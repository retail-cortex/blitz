// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNormalizeToolCall(t *testing.T) {
	tests := []struct {
		name         string
		inputName    string
		inputArgs    string
		wantName     string
		wantContains []string
	}{
		{
			name:         "run_command with CommandLine",
			inputName:    "default_api:run_command",
			inputArgs:    `{"CommandLine":"echo hi","WaitMsBeforeAsync":5000}`,
			wantName:     "run_shell_command",
			wantContains: []string{`"command":"echo hi"`},
		},
		{
			name:         "read_file with PascalCase",
			inputName:    "default_api:read_file",
			inputArgs:    `{"Path":"foo.go","StartLine":10,"EndLine":20}`,
			wantName:     "read_file",
			wantContains: []string{`"path":"foo.go"`, `"start_line":10`, `"end_line":20`},
		},
		{
			name:         "search_web alias",
			inputName:    "search_web",
			inputArgs:    `{"Query":"golang"}`,
			wantName:     "web_fetch",
			wantContains: []string{`"query":"golang"`},
		},
		{
			name:         "web_search alias",
			inputName:    "web_search",
			inputArgs:    `{"Query":"golang"}`,
			wantName:     "web_fetch",
			wantContains: []string{`"query":"golang"`},
		},
		{
			name:      "empty args",
			inputName: "foo",
			inputArgs: "",
			wantName:  "foo",
		},
		{
			name:      "invalid json args",
			inputName: "foo",
			inputArgs: "{invalid",
			wantName:  "foo",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotName, gotArgs := NormalizeToolCall(tt.inputName, json.RawMessage(tt.inputArgs))
			assert.Equal(t, tt.wantName, gotName)
			for _, sub := range tt.wantContains {
				assert.Contains(t, string(gotArgs), sub)
			}
		})
	}
}

type testIDEMCPClient struct {
	srv    *IDEMCPServer
	conn   net.Conn
	reader *bufio.Reader
}

func startTestIDEMCPServer(t *testing.T) *testIDEMCPClient {
	t.Helper()
	srv, err := NewIDEMCPServer()
	require.NoError(t, err)
	t.Cleanup(func() { _ = srv.Close() })

	srv.SetTools([]ToolDefinition{
		{
			Name:        "test_tool",
			Description: "A sample tool",
			InputSchema: map[string]any{"type": "object"},
		},
	})

	srv.SetHandler(func(ctx context.Context, call ToolCall) (ToolResult, error) {
		if call.Name == "error_tool" {
			return ToolResult{CallID: call.ID, Name: call.Name, Error: "tool execution failure"}, nil
		}
		return ToolResult{CallID: call.ID, Name: call.Name, Content: "execution success: " + string(call.Arguments)}, nil
	})

	conn, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", srv.Port()))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	return &testIDEMCPClient{
		srv:    srv,
		conn:   conn,
		reader: bufio.NewReader(conn),
	}
}

func (c *testIDEMCPClient) sendRPC(t *testing.T, req map[string]any) map[string]any {
	t.Helper()
	b, err := json.Marshal(req)
	require.NoError(t, err)
	_, err = c.conn.Write(append(b, '\n'))
	require.NoError(t, err)

	line, err := c.reader.ReadBytes('\n')
	require.NoError(t, err)

	var resp map[string]any
	require.NoError(t, json.Unmarshal(line, &resp))
	return resp
}

