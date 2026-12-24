// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package acp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type stubTransport struct {
	sendFn func(ctx context.Context, msg []byte) error
	recvCh chan recvResult
	once   sync.Once
}

type recvResult struct {
	msg []byte
	err error
}

func newStubTransport(sendFn func(ctx context.Context, msg []byte) error) *stubTransport {
	return &stubTransport{
		sendFn: sendFn,
		recvCh: make(chan recvResult, 4),
	}
}

func (s *stubTransport) Send(ctx context.Context, msg []byte) error {
	if s.sendFn != nil {
		return s.sendFn(ctx, msg)
	}
	return nil
}

func (s *stubTransport) Receive(ctx context.Context) ([]byte, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case r, ok := <-s.recvCh:
		if !ok {
			return nil, io.EOF
		}
		return r.msg, r.err
	}
}

func (s *stubTransport) Close() error {
	s.once.Do(func() { close(s.recvCh) })
	return nil
}

func TestClientNonFallbackRPCErrors(t *testing.T) {
	tests := []struct {
		name       string
		wantMethod string
		invoke     func(ctx context.Context, c *Client) error
	}{
		{
			name:       "NewSession returns internal error without fallback",
			wantMethod: "session/new",
			invoke: func(ctx context.Context, c *Client) error {
				_, err := c.NewSession(ctx, SessionNewParams{SessionID: "s1"})
				return err
			},
		},
		{
			name:       "CreateSession returns internal error without fallback",
			wantMethod: "session/create",
			invoke: func(ctx context.Context, c *Client) error {
				_, err := c.CreateSession(ctx, SessionCreateParams{SessionID: "s2"})
				return err
			},
		},
		{
			name:       "Prompt returns RPC error",
			wantMethod: "session/prompt",
			invoke: func(ctx context.Context, c *Client) error {
				_, err := c.Prompt(ctx, SessionPromptParams{SessionID: "s3"}, nil)
				return err
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()

			clientTr, serverTr := NewPipePair()
			t.Cleanup(func() { _ = serverTr.Close() })
			client := NewClient(clientTr)
			t.Cleanup(func() { _ = client.Close() })

			go func() {
				req, ok := recvTestRequest(t, ctx, serverTr, tc.wantMethod)
				if !ok {
					return
				}
				sendTestResponse(t, ctx, serverTr, req.ID, nil, &RPCError{Code: CodeInternalError, Message: "boom"})
			}()

			err := tc.invoke(ctx, client)
			require.Error(t, err)
			assert.ErrorContains(t, err, "boom")
		})
	}
}

func TestClientCallSendAndTimeoutErrors(t *testing.T) {
	t.Run("transport send failure", func(t *testing.T) {
		tr := newStubTransport(func(context.Context, []byte) error {
			return errors.New("broken pipe")
		})
		client := NewClient(tr)
		t.Cleanup(func() { _ = client.Close() })

		err := client.Call(context.Background(), "ping", nil, nil)
		require.Error(t, err)
		assert.ErrorContains(t, err, "acp send: broken pipe")
	})

	t.Run("context deadline exceeded while awaiting response", func(t *testing.T) {
		tr := newStubTransport(nil)
		client := NewClient(tr)
		t.Cleanup(func() { _ = client.Close() })

		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		defer cancel()

		err := client.Call(ctx, "slow/method", nil, nil)
		assert.ErrorIs(t, err, context.DeadlineExceeded)
	})

	t.Run("client closed while awaiting response", func(t *testing.T) {
		sent := make(chan struct{}, 1)
		tr := newStubTransport(func(context.Context, []byte) error {
			sent <- struct{}{}
			return nil
		})
		client := NewClient(tr)

		done := make(chan error, 1)
		go func() {
			done <- client.Call(context.Background(), "hang/method", nil, nil)
		}()

		<-sent
		require.NoError(t, client.Close())
		assert.NoError(t, <-done)
	})
}

func TestClientReadLoopPeerDisconnect(t *testing.T) {
	sent := make(chan struct{}, 1)
	tr := newStubTransport(func(context.Context, []byte) error {
		sent <- struct{}{}
		return nil
	})
	client := NewClient(tr)
	t.Cleanup(func() { _ = client.Close() })

	errCh := make(chan error, 1)
	go func() {
		errCh <- client.Call(context.Background(), "wait/disconnect", nil, nil)
	}()

	<-sent
	tr.recvCh <- recvResult{err: io.ErrUnexpectedEOF}

	err := <-errCh
	require.Error(t, err)
	assert.True(t, client.Closed())
}

func TestDecodeCallResponseNilAndDuplicateResponse(t *testing.T) {
	err := decodeCallResponse(nil, nil)
	assert.ErrorContains(t, err, "closed without response")

	tr := newStubTransport(nil)
	client := NewClient(tr)
	t.Cleanup(func() { _ = client.Close() })

	ch, unregister, err := client.registerPendingRequest("42")
	require.NoError(t, err)
	defer unregister()

	raw, err := json.Marshal(Response{JSONRPC: "2.0", ID: ID{Num: 42}, Result: json.RawMessage(`{"ok":true}`)})
	require.NoError(t, err)

	// First response fills the buffered channel; second takes the non-blocking default branch.
	client.handleMessage(raw)
	client.handleMessage(raw)
	resp := <-ch
	require.NotNil(t, resp)
	assert.Equal(t, int64(42), resp.ID.Num)
}
