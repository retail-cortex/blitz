// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine"
	"github.com/retail-cortex/blitz/pkg/engine/audit"
	"github.com/retail-cortex/blitz/pkg/engine/runtime"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/genai"
)

func readAuditEntries(t *testing.T, path string) []audit.Entry {
	t.Helper()
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	var out []audit.Entry
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var e audit.Entry
		require.NoError(t, json.Unmarshal([]byte(line), &e))
		out = append(out, e)
	}
	return out
}

func serveExternalDirsAudit(t *testing.T, home, globalExt, cliExt, auditDir string) (pb.WorkspaceServiceClient, *Server) {
	t.Helper()
	globalCfg := filepath.Join(home, ".blitz")
	require.NoError(t, os.MkdirAll(globalCfg, 0o700))
	globalTOML := strings.Join([]string{
		"[audit]",
		"enabled = true",
		"dir = " + strconv.Quote(auditDir),
		"",
		"[sandbox]",
		"read_only_paths = [" + strconv.Quote(globalExt) + "]",
	}, "\n") + "\n"
	require.NoError(t, os.WriteFile(filepath.Join(globalCfg, ".env.toml"), []byte(globalTOML), 0o600))

	s := New(func(ctx context.Context, dir string) (*engine.Workspace, error) {
		cfg, err := config.LoadWorkspace("", dir)
		if err != nil {
			return nil, err
		}
		cfg.Tools.WorkspaceDir = dir
		cfg.Session.StorageDir = t.TempDir()
		cfg.Images.Dir = t.TempDir()
		cfg.Sandbox.AllowedPaths = append(cfg.Sandbox.AllowedPaths, cliExt)
		return engine.Open(ctx, cfg, engine.Options{
			Model: runtime.NewMockLLM("gemini-3.8-flash", genai.NewContentFromText("ok", genai.RoleModel)),
		})
	}, WithCLIAddDirs([]string{cliExt}))
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(func() { srv.Close(); s.Close() })
	return pb.NewWorkspaceServiceClient(http.DefaultClient, srv.URL), s
}

func assertExternalDirTypedErrors(t *testing.T, ctx context.Context, w pb.WorkspaceServiceClient, ws, home, roExt, globalExt string) {
	t.Helper()
	// Typed error reason checks.
	_, err := w.AddExternalDir(ctx, connect.NewRequest(&pb.AddExternalDirRequest{
		Workspace: ws,
		Path:      home,
		Mode:      pb.ExternalDirMode_EXTERNAL_DIR_MODE_READ_ONLY,
	}))
	code, info := errorReason(t, err)
	assert.Equal(t, connect.CodePermissionDenied, code)
	assert.Equal(t, "BLOCKED_EXTERNAL_DIR", info.Reason)

	_, err = w.AddExternalDir(ctx, connect.NewRequest(&pb.AddExternalDirRequest{
		Workspace: ws,
		Path:      roExt,
		Mode:      pb.ExternalDirMode_EXTERNAL_DIR_MODE_READ_ONLY,
	}))
	code, info = errorReason(t, err)
	assert.Equal(t, connect.CodeAlreadyExists, code)
	assert.Equal(t, "EXTERNAL_DIR_EXISTS", info.Reason)

	_, err = w.UpdateExternalDir(ctx, connect.NewRequest(&pb.UpdateExternalDirRequest{
		Workspace: ws,
		Path:      globalExt,
		Mode:      pb.ExternalDirMode_EXTERNAL_DIR_MODE_READ_WRITE,
	}))
	code, info = errorReason(t, err)
	assert.Equal(t, connect.CodeFailedPrecondition, code)
	assert.Equal(t, "EXTERNAL_DIR_GLOBAL_READONLY", info.Reason)

	_, err = w.RemoveExternalDir(ctx, connect.NewRequest(&pb.RemoveExternalDirRequest{
		Workspace: ws,
		Path:      filepath.Join(t.TempDir(), "missing"),
	}))
	code, info = errorReason(t, err)
	assert.Equal(t, connect.CodeNotFound, code)
	assert.Equal(t, "EXTERNAL_DIR_NOT_FOUND", info.Reason)

	_, err = w.AddExternalDir(ctx, connect.NewRequest(&pb.AddExternalDirRequest{
		Workspace: ws,
		Path:      ws,
		Mode:      pb.ExternalDirMode_EXTERNAL_DIR_MODE_READ_ONLY,
	}))
	code, info = errorReason(t, err)
	assert.Equal(t, connect.CodeInvalidArgument, code)
	assert.Equal(t, "INVALID_EXTERNAL_DIR", info.Reason)
}