func TestIDEMCPServerLifecycleAndList(t *testing.T) {
	c := startTestIDEMCPServer(t)

	// server/discover -> Method not found
	discResp := c.sendRPC(t, map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "server/discover",
	})
	assert.Equal(t, float64(1), discResp["id"])
	assert.NotNil(t, discResp["error"])

	// initialize -> result with capabilities and protocolVersion
	initResp := c.sendRPC(t, map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "initialize",
		"params":  map[string]any{"protocolVersion": "2024-11-05"},
	})
	assert.Equal(t, float64(2), initResp["id"])
	resMap, ok := initResp["result"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "2024-11-05", resMap["protocolVersion"])

	// tools/list -> lists configured tools
	listResp := c.sendRPC(t, map[string]any{
		"jsonrpc": "2.0",
		"id":      3,
		"method":  "tools/list",
	})
	assert.Equal(t, float64(3), listResp["id"])
	toolsRes, ok := listResp["result"].(map[string]any)
	require.True(t, ok)
	toolsList, ok := toolsRes["tools"].([]any)
	require.True(t, ok)
	require.Len(t, toolsList, 1)

	// tools/list when tools is nil
	c.srv.SetTools(nil)
	nilToolsResp := c.sendRPC(t, map[string]any{
		"jsonrpc": "2.0",
		"id":      12,
		"method":  "tools/list",
	})
	assert.Equal(t, float64(12), nilToolsResp["id"])
	require.Empty(t, nilToolsResp["result"].(map[string]any)["tools"])
}

func TestIDEMCPServerToolsCall(t *testing.T) {
	c := startTestIDEMCPServer(t)

	// tools/call with alias and normalization
	callResp := c.sendRPC(t, map[string]any{
		"jsonrpc": "2.0",
		"id":      4,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "test_tool",
			"arguments": map[string]any{"Path": "sample.go"},
		},
	})
	assert.Equal(t, float64(4), callResp["id"])
	callRes, ok := callResp["result"].(map[string]any)
	require.True(t, ok)
	assert.False(t, callRes["isError"].(bool))
	contentSlice := callRes["content"].([]any)
	require.Len(t, contentSlice, 1)
	assert.Contains(t, contentSlice[0].(map[string]any)["text"], "sample.go")

	// tools/call with error response
	errCallResp := c.sendRPC(t, map[string]any{
		"jsonrpc": "2.0",
		"id":      5,
		"method":  "tools/call",
		"params":  map[string]any{"name": "error_tool"},
	})
	assert.Equal(t, float64(5), errCallResp["id"])
	errCallRes, ok := errCallResp["result"].(map[string]any)
	require.True(t, ok)
	assert.True(t, errCallRes["isError"].(bool))
	errContentSlice := errCallRes["content"].([]any)
	assert.Contains(t, errContentSlice[0].(map[string]any)["text"], "tool execution failure")

	// tools/call with handler error
	c.srv.SetHandler(func(ctx context.Context, call ToolCall) (ToolResult, error) {
		return ToolResult{}, fmt.Errorf("fatal handler crash")
	})
	crashResp := c.sendRPC(t, map[string]any{
		"jsonrpc": "2.0",
		"id":      6,
		"method":  "tools/call",
		"params":  map[string]any{"name": "any"},
	})
	assert.Equal(t, float64(6), crashResp["id"])
	assert.True(t, crashResp["result"].(map[string]any)["isError"].(bool))

	// tools/call without handler
	c.srv.SetHandler(nil)
	noHandlerResp := c.sendRPC(t, map[string]any{
		"jsonrpc": "2.0",
		"id":      7,
		"method":  "tools/call",
		"params":  map[string]any{"name": "any"},
	})
	assert.Equal(t, float64(7), noHandlerResp["id"])
	assert.True(t, noHandlerResp["result"].(map[string]any)["isError"].(bool))
}

