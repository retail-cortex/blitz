// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine"
	"github.com/retail-cortex/blitz/pkg/engine/runtime"
	"github.com/retail-cortex/blitz/pkg/scratch"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func serveScratch(t *testing.T, mutate func(*config.Config), opts ...Option) (pb.ScratchServiceClient, pb.WorkspaceServiceClient, *Server) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("APPDATA", filepath.Join(home, "AppData", "Roaming"))
	t.Setenv("LOCALAPPDATA", filepath.Join(home, "AppData", "Local"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("MODENV_PREFIX", "")
	t.Setenv("BLITZ_SCRATCH_DIR", "")
	s := New(func(ctx context.Context, dir string) (*engine.Workspace, error) {
		cfg := config.DefaultConfig()
		cfg.Tools.WorkspaceDir = dir
		cfg.Session.StorageDir = t.TempDir()
		if mutate != nil {
			mutate(cfg)
		}
		return engine.Open(ctx, cfg, engine.Options{
			Model: runtime.NewMockLLM("gemini-3.8-flash"),
		})
	}, opts...)
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(func() { srv.Close(); _ = s.Close() })
	return pb.NewScratchServiceClient(http.DefaultClient, srv.URL),
		pb.NewWorkspaceServiceClient(http.DefaultClient, srv.URL),
		s
}

// TestScratchServiceCRUD tests List, Create, Read, Write, Rename, Delete, and
// CloseWorkspace preservation end-to-end.
// Implements: SCR-01, SCR-02, SCR-03, SCR-04, SCR-05, SCR-06, SCR-08, SCR-09.
func TestScratchServiceCRUD(t *testing.T) {
	sc, wsClient, _ := serveScratch(t, nil, WithConfigDir(t.TempDir()))
	ctx := context.Background()
	ws := t.TempDir()

	wsList, err := sc.ListScratches(ctx, connect.NewRequest(&pb.ListScratchesRequest{
		Scope: pb.ScratchScope_SCRATCH_SCOPE_WORKSPACE, WorkspaceId: ws,
	}))
	require.NoError(t, err)
	assert.Empty(t, wsList.Msg.Entries)

	glList, err := sc.ListScratches(ctx, connect.NewRequest(&pb.ListScratchesRequest{
		Scope: pb.ScratchScope_SCRATCH_SCOPE_GLOBAL,
	}))
	require.NoError(t, err)
	assert.Empty(t, glList.Msg.Entries)

	c1, err := sc.CreateScratch(ctx, connect.NewRequest(&pb.CreateScratchRequest{
		Scope: pb.ScratchScope_SCRATCH_SCOPE_WORKSPACE, WorkspaceId: ws, Extension: "go", InitialContent: []byte("package main\n"),
	}))
	require.NoError(t, err)
	assert.Equal(t, "scratch.go", c1.Msg.Entry.Ref.Name)
	assert.Equal(t, "go", c1.Msg.Entry.LanguageId)
	assert.Equal(t, int64(len("package main\n")), c1.Msg.Entry.SizeBytes)

	c2, err := sc.CreateScratch(ctx, connect.NewRequest(&pb.CreateScratchRequest{
		Scope: pb.ScratchScope_SCRATCH_SCOPE_WORKSPACE, WorkspaceId: ws, Extension: ".go",
	}))
	require.NoError(t, err)
	assert.Equal(t, "scratch_1.go", c2.Msg.Entry.Ref.Name)

	g1, err := sc.CreateScratch(ctx, connect.NewRequest(&pb.CreateScratchRequest{
		Scope: pb.ScratchScope_SCRATCH_SCOPE_GLOBAL, Extension: "md", InitialContent: []byte("# notes\n"),
	}))
	require.NoError(t, err)
	assert.Equal(t, "scratch.md", g1.Msg.Entry.Ref.Name)
	assert.Empty(t, g1.Msg.Entry.Ref.WorkspaceId)

	rd, err := sc.ReadScratch(ctx, connect.NewRequest(&pb.ReadScratchRequest{Ref: c1.Msg.Entry.Ref}))
	require.NoError(t, err)
	assert.Equal(t, []byte("package main\n"), rd.Msg.Content)

	wr, err := sc.WriteScratch(ctx, connect.NewRequest(&pb.WriteScratchRequest{
		Ref: c1.Msg.Entry.Ref, Content: []byte(`{"ok":true}`),
	}))
	require.NoError(t, err)
	assert.Equal(t, int64(len(`{"ok":true}`)), wr.Msg.Entry.SizeBytes)

	rn, err := sc.RenameScratch(ctx, connect.NewRequest(&pb.RenameScratchRequest{
		Ref: c1.Msg.Entry.Ref, NewName: "payload.json",
	}))
	require.NoError(t, err)
	assert.Equal(t, "payload.json", rn.Msg.Entry.Ref.Name)
	assert.Equal(t, "json", rn.Msg.Entry.LanguageId)

	_, err = sc.RenameScratch(ctx, connect.NewRequest(&pb.RenameScratchRequest{
		Ref: c2.Msg.Entry.Ref, NewName: "payload.json",
	}))
	code, info := errorReason(t, err)
	assert.Equal(t, connect.CodeAlreadyExists, code)
	assert.Equal(t, "FILE_EXISTS", info.Reason)

	// CloseWorkspace must preserve workspace scratches.
	_, err = wsClient.GetSandbox(ctx, connect.NewRequest(&pb.GetSandboxRequest{Workspace: ws}))
	require.NoError(t, err)
	_, err = wsClient.CloseWorkspace(ctx, connect.NewRequest(&pb.CloseWorkspaceRequest{Workspace: ws}))
	require.NoError(t, err)
	afterClose, err := sc.ListScratches(ctx, connect.NewRequest(&pb.ListScratchesRequest{
		Scope: pb.ScratchScope_SCRATCH_SCOPE_WORKSPACE, WorkspaceId: ws,
	}))
	require.NoError(t, err)
	assert.Len(t, afterClose.Msg.Entries, 2)

	_, err = sc.DeleteScratch(ctx, connect.NewRequest(&pb.DeleteScratchRequest{Ref: c2.Msg.Entry.Ref}))
	require.NoError(t, err)
	_, err = sc.DeleteScratch(ctx, connect.NewRequest(&pb.DeleteScratchRequest{Ref: c2.Msg.Entry.Ref}))
	code, info = errorReason(t, err)
	assert.Equal(t, connect.CodeNotFound, code)
	assert.Equal(t, "FILE_NOT_FOUND", info.Reason)
}

// TestScratchServiceBuffers tests rotating scratch buffers buffer_1.txt..buffer_5.txt
// and BUFFER_NON_EMPTY / overwrite semantics.
// Implements: SCR-10.
func TestScratchServiceBuffers(t *testing.T) {
	sc, _, _ := serveScratch(t, nil, WithConfigDir(t.TempDir()))
	ctx := context.Background()

	for range 5 {
		bufRes, err := sc.CreateScratch(ctx, connect.NewRequest(&pb.CreateScratchRequest{
			Scope: pb.ScratchScope_SCRATCH_SCOPE_GLOBAL, Buffer: true, InitialContent: []byte("buf content"),
		}))
		require.NoError(t, err)
		assert.Equal(t, "txt", bufRes.Msg.Entry.Extension)
	}

	_, err := sc.CreateScratch(ctx, connect.NewRequest(&pb.CreateScratchRequest{
		Scope: pb.ScratchScope_SCRATCH_SCOPE_GLOBAL, Buffer: true, InitialContent: []byte("rotated"), Overwrite: false,
	}))
	code, info := errorReason(t, err)
	assert.Equal(t, connect.CodeFailedPrecondition, code)
	assert.Equal(t, "BUFFER_NON_EMPTY", info.Reason)
	assert.Equal(t, "buffer_1.txt", info.Metadata["buffer"])

	rot, err := sc.CreateScratch(ctx, connect.NewRequest(&pb.CreateScratchRequest{
		Scope: pb.ScratchScope_SCRATCH_SCOPE_GLOBAL, Buffer: true, InitialContent: []byte("rotated"), Overwrite: true,
	}))
	require.NoError(t, err)
	assert.Equal(t, "buffer_1.txt", rot.Msg.Entry.Ref.Name)
	rdRot, err := sc.ReadScratch(ctx, connect.NewRequest(&pb.ReadScratchRequest{Ref: rot.Msg.Entry.Ref}))
	require.NoError(t, err)
	assert.Equal(t, []byte("rotated"), rdRot.Msg.Content)
}

// TestScratchServiceTransfer tests moving and copying scratches between scopes.
// Implements: SCR-07.
func TestScratchServiceTransfer(t *testing.T) {
	sc, _, _ := serveScratch(t, nil, WithConfigDir(t.TempDir()))
	ctx := context.Background()
	ws := t.TempDir()

	created, err := sc.CreateScratch(ctx, connect.NewRequest(&pb.CreateScratchRequest{
		Scope: pb.ScratchScope_SCRATCH_SCOPE_WORKSPACE, WorkspaceId: ws, Extension: "sql", InitialContent: []byte("SELECT 1;\n"),
	}))
	require.NoError(t, err)

	moved, err := sc.TransferScratch(ctx, connect.NewRequest(&pb.TransferScratchRequest{
		Source: created.Msg.Entry.Ref, TargetScope: pb.ScratchScope_SCRATCH_SCOPE_GLOBAL, CopyOnly: false,
	}))
	require.NoError(t, err)
	assert.Equal(t, pb.ScratchScope_SCRATCH_SCOPE_GLOBAL, moved.Msg.Entry.Ref.Scope)
	_, err = sc.ReadScratch(ctx, connect.NewRequest(&pb.ReadScratchRequest{Ref: created.Msg.Entry.Ref}))
	assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))

	copied, err := sc.TransferScratch(ctx, connect.NewRequest(&pb.TransferScratchRequest{
		Source: moved.Msg.Entry.Ref, TargetScope: pb.ScratchScope_SCRATCH_SCOPE_WORKSPACE, TargetWorkspaceId: ws, CopyOnly: true,
	}))
	require.NoError(t, err)
	assert.Equal(t, pb.ScratchScope_SCRATCH_SCOPE_WORKSPACE, copied.Msg.Entry.Ref.Scope)

	rdSrc, err := sc.ReadScratch(ctx, connect.NewRequest(&pb.ReadScratchRequest{Ref: moved.Msg.Entry.Ref}))
	require.NoError(t, err)
	assert.Equal(t, []byte("SELECT 1;\n"), rdSrc.Msg.Content)
	rdDst, err := sc.ReadScratch(ctx, connect.NewRequest(&pb.ReadScratchRequest{Ref: copied.Msg.Entry.Ref}))
	require.NoError(t, err)
	assert.Equal(t, []byte("SELECT 1;\n"), rdDst.Msg.Content)

	_, err = sc.TransferScratch(ctx, connect.NewRequest(&pb.TransferScratchRequest{
		Source: moved.Msg.Entry.Ref, TargetScope: pb.ScratchScope_SCRATCH_SCOPE_WORKSPACE, TargetWorkspaceId: ws, CopyOnly: true,
	}))
	code, info := errorReason(t, err)
	assert.Equal(t, connect.CodeAlreadyExists, code)
	assert.Equal(t, "FILE_EXISTS", info.Reason)
}