func TestExternalDirsServiceLifecycleAndAudit(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("MODENV_PREFIX", "")

	ws := t.TempDir()
	roExt := t.TempDir()
	rwExt := t.TempDir()
	globalExt := t.TempDir()
	cliExt := t.TempDir()
	auditDir := filepath.Join(t.TempDir(), "audit")

	w, s := serveExternalDirsAudit(t, home, globalExt, cliExt, auditDir)
	ctx := context.Background()

	// Closed workspace is not opened eagerly when listing or mutating.
	listResp, err := w.ListExternalDirs(ctx, connect.NewRequest(&pb.ListExternalDirsRequest{Workspace: ws}))
	require.NoError(t, err)
	assert.Empty(t, s.openDirs(), "ListExternalDirs must not open a closed workspace")
	assert.False(t, listResp.Msg.NeedsReopen)
	require.Len(t, listResp.Msg.Dirs, 2) // globalExt + cliExt

	addRO, err := w.AddExternalDir(ctx, connect.NewRequest(&pb.AddExternalDirRequest{
		Workspace: ws,
		Path:      roExt,
		Mode:      pb.ExternalDirMode_EXTERNAL_DIR_MODE_READ_ONLY,
	}))
	require.NoError(t, err)
	assert.False(t, addRO.Msg.Reopened)
	assert.False(t, addRO.Msg.NeedsReopen)
	assert.Empty(t, s.openDirs(), "AddExternalDir on a closed workspace must keep it closed")

	// Verify closed-workspace audit record was written with "local" fallback.
	auditFiles, err := filepath.Glob(filepath.Join(auditDir, "audit-*.jsonl"))
	require.NoError(t, err)
	require.NotEmpty(t, auditFiles)
	entries := readAuditEntries(t, auditFiles[0])
	require.NotEmpty(t, entries)
	last := entries[len(entries)-1]
	assert.Equal(t, audit.KindExternalDir, last.Kind)
	assert.Equal(t, "local", last.Caller)
	assert.Equal(t, "add", last.Tool)
	assert.Equal(t, config.CanonicalSandboxPath(ws, roExt), last.Detail)

	// Open the workspace and inspect active roots + GetSandbox warnings slice.
	sbResp, err := w.GetSandbox(ctx, connect.NewRequest(&pb.GetSandboxRequest{Workspace: ws}))
	require.NoError(t, err)
	assert.NotEmpty(t, sbResp.Msg.Summary)

	listOpen, err := w.ListExternalDirs(ctx, connect.NewRequest(&pb.ListExternalDirsRequest{Workspace: ws}))
	require.NoError(t, err)
	assert.False(t, listOpen.Msg.NeedsReopen)
	for _, d := range listOpen.Msg.Dirs {
		assert.True(t, d.Active, "expected %s to be active after open", d.Path)
	}

	// Mutating an open workspace updates it in place (reopened=false, active=true).
	addRW, err := w.AddExternalDir(ctx, connect.NewRequest(&pb.AddExternalDirRequest{
		Workspace: ws,
		Path:      rwExt,
		Mode:      pb.ExternalDirMode_EXTERNAL_DIR_MODE_READ_WRITE,
	}))
	require.NoError(t, err)
	assert.False(t, addRW.Msg.Reopened)
	assert.False(t, addRW.Msg.NeedsReopen)
	assert.NotEmpty(t, s.openDirs(), "AddExternalDir on an open workspace must keep it open")
	for _, d := range addRW.Msg.Dirs {
		assert.True(t, d.Active, "expected %s to be active immediately after in-place reload", d.Path)
	}
	sbAfterAdd, err := w.GetSandbox(ctx, connect.NewRequest(&pb.GetSandboxRequest{Workspace: ws}))
	require.NoError(t, err)
	assert.Contains(t, strings.Join(sbAfterAdd.Msg.Summary, "\n"), config.CanonicalSandboxPath(ws, rwExt))

	assertExternalDirTypedErrors(t, ctx, w, ws, home, roExt, globalExt)
}