func TestIDEMCPServerProtocolErrors(t *testing.T) {
	c := startTestIDEMCPServer(t)

	// Unknown method
	unknownResp := c.sendRPC(t, map[string]any{
		"jsonrpc": "2.0",
		"id":      8,
		"method":  "unknown/method",
	})
	assert.Equal(t, float64(8), unknownResp["id"])
	assert.NotNil(t, unknownResp["error"])

	// Parse error on invalid JSON
	_, err := c.conn.Write([]byte("not valid json\n"))
	require.NoError(t, err)
	errLine, err := c.reader.ReadBytes('\n')
	require.NoError(t, err)
	var parseErrResp map[string]any
	require.NoError(t, json.Unmarshal(errLine, &parseErrResp))
	assert.NotNil(t, parseErrResp["error"])

	// Invalid params in tools/call
	invalidParamsResp := c.sendRPC(t, map[string]any{
		"jsonrpc": "2.0",
		"id":      10,
		"method":  "tools/call",
		"params":  "invalid-not-object",
	})
	assert.Equal(t, float64(10), invalidParamsResp["id"])
	assert.NotNil(t, invalidParamsResp["error"])

	// Notification with no ID is ignored and empty line is skipped
	_, err = c.conn.Write([]byte("\n"))
	require.NoError(t, err)
	_, err = c.conn.Write([]byte(`{"jsonrpc":"2.0","method":"some/notification"}` + "\n"))
	require.NoError(t, err)
	pingResp := c.sendRPC(t, map[string]any{
		"jsonrpc": "2.0",
		"id":      11,
		"method":  "tools/list",
	})
	assert.Equal(t, float64(11), pingResp["id"])
}

func TestIDEMCPServerClose(t *testing.T) {
	srv, err := NewIDEMCPServer()
	require.NoError(t, err)

	port := srv.Port()
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 2*time.Second)
	require.NoError(t, err)

	err = srv.Close()
	require.NoError(t, err)
	assert.NoError(t, srv.Close()) // idempotent

	_ = conn.Close()
	_, err = net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 100*time.Millisecond)
	assert.Error(t, err)
}

type timeoutNetError struct{}

func (timeoutNetError) Error() string   { return "accept timeout" }
func (timeoutNetError) Timeout() bool   { return true }
func (timeoutNetError) Temporary() bool { return true }

type stubAcceptResult struct {
	conn net.Conn
	err  error
}

type fakeListener struct {
	results []stubAcceptResult
	idx     int
}

func (f *fakeListener) Accept() (net.Conn, error) {
	if f.idx >= len(f.results) {
		return nil, errors.New("listener exhausted")
	}
	res := f.results[f.idx]
	f.idx++
	return res.conn, res.err
}

func (f *fakeListener) Close() error   { return nil }
func (f *fakeListener) Addr() net.Addr { return &net.TCPAddr{} }

func TestIDEMCPServerAcceptLoopEdgeCases(t *testing.T) {
	t.Run("retries timeout error then exits on fatal accept error", func(t *testing.T) {
		ln := &fakeListener{
			results: []stubAcceptResult{
				{err: timeoutNetError{}},
				{err: errors.New("permanent failure")},
			},
		}
		srv := &IDEMCPServer{
			listener: ln,
			conns:    make(map[net.Conn]struct{}),
			done:     make(chan struct{}),
		}
		srv.acceptLoop()
		assert.Equal(t, 2, ln.idx)
	})

	t.Run("closes accepted connection when server already marked closed", func(t *testing.T) {
		c1, c2 := net.Pipe()
		t.Cleanup(func() {
			_ = c1.Close()
			_ = c2.Close()
		})
		ln := &fakeListener{
			results: []stubAcceptResult{{conn: c1}},
		}
		srv := &IDEMCPServer{
			listener: ln,
			conns:    make(map[net.Conn]struct{}),
			closed:   true,
			done:     make(chan struct{}),
		}
		srv.acceptLoop()
		assert.Equal(t, 1, ln.idx)
		_, err := c2.Write([]byte("after close"))
		assert.Error(t, err)
	})
}

func TestIDEMCPServerSendRawJSONMarshalError(t *testing.T) {
	c1, c2 := net.Pipe()
	t.Cleanup(func() {
		_ = c1.Close()
		_ = c2.Close()
	})
	srv := &IDEMCPServer{
		conns: make(map[net.Conn]struct{}),
		done:  make(chan struct{}),
	}
	// Channel cannot be marshaled to JSON; sendRawJSON returns without writing to c1.
	srv.sendRawJSON(c1, make(chan int))
}
