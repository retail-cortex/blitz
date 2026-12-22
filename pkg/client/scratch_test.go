// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package client

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestScratchClient verifies all ScratchService client wrapper methods across
// workspace and global scopes (Implements: SCR-01..SCR-10, §5.2).
func TestScratchClient(t *testing.T) {
	r, baseURL := attachURL(t, nil)
	sc := AttachScratchHTTP(http.DefaultClient, baseURL)
	ctx := context.Background()
	ws := r.Dir()

	// Initially empty in both workspace and global scopes.
	entries, err := sc.ListScratches(ctx, pb.ScratchScope_SCRATCH_SCOPE_WORKSPACE, ws)
	require.NoError(t, err)
	assert.Empty(t, entries)

	entries, err = sc.ListScratches(ctx, pb.ScratchScope_SCRATCH_SCOPE_GLOBAL, "")
	require.NoError(t, err)
	assert.Empty(t, entries)

	// Create auto-numbered workspace scratches (SCR-01, SCR-03).
	first, err := sc.CreateScratch(ctx, pb.ScratchScope_SCRATCH_SCOPE_WORKSPACE, ws, "go", []byte("package main\n"), false, false)
	require.NoError(t, err)
	assert.Equal(t, "scratch.go", first.GetRef().GetName())
	assert.Equal(t, "go", first.GetLanguageId())
	assert.FileExists(t, first.GetPath())

	second, err := sc.CreateScratch(ctx, pb.ScratchScope_SCRATCH_SCOPE_WORKSPACE, ws, "go", nil, false, false)
	require.NoError(t, err)
	assert.Equal(t, "scratch_1.go", second.GetRef().GetName())

	// Read & Write round-trip (SCR-05).
	gotEntry, content, err := sc.ReadScratch(ctx, first.GetRef())
	require.NoError(t, err)
	assert.Equal(t, first.GetPath(), gotEntry.GetPath())
	assert.Equal(t, []byte("package main\n"), content)

	updated, err := sc.WriteScratch(ctx, first.GetRef(), []byte("package main\nfunc main() {}\n"))
	require.NoError(t, err)
	assert.Greater(t, updated.GetSizeBytes(), first.GetSizeBytes())

	// Rename and change language/extension (SCR-06).
	renamed, err := sc.RenameScratch(ctx, second.GetRef(), "notes.md")
	require.NoError(t, err)
	assert.Equal(t, "notes.md", renamed.GetRef().GetName())
	assert.Equal(t, "markdown", renamed.GetLanguageId())

	// Transfer copy to global scope (SCR-02, SCR-07).
	transferred, err := sc.TransferScratch(ctx, first.GetRef(), pb.ScratchScope_SCRATCH_SCOPE_GLOBAL, "", true)
	require.NoError(t, err)
	assert.Equal(t, pb.ScratchScope_SCRATCH_SCOPE_GLOBAL, transferred.GetRef().GetScope())
	assert.Equal(t, "scratch.go", transferred.GetRef().GetName())

	globalEntries, err := sc.ListScratches(ctx, pb.ScratchScope_SCRATCH_SCOPE_GLOBAL, "")
	require.NoError(t, err)
	require.Len(t, globalEntries, 1)
	assert.Equal(t, "scratch.go", globalEntries[0].GetRef().GetName())

	// Promote copy into the workspace repository (SCR-07).
	rel, err := sc.PromoteScratch(ctx, transferred.GetRef(), ws, "cmd/hello/main.go", true)
	require.NoError(t, err)
	assert.Equal(t, "cmd/hello/main.go", rel)
	promotedBytes, err := os.ReadFile(filepath.Join(ws, "cmd", "hello", "main.go"))
	require.NoError(t, err)
	assert.Equal(t, "package main\nfunc main() {}\n", string(promotedBytes))

	// Rotating buffer creation (SCR-10).
	buf, err := sc.CreateScratch(ctx, pb.ScratchScope_SCRATCH_SCOPE_GLOBAL, "", "", []byte("buf1"), true, false)
	require.NoError(t, err)
	assert.Equal(t, "buffer_1.txt", buf.GetRef().GetName())

	// Delete removes the file (SCR-08).
	require.NoError(t, sc.DeleteScratch(ctx, renamed.GetRef()))
	_, _, err = sc.ReadScratch(ctx, renamed.GetRef())
	require.Error(t, err)
}

// TestScratchClientErrors verifies error propagation for unreachable servers
// and invalid requests (Implements: SCR-01, SCR-02, §5.2).
func TestScratchClientErrors(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()
	sc := AttachScratchHTTP(http.DefaultClient, srv.URL)
	ctx := context.Background()
	ref := &pb.ScratchRef{Scope: pb.ScratchScope_SCRATCH_SCOPE_GLOBAL, Name: "missing.txt"}

	_, err := sc.ListScratches(ctx, pb.ScratchScope_SCRATCH_SCOPE_GLOBAL, "")
	assert.Error(t, err)
	_, err = sc.CreateScratch(ctx, pb.ScratchScope_SCRATCH_SCOPE_GLOBAL, "", "txt", nil, false, false)
	assert.Error(t, err)
	_, _, err = sc.ReadScratch(ctx, ref)
	assert.Error(t, err)
	_, err = sc.WriteScratch(ctx, ref, []byte("x"))
	assert.Error(t, err)
	_, err = sc.RenameScratch(ctx, ref, "other.txt")
	assert.Error(t, err)
	assert.Error(t, sc.DeleteScratch(ctx, ref))
	_, err = sc.TransferScratch(ctx, ref, pb.ScratchScope_SCRATCH_SCOPE_GLOBAL, "", true)
	assert.Error(t, err)
	_, err = sc.PromoteScratch(ctx, ref, "/tmp", "out.txt", true)
	assert.Error(t, err)

	// AttachScratch on a missing socket also surfaces an error cleanly.
	sockClient := AttachScratch(filepath.Join(t.TempDir(), "missing.sock"))
	_, err = sockClient.ListScratches(ctx, pb.ScratchScope_SCRATCH_SCOPE_GLOBAL, "")
	assert.Error(t, err)
}
