// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine"
	"github.com/retail-cortex/blitz/pkg/engine/runtime"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/genai"
)

// Implements: SRV-08

type bearerTransport struct {
	token string
	base  http.RoundTripper
}

func (b bearerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	clone := r.Clone(r.Context())
	if b.token != "" {
		clone.Header.Set("Authorization", "Bearer "+b.token)
	}
	return b.base.RoundTrip(clone)
}

func serveMCP(t *testing.T, token string, replies ...*genai.Content) (*httptest.Server, *Server) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("MODENV_PREFIX", "")
	t.Chdir(t.TempDir())
	var opts []Option
	if token != "" {
		opts = append(opts, WithMCPToken(token))
	}
	s := New(func(ctx context.Context, dir string) (*engine.Workspace, error) {
		cfg := config.DefaultConfig()
		cfg.Tools.WorkspaceDir = dir
		cfg.Session.StorageDir = t.TempDir()
		return engine.Open(ctx, cfg, engine.Options{
			Model: runtime.NewMockLLM("gemini-3.8-flash", replies...),
		})
	}, opts...)
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(func() {
		ts.Close()
		_ = s.Close()
	})
	return ts, s
}

func connectMCPClient(t *testing.T, endpoint, token string) *mcp.ClientSession {
	t.Helper()
	hc := &http.Client{Transport: bearerTransport{token: token, base: http.DefaultTransport}}
	t.Cleanup(hc.CloseIdleConnections)
	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "1.0"}, nil)
	sess, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{
		Endpoint:   endpoint,
		HTTPClient: hc,
	}, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = sess.Close() })
	return sess
}

func decodeToolResult[T any](t *testing.T, res *mcp.CallToolResult) T {
	t.Helper()
	if res.IsError {
		var msg string
		if len(res.Content) > 0 {
			if tc, ok := res.Content[0].(*mcp.TextContent); ok {
				msg = tc.Text
			}
		}
		require.False(t, res.IsError, "unexpected tool error: %s", msg)
	}
	var out T
	if res.StructuredContent != nil {
		raw, err := json.Marshal(res.StructuredContent)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(raw, &out))
		return out
	}
	require.NotEmpty(t, res.Content)
	tc, ok := res.Content[0].(*mcp.TextContent)
	require.True(t, ok)
	require.NoError(t, json.Unmarshal([]byte(tc.Text), &out))
	return out
}

func TestMCPEndpointAuth(t *testing.T) {
	ts, s := serveMCP(t, "secret-mcp-token")
	assert.Equal(t, "secret-mcp-token", s.MCPToken())

	for _, tc := range []struct {
		name   string
		header string
		status int
	}{
		{"missing authorization", "", http.StatusUnauthorized},
		{"wrong scheme", "Basic abc", http.StatusUnauthorized},
		{"wrong token", "Bearer wrong-token", http.StatusUnauthorized},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req, err := http.NewRequest(http.MethodPost, ts.URL+"/mcp", nil)
			require.NoError(t, err)
			if tc.header != "" {
				req.Header.Set("Authorization", tc.header)
			}
			resp, err := http.DefaultClient.Do(req)
			require.NoError(t, err)
			defer resp.Body.Close()
			assert.Equal(t, tc.status, resp.StatusCode)
			assert.Contains(t, resp.Header.Get("WWW-Authenticate"), "Bearer")
		})
	}

	// Default generated token is non-empty and works.
	tsAuto, sAuto := serveMCP(t, "")
	require.NotEmpty(t, sAuto.MCPToken())
	sess := connectMCPClient(t, tsAuto.URL+"/mcp", sAuto.MCPToken())
	listed, err := sess.ListTools(context.Background(), nil)
	require.NoError(t, err)
	assert.Len(t, listed.Tools, 5)

	// Pre-authenticated enterprise caller via WithCaller bypasses local token check.
	req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
	assert.False(t, s.authorizeMCP(req))
	req = req.WithContext(WithCaller(req.Context(), "ent-user-42"))
	assert.True(t, s.authorizeMCP(req))
}

