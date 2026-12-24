// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package server

import (
	"bytes"
	"context"
	"image"
	"image/png"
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
	"github.com/retail-cortex/blitz/pkg/ostrash"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/genai"
)

func serverSlashJoin(parts ...string) string {
	return filepath.ToSlash(filepath.Join(parts...))
}

type externalFilesFixture struct {
	wsDir      string
	extRO      string
	extRW      string
	extROReal  string
	extRWReal  string
	extROSlash string
	extRWSlash string
	extRONotes string
	extROEnv   string
	extRODocs  string
	extROCSV   string
	extRWMoved string
	srvURL     string
	files      pb.FileServiceClient
	workspaces pb.WorkspaceServiceClient
}

func setupExternalFilesFixture(t *testing.T) externalFilesFixture {
	t.Helper()
	wsDir := t.TempDir()
	extRO := t.TempDir()
	extRW := t.TempDir()

	require.NoError(t, os.MkdirAll(filepath.Join(wsDir, "vendor-ro"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(wsDir, "main.go"), []byte("package main\n\nfunc PrimaryMain() {}\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(wsDir, "vendor-ro", "lib.go"), []byte("package vendorro\n\nfunc VendorLib() {}\n"), 0o644))

	require.NoError(t, os.MkdirAll(filepath.Join(extRO, "docs"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(extRO, "pkg"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(extRO, "docs", "notes.md"), []byte("# Notes\nExternal Pelican Architecture.\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(extRO, "pkg", "ext.go"), []byte("package pkg\n\nfunc ExtShared() {}\nfunc CallExt() { ExtShared() }\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(extRO, ".env"), []byte("TOPSECRET=1\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(extRW, "rw.txt"), []byte("rw-data\n"), 0o644))

	extROReal, _ := filepath.EvalSymlinks(extRO)
	extRWReal, _ := filepath.EvalSymlinks(extRW)

	s := New(func(openCtx context.Context, dir string) (*engine.Workspace, error) {
		cfg := config.DefaultConfig()
		cfg.Tools.WorkspaceDir = dir
		cfg.Session.StorageDir = t.TempDir()
		cfg.Tools.ApprovalsFile = filepath.Join(t.TempDir(), "approvals.json")
		cfg.Images.Dir = t.TempDir()
		cfg.Blitz.PermissionMode = "default"
		cfg.Search.Enabled = true
		cfg.Search.Graph = true
		cfg.Search.Enrich = false
		cfg.Sandbox.AllowedPaths = []string{extRW}
		cfg.Sandbox.ReadOnlyPaths = []string{extRO, "vendor-ro"}
		cfg.Sandbox.BlockedPaths = []string{"**/.env"}
		return engine.Open(openCtx, cfg, engine.Options{
			Model: runtime.NewMockLLM("gemini-3.8-flash", genai.NewContentFromText("ok", genai.RoleModel)),
		})
	})
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(func() {
		srv.Close()
		s.Close()
	})

	return externalFilesFixture{
		wsDir:      wsDir,
		extRO:      extRO,
		extRW:      extRW,
		extROReal:  extROReal,
		extRWReal:  extRWReal,
		extROSlash: filepath.ToSlash(extROReal),
		extRWSlash: filepath.ToSlash(extRWReal),
		extRONotes: serverSlashJoin(extROReal, "docs", "notes.md"),
		extROEnv:   serverSlashJoin(extROReal, ".env"),
		extRODocs:  serverSlashJoin(extROReal, "docs"),
		extROCSV:   serverSlashJoin(extROReal, "docs", "data.csv"),
		extRWMoved: serverSlashJoin(extRWReal, "moved.go"),
		srvURL:     srv.URL,
		files:      pb.NewFileServiceClient(http.DefaultClient, srv.URL),
		workspaces: pb.NewWorkspaceServiceClient(http.DefaultClient, srv.URL),
	}
}

func assertExternalRootsAndReadOnly(t *testing.T, fx externalFilesFixture) {
	t.Helper()
	ctx := context.Background()

	// 1. Cold-open ListDir("") returns non-nested external roots with ReadOnly flag,
	// excluding nested vendor-ro from external_roots while marking it read_only in entries.
	rootRes, err := fx.files.ListDir(ctx, connect.NewRequest(&pb.ListDirRequest{Workspace: fx.wsDir, Path: ""}))
	require.NoError(t, err)
	assert.False(t, rootRes.Msg.ReadOnly)
	assert.Equal(t, []*pb.MountedRoot{
		{Path: fx.extRWSlash, ReadOnly: false},
		{Path: fx.extROSlash, ReadOnly: true},
	}, rootRes.Msg.ExternalRoots)

	entryByName := make(map[string]*pb.FileEntry, len(rootRes.Msg.Entries))
	for _, e := range rootRes.Msg.Entries {
		entryByName[e.Name] = e
	}
	require.Contains(t, entryByName, "vendor-ro")
	assert.True(t, entryByName["vendor-ro"].ReadOnly)
	require.Contains(t, entryByName, "main.go")
	assert.False(t, entryByName["main.go"].ReadOnly)

	// 2. ListDir and ReadFile inside RO external root report read_only=true, including blocked .env.
	roList, err := fx.files.ListDir(ctx, connect.NewRequest(&pb.ListDirRequest{
		Workspace:  fx.wsDir,
		Path:       fx.extROSlash,
		ShowHidden: true,
	}))
	require.NoError(t, err)
	assert.True(t, roList.Msg.ReadOnly)
	roEntries := make(map[string]*pb.FileEntry, len(roList.Msg.Entries))
	for _, e := range roList.Msg.Entries {
		roEntries[e.Name] = e
	}
	require.Contains(t, roEntries, ".env")
	assert.Equal(t, "blocked", roEntries[".env"].AgentRule)
	assert.True(t, roEntries[".env"].ReadOnly)

	noteRead, err := fx.files.ReadFile(ctx, connect.NewRequest(&pb.ReadFileRequest{
		Workspace: fx.wsDir,
		Path:      fx.extRONotes,
	}))
	require.NoError(t, err)
	assert.True(t, noteRead.Msg.ReadOnly)

	envRead, err := fx.files.ReadFile(ctx, connect.NewRequest(&pb.ReadFileRequest{
		Workspace: fx.wsDir,
		Path:      fx.extROEnv,
	}))
	require.NoError(t, err)
	assert.Equal(t, "blocked", envRead.Msg.AgentRule)
	assert.True(t, envRead.Msg.ReadOnly)

	// 3. WriteFile on RO external root -> FailedPrecondition (READ_ONLY).
	_, err = fx.files.WriteFile(ctx, connect.NewRequest(&pb.WriteFileRequest{
		Workspace: fx.wsDir,
		Path:      fx.extRONotes,
		Text:      "mutated",
		Version:   noteRead.Msg.Version,
	}))
	code, info := errorReason(t, err)
	assert.Equal(t, connect.CodeFailedPrecondition, code)
	assert.Equal(t, "READ_ONLY", info.Reason)

	// 4. Cross-root RenameFile and ostrash.ErrUnavailable -> FailedPrecondition.
	_, err = fx.files.RenameFile(ctx, connect.NewRequest(&pb.RenameFileRequest{
		Workspace: fx.wsDir,
		From:      "main.go",
		To:        fx.extRWMoved,
	}))
	code, info = errorReason(t, err)
	assert.Equal(t, connect.CodeFailedPrecondition, code)
	assert.Equal(t, "FAILED_PRECONDITION", info.Reason)

	code, info = errorReason(t, fileError(ostrash.ErrUnavailable))
	assert.Equal(t, connect.CodeFailedPrecondition, code)
	assert.Equal(t, "FAILED_PRECONDITION", info.Reason)
}

func assertExternalSearchGraphAndFind(t *testing.T, fx externalFilesFixture) {
	t.Helper()
	ctx := context.Background()

	require.Eventually(t, func() bool {
		sRes, sErr := fx.workspaces.SearchWorkspace(ctx, connect.NewRequest(&pb.SearchWorkspaceRequest{
			Workspace: fx.wsDir,
			Query:     "Pelican",
			Folder:    fx.extRODocs,
		}))
		if sErr != nil || len(sRes.Msg.Hits) != 1 || sRes.Msg.Hits[0].Ref != fx.extRONotes {
			return false
		}
		gRes, gErr := fx.workspaces.QueryGraph(ctx, connect.NewRequest(&pb.QueryGraphRequest{
			Workspace: fx.wsDir,
			Operation: "query",
			Query:     "ExtShared",
		}))
		if gErr != nil {
			return false
		}
		for _, n := range gRes.Msg.Nodes {
			if n.Id == "sym:ext:"+fx.extROSlash+"::pkg.ExtShared" {
				return true
			}
		}
		return false
	}, 10*time.Second, 50*time.Millisecond)

	found, err := fx.files.FindFiles(ctx, connect.NewRequest(&pb.FindFilesRequest{
		Workspace: fx.wsDir,
		Query:     "notes.md",
	}))
	require.NoError(t, err)
	assert.Contains(t, found.Msg.Paths, fx.extRONotes)

	ctxCanceled, cancelCanceled := context.WithCancel(ctx)
	cancelCanceled()
	_, err = fx.files.FindFiles(ctxCanceled, connect.NewRequest(&pb.FindFilesRequest{
		Workspace: fx.wsDir,
		Query:     "notes.md",
	}))
	assert.Error(t, err)
}

func assertExternalDocxTableAndGit(t *testing.T, fx externalFilesFixture) {
	t.Helper()
	ctx := context.Background()

	var diagPNG bytes.Buffer
	require.NoError(t, png.Encode(&diagPNG, image.NewGray(image.Rect(0, 0, 2, 2))))
	rendered, err := fx.files.RenderDocx(ctx, connect.NewRequest(&pb.RenderDocxRequest{
		Workspace: fx.wsDir,
		Path:      fx.extRONotes,
		Markdown:  "# Notes\n\n```mermaid\ngraph TD; A-->B\n```\n",
		Diagrams: []*pb.DocxDiagram{{
			Source: "graph TD; A-->B",
			Png:    diagPNG.Bytes(),
			Width:  100,
			Height: 80,
		}},
	}))
	require.NoError(t, err)
	assert.NotEmpty(t, rendered.Msg.Data)

	require.NoError(t, os.WriteFile(filepath.Join(fx.extRO, "docs", "data.csv"), []byte("name,score\nalice,10\nbob,20\n"), 0o644))
	table, err := fx.files.ReadTable(ctx, connect.NewRequest(&pb.ReadTableRequest{
		Workspace: fx.wsDir,
		Path:      fx.extROCSV,
		Filters:   []*pb.ColumnFilter{{Column: 0, Expr: "alice"}},
	}))
	require.NoError(t, err)
	assert.Equal(t, int32(1), table.Msg.Matched)
	assert.Equal(t, int32(2), table.Msg.Total)

	_, err = fx.files.GitFileAction(ctx, connect.NewRequest(&pb.GitFileActionRequest{
		Workspace: fx.wsDir,
		Path:      fx.extRONotes,
		Action:    pb.GitAction_GIT_ACTION_UNSPECIFIED,
	}))
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))

	_, err = fx.files.GitFileAction(ctx, connect.NewRequest(&pb.GitFileActionRequest{
		Workspace: fx.wsDir,
		Path:      fx.extRONotes,
		Action:    pb.GitAction_GIT_ACTION_STAGE,
	}))
	assert.Error(t, err)

	_, err = fx.files.GetFileHistory(ctx, connect.NewRequest(&pb.GetFileHistoryRequest{
		Workspace: fx.wsDir,
		Path:      fx.extRONotes,
	}))
	assert.Error(t, err)
}

func assertExternalTerminalAndWorkspaceTrash(t *testing.T, fx externalFilesFixture) {
	t.Helper()
	ctx := context.Background()

	terms := pb.NewTerminalServiceClient(http.DefaultClient, fx.srvURL)
	openTerm, err := terms.OpenTerminal(ctx, connect.NewRequest(&pb.OpenTerminalRequest{
		Workspace: fx.wsDir,
		Dir:       fx.extRODocs,
		Cols:      80,
		Rows:      24,
	}))
	if err == nil {
		assert.Equal(t, fx.extRODocs, openTerm.Msg.Terminal.Dir)
		listedTerms, lerr := terms.ListTerminals(ctx, connect.NewRequest(&pb.ListTerminalsRequest{Workspace: fx.wsDir}))
		require.NoError(t, lerr)
		require.NotEmpty(t, listedTerms.Msg.Terminals)
		assert.Equal(t, fx.extRODocs, listedTerms.Msg.Terminals[0].Dir)
		_, _ = terms.CloseTerminal(ctx, connect.NewRequest(&pb.CloseTerminalRequest{Workspace: fx.wsDir, Id: openTerm.Msg.Terminal.Id}))
	}

	// DeleteFile(undoable=true) on external RO in workspace-trash mode returns READ_ONLY.
	wsDir2 := t.TempDir()
	sw := New(func(openCtx context.Context, dir string) (*engine.Workspace, error) {
		cfg := config.DefaultConfig()
		cfg.Tools.WorkspaceDir = dir
		cfg.Tools.Trash = config.TrashWorkspace
		cfg.Session.StorageDir = t.TempDir()
		cfg.Tools.ApprovalsFile = filepath.Join(t.TempDir(), "approvals.json")
		cfg.Images.Dir = t.TempDir()
		cfg.Search.Enabled = false
		cfg.Sandbox.ReadOnlyPaths = []string{fx.extRO}
		return engine.Open(openCtx, cfg, engine.Options{
			Model: runtime.NewMockLLM("gemini-3.8-flash", genai.NewContentFromText("ok", genai.RoleModel)),
		})
	})
	srvW := httptest.NewServer(sw.Handler())
	t.Cleanup(func() {
		srvW.Close()
		sw.Close()
	})
	filesW := pb.NewFileServiceClient(http.DefaultClient, srvW.URL)
	_, err = filesW.DeleteFile(ctx, connect.NewRequest(&pb.DeleteFileRequest{
		Workspace: wsDir2,
		Path:      fx.extRONotes,
		Undoable:  true,
	}))
	code, info := errorReason(t, err)
	assert.Equal(t, connect.CodeFailedPrecondition, code)
	assert.Equal(t, "READ_ONLY", info.Reason)
}

func TestFileServiceExternalRootsMetadataAndTools(t *testing.T) {
	fx := setupExternalFilesFixture(t)
	assertExternalRootsAndReadOnly(t, fx)
	assertExternalSearchGraphAndFind(t, fx)
	assertExternalDocxTableAndGit(t, fx)
	assertExternalTerminalAndWorkspaceTrash(t, fx)
}