func assertExternalDirsMutateDuringApproval(t *testing.T, ctx context.Context, c every, s *Server, ws, ext, ext2, requestID string) {
	t.Helper()
	// While turn runs: AddExternalDir updates in place without closing or disrupting the turn.
	res, aerr := c.workspaces.AddExternalDir(ctx, connect.NewRequest(&pb.AddExternalDirRequest{
		Workspace: ws,
		Path:      ext,
		Mode:      pb.ExternalDirMode_EXTERNAL_DIR_MODE_READ_ONLY,
	}))
	require.NoError(t, aerr)
	assert.False(t, res.Msg.Reopened)
	assert.False(t, res.Msg.NeedsReopen)
	assert.NotEmpty(t, s.openDirs())

	listRes, lerr := c.workspaces.ListExternalDirs(ctx, connect.NewRequest(&pb.ListExternalDirsRequest{Workspace: ws}))
	require.NoError(t, lerr)
	assert.False(t, listRes.Msg.NeedsReopen)
	require.Len(t, listRes.Msg.Dirs, 1)
	assert.True(t, listRes.Msg.Dirs[0].Active, "new dir is active immediately while turn runs")

	// SaveConfigFile mutating sandbox.read_only_paths also updates in place without disrupting the active turn.
	saveRes, serr := c.config.SaveConfigFile(ctx, connect.NewRequest(&pb.SaveConfigFileRequest{
		Workspace: ws,
		Text:      fmt.Sprintf("[sandbox]\nread_only_paths = [%s, %s]\n", strconv.Quote(ext), strconv.Quote(ext2)),
	}))
	require.NoError(t, serr)
	assert.Empty(t, saveRes.Msg.Change.Problems)

	listAfterSave, lerr := c.workspaces.ListExternalDirs(ctx, connect.NewRequest(&pb.ListExternalDirsRequest{Workspace: ws}))
	require.NoError(t, lerr)
	assert.False(t, listAfterSave.Msg.NeedsReopen)
	require.Len(t, listAfterSave.Msg.Dirs, 2)
	for _, d := range listAfterSave.Msg.Dirs {
		assert.True(t, d.Active, "saved dir %s must be active immediately", d.Path)
	}

	_, err := c.sessions.Approve(ctx, connect.NewRequest(&pb.ApproveRequest{
		Workspace: ws,
		RequestId: requestID,
		Decision:  pb.Decision_DECISION_DENY,
	}))
	require.NoError(t, err)
}

func TestExternalDirsBusyReopenAndSaveConfigFile(t *testing.T) {
	c, s := serveEvery(t, nil, call("create_file", map[string]any{"path": "a.txt", "content": "a"}), genai.NewContentFromText("done", genai.RoleModel))
	ws := t.TempDir()
	ext := t.TempDir()
	ext2 := t.TempDir()
	ctx := context.Background()

	sess, err := c.sessions.NewSession(ctx, connect.NewRequest(&pb.NewSessionRequest{Workspace: ws}))
	require.NoError(t, err)
	stream, err := c.sessions.RunTurn(ctx, connect.NewRequest(&pb.RunTurnRequest{
		Workspace: ws,
		SessionId: sess.Msg.Session.Id,
		Turn:      &pb.Turn{Text: "go"},
	}))
	require.NoError(t, err)

	for stream.Receive() {
		if ar := stream.Msg().Event.GetApprovalRequest(); ar != nil {
			assertExternalDirsMutateDuringApproval(t, ctx, c, s, ws, ext, ext2, ar.RequestId)
		}
	}

	// UpdateExternalDir updates ext to rw in place, keeping the workspace open.
	updRes, err := c.workspaces.UpdateExternalDir(ctx, connect.NewRequest(&pb.UpdateExternalDirRequest{
		Workspace: ws,
		Path:      ext,
		Mode:      pb.ExternalDirMode_EXTERNAL_DIR_MODE_READ_WRITE,
	}))
	require.NoError(t, err)
	assert.False(t, updRes.Msg.Reopened)
	assert.False(t, updRes.Msg.NeedsReopen)
	assert.NotEmpty(t, s.openDirs())

	// SaveConfigFile on workspace scope removing sandbox paths updates in place without closing.
	saveIdle, err := c.config.SaveConfigFile(ctx, connect.NewRequest(&pb.SaveConfigFileRequest{
		Workspace: ws,
		Text:      "[ui]\ntheme = \"dark\"\n",
	}))
	require.NoError(t, err)
	assert.Empty(t, saveIdle.Msg.Change.Problems)
	assert.NotEmpty(t, s.openDirs(), "SaveConfigFile changing sandbox.* must keep workspace open")

	listEmpty, err := c.workspaces.ListExternalDirs(ctx, connect.NewRequest(&pb.ListExternalDirsRequest{Workspace: ws}))
	require.NoError(t, err)
	assert.Empty(t, listEmpty.Msg.Dirs)
	assert.False(t, listEmpty.Msg.NeedsReopen)
}