func callMCPTool(t *testing.T, sess *mcp.ClientSession, name string, args map[string]any) *mcp.CallToolResult {
	t.Helper()
	res, err := sess.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      name,
		Arguments: args,
	})
	require.NoError(t, err)
	return res
}

func callMCPToolDecode[T any](t *testing.T, sess *mcp.ClientSession, name string, args map[string]any) T {
	t.Helper()
	return decodeToolResult[T](t, callMCPTool(t, sess, name, args))
}

func writeTestMCPWorkflow(t *testing.T, dir, name, body string) {
	t.Helper()
	wfDir := filepath.Join(dir, ".agents", "workflows")
	require.NoError(t, os.MkdirAll(wfDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(wfDir, name+".flow.yaml"), []byte(body), 0o644))
}

func waitMCPRunDone(t *testing.T, s *Server, runID string) {
	t.Helper()
	run, err := s.run(runID)
	require.NoError(t, err)
	<-run.done
}

func verifyMCPWorkflowRun(t *testing.T, sess *mcp.ClientSession, dir string) {
	t.Helper()
	writeTestMCPWorkflow(t, dir, "hello", `description: Say hello
nodes:
  - {id: greet, type: agent, title: Greet, instructions: Say hello.}
`)
	wfOut := callMCPToolDecode[mcpWorkflowRunOut](t, sess, "blitz_workflow_run", map[string]any{
		"workspace": dir,
		"workflow":  "hello",
		"input":     "world",
	})
	assert.Equal(t, "hello", wfOut.Workflow)
	assert.Equal(t, "done", wfOut.Status)
	assert.Equal(t, "workflow step output", wfOut.Output)
	require.NotEmpty(t, wfOut.Steps)

	badWf := callMCPTool(t, sess, "blitz_workflow_run", map[string]any{
		"workspace": dir,
		"workflow":  "does-not-exist",
	})
	assert.True(t, badWf.IsError)
}

func TestMCPEndpointThreadAndWorkflowTools(t *testing.T) {
	ts, s := serveMCP(t, "test-token", text("first reply"), text("background reply"), text("workflow step output"))
	sess := connectMCPClient(t, ts.URL+"/mcp", s.MCPToken())
	dir := t.TempDir()

	listed, err := sess.ListTools(context.Background(), nil)
	require.NoError(t, err)
	var names []string
	for _, tool := range listed.Tools {
		names = append(names, tool.Name)
	}
	assert.ElementsMatch(t, []string{
		"blitz_thread_start",
		"blitz_thread_send",
		"blitz_thread_show",
		"blitz_thread_list",
		"blitz_workflow_run",
	}, names)

	started := callMCPToolDecode[mcpThreadSummary](t, sess, "blitz_thread_start", map[string]any{"workspace": dir, "title": "MCP Thread"})
	require.NotEmpty(t, started.SessionID)
	assert.Equal(t, "MCP Thread", started.Title)

	sent := callMCPToolDecode[mcpThreadSendOut](t, sess, "blitz_thread_send", map[string]any{
		"workspace": dir, "session_id": started.SessionID, "prompt": "hello via mcp",
	})
	assert.Equal(t, started.SessionID, sent.SessionID)
	assert.Equal(t, "done", sent.Status)
	assert.Equal(t, "first reply", sent.Output)

	shown := callMCPToolDecode[mcpThreadShowOut](t, sess, "blitz_thread_show", map[string]any{
		"workspace": dir, "session_id": started.SessionID,
	})
	assert.Equal(t, started.SessionID, shown.Thread.SessionID)
	require.Len(t, shown.Messages, 2)
	assert.Equal(t, "hello via mcp", shown.Messages[0].Text)
	assert.Equal(t, "first reply", shown.Messages[1].Text)

	threads := callMCPToolDecode[mcpThreadListOut](t, sess, "blitz_thread_list", map[string]any{"workspace": dir})
	require.NotEmpty(t, threads.Threads)
	assert.Equal(t, started.SessionID, threads.Threads[0].SessionID)

	bg := callMCPToolDecode[mcpThreadSendOut](t, sess, "blitz_thread_send", map[string]any{
		"workspace": dir, "session_id": started.SessionID, "prompt": "run in bg", "wait": false,
	})
	assert.Equal(t, started.SessionID, bg.SessionID)
	assert.NotEmpty(t, bg.RunID)
	waitMCPRunDone(t, s, bg.RunID)

	verifyMCPWorkflowRun(t, sess, dir)
}