// TestScratchServicePromote tests promoting scratches into a workspace repo:
// copy, move, collision, and unsafe path rejection.
// Implements: SCR-07.
func TestScratchServicePromote(t *testing.T) {
	cfgDir := t.TempDir()
	sc, _, _ := serveScratch(t, nil, WithConfigDir(cfgDir))
	ctx := context.Background()
	ws := t.TempDir()

	wsScratch, err := sc.CreateScratch(ctx, connect.NewRequest(&pb.CreateScratchRequest{
		Scope: pb.ScratchScope_SCRATCH_SCOPE_WORKSPACE, WorkspaceId: ws, Extension: "go", InitialContent: []byte("package promoted\n"),
	}))
	require.NoError(t, err)

	copyRes, err := sc.PromoteScratch(ctx, connect.NewRequest(&pb.PromoteScratchRequest{
		Ref: wsScratch.Msg.Entry.Ref, WorkspaceId: ws, TargetRelativePath: "pkg/sub/promoted.go", CopyOnly: true,
	}))
	require.NoError(t, err)
	assert.Equal(t, "pkg/sub/promoted.go", copyRes.Msg.WorkspaceRelativePath)
	got, err := os.ReadFile(filepath.Join(ws, "pkg", "sub", "promoted.go"))
	require.NoError(t, err)
	assert.Equal(t, []byte("package promoted\n"), got)

	_, err = sc.PromoteScratch(ctx, connect.NewRequest(&pb.PromoteScratchRequest{
		Ref: wsScratch.Msg.Entry.Ref, WorkspaceId: ws, TargetRelativePath: "pkg/sub/promoted.go", CopyOnly: false,
	}))
	code, info := errorReason(t, err)
	assert.Equal(t, connect.CodeAlreadyExists, code)
	assert.Equal(t, "FILE_EXISTS", info.Reason)

	outside := t.TempDir()
	require.NoError(t, os.Symlink(outside, filepath.Join(ws, "linkdir")))
	require.NoError(t, os.Symlink(filepath.Join(outside, "target.txt"), filepath.Join(ws, "linkfile.txt")))
	require.NoError(t, os.WriteFile(filepath.Join(ws, "plainfile"), []byte("x"), 0o644))

	for _, tc := range []struct{ name, path string }{
		{"empty", ""},
		{"dot", "."},
		{"nul", "a\x00b.txt"},
		{"absolute", filepath.Join(outside, "abs.txt")},
		{"traversal", "../escape.txt"},
		{"nested_traversal", "pkg/../../escape.txt"},
		{"git_dir", ".git/hooks/pre-commit"},
		{"git_upper", ".GIT/config"},
		{"nested_git", "sub/.git/config"},
		{"symlink_parent", "linkdir/file.go"},
		{"symlink_target", "linkfile.txt"},
		{"parent_is_file", "plainfile/child.go"},
	} {
		t.Run("reject_"+tc.name, func(t *testing.T) {
			_, err := sc.PromoteScratch(ctx, connect.NewRequest(&pb.PromoteScratchRequest{
				Ref: wsScratch.Msg.Entry.Ref, WorkspaceId: ws, TargetRelativePath: tc.path,
			}))
			code, info := errorReason(t, err)
			assert.Equal(t, connect.CodeInvalidArgument, code)
			assert.Equal(t, "BAD_PATH", info.Reason)
		})
	}

	moveRes, err := sc.PromoteScratch(ctx, connect.NewRequest(&pb.PromoteScratchRequest{
		Ref: wsScratch.Msg.Entry.Ref, WorkspaceId: ws, TargetRelativePath: "moved.go", CopyOnly: false,
	}))
	require.NoError(t, err)
	assert.Equal(t, "moved.go", moveRes.Msg.WorkspaceRelativePath)
	_, err = sc.ReadScratch(ctx, connect.NewRequest(&pb.ReadScratchRequest{Ref: wsScratch.Msg.Entry.Ref}))
	assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
}