func TestExternalDirAuditWithCaller(t *testing.T) {
	_, s := serve(t, nil, genai.NewContentFromText("ok", genai.RoleModel))
	home, err := os.UserHomeDir()
	require.NoError(t, err)
	auditDir := filepath.Join(t.TempDir(), "audit")
	require.NoError(t, os.MkdirAll(filepath.Join(home, ".blitz"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(home, ".blitz", ".env.toml"), []byte(fmt.Sprintf("[audit]\nenabled = true\ndir = %s\n", strconv.Quote(auditDir))), 0o600))

	ws := t.TempDir()
	ext := t.TempDir()
	h := workspaceService{s: s}

	ctx := WithCaller(context.Background(), "principal-99")
	_, err = h.AddExternalDir(ctx, connect.NewRequest(&pb.AddExternalDirRequest{
		Workspace: ws,
		Path:      ext,
		Mode:      pb.ExternalDirMode_EXTERNAL_DIR_MODE_READ_ONLY,
	}))
	require.NoError(t, err)

	auditFiles, err := filepath.Glob(filepath.Join(auditDir, "audit-*.jsonl"))
	require.NoError(t, err)
	require.NotEmpty(t, auditFiles)
	entries := readAuditEntries(t, auditFiles[0])
	require.NotEmpty(t, entries)
	assert.Equal(t, "principal-99", entries[len(entries)-1].Caller)
}

func TestExternalDirsErrorAndCLIDedupPaths(t *testing.T) {
	c, s := serve(t, nil, genai.NewContentFromText("ok", genai.RoleModel))
	ctx := context.Background()
	ws := t.TempDir()
	ext := t.TempDir()
	cliOnly := t.TempDir()
	h := workspaceService{s: s}

	// Unspecified mode returns INVALID_EXTERNAL_DIR.
	_, err := h.AddExternalDir(ctx, connect.NewRequest(&pb.AddExternalDirRequest{
		Workspace: ws,
		Path:      ext,
		Mode:      pb.ExternalDirMode_EXTERNAL_DIR_MODE_UNSPECIFIED,
	}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))

	_, err = h.UpdateExternalDir(ctx, connect.NewRequest(&pb.UpdateExternalDirRequest{
		Workspace: ws,
		Path:      ext,
		Mode:      pb.ExternalDirMode_EXTERNAL_DIR_MODE_UNSPECIFIED,
	}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))

	// Add then open workspace so RemoveExternalDir captures openAudit and reloads in place.
	_, err = h.AddExternalDir(ctx, connect.NewRequest(&pb.AddExternalDirRequest{
		Workspace: ws,
		Path:      ext,
		Mode:      pb.ExternalDirMode_EXTERNAL_DIR_MODE_READ_ONLY,
	}))
	require.NoError(t, err)
	_, err = c.workspaces.GetSandbox(ctx, connect.NewRequest(&pb.GetSandboxRequest{Workspace: ws}))
	require.NoError(t, err)
	s.cliAddDirs = []string{ext, cliOnly}

	listed, err := h.ListExternalDirs(ctx, connect.NewRequest(&pb.ListExternalDirsRequest{Workspace: ws}))
	require.NoError(t, err)
	require.Len(t, listed.Msg.Dirs, 2)

	remRes, err := h.RemoveExternalDir(ctx, connect.NewRequest(&pb.RemoveExternalDirRequest{
		Workspace: ws,
		Path:      ext,
	}))
	require.NoError(t, err)
	assert.False(t, remRes.Msg.Reopened)
	assert.False(t, remRes.Msg.NeedsReopen)
	assert.NotEmpty(t, s.openDirs())

	// Malformed workspace TOML surfaces INVALID_EXTERNAL_DIR on ListExternalDirs.
	wsToml := filepath.Join(config.WorkspaceSettingsDir(s.configDir, ws), ".env.toml")
	require.NoError(t, os.WriteFile(wsToml, []byte("[sandbox\nbad"), 0o600))
	_, err = h.ListExternalDirs(ctx, connect.NewRequest(&pb.ListExternalDirsRequest{Workspace: ws}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
}