func assertMCPToolErrors(t *testing.T, sess *mcp.ClientSession, cases []struct {
	name string
	tool string
	args map[string]any
}) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := callMCPTool(t, sess, tc.tool, tc.args)
			assert.True(t, res.IsError, "expected tool error for %s", tc.name)
		})
	}
}

func verifyMCPAutoSessionAndWorkflows(t *testing.T, s *Server, sess *mcp.ClientSession, dir string) {
	t.Helper()
	sent := callMCPToolDecode[mcpThreadSendOut](t, sess, "blitz_thread_send", map[string]any{"workspace": dir, "prompt": "hello auto"})
	require.NotEmpty(t, sent.SessionID)
	assert.Equal(t, "auto session reply", sent.Output)

	shown := callMCPToolDecode[mcpThreadShowOut](t, sess, "blitz_thread_show", map[string]any{
		"workspace": dir, "include_messages": false,
	})
	assert.Equal(t, sent.SessionID, shown.Thread.SessionID)
	assert.Empty(t, shown.Messages)

	callMCPTool(t, sess, "blitz_thread_start", map[string]any{"workspace": dir, "title": "Second"})
	listed := callMCPToolDecode[mcpThreadListOut](t, sess, "blitz_thread_list", map[string]any{"workspace": dir, "limit": 1})
	assert.Len(t, listed.Threads, 1)

	writeTestMCPWorkflow(t, dir, "bg", `description: Background
nodes:
  - {id: step1, type: agent, title: Step 1, instructions: Say ok.}
`)
	for _, args := range []map[string]any{
		{"workspace": dir, "workflow": "bg", "wait": false},
		{"workspace": dir, "workflow": "bg", "session_id": sent.SessionID, "wait": false},
	} {
		wfOut := callMCPToolDecode[mcpWorkflowRunOut](t, sess, "blitz_workflow_run", args)
		assert.NotEmpty(t, wfOut.RunID)
		waitMCPRunDone(t, s, wfOut.RunID)
	}
}

func TestMCPEndpointErrorsAndEdgeCases(t *testing.T) {
	// WithMCPToken with whitespace does not overwrite generated token.
	ts, s := serveMCP(t, "   ", text("auto session reply"), text("bg workflow 1"), text("bg workflow 2"), text("reuse active reply"))
	assert.NotEmpty(t, s.MCPToken())
	sess := connectMCPClient(t, ts.URL+"/mcp", s.MCPToken())
	dir := t.TempDir()

	assertMCPToolErrors(t, sess, []struct {
		name string
		tool string
		args map[string]any
	}{
		{"start missing workspace", "blitz_thread_start", map[string]any{"workspace": " "}},
		{"start invalid workspace", "blitz_thread_start", map[string]any{"workspace": "relative/path"}},
		{"send missing workspace", "blitz_thread_send", map[string]any{"workspace": "", "prompt": "hi"}},
		{"send missing prompt", "blitz_thread_send", map[string]any{"workspace": dir, "prompt": "  "}},
		{"send invalid workspace", "blitz_thread_send", map[string]any{"workspace": "relative/path", "prompt": "hi"}},
		{"show missing workspace", "blitz_thread_show", map[string]any{"workspace": ""}},
		{"show no active session", "blitz_thread_show", map[string]any{"workspace": dir}},
		{"show session not found", "blitz_thread_show", map[string]any{"workspace": dir, "session_id": "nonexistent"}},
		{"list missing workspace", "blitz_thread_list", map[string]any{"workspace": ""}},
		{"workflow missing workspace", "blitz_workflow_run", map[string]any{"workspace": "", "workflow": "hello"}},
		{"workflow missing name", "blitz_workflow_run", map[string]any{"workspace": dir, "workflow": "/"}},
		{"show invalid workspace", "blitz_thread_show", map[string]any{"workspace": "rel/path"}},
		{"list invalid workspace", "blitz_thread_list", map[string]any{"workspace": "rel/path"}},
		{"workflow invalid workspace", "blitz_workflow_run", map[string]any{"workspace": "rel/path", "workflow": "bg"}},
		{"start worktree non-repo", "blitz_thread_start", map[string]any{"workspace": dir, "worktree": true, "worktree_name": "wt"}},
	})

	// Unknown tool returns protocol error.
	_, err := sess.CallTool(context.Background(), &mcp.CallToolParams{Name: "blitz_unknown_tool", Arguments: map[string]any{}})
	assert.Error(t, err)

	verifyMCPAutoSessionAndWorkflows(t, s, sess, dir)

	// blitz_thread_start with worktree=true on a real git repo.
	repoDir := initTestGitRepo(t)
	wtStarted := callMCPToolDecode[mcpThreadSummary](t, sess, "blitz_thread_start", map[string]any{
		"workspace": repoDir, "worktree": true, "worktree_name": "mcp-wt", "title": "WT Thread",
	})
	assert.Equal(t, "mcp-wt", wtStarted.Worktree)
	assert.Equal(t, "WT Thread", wtStarted.Title)

	// blitz_thread_send reusing active session (no session_id passed).
	sendActiveRes := callMCPTool(t, sess, "blitz_thread_send", map[string]any{"workspace": dir, "prompt": "reuse active"})
	assert.False(t, sendActiveRes.IsError)

	// authorizeMCP returns false when mcpToken is empty.
	sEmpty := &Server{}
	assert.False(t, sEmpty.authorizeMCP(httptest.NewRequest(http.MethodPost, "/mcp", nil)))

	// Closing server while an MCP client session is connected exercises closeMCP loop.
	require.NoError(t, s.Close())
}