// TestScratchServicePromoteReadOnlyAndErrors tests read-only Viewer clone
// rejection, scratch-workspace rejection, and error helpers on PromoteScratch.
// Implements: SCR-07.
func TestScratchServicePromoteReadOnlyAndErrors(t *testing.T) {
	cfgDir := t.TempDir()
	roClient, _, _ := serveScratch(t, func(cfg *config.Config) {
		cfg.Tools.ReadOnly = "viewer"
	}, WithConfigDir(cfgDir))
	ctx := context.Background()
	roWS := t.TempDir()

	roScratch, err := roClient.CreateScratch(ctx, connect.NewRequest(&pb.CreateScratchRequest{
		Scope: pb.ScratchScope_SCRATCH_SCOPE_GLOBAL, Extension: "txt", InitialContent: []byte("read only test"),
	}))
	require.NoError(t, err)

	_, err = roClient.PromoteScratch(ctx, connect.NewRequest(&pb.PromoteScratchRequest{
		Ref: roScratch.Msg.Entry.Ref, WorkspaceId: roWS, TargetRelativePath: "out.txt", CopyOnly: false,
	}))
	code, info := errorReason(t, err)
	assert.Equal(t, connect.CodeFailedPrecondition, code)
	assert.Equal(t, "READ_ONLY", info.Reason)
	_, err = roClient.ReadScratch(ctx, connect.NewRequest(&pb.ReadScratchRequest{Ref: roScratch.Msg.Entry.Ref}))
	require.NoError(t, err, "source scratch must remain when read-only promote fails")

	for _, tc := range []struct {
		name   string
		req    *pb.PromoteScratchRequest
		code   connect.Code
		reason string
	}{
		{"nil_ref", &pb.PromoteScratchRequest{WorkspaceId: roWS, TargetRelativePath: "a.txt"}, connect.CodeInvalidArgument, "INVALID_ARGUMENT"},
		{"scratch_workspace", &pb.PromoteScratchRequest{Ref: roScratch.Msg.Entry.Ref, WorkspaceId: config.ScratchWorkspace(cfgDir), TargetRelativePath: "a.txt"}, connect.CodeInvalidArgument, "INVALID_WORKSPACE"},
		{"relative_workspace", &pb.PromoteScratchRequest{Ref: roScratch.Msg.Entry.Ref, WorkspaceId: "relative/dir", TargetRelativePath: "a.txt"}, connect.CodeInvalidArgument, "INVALID_WORKSPACE"},
		{"missing_source", &pb.PromoteScratchRequest{Ref: &pb.ScratchRef{Scope: pb.ScratchScope_SCRATCH_SCOPE_GLOBAL, Name: "missing.txt"}, WorkspaceId: roWS, TargetRelativePath: "a.txt"}, connect.CodeNotFound, "FILE_NOT_FOUND"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := roClient.PromoteScratch(ctx, connect.NewRequest(tc.req))
			code, info := errorReason(t, err)
			assert.Equal(t, tc.code, code)
			assert.Equal(t, tc.reason, info.Reason)
		})
	}

	code, info = errorReason(t, promoteWriteError("a.go", &engine.FileChangedError{Path: "a.go", Current: "v1"}))
	assert.Equal(t, connect.CodeAlreadyExists, code)
	assert.Equal(t, "FILE_EXISTS", info.Reason)
	code, info = errorReason(t, promoteWriteError("a.go", engine.ErrBadPath))
	assert.Equal(t, connect.CodeInvalidArgument, code)
	assert.Equal(t, "BAD_PATH", info.Reason)
}

