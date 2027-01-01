// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package runtime

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine/runtime/wirefake"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func realtimeConfig(t *testing.T) *config.Config {
	t.Helper()
	t.Setenv("OPENAI_API_KEY", "test-key")
	c := config.DefaultConfig()
	c.Dir = t.TempDir()
	c.LLM.OpenAI.Auth = "chatgpt"
	c.Voice = config.VoiceConfig{Enabled: true, Engine: "openai"}
	return c
}

// VOX-81: a plan or workspace key alone must never open a socket.
func TestOpenAIVoiceReadiness(t *testing.T) {
	c := realtimeConfig(t)
	require.NoError(t, CheckOpenAIVoice(c))
	t.Setenv("OPENAI_API_KEY", "")
	assert.ErrorIs(t, CheckOpenAIVoice(c), ErrRealtimeKey)
	c.LLM.OpenAI.BaseURL = "https://other.invalid"
	assert.ErrorIs(t, CheckOpenAIVoice(c), ErrRealtimeEndpoint)
	c.Voice.OpenAIModel = "bogus"
	assert.ErrorIs(t, CheckOpenAIVoice(c), ErrRealtimeModel)
	c.Enterprise.URL = "https://org.invalid"
	assert.ErrorIs(t, CheckOpenAIVoice(c), ErrOwnProviderOff)
	c.Voice.Enabled = false
	_, err := NewOpenAIVoice(t.Context(), c, RealtimeOptions{})
	assert.ErrorIs(t, err, ErrRealtimeStopped)
}

// VOX-82: verify GA setup, duration including the filter tail and cancellation.
func TestOpenAIVoiceSocket(t *testing.T) {
	c := realtimeConfig(t)
	c.Voice.Listen = "hold"
	f := wirefake.NewRealtime(t, "")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s, err := dialRealtime(ctx, c, RealtimeOptions{Instructions: "hello", Tools: []RealtimeTool{{Name: "status", Type: "function"}}}, f.Dial)
	require.NoError(t, err)
	defer s.Close()
	setup := f.Next("session.update")["session"].(map[string]any)
	assert.Equal(t, "hello", setup["instructions"])
	assert.Nil(t, setup["audio"].(map[string]any)["input"].(map[string]any)["turn_detection"])
	for range 2 {
		require.NoError(t, s.Send(RealtimeCommand{Kind: "audio", Audio: make([]byte, 3200)}))
	}
	require.NoError(t, s.Send(RealtimeCommand{Kind: "commit"}))
	n := 0
	for range 3 {
		b, err := base64.StdEncoding.DecodeString(f.Next("input_audio_buffer.append")["audio"].(string))
		require.NoError(t, err)
		n += len(b)
	}
	assert.InDelta(t, 9600, n, 2)
	f.Next("input_audio_buffer.commit")
	for _, tc := range []struct{ cmd, kind string }{{"tell", "conversation.item.create"}, {"respond", "response.create"}, {"cancel", "response.cancel"}, {"truncate", "conversation.item.truncate"}, {"result", "conversation.item.create"}} {
		require.NoError(t, s.Send(RealtimeCommand{Kind: tc.cmd, ID: "i", Text: "ok"}))
		f.Next(tc.kind)
	}
	f.Send(`{"type":"response.output_audio.delta","item_id":"i","response_id":"r","delta":"AQI="}`)
	ev, err := s.Read()
	require.NoError(t, err)
	assert.Equal(t, []byte{1, 2}, ev.PCM)
	cancel()
	select {
	case <-f.Stopped():
	case <-time.After(3 * time.Second):
		t.Fatal("socket left open")
	}
	_, err = s.Read()
	assert.ErrorIs(t, err, ErrRealtimeStopped)
}

func TestRealtimeSetupFailure(t *testing.T) {
	for _, tc := range []struct {
		name, frame string
		err         error
	}{
		{"quota", `{"type":"error","error":{"code":"insufficient_quota","message":"private"}}`, ErrRealtimeQuota},
		{"key", `{"type":"error","error":{"code":"invalid_api_key"}}`, ErrRealtimeKey},
		{"access", `{"type":"error","error":{"code":"model_not_found"}}`, ErrRealtimeModel},
		{"malformed", `{`, ErrRealtimeStopped}, {"wrong setup", `{"type":"session.updated"}`, ErrRealtimeModel},
		{"bad audio", `{"type":"response.output_audio.delta","delta":"!!"}`, ErrRealtimeStopped},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := wirefake.NewRealtime(t, tc.frame)
			_, err := dialRealtime(t.Context(), realtimeConfig(t), RealtimeOptions{Instructions: "sample"}, f.Dial)
			assert.ErrorIs(t, err, tc.err)
			assert.NotContains(t, err.Error(), "private")
		})
	}
}

func TestRealtimeTapAndDisconnect(t *testing.T) {
	f := wirefake.NewRealtime(t, "")
	c := realtimeConfig(t)
	s, err := dialRealtime(t.Context(), c, RealtimeOptions{Instructions: "talk", Tools: []RealtimeTool{{Name: "status", Type: "function"}}}, f.Dial)
	require.NoError(t, err)
	defer s.Close()
	setup := f.Next("session.update")["session"].(map[string]any)
	input := setup["audio"].(map[string]any)["input"].(map[string]any)
	assert.Equal(t, map[string]any{"type": "server_vad", "create_response": false, "interrupt_response": false}, input["turn_detection"])
	assert.NotNil(t, input["transcription"])
	assert.ErrorIs(t, s.Send(RealtimeCommand{Kind: "audio", Audio: []byte{1}}), ErrRealtimeStopped)
	f.Send(`{"type":"response.done","response":{"status":"failed","status_details":{"error":{"type":"rate_limit_error"}}}}`)
	_, err = s.Read()
	assert.ErrorIs(t, err, ErrRealtimeQuota)
	f.Drop()
	_, err = s.Read()
	assert.ErrorIs(t, err, ErrRealtimeStopped)
}

func TestRealtimeHandshakeRefused(t *testing.T) {
	for status, want := range map[int]error{401: ErrRealtimeKey, 403: ErrRealtimeModel, 429: ErrRealtimeQuota, 500: ErrRealtimeStopped} {
		_, err := dialRealtime(t.Context(), realtimeConfig(t), RealtimeOptions{}, func(context.Context, string, http.Header) (*websocket.Conn, *http.Response, error) {
			return nil, &http.Response{StatusCode: status, Body: http.NoBody}, errors.New("private")
		})
		assert.ErrorIs(t, err, want)
	}
}