func TestMCPEndpointExtraBranches(t *testing.T) {
	ts, s := serveMCP(t, "tok", genai.NewContentFromText("ok", genai.RoleModel), genai.NewContentFromText("ok2", genai.RoleModel))
	sess := connectMCPClient(t, ts.URL+"/mcp", "tok")
	ctx := context.Background()

	dir := t.TempDir()
	wfDir := filepath.Join(dir, ".agents", "workflows")
	require.NoError(t, os.MkdirAll(wfDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(wfDir, "failflow.flow.yaml"), []byte("description: Fail\nnodes:\n  - {id: step1, type: agent, title: Step1, instructions: Do it.}\n"), 0o644))

	// Create two sessions with messages so both appear in list, then list with limit=1.
	for i := 0; i < 2; i++ {
		res, err := sess.CallTool(ctx, &mcp.CallToolParams{
			Name:      "blitz_thread_start",
			Arguments: map[string]any{"workspace": dir},
		})
		require.NoError(t, err)
		started := decodeToolResult[mcpThreadSummary](t, res)
		sendRes, err := sess.CallTool(ctx, &mcp.CallToolParams{
			Name:      "blitz_thread_send",
			Arguments: map[string]any{"workspace": dir, "session_id": started.SessionID, "prompt": "hi"},
		})
		require.NoError(t, err)
		require.False(t, sendRes.IsError)
	}
	listRes, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name:      "blitz_thread_list",
		Arguments: map[string]any{"workspace": dir, "all": true, "limit": 1},
	})
	require.NoError(t, err)
	listed := decodeToolResult[mcpThreadListOut](t, listRes)
	assert.Len(t, listed.Threads, 1)

	// Calling mcpThreadSend directly with a cancelled context exercises runErr != nil.
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	_, sendOut, sendErr := s.mcpThreadSend(cctx, nil, mcpThreadSendIn{Workspace: dir, Prompt: "hi"})
	require.NoError(t, sendErr)
	assert.Equal(t, "failed", sendOut.Status)
	assert.NotEmpty(t, sendOut.Error)

	// Calling mcpWorkflowRun directly with a cancelled context exercises runErr != nil.
	_, wfOut, wfErr := s.mcpWorkflowRun(cctx, nil, mcpWorkflowRunIn{Workspace: dir, Workflow: "failflow"})
	require.NoError(t, wfErr)
	assert.Equal(t, "failed", wfOut.Status)
	assert.NotEmpty(t, wfOut.Error)
}