// TestScratchServiceConfigOverrides tests global_dir from .env.toml and BLITZ_SCRATCH_DIR.
// Implements: SCR-02.
func TestScratchServiceConfigOverrides(t *testing.T) {
	cfgDir := t.TempDir()
	customGlobal := filepath.Join(t.TempDir(), "custom-scratches")
	require.NoError(t, os.WriteFile(
		filepath.Join(cfgDir, ".env.toml"),
		[]byte("[scratches]\nglobal_dir = \""+filepath.ToSlash(customGlobal)+"\"\n"),
		0o600,
	))

	sc, _, _ := serveScratch(t, nil, WithConfigDir(cfgDir))
	ctx := context.Background()
	g, err := sc.CreateScratch(ctx, connect.NewRequest(&pb.CreateScratchRequest{
		Scope: pb.ScratchScope_SCRATCH_SCOPE_GLOBAL, Extension: "txt",
	}))
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(customGlobal, "scratch.txt"), g.Msg.Entry.Path)

	envGlobal := filepath.Join(t.TempDir(), "env-scratches")
	t.Setenv("BLITZ_SCRATCH_DIR", envGlobal)
	scEnv := New(nil, WithConfigDir(cfgDir))
	srvEnv := httptest.NewServer(scEnv.Handler())
	t.Cleanup(func() { srvEnv.Close(); _ = scEnv.Close() })
	envClient := pb.NewScratchServiceClient(http.DefaultClient, srvEnv.URL)
	gEnv, err := envClient.CreateScratch(ctx, connect.NewRequest(&pb.CreateScratchRequest{
		Scope: pb.ScratchScope_SCRATCH_SCOPE_GLOBAL, Extension: "txt",
	}))
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(envGlobal, "scratch.txt"), gEnv.Msg.Entry.Path)
}

