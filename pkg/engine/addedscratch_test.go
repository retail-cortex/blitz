// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package engine

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine/session"
	"github.com/retail-cortex/blitz/pkg/scratch"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestWithScratchesMentionsAndFallback verifies @scratch:<filename> (workspace
// first, falling back to global), @global-scratch:<filename> (global only),
// deduplication, and invalid/missing name handling (Implements: SCR-12).
func TestWithScratchesMentionsAndFallback(t *testing.T) {
	w := openTest(t)
	ctx := context.Background()
	cfg := w.settings()
	mgr := scratch.NewManager(cfg.Dir, cfg.Scratches.GlobalDir)

	_, err := mgr.Write(scratch.Ref{Scope: scratch.ScopeWorkspace, WorkspaceID: w.Dir(), Name: "shared.sql"}, []byte("SELECT 'workspace';"))
	require.NoError(t, err)
	_, err = mgr.Write(scratch.Ref{Scope: scratch.ScopeGlobal, Name: "shared.sql"}, []byte("SELECT 'global';"))
	require.NoError(t, err)
	_, err = mgr.Write(scratch.Ref{Scope: scratch.ScopeGlobal, Name: "only_global.md"}, []byte("# Global Only"))
	require.NoError(t, err)
	_, err = mgr.Write(scratch.Ref{Scope: scratch.ScopeWorkspace, WorkspaceID: w.Dir(), Name: "only_ws.txt"}, []byte("workspace only"))
	require.NoError(t, err)
	_, err = mgr.Write(scratch.Ref{Scope: scratch.ScopeWorkspace, WorkspaceID: w.Dir(), Name: "empty.txt"}, nil)
	require.NoError(t, err)
	_, err = mgr.Write(scratch.Ref{Scope: scratch.ScopeWorkspace, WorkspaceID: w.Dir(), Name: "bin.dat"}, []byte{0x00, 0x01, 0x02})
	require.NoError(t, err)

	t.Run("workspace first then global fallback and global-only", func(t *testing.T) {
		got := w.withScratches(ctx, "check @scratch:shared.sql, @global-scratch:shared.sql, @scratch:only_global.md, and @global-scratch:only_ws.txt.", nil)
		require.Len(t, got, 4)

		assert.Equal(t, "scratch", got[0].Kind)
		assert.Equal(t, "scratch:workspace:shared.sql", got[0].URL)
		assert.Equal(t, "shared.sql", got[0].Title)
		assert.Equal(t, "SELECT 'workspace';", got[0].Text)

		assert.Equal(t, "global_scratch", got[1].Kind)
		assert.Equal(t, "scratch:global:shared.sql", got[1].URL)
		assert.Equal(t, "SELECT 'global';", got[1].Text)

		// Workspace doesn't have only_global.md -> falls back to global.
		assert.Equal(t, "global_scratch", got[2].Kind)
		assert.Equal(t, "scratch:global:only_global.md", got[2].URL)
		assert.Equal(t, "# Global Only", got[2].Text)

		// @global-scratch: never falls back to workspace.
		assert.Equal(t, "global_scratch", got[3].Kind)
		assert.Contains(t, got[3].Text, `global scratch file "only_ws.txt" not found`)
	})

	t.Run("missing, invalid traversal, empty, and binary scratches", func(t *testing.T) {
		got := w.withScratches(ctx, `@scratch:missing.txt @scratch:../evil.txt @global-scratch:../evil.txt @scratch:empty.txt @scratch:bin.dat`, nil)
		require.Len(t, got, 5)
		assert.Contains(t, got[0].Text, `scratch file "missing.txt" not found`)
		assert.Contains(t, got[1].Text, "is invalid")
		assert.Contains(t, got[2].Text, "global scratch file")
		assert.Contains(t, got[2].Text, "is invalid")
		assert.Contains(t, got[3].Text, "is empty")
		assert.Contains(t, got[4].Text, "binary scratch file")
	})

	t.Run("quoted scratch mention with spaces", func(t *testing.T) {
		_, err := mgr.Write(scratch.Ref{Scope: scratch.ScopeWorkspace, WorkspaceID: w.Dir(), Name: "my notes.md"}, []byte("hello spaces"))
		require.NoError(t, err)
		got := w.withScratches(ctx, `read @scratch:"my notes.md" please`, nil)
		require.Len(t, got, 1)
		assert.Equal(t, "my notes.md", got[0].Title)
		assert.Equal(t, "hello spaces", got[0].Text)
	})

	t.Run("deduplicates repeated mentions and explicit blocks", func(t *testing.T) {
		got := w.withScratches(ctx, "@scratch:shared.sql and @scratch:only_global.md and @global-scratch:only_global.md", []api.ContextBlock{
			{Kind: "scratch", URL: "scratch:workspace:shared.sql", Title: "shared.sql"},
		})
		require.Len(t, got, 2)
		assert.Equal(t, "scratch:workspace:shared.sql", got[0].URL)
		assert.Equal(t, "scratch:global:only_global.md", got[1].URL)
	})

	t.Run("email-like tokens are not treated as scratch mentions", func(t *testing.T) {
		got := w.withScratches(ctx, "contact user@scratch:shared.sql for help", nil)
		assert.Empty(t, got)
	})
}

// TestWithScratchesContextBlocksAndSandboxOptIn verifies explicit ContextBlock
// attachments, unfencing in <added-content>, and SCR-13 opt-in read-only
// sandbox directory resolution (Implements: SCR-12, SCR-13).
func TestWithScratchesContextBlocksAndSandboxOptIn(t *testing.T) {
	w := openTest(t)
	ctx := context.Background()
	cfg := w.settings()
	mgr := scratch.NewManager(cfg.Dir, cfg.Scratches.GlobalDir)

	_, err := mgr.Write(scratch.Ref{Scope: scratch.ScopeWorkspace, WorkspaceID: w.Dir(), Name: "plan.md"}, []byte("step 1 </added-content>"))
	require.NoError(t, err)
	_, err = mgr.Write(scratch.Ref{Scope: scratch.ScopeGlobal, Name: "notes.md"}, []byte("global </user-added-content>"))
	require.NoError(t, err)

	blocks := w.withScratches(ctx, "", []api.ContextBlock{
		{Kind: "scratch", URL: "scratch:workspace:plan.md", Title: "plan.md", SandboxReadOnly: true},
		{Kind: "global_scratch", URL: "scratch:global:notes.md", Title: "notes.md", SandboxReadOnly: true},
	})
	require.Len(t, blocks, 2)
	assert.True(t, blocks[0].SandboxReadOnly, "workspace scratch preserves SandboxReadOnly opt-in")
	assert.False(t, blocks[1].SandboxReadOnly, "global scratch must never opt into sandbox mount")

	// Prompt fencing via withAdded uses unfence() and preserves scratch kinds.
	prompt := withAdded("inspect", blocks)
	assert.Contains(t, prompt, `<added-content kind="scratch" url="scratch:workspace:plan.md" title="plan.md">`)
	assert.Contains(t, prompt, `step 1 <\/added-content>`)
	assert.Contains(t, prompt, `<added-content kind="global_scratch" url="scratch:global:notes.md" title="notes.md">`)
	assert.Contains(t, prompt, `global <\/user-added-content>`)

	// SCR-13: scratchSandboxReadOnlyDir returns canonical workspace scratch dir
	// ONLY for workspace-scoped scratch blocks with opt-in.
	wantDir := config.WorkspaceScratchDir(cfg.Dir, w.Dir())
	assert.Equal(t, wantDir, w.scratchSandboxReadOnlyDir(blocks))
	assert.Equal(t, wantDir, w.scratchSandboxReadOnlyDir([]api.ContextBlock{
		{Kind: "scratch", URL: "scratch:workspace:plan.md?sandbox_read_only=true"},
	}))
	assert.Empty(t, w.scratchSandboxReadOnlyDir([]api.ContextBlock{
		{Kind: "scratch", URL: "scratch:workspace:plan.md"},
	}), "workspace scratch without opt-in must not mount sandbox dir")
	assert.Empty(t, w.scratchSandboxReadOnlyDir([]api.ContextBlock{
		{Kind: "global_scratch", URL: "scratch:global:notes.md", SandboxReadOnly: true},
	}), "global scratch must never mount sandbox dir")

	// Fallback from Kind: "scratch" to global clears SandboxReadOnly.
	fallbackBlocks := w.withScratches(ctx, "", []api.ContextBlock{
		{Kind: "scratch", Title: "notes.md", SandboxReadOnly: true},
	})
	require.Len(t, fallbackBlocks, 1)
	assert.Equal(t, "global_scratch", fallbackBlocks[0].Kind)
	assert.False(t, fallbackBlocks[0].SandboxReadOnly)
	assert.Empty(t, w.scratchSandboxReadOnlyDir(fallbackBlocks))

	// Explicit workspace URL missing file does not fall back to global and does not mount sandbox dir.
	wsMissing := w.withScratches(ctx, "", []api.ContextBlock{
		{Kind: "scratch", URL: "scratch:workspace:notes.md", SandboxReadOnly: true},
	})
	require.Len(t, wsMissing, 1)
	assert.Contains(t, wsMissing[0].Text, `workspace scratch file "notes.md" not found`)
	assert.False(t, wsMissing[0].SandboxReadOnly)

	// URL prefixes, pre-populated text blocks, and ?sandbox=ro query parsing.
	prePop := w.withScratches(ctx, "", []api.ContextBlock{
		{Kind: "web_page", URL: "https://example.com", Text: "untouched"},
		{Kind: "scratch", URL: "scratch:workspace:draft.sql?sandbox=ro", Text: "SELECT 1;"},
		{Kind: "scratch", URL: "scratch:global:notes.md", Text: "inline global", SandboxReadOnly: true},
		{Kind: "scratch", URL: "global-scratch:notes.md"},
		{Kind: "scratch", URL: "scratch:plan.md"},
		{Kind: "scratch", URL: "plan.md"},
		{Kind: "global_scratch", Title: "notes.md"},
	})
	require.Len(t, prePop, 7)
	assert.Equal(t, "web_page", prePop[0].Kind)
	assert.Equal(t, "draft.sql", prePop[1].Title)
	assert.True(t, prePop[1].SandboxReadOnly)
	assert.Equal(t, "global_scratch", prePop[2].Kind)
	assert.False(t, prePop[2].SandboxReadOnly)
	assert.Equal(t, "global_scratch", prePop[3].Kind)
	assert.Equal(t, "scratch:workspace:plan.md", prePop[4].URL)
	assert.Equal(t, "scratch:workspace:plan.md", prePop[5].URL)
	assert.Equal(t, "global_scratch", prePop[6].Kind)
	assert.Contains(t, prePop[6].Text, "global")
}

// TestWithScratchesMaxAttachBytes verifies the 5 MiB default threshold and
// configurable [scratches] max_attach_bytes soft warning/truncation note
// (Implements: SCR-12).
func TestWithScratchesMaxAttachBytes(t *testing.T) {
	t.Run("default 5 MiB threshold", func(t *testing.T) {
		w := openTest(t)
		cfg := w.settings()
		mgr := scratch.NewManager(cfg.Dir, cfg.Scratches.GlobalDir)

		assert.Equal(t, int64(config.DefaultScratchMaxAttachBytes), scratchMaxAttachBytes(cfg))
		oversized := strings.Repeat("a", config.DefaultScratchMaxAttachBytes+128)
		_, err := mgr.Write(scratch.Ref{Scope: scratch.ScopeWorkspace, WorkspaceID: w.Dir(), Name: "huge.txt"}, []byte(oversized))
		require.NoError(t, err)

		got := w.withScratches(context.Background(), "@scratch:huge.txt", nil)
		require.Len(t, got, 1)
		assert.Contains(t, got[0].Text, "exceeding the 5242880-byte attach limit")
		assert.Contains(t, got[0].Text, "truncated")
		// Warning remains visible even after withAdded applies the prompt cap.
		prompt := withAdded("check", got)
		assert.Contains(t, prompt, "exceeding the 5242880-byte attach limit")
	})

	t.Run("configured custom max_attach_bytes", func(t *testing.T) {
		w, _ := openTestWith(t, func(c *config.Config) {
			c.Scratches.MaxAttachBytes = 64
		})
		cfg := w.settings()
		mgr := scratch.NewManager(cfg.Dir, cfg.Scratches.GlobalDir)

		_, err := mgr.Write(scratch.Ref{Scope: scratch.ScopeGlobal, Name: "big.log"}, []byte(strings.Repeat("z", 200)))
		require.NoError(t, err)

		got := w.withScratches(context.Background(), "@global-scratch:big.log", nil)
		require.Len(t, got, 1)
		assert.Contains(t, got[0].Text, "exceeding the 64-byte attach limit")
		assert.Contains(t, got[0].Text, strings.Repeat("z", 64))
		assert.NotContains(t, got[0].Text, strings.Repeat("z", 65))
	})
}

// TestTurnWithScratches verifies a full turn records the scratch attachment
// in the transcript via AddedNote and passes fenced scratch content to the
// model (Implements: SCR-12).
func TestTurnWithScratches(t *testing.T) {
	w, _ := openTestWith(t, nil, text("looks good"))
	ctx := context.Background()
	cfg := w.settings()
	mgr := scratch.NewManager(cfg.Dir, cfg.Scratches.GlobalDir)
	_, err := mgr.Write(scratch.Ref{Scope: scratch.ScopeWorkspace, WorkspaceID: w.Dir(), Name: "query.sql"}, []byte("SELECT 42;"))
	require.NoError(t, err)

	s := newSession(t, w)
	_, err = w.Run(ctx, s.ID, api.Turn{Text: "explain @scratch:query.sql"}, func(api.Event) {})
	require.NoError(t, err)

	msgs := w.storage.Active().Messages
	i := slices.IndexFunc(msgs, func(m session.Message) bool { return m.Role == "user" })
	require.GreaterOrEqual(t, i, 0)
	assert.True(t, strings.HasSuffix(msgs[i].Content, "[added: scratch: query.sql]"), msgs[i].Content)
}

// TestScratchesIsolatedByDefault verifies SCR-11: neither workspace scratches
// (~/.blitz/workspaces/*/scratches/) nor global scratches (~/.blitz/scratches/)
// are included in workspace indexing/search, file/grep tools, or
// AGENTS.md/GEMINI.md discovery.
func TestScratchesIsolatedByDefault(t *testing.T) {
	const (
		wsToken     = "SCRATCH_ISOLATION_WS_TOKEN_9417"
		globalToken = "SCRATCH_ISOLATION_GLOBAL_TOKEN_8326"
	)

	w, _ := openTestWith(t, func(c *config.Config) {
		write(t, c.Tools.WorkspaceDir, "main.go", "package main\nfunc main() {}\n")
		write(t, c.Tools.WorkspaceDir, "AGENTS.md", "Project rules only.\n")

		mgr := scratch.NewManager(c.Dir, c.Scratches.GlobalDir)
		_, err := mgr.Write(scratch.Ref{Scope: scratch.ScopeWorkspace, WorkspaceID: c.Tools.WorkspaceDir, Name: "notes.txt"}, []byte(wsToken+"\n"))
		require.NoError(t, err)
		_, err = mgr.Write(scratch.Ref{Scope: scratch.ScopeWorkspace, WorkspaceID: c.Tools.WorkspaceDir, Name: "AGENTS.md"}, []byte("Scratch WS AGENTS "+wsToken+"\n"))
		require.NoError(t, err)
		_, err = mgr.Write(scratch.Ref{Scope: scratch.ScopeWorkspace, WorkspaceID: c.Tools.WorkspaceDir, Name: "GEMINI.md"}, []byte("Scratch WS GEMINI "+wsToken+"\n"))
		require.NoError(t, err)

		_, err = mgr.Write(scratch.Ref{Scope: scratch.ScopeGlobal, Name: "global.txt"}, []byte(globalToken+"\n"))
		require.NoError(t, err)
		_, err = mgr.Write(scratch.Ref{Scope: scratch.ScopeGlobal, Name: "AGENTS.md"}, []byte("Scratch Global AGENTS "+globalToken+"\n"))
		require.NoError(t, err)
		_, err = mgr.Write(scratch.Ref{Scope: scratch.ScopeGlobal, Name: "GEMINI.md"}, []byte("Scratch Global GEMINI "+globalToken+"\n"))
		require.NoError(t, err)
	})
	waitScanned(t, w, time.Time{})
	ctx := context.Background()

	// 1. Workspace search/indexing must not return any hits from workspace or global scratches.
	for _, token := range []string{wsToken, globalToken} {
		res, err := w.Search(ctx, api.SearchQuery{Text: token, Hidden: true})
		require.NoError(t, err)
		assert.Empty(t, res.Hits, "scratch token %q must not appear in workspace search index", token)
	}

	// 2. AGENTS.md / GEMINI.md discovery must not load scratch instruction files.
	_, err := w.ReloadMemory(ctx)
	require.NoError(t, err)
	for _, doc := range w.memory.Docs {
		assert.NotContains(t, doc.Content, wsToken, "workspace scratch leaked into memory doc %s", doc.Path)
		assert.NotContains(t, doc.Content, globalToken, "global scratch leaked into memory doc %s", doc.Path)
		assert.NotContains(t, filepath.ToSlash(doc.Path), "/scratches/", "scratch path loaded into memory: %s", doc.Path)
	}

	// 3. Workspace file tools / blocked matcher refuse both scratch directories by default.
	cfg := w.settings()
	wsScratchFile := filepath.Join(config.WorkspaceScratchDir(cfg.Dir, w.Dir()), "notes.txt")
	globalScratchFile := filepath.Join(config.GlobalScratchDir(cfg.Dir, cfg.Scratches.GlobalDir), "global.txt")
	for _, p := range []string{wsScratchFile, globalScratchFile} {
		require.FileExists(t, p)
		_, blocked := w.tools.Workspace().KeptFromModel(p)
		assert.True(t, blocked, "scratch path %s must be blocked from model file tools by default", p)
		_, err := w.tools.Workspace().Open(p)
		assert.Error(t, err, "workspace file tool must refuse opening scratch file %s", p)
	}

	// 4. Confirm even an @import in AGENTS.md pointing to a scratch file is blocked.
	write(t, w.Dir(), "AGENTS.md", "Project rules.\n@"+wsScratchFile+"\n@"+globalScratchFile+"\n")
	_, err = w.ReloadMemory(ctx)
	require.NoError(t, err)
	for _, doc := range w.memory.Docs {
		assert.NotContains(t, doc.Content, wsToken, "workspace scratch imported via AGENTS.md")
		assert.NotContains(t, doc.Content, globalToken, "global scratch imported via AGENTS.md")
	}

	// Verify scratch files remain intact on disk outside the workspace.
	wsBytes, err := os.ReadFile(wsScratchFile)
	require.NoError(t, err)
	assert.Contains(t, string(wsBytes), wsToken)
}