// TestScratchServiceValidation tests error mapping and workspace/ref validation across RPCs.
// Implements: SCR-01, SCR-02.
func TestScratchServiceValidation(t *testing.T) {
	cfgDir := t.TempDir()
	sc, _, _ := serveScratch(t, nil, WithConfigDir(cfgDir))
	ws := t.TempDir()
	fileNotDir := filepath.Join(ws, "file.txt")
	require.NoError(t, os.WriteFile(fileNotDir, []byte("hi"), 0o600))
	globalRef := &pb.ScratchRef{Scope: pb.ScratchScope_SCRATCH_SCOPE_GLOBAL, Name: "a.txt"}

	cases := []struct {
		name   string
		call   func() error
		code   connect.Code
		reason string
	}{
		{"unspecified_scope_list", func() error { return unary(sc.ListScratches, &pb.ListScratchesRequest{}) }, connect.CodeInvalidArgument, "INVALID_ARGUMENT"},
		{"unspecified_scope_create", func() error { return unary(sc.CreateScratch, &pb.CreateScratchRequest{Extension: "go"}) }, connect.CodeInvalidArgument, "INVALID_ARGUMENT"},
		{"empty_workspace_list", func() error {
			return unary(sc.ListScratches, &pb.ListScratchesRequest{Scope: pb.ScratchScope_SCRATCH_SCOPE_WORKSPACE})
		}, connect.CodeInvalidArgument, "INVALID_WORKSPACE"},
		{"relative_workspace_create", func() error {
			return unary(sc.CreateScratch, &pb.CreateScratchRequest{Scope: pb.ScratchScope_SCRATCH_SCOPE_WORKSPACE, WorkspaceId: "relative/dir", Extension: "go"})
		}, connect.CodeInvalidArgument, "INVALID_WORKSPACE"},
		{"nonexistent_workspace", func() error {
			return unary(sc.ListScratches, &pb.ListScratchesRequest{Scope: pb.ScratchScope_SCRATCH_SCOPE_WORKSPACE, WorkspaceId: filepath.Join(ws, "missing")})
		}, connect.CodeInvalidArgument, "INVALID_WORKSPACE"},
		{"file_as_workspace", func() error {
			return unary(sc.ListScratches, &pb.ListScratchesRequest{Scope: pb.ScratchScope_SCRATCH_SCOPE_WORKSPACE, WorkspaceId: fileNotDir})
		}, connect.CodeInvalidArgument, "INVALID_WORKSPACE"},
		{"scratch_workspace_rejected", func() error {
			return unary(sc.ListScratches, &pb.ListScratchesRequest{Scope: pb.ScratchScope_SCRATCH_SCOPE_WORKSPACE, WorkspaceId: config.ScratchWorkspace(cfgDir)})
		}, connect.CodeInvalidArgument, "INVALID_WORKSPACE"},
		{"invalid_extension", func() error {
			return unary(sc.CreateScratch, &pb.CreateScratchRequest{Scope: pb.ScratchScope_SCRATCH_SCOPE_GLOBAL, Extension: "../bad"})
		}, connect.CodeInvalidArgument, "INVALID_ARGUMENT"},
		{"nil_ref_read", func() error { return unary(sc.ReadScratch, &pb.ReadScratchRequest{}) }, connect.CodeInvalidArgument, "INVALID_ARGUMENT"},
		{"unspecified_scope_ref", func() error {
			return unary(sc.ReadScratch, &pb.ReadScratchRequest{Ref: &pb.ScratchRef{Name: "a.txt"}})
		}, connect.CodeInvalidArgument, "INVALID_ARGUMENT"},
		{"bad_workspace_ref_write", func() error {
			return unary(sc.WriteScratch, &pb.WriteScratchRequest{Ref: &pb.ScratchRef{Scope: pb.ScratchScope_SCRATCH_SCOPE_WORKSPACE, WorkspaceId: "rel", Name: "a.txt"}})
		}, connect.CodeInvalidArgument, "INVALID_WORKSPACE"},
		{"traversal_name_write", func() error {
			return unary(sc.WriteScratch, &pb.WriteScratchRequest{Ref: &pb.ScratchRef{Scope: pb.ScratchScope_SCRATCH_SCOPE_GLOBAL, Name: "../escape.txt"}})
		}, connect.CodeInvalidArgument, "INVALID_ARGUMENT"},
		{"nil_ref_rename", func() error { return unary(sc.RenameScratch, &pb.RenameScratchRequest{NewName: "b.txt"}) }, connect.CodeInvalidArgument, "INVALID_ARGUMENT"},
		{"nil_ref_delete", func() error { return unary(sc.DeleteScratch, &pb.DeleteScratchRequest{}) }, connect.CodeInvalidArgument, "INVALID_ARGUMENT"},
		{"nil_src_transfer", func() error {
			return unary(sc.TransferScratch, &pb.TransferScratchRequest{TargetScope: pb.ScratchScope_SCRATCH_SCOPE_GLOBAL})
		}, connect.CodeInvalidArgument, "INVALID_ARGUMENT"},
		{"bad_dst_scope_transfer", func() error { return unary(sc.TransferScratch, &pb.TransferScratchRequest{Source: globalRef}) }, connect.CodeInvalidArgument, "INVALID_ARGUMENT"},
		{"bad_dst_ws_transfer", func() error {
			return unary(sc.TransferScratch, &pb.TransferScratchRequest{Source: globalRef, TargetScope: pb.ScratchScope_SCRATCH_SCOPE_WORKSPACE, TargetWorkspaceId: "rel"})
		}, connect.CodeInvalidArgument, "INVALID_WORKSPACE"},
		{"missing_scratch_read", func() error { return unary(sc.ReadScratch, &pb.ReadScratchRequest{Ref: globalRef}) }, connect.CodeNotFound, "FILE_NOT_FOUND"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, info := errorReason(t, tc.call())
			assert.Equal(t, tc.code, code)
			assert.Equal(t, tc.reason, info.Reason)
		})
	}

	assert.NoError(t, scratchError(nil))
	assert.Equal(t, connect.CodeInternal, connect.CodeOf(scratchError(errors.New("unexpected"))))
	assert.Equal(t, pb.ScratchScope_SCRATCH_SCOPE_UNSPECIFIED, scratchScopeToProto(scratch.Scope("other")))
	assert.Equal(t, pb.WatchScratchesResponse_EVENT_TYPE_UNSPECIFIED, scratchEventTypeToProto(scratch.EventType("other")))
}

func startScratchWatch(ctx context.Context, client pb.ScratchServiceClient, ws string) (<-chan *pb.WatchScratchesResponse, <-chan error) {
	events := make(chan *pb.WatchScratchesResponse, 16)
	done := make(chan error, 1)
	go func() {
		stream, err := client.WatchScratches(ctx, connect.NewRequest(&pb.WatchScratchesRequest{WorkspaceId: ws}))
		if err != nil {
			done <- err
			return
		}
		defer stream.Close()
		for stream.Receive() {
			events <- stream.Msg()
		}
		done <- stream.Err()
	}()
	return events, done
}

func waitScratchEvent(t *testing.T, events <-chan *pb.WatchScratchesResponse, done <-chan error, wantType pb.WatchScratchesResponse_EventType, wantName string) *pb.WatchScratchesResponse {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case ev := <-events:
			if ev.Type == wantType && ev.Entry != nil && ev.Entry.Ref.Name == wantName {
				return ev
			}
		case err := <-done:
			t.Fatalf("watch ended early while waiting for %v %s: %v", wantType, wantName, err)
		case <-deadline:
			t.Fatalf("timed out waiting for %v %s", wantType, wantName)
		}
	}
}

// TestScratchServiceWatch tests WatchScratches live streaming on external disk
// create/update/delete, invalid workspace rejection, and the active watcher cap.
// Implements: SCR-05, SCR-06, SCR-08.
func TestScratchServiceWatch(t *testing.T) {
	sc, _, s := serveScratch(t, nil, WithConfigDir(t.TempDir()))
	ctx := context.Background()
	ws := t.TempDir()

	badStream, err := sc.WatchScratches(ctx, connect.NewRequest(&pb.WatchScratchesRequest{WorkspaceId: "relative/dir"}))
	if err == nil {
		err = streamErr(badStream, nil)
	}
	code, info := errorReason(t, err)
	assert.Equal(t, connect.CodeInvalidArgument, code)
	assert.Equal(t, "INVALID_WORKSPACE", info.Reason)
	assert.Equal(t, int32(0), s.scratchWatchers.Load())

	seed, err := sc.CreateScratch(ctx, connect.NewRequest(&pb.CreateScratchRequest{
		Scope: pb.ScratchScope_SCRATCH_SCOPE_WORKSPACE, WorkspaceId: ws, Extension: "txt",
	}))
	require.NoError(t, err)
	wsScratchDir := filepath.Dir(seed.Msg.Entry.Path)

	wctx, cancelWatch := context.WithCancel(ctx)
	events, watchDone := startScratchWatch(wctx, sc, ws)
	require.Eventually(t, func() bool { return s.scratchWatchers.Load() == 1 }, 5*time.Second, 10*time.Millisecond)
	time.Sleep(50 * time.Millisecond)

	extPath := filepath.Join(wsScratchDir, "external.json")
	require.NoError(t, os.WriteFile(extPath, []byte(`{"v":1}`), 0o600))
	ev := waitScratchEvent(t, events, watchDone, pb.WatchScratchesResponse_EVENT_TYPE_CREATED, "external.json")
	assert.Equal(t, "json", ev.Entry.LanguageId)

	require.NoError(t, os.WriteFile(extPath, []byte(`{"v":2,"updated":true}`), 0o600))
	waitScratchEvent(t, events, watchDone, pb.WatchScratchesResponse_EVENT_TYPE_UPDATED, "external.json")

	require.NoError(t, os.Remove(extPath))
	waitScratchEvent(t, events, watchDone, pb.WatchScratchesResponse_EVENT_TYPE_DELETED, "external.json")

	oldMax := maxScratchWatchers
	maxScratchWatchers = 1
	t.Cleanup(func() { maxScratchWatchers = oldMax })

	capStream, capErr := sc.WatchScratches(ctx, connect.NewRequest(&pb.WatchScratchesRequest{WorkspaceId: ws}))
	if capErr == nil {
		capErr = streamErr(capStream, nil)
	}
	code, info = errorReason(t, capErr)
	assert.Equal(t, connect.CodeResourceExhausted, code)
	assert.Equal(t, "TOO_MANY_SCRATCH_WATCHERS", info.Reason)

	cancelWatch()
	<-watchDone
	require.Eventually(t, func() bool { return s.scratchWatchers.Load() == 0 }, 5*time.Second, 10*time.Millisecond)
}
