// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package session

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/engine/optimizer"
	"github.com/retail-cortex/blitz/pkg/engine/sift"
	"github.com/retail-cortex/blitz/pkg/engine/tiers"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newStorage(t *testing.T) (*Storage, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "sessions")
	s, err := NewStorage(dir)
	require.NoError(t, err)
	return s, dir
}

func TestStoragePermissions(t *testing.T) {
	s, dir := newStorage(t)
	rec, err := s.CreateSession("", "t", "conductor")
	require.NoError(t, err)
	require.NoError(t, s.AddMessage("user", "my password is hunter2"))

	info, _ := os.Stat(dir)
	assert.Equal(t, fs.FileMode(0o700), info.Mode().Perm(), "session dir mode = %v, want 0700", info.Mode().Perm())
	for _, suffix := range []string{metaSuffix, messagesSuffix} {
		t.Run(suffix, func(t *testing.T) {
			info, err := os.Stat(filepath.Join(dir, rec.ID+suffix))
			require.NoError(t, err)
			assert.Equal(t, fs.FileMode(0o600), info.Mode().Perm(), "%s mode = %v, want 0600", suffix, info.Mode().Perm())
		})
	}
}

func TestStorageTightensExistingDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "old")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	_, err := NewStorage(dir)
	require.NoError(t, err)
	info, _ := os.Stat(dir)
	assert.Equal(t, fs.FileMode(0o700), info.Mode().Perm(), "existing dir not tightened: %v", info.Mode().Perm())
}

func TestSessionIDValidation(t *testing.T) {
	s, dir := newStorage(t)
	outside := filepath.Join(filepath.Dir(dir), "stolen.json")
	_ = os.WriteFile(outside, []byte(`{"id":"x"}`), 0o600)

	// Negative: traversal and unsafe IDs rejected for both create and load.
	for _, id := range []string{"../stolen", "a/b", ".hidden", "..", "x y", strings.Repeat("a", 200)} {
		t.Run(id, func(t *testing.T) {
			_, err := s.CreateSession(id, "t", "a")
			assert.ErrorIs(t, err, ErrInvalidID, "CreateSession(%q) expected ErrInvalidID, got %v", id, err)
			_, err = s.Load(id)
			assert.ErrorIs(t, err, ErrInvalidID, "Load(%q) expected ErrInvalidID, got %v", id, err)
		})
	}
	// Positive: well-formed IDs accepted.
	for _, id := range []string{"session-1", "abc.DEF_9"} {
		t.Run(id, func(t *testing.T) {
			_, err := s.CreateSession(id, "t", "a")
			assert.NoError(t, err, "CreateSession(%q)", id)
		})
	}
}

func TestNewSessionIDUnique(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 1000; i++ {
		id := NewSessionID()
		require.NoError(t, ValidateID(id), "generated invalid id %q", id)
		require.False(t, seen[id], "duplicate id %q", id)
		seen[id] = true
	}
	// Default-ID sessions created in the same second no longer collide.
	s, _ := newStorage(t)
	a, _ := s.CreateSession("", "a", "x")
	b, _ := s.CreateSession("", "b", "x")
	assert.NotEqual(t, b.ID, a.ID, "sessions created back-to-back share ID %q", a.ID)
}

func TestAddMessageAppendsAndLoadRoundTrip(t *testing.T) {
	s, dir := newStorage(t)

	// Negative: no active session.
	assert.Error(t, s.AddMessage("user", "hi"), "expected error without active session")

	rec, _ := s.CreateSession("", "Chat", "fabricator")
	for i := 0; i < 3; i++ {
		require.NoError(t, s.AddMessage("user", "msg"))
	}
	// Messages file is append-only JSONL: one line per message.
	data, _ := os.ReadFile(filepath.Join(dir, rec.ID+messagesSuffix))
	n := strings.Count(string(data), "\n")
	assert.Equal(t, 3, n, "expected 3 JSONL lines, got %d", n)
	// Metadata stays small and does not embed messages.
	meta, _ := os.ReadFile(filepath.Join(dir, rec.ID+metaSuffix))
	assert.NotContains(t, string(meta), `"messages"`, "metadata file should not contain messages")

	s2, _ := NewStorage(dir)
	loaded, err := s2.Load(rec.ID)
	require.NoError(t, err)
	assert.Len(t, loaded.Messages, 3, "unexpected loaded session %+v", loaded)
	assert.Equal(t, 3, loaded.MessageCount, "unexpected loaded session %+v", loaded)
	assert.Equal(t, "fabricator", loaded.Agent, "unexpected loaded session %+v", loaded)
	assert.Equal(t, rec.ID, s2.Active().ID, "Load should make the session active")

	// Negative: unknown session.
	_, err = s2.Load("nope")
	assert.Error(t, err, "expected not found, got")
	assert.Contains(t, err.Error(), "not found", "expected not found, got %v", err)
}

func TestLoadToleratesTornLine(t *testing.T) {
	s, dir := newStorage(t)
	rec, _ := s.CreateSession("", "t", "a")
	_ = s.AddMessage("user", "complete")
	f, _ := os.OpenFile(filepath.Join(dir, rec.ID+messagesSuffix), os.O_APPEND|os.O_WRONLY, 0o600)
	f.WriteString(`{"role":"model","content":"trunc`)
	f.Close()

	loaded, err := s.Load(rec.ID)
	require.NoError(t, err)
	assert.Len(t, loaded.Messages, 1, "expected torn line skipped, got %+v", loaded.Messages)
	assert.Equal(t, "complete", loaded.Messages[0].Content, "expected torn line skipped, got %+v", loaded.Messages)

	// The next message after the crash isn't lost with the torn one (N26
	// engine-sub-2#8).
	s2, err := NewStorage(dir)
	require.NoError(t, err)
	require.NoError(t, s2.AppendTo(rec.ID, Message{Role: "user", Content: "after"}))
	loaded, err = s2.Load(rec.ID)
	require.NoError(t, err)
	require.Len(t, loaded.Messages, 2, "%+v", loaded.Messages)
	assert.Equal(t, "after", loaded.Messages[1].Content)
}

func TestListMetadataAndLegacy(t *testing.T) {
	s, dir := newStorage(t)
	old, _ := s.CreateSession("", "old", "a")
	_ = s.AddMessage("user", "1")
	time.Sleep(10 * time.Millisecond)
	newer, _ := s.CreateSession("", "new", "a")
	_ = s.AddMessage("user", "1")
	_ = s.AddMessage("user", "2")

	legacy := SessionRecord{ID: "legacy-1", Title: "legacy", UpdatedAt: time.Unix(0, 0), Messages: []Message{{Role: "user", Content: "x"}}}
	b, _ := json.Marshal(legacy)
	_ = os.WriteFile(filepath.Join(dir, "legacy-1.json"), b, 0o600)
	_ = os.WriteFile(filepath.Join(dir, "garbage.meta.json"), []byte("{not json"), 0o600)

	list, err := s.List()
	require.NoError(t, err)
	require.Len(t, list, 3, "expected 3 sessions (corrupt skipped), got %d", len(list))
	assert.Equal(t, newer.ID, list[0].ID, "unexpected order: %s, %s, %s", list[0].ID, list[1].ID, list[2].ID)
	assert.Equal(t, old.ID, list[1].ID, "unexpected order: %s, %s, %s", list[0].ID, list[1].ID, list[2].ID)
	assert.Equal(t, "legacy-1", list[2].ID, "unexpected order: %s, %s, %s", list[0].ID, list[1].ID, list[2].ID)
	assert.Equal(t, 2, list[0].MessageCount, "unexpected message counts %d, %d", list[0].MessageCount, list[2].MessageCount)
	assert.Equal(t, 1, list[2].MessageCount, "unexpected message counts %d, %d", list[0].MessageCount, list[2].MessageCount)
	for _, r := range list {
		assert.Len(t, r.Messages, 0, "List should not load message bodies for %s", r.ID)
	}

	// Legacy sessions still load.
	rec, err := s.Load("legacy-1")
	assert.NoError(t, err, "legacy load failed: %v %+v", err, rec)
	assert.Len(t, rec.Messages, 1, "legacy load failed: %v %+v", err, rec)
}

func TestActiveReturnsSnapshot(t *testing.T) {
	s, _ := newStorage(t)
	assert.Nil(t, s.Active(), "expected nil active session initially")
	_, _ = s.CreateSession("", "t", "a")
	snap := s.Active()
	snap.Title = "mutated"
	_ = s.AddMessage("user", "x")
	assert.NotEqual(t, "mutated", s.Active().Title, "Active should return an independent copy")
	assert.Len(t, snap.Messages, 0, "Active should return an independent copy")
}

func TestWorkspaceScopedSessions(t *testing.T) {
	s, dir := newStorage(t)
	s.SetWorkspace("/work/a")
	a1, _ := s.CreateSession("", "a1", "x")
	require.NoError(t, s.AddMessage("user", "hi")) // saved with its first message
	time.Sleep(5 * time.Millisecond)
	s.SetWorkspace("/work/b")
	b1, _ := s.CreateSession("", "b1", "x")
	require.NoError(t, s.AddMessage("user", "hi"))
	time.Sleep(5 * time.Millisecond)
	s.SetWorkspace("/work/a")
	a2, _ := s.CreateSession("", "a2", "x")
	require.NoError(t, s.AddMessage("user", "hi"))

	assert.Equal(t, "/work/a", a1.Workspace, "workspace not recorded: %q %q", a1.Workspace, b1.Workspace)
	assert.Equal(t, "/work/b", b1.Workspace, "workspace not recorded: %q %q", a1.Workspace, b1.Workspace)
	listA, _ := s.ListWorkspace("/work/a")
	assert.Len(t, listA, 2, "workspace a sessions: %+v", listA)
	assert.Equal(t, a2.ID, listA[0].ID, "workspace a sessions: %+v", listA)
	assert.Equal(t, a1.ID, listA[1].ID, "workspace a sessions: %+v", listA)
	listB, _ := s.ListWorkspace("/work/b")
	assert.Len(t, listB, 1, "workspace b sessions: %+v", listB)
	assert.Equal(t, b1.ID, listB[0].ID, "workspace b sessions: %+v", listB)
	all, _ := s.List()
	assert.Len(t, all, 3, "List should include every workspace, got %d", len(all))
	none, _ := s.ListWorkspace("/work/c")
	assert.Len(t, none, 0, "unknown workspace should be empty: %+v", none)

	// Workspace survives restarts (it's in the metadata file).
	s2, _ := NewStorage(dir)
	l, _ := s2.ListWorkspace("/work/b")
	assert.Len(t, l, 1, "workspace not persisted")
}

func TestLegacySessionAdoptedOnResume(t *testing.T) {
	s, dir := newStorage(t)
	legacy, _ := s.CreateSession("", "old", "x") // no workspace set: legacy record
	require.NoError(t, s.AddMessage("user", "hi"))
	require.Equal(t, "", legacy.Workspace, "expected legacy session without workspace")
	s2, _ := NewStorage(dir)
	s2.SetWorkspace("/work/a")
	l, _ := s2.ListWorkspace("/work/a")
	assert.Len(t, l, 0, "legacy sessions must not appear in a workspace listing before being resumed")
	rec, err := s2.Load(legacy.ID)
	require.NoError(t, err, "legacy session not adopted: %+v", rec)
	require.Equal(t, "/work/a", rec.Workspace, "legacy session not adopted: %+v %v", rec, err)
	s3, _ := NewStorage(dir)
	l, _ = s3.ListWorkspace("/work/a")
	assert.Len(t, l, 1, "adoption not persisted")
	// Sessions that already have a workspace keep it when loaded elsewhere.
	s3.SetWorkspace("/work/b")
	rec, _ = s3.Load(legacy.ID)
	assert.Equal(t, "/work/a", rec.Workspace, "owned session re-assigned to %q", rec.Workspace)
}

func TestLastTurnPersistsForActiveAndOtherSessions(t *testing.T) {
	dir := t.TempDir()
	s, err := NewStorage(dir)
	require.NoError(t, err)
	a, _ := s.CreateSession("a", "A", "conductor")
	require.NoError(t, s.AddMessage("user", "hi")) // saved with its first message
	b, _ := s.CreateSession("b", "B", "conductor") // b is now active

	tp, n := s.LastTurn(a.ID)
	require.Equal(t, "", tp, "new session has a last turn: %q %d", tp, n)
	require.Equal(t, 0, n, "new session has a last turn: %q %d", tp, n)
	const tpA, tpB = "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01", "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	require.NoError(t, s.SetLastTurn(a.ID, tpA, 3))
	require.NoError(t, s.SetLastTurn(b.ID, tpB, 1))
	require.NoError(t, s.AddMessage("user", "hi"))

	s2, _ := NewStorage(dir) // a later process, e.g. --resume
	for id, want := range map[string]string{a.ID: tpA, b.ID: tpB} {
		t.Run(id, func(t *testing.T) {
			tp, _ := s2.LastTurn(id)
			assert.Equal(t, want, tp, "%s: LastTurn = %q, want %q", id, tp, want)
		})
	}
	_, n = s2.LastTurn(a.ID)
	assert.Equal(t, 3, n, "index = %d, want 3", n)
	tp, _ = s2.LastTurn("../escape")
	assert.Equal(t, "", tp, "invalid id accepted")
	assert.Error(t, s2.SetLastTurn("missing", tpA, 1), "SetLastTurn on a missing session should fail")
}

func TestMessageKindsAndTruncate(t *testing.T) {
	s, _ := newStorage(t)
	rec, err := s.CreateSession("", "", "conductor")
	require.NoError(t, err)
	three := 3
	for _, m := range []Message{
		{Role: "user", Content: "first", Events: new(int)},
		{Role: "model", Content: "reply"},
		{Role: "user", Content: "mid-turn", Kind: KindSteer},
		{Role: "user", Content: "second", Events: &three},
		{Role: "model", Content: "reply 2"},
	} {
		require.NoError(t, s.Append(m))
	}
	got, err := s.Load(rec.ID)
	require.NoError(t, err)
	var prompts []string
	for _, m := range got.Messages {
		if m.IsPrompt() {
			prompts = append(prompts, m.Content)
		}
	}
	require.Equal(t, "first,second", strings.Join(prompts, ","), "round trip: %+v", got.Messages)
	require.NotNil(t, got.Messages[3].Events, "round trip: %+v", got.Messages)
	require.Equal(t, 3, *got.Messages[3].Events, "round trip: %+v", got.Messages)
	require.Equal(t, KindSteer, got.Messages[2].Kind, "round trip: %+v", got.Messages)

	require.NoError(t, s.Truncate(3))
	assert.Error(t, s.Truncate(9), "truncating past the end")
	got, _ = s.Load(rec.ID)
	require.Equal(t, 3, got.MessageCount, "after truncating: %d %+v", got.MessageCount, got.Messages)
	require.Len(t, got.Messages, 3, "after truncating: %d %+v", got.MessageCount, got.Messages)
	require.Equal(t, "mid-turn", got.Messages[2].Content, "after truncating: %d %+v", got.MessageCount, got.Messages)
	require.NoError(t, s.AddMessage("user", "third"))
	got, _ = s.Load(rec.ID)
	assert.Equal(t, 4, got.MessageCount, "appending after truncating")
	if assert.Len(t, got.Messages, 4, "appending after truncating") {
		assert.Equal(t, "third", got.Messages[3].Content)
	}
}

// A session's usage is kept in its metadata, active or not, and read back
// by a later process; a session the store doesn't have is left alone.
// A conversation's own model is kept in its metadata, active or not, read
// back by a later process, and carried by a snapshot (spec_056 CA-100).
func TestModelPersists(t *testing.T) {
	dir := t.TempDir()
	s, err := NewStorage(dir)
	require.NoError(t, err)
	a, _ := s.CreateSession("a", "A", "conductor")
	require.NoError(t, s.AddMessage("user", "hi"))
	require.NoError(t, s.SetModel(a.ID, "anthropic/claude-x")) // while active
	b, _ := s.CreateSession("b", "B", "conductor")
	require.NoError(t, s.AddMessage("user", "hi"))
	assert.Equal(t, "anthropic/claude-x", s.Model(a.ID), "read from its metadata")
	require.NoError(t, s.SetModel(a.ID, "gemini/gemini-3-pro")) // no longer active
	assert.Empty(t, s.Model(b.ID))

	s2, _ := NewStorage(dir) // a later process
	assert.Equal(t, "gemini/gemini-3-pro", s2.Model(a.ID))
	snap, err := s2.Snapshot(a.ID, "saved", false)
	require.NoError(t, err)
	assert.Equal(t, "gemini/gemini-3-pro", s2.Model(snap.ID), "a snapshot is the same conversation, on the same model")

	assert.Empty(t, s2.Model("../bad"))
	assert.Empty(t, s2.Model("session-20200101-000000-00000000"))
	assert.Error(t, s2.SetModel("../bad", "x"))
	assert.ErrorIs(t, s2.SetModel("session-20200101-000000-00000000", "x"), os.ErrNotExist)
}

// A conversation's optimizer settings are kept in its metadata, active or
// not, read back by a later process, and carried by a snapshot
// (.agents/specs/008 OPT-01).
func TestOptimizerPersists(t *testing.T) {
	dir := t.TempDir()
	s, err := NewStorage(dir)
	require.NoError(t, err)
	get := func(s *Storage, id string) optimizer.Settings {
		t.Helper()
		o, err := s.Optimizer(id)
		require.NoError(t, err)
		return o
	}
	a, _ := s.CreateSession("a", "A", "conductor")
	require.NoError(t, s.AddMessage("user", "hi"))
	assert.Equal(t, optimizer.Settings{}, get(s, a.ID), "off until set")
	require.NoError(t, s.SetOptimizer(a.ID, optimizer.Settings{Enabled: true, Mode: optimizer.ModeCoding})) // while active
	b, _ := s.CreateSession("b", "B", "conductor")
	require.NoError(t, s.AddMessage("user", "hi"))
	assert.Equal(t, optimizer.ModeCoding, get(s, a.ID).Mode, "read from its metadata")
	require.NoError(t, s.SetOptimizer(a.ID, optimizer.Settings{Enabled: true, MaxToolTokens: 500})) // no longer active
	assert.Equal(t, optimizer.Settings{}, get(s, b.ID))

	s2, _ := NewStorage(dir) // a later process
	assert.Equal(t, optimizer.Settings{Enabled: true, MaxToolTokens: 500}, get(s2, a.ID))
	snap, err := s2.Snapshot(a.ID, "saved", false)
	require.NoError(t, err)
	assert.True(t, get(s2, snap.ID).Enabled, "a snapshot keeps its optimizer")

	_, err = s2.Optimizer("../bad")
	assert.Error(t, err)
	_, err = s2.Optimizer("session-20200101-000000-00000000")
	assert.ErrorIs(t, err, os.ErrNotExist)
	assert.Error(t, s2.SetOptimizer("../bad", optimizer.Settings{}))
	assert.ErrorIs(t, s2.SetOptimizer("session-20200101-000000-00000000", optimizer.Settings{}), os.ErrNotExist)
}

// TestTiersPersists checks per-session tiering settings persist across
// active/inactive states, process restarts, and snapshots (Implements: TIER-01).
func TestTiersPersists(t *testing.T) {
	dir := t.TempDir()
	s, err := NewStorage(dir)
	require.NoError(t, err)
	get := func(st *Storage, id string) tiers.Settings {
		t.Helper()
		ts, err := st.Tiers(id)
		require.NoError(t, err)
		return ts
	}
	on, off := true, false
	a, _ := s.CreateSession("a", "A", "conductor")
	require.NoError(t, s.AddMessage("user", "hi"))
	assert.Equal(t, tiers.Settings{}, get(s, a.ID), "unset until configured")
	require.NoError(t, s.SetTiers(a.ID, tiers.Settings{Enabled: &on, Lightweight: "gpt-5-mini"})) // while active

	b, _ := s.CreateSession("b", "B", "conductor")
	require.NoError(t, s.AddMessage("user", "hi"))
	assert.Equal(t, "gpt-5-mini", get(s, a.ID).Lightweight, "read from metadata")
	require.NoError(t, s.SetTiers(a.ID, tiers.Settings{Enabled: &on, Frontier: "gpt-5.4-pro", VerifyDiff: &off})) // inactive
	assert.Equal(t, tiers.Settings{}, get(s, b.ID))

	s2, _ := NewStorage(dir) // a later process
	got := get(s2, a.ID)
	assert.True(t, got.IsEnabled())
	assert.Equal(t, "gpt-5.4-pro", got.Frontier)
	assert.False(t, got.VerifyDiffEnabled())

	snap, err := s2.Snapshot(a.ID, "saved-tiers", false)
	require.NoError(t, err)
	assert.True(t, get(s2, snap.ID).IsEnabled(), "snapshot preserves tier settings")
	assert.Equal(t, "gpt-5.4-pro", get(s2, snap.ID).Frontier)

	_, err = s2.Tiers("../bad")
	assert.Error(t, err)
	_, err = s2.Tiers("session-20200101-000000-00000000")
	assert.ErrorIs(t, err, os.ErrNotExist)
	assert.Error(t, s2.SetTiers("../bad", tiers.Settings{}))
	assert.ErrorIs(t, s2.SetTiers("session-20200101-000000-00000000", tiers.Settings{}), os.ErrNotExist)
}

func TestSelfImprovePersists(t *testing.T) {
	dir := t.TempDir()
	s, err := NewStorage(dir)
	require.NoError(t, err)
	get := func(st *Storage, id string) sift.Settings {
		t.Helper()
		si, err := st.SelfImprove(id)
		require.NoError(t, err)
		return si
	}
	on, off := true, false
	a, _ := s.CreateSession("a", "A", "conductor")
	require.NoError(t, s.AddMessage("user", "hi"))
	assert.Equal(t, sift.Settings{}, get(s, a.ID))
	require.NoError(t, s.SetSelfImprove(a.ID, sift.Settings{Enabled: &on, CodingModel: "gpt-5-mini", MaxCostUSD: 3.5}))

	b, _ := s.CreateSession("b", "B", "conductor")
	require.NoError(t, s.AddMessage("user", "hi"))
	assert.Equal(t, "gpt-5-mini", get(s, a.ID).CodingModel)
	require.NoError(t, s.SetSelfImprove(a.ID, sift.Settings{Enabled: &on, JudgeModel: "gpt-5.4", Nudge: &off, MaxCostUSD: 4.0}))
	assert.Equal(t, sift.Settings{}, get(s, b.ID))

	s2, _ := NewStorage(dir)
	got := get(s2, a.ID)
	assert.True(t, got.IsEnabled())
	assert.Equal(t, "gpt-5.4", got.JudgeModel)
	assert.False(t, got.NudgeEnabled())
	assert.Equal(t, 4.0, got.MaxCostUSD)

	_, err = s2.SelfImprove("../bad")
	assert.Error(t, err)
	_, err = s2.SelfImprove("session-20200101-000000-00000000")
	assert.ErrorIs(t, err, os.ErrNotExist)
	assert.Error(t, s2.SetSelfImprove("../bad", sift.Settings{}))
	assert.ErrorIs(t, s2.SetSelfImprove("session-20200101-000000-00000000", sift.Settings{}), os.ErrNotExist)
}

func TestUsagePersists(t *testing.T) {
	dir := t.TempDir()
	s, err := NewStorage(dir)
	require.NoError(t, err)
	a, _ := s.CreateSession("a", "A", "conductor")
	require.NoError(t, s.AddMessage("user", "hi")) // saved with its first message
	b, _ := s.CreateSession("b", "B", "conductor") // b is now active
	_, ok := s.Usage(a.ID)
	assert.False(t, ok, "a new session has usage")

	ua := api.Usage{Calls: 3, Input: 1200, Cached: 400, CacheWrite: 100, Output: 300, LastPrompt: 700, CostUSD: 0.0123, Priced: true}
	ub := api.Usage{Calls: 1, Input: 10, Output: 5, LastPrompt: 10}
	require.NoError(t, s.SetUsage(a.ID, ua))
	require.NoError(t, s.SetUsage(b.ID, ub))
	require.NoError(t, s.AddMessage("user", "hi")) // rewrites b's metadata: the usage stays

	s2, _ := NewStorage(dir) // a later process
	for id, want := range map[string]api.Usage{a.ID: ua, b.ID: ub} {
		t.Run(id, func(t *testing.T) {
			got, ok := s2.Usage(id)
			require.True(t, ok)
			assert.Equal(t, want, got)
		})
	}
	assert.NoError(t, s2.SetUsage("missing", ua), "another store's session")

	// A snapshot has the conversation's size, not its cost.
	snap, err := s2.Snapshot(b.ID, "saved", false)
	require.NoError(t, err)
	got, ok := s2.Usage(snap.ID)
	require.True(t, ok)
	assert.Equal(t, api.Usage{LastPrompt: 10, Priced: true}, got)
	_, ok = s2.Usage("../escape")
	assert.False(t, ok)
	assert.Error(t, s2.SetUsage("../escape", ua))
}

// AppendTo writes to the session named, active or not, and keeps its
// metadata (count, title, time) current.
func TestAppendToAnySession(t *testing.T) {
	dir := t.TempDir()
	s, _ := NewStorage(dir)
	a, _ := s.CreateSession("", "", "conductor")
	require.NoError(t, s.AppendTo(a.ID, Message{Role: "user", Content: "first question for a"})) // saves a
	b, _ := s.CreateSession("", "", "conductor")                                                 // b is active
	require.NoError(t, s.AppendTo(a.ID, Message{Role: "model", Content: "an answer"}))
	require.NoError(t, s.AppendTo(b.ID, Message{Role: "user", Content: "for b"}))
	assert.Len(t, s.Active().Messages, 1, "the active session's messages in memory")

	s2, _ := NewStorage(dir) // no active session: a restarted service
	require.NoError(t, s2.AppendTo(a.ID, Message{Role: "user", Content: "after the restart"}))
	got, err := s2.Load(a.ID)
	require.NoError(t, err)
	var texts []string
	for _, m := range got.Messages {
		texts = append(texts, m.Content)
	}
	assert.Equal(t, []string{"first question for a", "an answer", "after the restart"}, texts)
	assert.Equal(t, 3, got.MessageCount)
	assert.Equal(t, "first question for a", got.Title)
	assert.False(t, got.UpdatedAt.Before(got.Messages[2].Timestamp))

	// A session opened by a process since restarted, never saved: its first
	// message saves it under the ID the client holds.
	const lost = "session-20260101-000000-deadbeef"
	require.NoError(t, s2.AppendTo(lost, Message{Role: "user", Content: "hello again"}))
	rec, err := s2.Load(lost)
	require.NoError(t, err)
	assert.Equal(t, "hello again", rec.Title)
	assert.Len(t, rec.Messages, 1)
	assert.Error(t, s2.AppendTo("../escape", Message{Role: "user", Content: "x"}))
}

// A new chat is saved with its first message: until then it isn't on
// disk, listed or loadable, and one replaced unused leaves nothing.
// Chats saved empty by earlier versions aren't listed either.
func TestNewSessionsAreSavedWithTheirFirstMessage(t *testing.T) {
	dir := t.TempDir()
	s, _ := NewStorage(dir)
	unused, _ := s.CreateSession("", "", "conductor")
	used, _ := s.CreateSession("", "", "conductor") // the unused one is dropped
	assert.Equal(t, used.ID, s.Active().ID)
	list, _ := s.List()
	assert.Empty(t, list, "an empty chat listed")
	_, err := s.Snapshot(used.ID, "early", false)
	assert.ErrorContains(t, err, "nothing to save")

	require.NoError(t, s.AddMessage("user", "the first prompt"))
	list, _ = s.List()
	require.Len(t, list, 1)
	assert.Equal(t, used.ID, list[0].ID)
	assert.Equal(t, "the first prompt", list[0].Title)
	_, err = os.Stat(filepath.Join(dir, unused.ID+".meta.json"))
	assert.True(t, os.IsNotExist(err), "the unused chat was written")

	// An empty chat from an earlier version: on disk, not listed.
	old := `{"id":"session-20260101-000000-0000beef","title":"","agent":"conductor","created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z","message_count":0}`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "session-20260101-000000-0000beef.meta.json"), []byte(old), 0o600))
	list, _ = s.List()
	assert.Len(t, list, 1, "an old empty chat listed")

	// Renaming a new chat saves it (the user named it).
	s.CreateSession("", "", "conductor")
	require.NoError(t, s.Rename("plans"))
	list, _ = s.List()
	assert.Len(t, list, 1, "a renamed chat with no messages is still empty: not listed")
}

func TestRemoveEmpty(t *testing.T) {
	meta := func(id, title string, count int) string {
		return fmt.Sprintf(`{"id":%q,"title":%q,"agent":"conductor","created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z","message_count":%d}`, id, title, count)
	}
	tests := []struct {
		name     string
		title    string
		count    int
		messages string // the transcript's content ("": none)
		events   string // the history's content ("": none)
		removed  bool
	}{
		{name: "empty", removed: true},
		{name: "named", title: "plans"},
		{name: "with messages", count: 1, messages: "{\"role\":\"user\",\"content\":\"hi\"}\n"},
		{name: "transcript but no count", messages: "{\"role\":\"user\",\"content\":\"hi\"}\n"},
		{name: "history only", events: "{}\n"},
	}
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			s, err := NewStorage(dir)
			require.NoError(t, err)
			id := fmt.Sprintf("session-20260101-000000-0000000%d", i)
			require.NoError(t, os.WriteFile(filepath.Join(dir, id+".meta.json"), []byte(meta(id, tt.title, tt.count)), 0o600))
			if tt.messages != "" {
				require.NoError(t, os.WriteFile(filepath.Join(dir, id+".jsonl"), []byte(tt.messages), 0o600))
			}
			if tt.events != "" {
				require.NoError(t, os.WriteFile(filepath.Join(dir, id+".events.jsonl"), []byte(tt.events), 0o600))
			}

			n, err := s.RemoveEmpty()
			require.NoError(t, err)
			_, statErr := os.Stat(filepath.Join(dir, id+".meta.json"))
			if tt.removed {
				assert.Equal(t, 1, n)
				assert.True(t, os.IsNotExist(statErr), "the empty chat is still there")
			} else {
				assert.Zero(t, n)
				assert.NoError(t, statErr, "a chat with something in it was removed")
			}
		})
	}
}

func TestRemoveEmptyKeepsTheActiveSession(t *testing.T) {
	dir := t.TempDir()
	s, err := NewStorage(dir)
	require.NoError(t, err)
	rec, err := s.CreateSession("", "", "conductor")
	require.NoError(t, err)
	require.NoError(t, s.SetUsage(rec.ID, api.Usage{Input: 1})) // saves its metadata, still empty
	n, err := s.RemoveEmpty()
	require.NoError(t, err)
	assert.Zero(t, n)
	_, err = os.Stat(filepath.Join(dir, rec.ID+".meta.json"))
	assert.NoError(t, err)
}

// /cd carries a session to another workspace: it is listed there, not in
// the old one, and remembers where it came from.
func TestMoveSession(t *testing.T) {
	dir := t.TempDir()
	a, _ := NewStorage(dir)
	a.SetWorkspace("/work/a")
	rec, err := a.CreateSession("", "", "conductor")
	require.NoError(t, err)
	require.NoError(t, a.AddMessage("user", "first"))
	require.NoError(t, a.AddMessage("model", "ok"))

	b, _ := NewStorage(dir)
	b.SetWorkspace("/work/b")
	moved, err := b.Move(rec.ID)
	require.NoError(t, err)
	assert.Equal(t, "/work/b", moved.Workspace)
	assert.Equal(t, "/work/a", moved.MovedFrom)
	assert.Equal(t, 2, moved.MovedAt)
	assert.Equal(t, rec.ID, b.Active().ID)

	inB, _ := b.ListWorkspace("/work/b")
	inA, _ := a.ListWorkspace("/work/a")
	assert.Len(t, inB, 1)
	assert.Empty(t, inA)

	again, err := b.Move(rec.ID) // already here: unchanged
	require.NoError(t, err)
	assert.Equal(t, "/work/a", again.MovedFrom)
	_, err = b.Move("session-20260101-000000-0000dead")
	assert.Error(t, err)
}

func TestDelete(t *testing.T) {
	tests := []struct {
		name string
		// setup saves sessions in s and returns the ID to delete.
		setup func(t *testing.T, s *Storage) string
		err   error // nil: deleted
	}{
		{
			name: "a past session",
			setup: func(t *testing.T, s *Storage) string {
				old, err := s.CreateSession("", "old", "conductor")
				require.NoError(t, err)
				require.NoError(t, s.AddMessage("user", "hi"))
				require.NoError(t, os.WriteFile(s.path(old.ID, eventsSuffix), []byte("{}\n"), 0o600))
				_, err = s.CreateSession("", "", "conductor")
				require.NoError(t, err)
				return old.ID
			},
		},
		{
			name: "a snapshot",
			setup: func(t *testing.T, s *Storage) string {
				_, err := s.CreateSession("", "", "conductor")
				require.NoError(t, err)
				require.NoError(t, s.AddMessage("user", "hi"))
				snap, err := s.Snapshot(s.Active().ID, "keep", false)
				require.NoError(t, err)
				return snap.ID
			},
		},
		{
			name: "a legacy session",
			setup: func(t *testing.T, s *Storage) string {
				id := "legacy-deleted"
				require.NoError(t, os.WriteFile(s.path(id, legacySuffix), []byte(`{"id":"legacy-deleted","messages":[{"role":"user","content":"hi"}]}`), 0o600))
				return id
			},
		},
		{
			name: "the active session",
			setup: func(t *testing.T, s *Storage) string {
				rec, err := s.CreateSession("", "", "conductor")
				require.NoError(t, err)
				require.NoError(t, s.AddMessage("user", "hi"))
				return rec.ID
			},
			err: api.ErrSessionOpen,
		},
		{
			name: "open in another storage",
			setup: func(t *testing.T, s *Storage) string {
				other, err := NewStorage(s.dir)
				require.NoError(t, err)
				rec, err := other.CreateSession("", "", "conductor")
				require.NoError(t, err)
				require.NoError(t, other.AddMessage("user", "hi"))
				t.Cleanup(func() { other.setActiveLocked(nil) })
				return rec.ID
			},
			err: api.ErrSessionOpen,
		},
		{name: "unknown", setup: func(*testing.T, *Storage) string { return "session-none" }, err: api.ErrSessionNotFound},
		{name: "not an ID", setup: func(*testing.T, *Storage) string { return "../escape" }, err: api.ErrSessionNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, err := NewStorage(t.TempDir())
			require.NoError(t, err)
			t.Cleanup(func() { s.setActiveLocked(nil) })
			id := tt.setup(t, s)
			before, err := s.List()
			require.NoError(t, err)

			err = s.Delete(id)
			after, lerr := s.List()
			require.NoError(t, lerr)
			if tt.err != nil {
				assert.ErrorIs(t, err, tt.err)
				assert.Len(t, after, len(before), "nothing is deleted")
				return
			}
			require.NoError(t, err)
			assert.Len(t, after, len(before)-1)
			for _, r := range after {
				assert.NotEqual(t, id, r.ID)
			}
			for _, suffix := range []string{metaSuffix, messagesSuffix, eventsSuffix, legacySuffix} {
				assert.NoFileExists(t, s.path(id, suffix))
			}
		})
	}
}

// Implements: DESK-07, SRV-06, SES-60, SES-61
func TestListWorkspaceAggregatesWorktrees(t *testing.T) {
	dir := t.TempDir()
	repo := filepath.Join(dir, "repo")
	wt1 := filepath.Join(repo, ".blitz", "worktrees", "wt-1")
	wt2 := filepath.Join(repo, ".blitz", "worktrees", "wt-2")
	otherRepo := filepath.Join(dir, "repo2")
	otherWT := filepath.Join(otherRepo, ".blitz", "worktrees", "wt-other")

	s, err := NewStorage(t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { s.Release() })

	// 1. Main checkout session.
	s.SetWorkspace(repo)
	mainRec, err := s.CreateSession("session-main", "", "conductor")
	require.NoError(t, err)
	require.NoError(t, s.AddMessage("user", "main prompt"))

	// 2. Worktree session whose Workspace and WorktreePath are under <repo>/.blitz/worktrees/wt-1.
	s.SetWorkspace(wt1)
	wt1Rec, err := s.CreateSession("session-wt1", "", "conductor")
	require.NoError(t, err)
	require.NoError(t, s.SetWorktree(wt1Rec.ID, "wt-1", wt1, "blitz/wt-1"))
	require.NoError(t, s.AddMessage("user", "wt1 prompt"))

	// 3. Session with only WorktreePath under <repo>/.blitz/worktrees/wt-2.
	s.SetWorkspace(filepath.Join(dir, "elsewhere"))
	wt2Rec, err := s.CreateSession("session-wt2", "", "conductor")
	require.NoError(t, err)
	require.NoError(t, s.AddMessage("user", "wt2 prompt"))
	require.NoError(t, s.SetWorktree(wt2Rec.ID, "wt-2", wt2, "blitz/wt-2"))

	// 4. Sibling repository worktree session (must NOT appear under repo).
	s.SetWorkspace(otherWT)
	otherRec, err := s.CreateSession("session-other", "", "conductor")
	require.NoError(t, err)
	require.NoError(t, s.SetWorktree(otherRec.ID, "wt-other", otherWT, "blitz/wt-other"))
	require.NoError(t, s.AddMessage("user", "other repo prompt"))

	// 5. Legacy unscoped session.
	s.SetWorkspace("")
	legacyRec, err := s.CreateSession("session-legacy", "", "conductor")
	require.NoError(t, err)
	require.NoError(t, s.AddMessage("user", "legacy prompt"))

	gotIDs := func(list []*SessionRecord) []string {
		ids := make([]string, len(list))
		for i, r := range list {
			ids[i] = r.ID
		}
		return ids
	}

	parentList, err := s.ListWorkspace(repo)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{mainRec.ID, wt1Rec.ID, wt2Rec.ID}, gotIDs(parentList))

	for _, r := range parentList {
		if r.ID == wt1Rec.ID {
			assert.Equal(t, "wt-1", r.Worktree)
			assert.Equal(t, wt1, r.WorktreePath)
			assert.Equal(t, "blitz/wt-1", r.WorktreeBranch)
		}
	}

	// Querying a specific worktree returns only that worktree's sessions.
	wt1List, err := s.ListWorkspace(wt1)
	require.NoError(t, err)
	assert.Equal(t, []string{wt1Rec.ID}, gotIDs(wt1List))

	// Querying empty workspace returns only legacy sessions.
	legacyList, err := s.ListWorkspace("")
	require.NoError(t, err)
	assert.Equal(t, []string{legacyRec.ID}, gotIDs(legacyList))

	// Querying otherRepo returns only otherRec.
	otherList, err := s.ListWorkspace(otherRepo)
	require.NoError(t, err)
	assert.Equal(t, []string{otherRec.ID}, gotIDs(otherList))
}

// Implements: DESK-07, SRV-06, SES-60, SES-61
func TestSetWorktree(t *testing.T) {
	storageDir := t.TempDir()
	s, err := NewStorage(storageDir)
	require.NoError(t, err)
	t.Cleanup(func() { s.Release() })

	assert.ErrorIs(t, s.SetWorktree("../bad", "wt", "/p", "blitz/wt"), ErrInvalidID)
	assert.Error(t, s.SetWorktree("session-missing", "wt", "/p", "blitz/wt"))

	// Saved session modified from another storage instance while not active.
	rec, err := s.CreateSession("session-saved", "", "conductor")
	require.NoError(t, err)
	require.NoError(t, s.AddMessage("user", "hello"))
	s.Release()

	other, err := NewStorage(storageDir)
	require.NoError(t, err)
	t.Cleanup(func() { other.Release() })
	require.NoError(t, other.SetWorktree(rec.ID, "wt-a", "/repo/.blitz/worktrees/wt-a", "blitz/wt-a"))

	loaded, err := other.Load(rec.ID)
	require.NoError(t, err)
	assert.Equal(t, "wt-a", loaded.Worktree)
	assert.Equal(t, "/repo/.blitz/worktrees/wt-a", loaded.WorktreePath)
	assert.Equal(t, "blitz/wt-a", loaded.WorktreeBranch)

	// Delegating SetWorktree when another storage owns the active session.
	require.NoError(t, s.SetWorktree(rec.ID, "wt-b", "/repo/.blitz/worktrees/wt-b", "blitz/wt-b"))
	assert.Equal(t, "wt-b", other.Active().Worktree)
}

// Implements: DESK-10, SES-62, SES-63
func TestSetLifecycleAndSnoozeAutoWake(t *testing.T) {
	storageDir := t.TempDir()
	s, err := NewStorage(storageDir)
	require.NoError(t, err)
	t.Cleanup(func() { s.Release() })
	s.SetWorkspace("/repo")

	boolPtr := func(v bool) *bool { return &v }
	strPtr := func(v string) *string { return &v }
	timePtr := func(v time.Time) *time.Time { return &v }

	// Invalid ID and invalid lifecycle are rejected.
	_, err = s.SetLifecycle("../bad", LifecycleUpdate{Pinned: boolPtr(true)})
	assert.ErrorIs(t, err, ErrInvalidID)
	_, err = s.SetLifecycle("session-1", LifecycleUpdate{Lifecycle: strPtr("bogus")})
	assert.ErrorIs(t, err, api.ErrInvalidLifecycle)
	_, err = s.SetLifecycle("session-missing", LifecycleUpdate{Pinned: boolPtr(true)})
	assert.ErrorIs(t, err, api.ErrSessionNotFound)

	// Create and save a session.
	rec, err := s.CreateSession("session-life", "", "conductor")
	require.NoError(t, err)
	require.NoError(t, s.AddMessage("user", "track lifecycle"))

	// Pinning does not alter lifecycle.
	got, err := s.SetLifecycle(rec.ID, LifecycleUpdate{Pinned: boolPtr(true)})
	require.NoError(t, err)
	assert.True(t, got.Pinned)
	assert.Equal(t, LifecycleActive, got.Lifecycle)

	// Snooze with a future wake time persists and keeps Pinned intact.
	base := time.Date(2026, 12, 11, 15, 0, 0, 0, time.UTC)
	origNow := nowFunc
	nowFunc = func() time.Time { return base }
	t.Cleanup(func() { nowFunc = origNow })

	wakeAt := base.Add(2 * time.Hour)
	got, err = s.SetLifecycle(rec.ID, LifecycleUpdate{
		Lifecycle:   strPtr(LifecycleSnoozed),
		SnoozeUntil: timePtr(wakeAt),
	})
	require.NoError(t, err)
	assert.True(t, got.Pinned)
	assert.Equal(t, LifecycleSnoozed, got.Lifecycle)
	assert.True(t, got.SnoozeUntil.Equal(wakeAt))

	// Before wakeAt, List and Active keep the session snoozed.
	listed, err := s.ListWorkspace("/repo")
	require.NoError(t, err)
	require.Len(t, listed, 1)
	assert.Equal(t, LifecycleSnoozed, listed[0].Lifecycle)
	assert.True(t, listed[0].SnoozeUntil.Equal(wakeAt))
	assert.Equal(t, LifecycleSnoozed, s.Active().Lifecycle)

	// Once snooze_until passes, List auto-wakes and persists the transition.
	nowFunc = func() time.Time { return wakeAt.Add(time.Minute) }
	listed, err = s.ListWorkspace("/repo")
	require.NoError(t, err)
	require.Len(t, listed, 1)
	assert.Equal(t, LifecycleActive, listed[0].Lifecycle)
	assert.True(t, listed[0].SnoozeUntil.IsZero())
	assert.Equal(t, LifecycleActive, s.Active().Lifecycle)

	// Re-snooze indefinitely and wake explicitly (e.g. approval/question event).
	got, err = s.SetLifecycle(rec.ID, LifecycleUpdate{Lifecycle: strPtr(LifecycleSnoozed)})
	require.NoError(t, err)
	assert.Equal(t, LifecycleSnoozed, got.Lifecycle)
	assert.True(t, got.SnoozeUntil.IsZero())

	woke, err := s.Wake(rec.ID)
	require.NoError(t, err)
	assert.True(t, woke)
	assert.Equal(t, LifecycleActive, s.Active().Lifecycle)

	// Second Wake is a no-op.
	woke, err = s.Wake(rec.ID)
	require.NoError(t, err)
	assert.False(t, woke)

	// Settling clears snooze_until and persists; delegating from another storage works.
	got, err = s.SetLifecycle(rec.ID, LifecycleUpdate{
		Lifecycle:   strPtr(LifecycleSnoozed),
		SnoozeUntil: timePtr(base.Add(5 * time.Hour)),
	})
	require.NoError(t, err)
	assert.Equal(t, LifecycleSnoozed, got.Lifecycle)

	other, err := NewStorage(storageDir)
	require.NoError(t, err)
	t.Cleanup(func() { other.Release() })
	got, err = other.SetLifecycle(rec.ID, LifecycleUpdate{
		Pinned:    boolPtr(false),
		Lifecycle: strPtr(LifecycleSettled),
	})
	require.NoError(t, err)
	assert.False(t, got.Pinned)
	assert.Equal(t, LifecycleSettled, got.Lifecycle)
	assert.True(t, got.SnoozeUntil.IsZero())

	// Auto-wake also fires on Load when snooze_until expired while closed.
	s.Release()
	_, err = other.SetLifecycle(rec.ID, LifecycleUpdate{
		Lifecycle:   strPtr(LifecycleSnoozed),
		SnoozeUntil: timePtr(base), // already expired relative to wakeAt+1m
	})
	require.NoError(t, err)
	loaded, err := other.Load(rec.ID)
	require.NoError(t, err)
	assert.Equal(t, LifecycleActive, loaded.Lifecycle)
	assert.True(t, loaded.SnoozeUntil.IsZero())
}

func TestStorageUncoveredBranches(t *testing.T) {
	strPtr := func(v string) *string { return &v }

	t.Run("Active wakes expired snooze", func(t *testing.T) {
		origNow := nowFunc
		base := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
		nowFunc = func() time.Time { return base }
		t.Cleanup(func() { nowFunc = origNow })

		s, err := NewStorage(t.TempDir())
		require.NoError(t, err)
		t.Cleanup(func() { s.Release() })
		rec, err := s.CreateSession("snooze-wake", "", "conductor")
		require.NoError(t, err)
		require.NoError(t, s.AddMessage("user", "hello"))

		wakeAt := base.Add(5 * time.Minute)
		_, err = s.SetLifecycle(rec.ID, LifecycleUpdate{
			Lifecycle:   strPtr(LifecycleSnoozed),
			SnoozeUntil: &wakeAt,
		})
		require.NoError(t, err)

		nowFunc = func() time.Time { return wakeAt.Add(time.Minute) }
		active := s.Active()
		require.NotNil(t, active)
		assert.Equal(t, LifecycleActive, active.Lifecycle)
		assert.True(t, active.SnoozeUntil.IsZero())
	})

	t.Run("PullRequest and SetPullRequest non-active, owner delegation, and error paths", func(t *testing.T) {
		dir := t.TempDir()
		s, err := NewStorage(dir)
		require.NoError(t, err)
		t.Cleanup(func() { s.Release() })

		rec1, err := s.CreateSession("pr-1", "", "conductor")
		require.NoError(t, err)
		require.NoError(t, s.AddMessage("user", "first"))

		// Delegate via a second Storage while rec1 is owned by s.
		other, err := NewStorage(dir)
		require.NoError(t, err)
		t.Cleanup(func() { other.Release() })
		require.NoError(t, other.SetPullRequest(rec1.ID, 7, true))
		pr, watch, err := other.PullRequest(rec1.ID)
		require.NoError(t, err)
		assert.Equal(t, 7, pr)
		assert.True(t, watch)

		// Create a second session so rec1 is no longer active.
		_, err = s.CreateSession("pr-2", "", "conductor")
		require.NoError(t, err)
		require.NoError(t, s.AddMessage("user", "second"))

		_, _, err = s.PullRequest("../invalid")
		require.Error(t, err)

		err = s.SetPullRequest("../invalid", 10, true)
		require.Error(t, err)

		_, _, err = s.PullRequest("nonexistent-id")
		require.Error(t, err)

		err = s.SetPullRequest("nonexistent-id", 10, true)
		require.Error(t, err)

		err = s.SetPullRequest(rec1.ID, 42, false)
		require.NoError(t, err)

		pr, watch, err = s.PullRequest(rec1.ID)
		require.NoError(t, err)
		assert.Equal(t, 42, pr)
		assert.False(t, watch)
	})

	t.Run("Wake and SetLifecycle error and SnoozeUntil update branches", func(t *testing.T) {
		dir := t.TempDir()
		s, err := NewStorage(dir)
		require.NoError(t, err)
		t.Cleanup(func() { s.Release() })

		rec1, err := s.CreateSession("s-1", "", "conductor")
		require.NoError(t, err)
		require.NoError(t, s.AddMessage("user", "one"))
		_, err = s.CreateSession("s-2", "", "conductor")
		require.NoError(t, err)
		require.NoError(t, s.AddMessage("user", "two"))

		// SetLifecycle updates SnoozeUntil on a snoozed non-active session when Lifecycle is nil.
		t1 := time.Now().UTC().Add(time.Hour)
		t2 := t1.Add(time.Hour)
		_, err = s.SetLifecycle(rec1.ID, LifecycleUpdate{Lifecycle: strPtr(LifecycleSnoozed), SnoozeUntil: &t1})
		require.NoError(t, err)
		updated, err := s.SetLifecycle(rec1.ID, LifecycleUpdate{SnoozeUntil: &t2})
		require.NoError(t, err)
		assert.WithinDuration(t, t2, updated.SnoozeUntil, time.Second)

		// Wake on invalid ID, nonexistent ID, and non-snoozed ID.
		_, err = s.Wake("../bad")
		require.Error(t, err)
		woke, err := s.Wake("nonexistent-id")
		require.NoError(t, err)
		assert.False(t, woke)
		woke, err = s.Wake(rec1.ID)
		require.NoError(t, err)
		assert.True(t, woke)
		woke, err = s.Wake(rec1.ID)
		require.NoError(t, err)
		assert.False(t, woke)
	})
}

// Implements: DESK-07, SRV-06, SES-60
func TestUnsavedWorktreeSessionPersistedAndListed(t *testing.T) {
	dir := t.TempDir()
	s, err := NewStorage(dir)
	require.NoError(t, err)
	t.Cleanup(func() { s.Release() })

	repo := filepath.Join(t.TempDir(), "repo")
	wt1 := filepath.Join(repo, ".blitz", "worktrees", "wt-empty")
	s.SetWorkspace(wt1)

	rec, err := s.CreateSession("session-wt-empty", "", "conductor")
	require.NoError(t, err)
	require.NoError(t, s.SetWorktree(rec.ID, "wt-empty", wt1, "blitz/wt-empty"))

	// Even with 0 messages, ListWorkspace on the parent repo includes the new worktree thread.
	listed, err := s.ListWorkspace(repo)
	require.NoError(t, err)
	require.Len(t, listed, 1)
	assert.Equal(t, rec.ID, listed[0].ID)
	assert.Equal(t, "wt-empty", listed[0].Worktree)

	// Load on the active session preserves its in-memory active state without error.
	activeLoaded, err := s.Load(rec.ID)
	require.NoError(t, err)
	assert.Equal(t, rec.ID, activeLoaded.ID)
	assert.Equal(t, "wt-empty", activeLoaded.Worktree)

	// RemoveEmpty preserves active worktree sessions even when another session is active.
	_, err = s.CreateSession("session-other", "", "conductor")
	require.NoError(t, err)
	removed, err := s.RemoveEmpty()
	require.NoError(t, err)
	assert.Equal(t, 0, removed)

	listedAfter, err := s.ListWorkspace(repo)
	require.NoError(t, err)
	require.Len(t, listedAfter, 1)
	assert.Equal(t, rec.ID, listedAfter[0].ID)

	// Settling a 0-message worktree session removes it from active listing and allows RemoveEmpty cleanup.
	settled := LifecycleSettled
	_, err = s.SetLifecycle(rec.ID, LifecycleUpdate{Lifecycle: &settled})
	require.NoError(t, err)
	listedSettled, err := s.ListWorkspace(repo)
	require.NoError(t, err)
	assert.Empty(t, listedSettled)
}

func TestStorageHasReadOnly(t *testing.T) {
	dir := t.TempDir()
	s, err := NewStorage(dir)
	require.NoError(t, err)
	t.Cleanup(func() { s.Release() })

	// 1. Saved session on disk.
	saved, err := s.CreateSession("session-saved", "", "conductor")
	require.NoError(t, err)
	require.NoError(t, s.AddMessage("user", "hello"))

	// 2. Legacy single-file session on disk.
	legacyID := "session-legacy-has"
	require.NoError(t, os.WriteFile(s.path(legacyID, legacySuffix), []byte(`{"id":"session-legacy-has","messages":[]}`), filePerm))

	// 3. Brand-new unsaved active session.
	unsaved, err := s.CreateSession("session-unsaved", "", "conductor")
	require.NoError(t, err)

	// 4. Session active in another storage instance sharing the same directory.
	other, err := NewStorage(dir)
	require.NoError(t, err)
	t.Cleanup(func() { other.Release() })
	otherUnsaved, err := other.CreateSession("session-other-unsaved", "", "conductor")
	require.NoError(t, err)

	tests := []struct {
		name string
		id   string
		want bool
	}{
		{name: "active unsaved session", id: unsaved.ID, want: true},
		{name: "saved non-active session", id: saved.ID, want: true},
		{name: "legacy saved session", id: legacyID, want: true},
		{name: "active in sibling storage", id: otherUnsaved.ID, want: true},
		{name: "nonexistent session", id: "no-such-session", want: false},
		{name: "invalid id", id: "../escape", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, s.Has(tt.id))
			// Has must never mutate the active session.
			require.NotNil(t, s.Active())
			assert.Equal(t, unsaved.ID, s.Active().ID)
		})
	}
}

func TestRecordSkillUsage(t *testing.T) {
	dir := t.TempDir()
	s, err := NewStorage(dir)
	require.NoError(t, err)
	t.Cleanup(func() { s.Release() })

	a, err := s.CreateSession("skill-a", "Skills test", "conductor")
	require.NoError(t, err)
	require.NoError(t, s.AddMessage("user", "hello"))

	// Upsert across activation, reference read, script run, and failure.
	require.NoError(t, s.RecordSkillUsage(a.ID, SkillUsageDelta{Name: "go", Type: 2, AppliedType: 1, Activations: 1}))
	require.NoError(t, s.RecordSkillUsage(a.ID, SkillUsageDelta{Name: "go", Type: 2, AppliedType: 2, RefsRead: 2}))
	require.NoError(t, s.RecordSkillUsage(a.ID, SkillUsageDelta{Name: "deploy", Type: 3, AppliedType: 1, Activations: 1, Meta: true}))
	require.NoError(t, s.RecordSkillUsage(a.ID, SkillUsageDelta{Name: "deploy", Type: 0, AppliedType: 3, ScriptsRun: 1, Failures: 1}))
	// Empty skill name and nonexistent session are safe no-ops; invalid ID errors.
	require.NoError(t, s.RecordSkillUsage(a.ID, SkillUsageDelta{Name: ""}))
	require.NoError(t, s.RecordSkillUsage("missing-session", SkillUsageDelta{Name: "go", Activations: 1}))
	assert.Error(t, s.RecordSkillUsage("../bad", SkillUsageDelta{Name: "go", Activations: 1}))

	// Active snapshot clones Skills so caller mutation cannot race with storage.
	active := s.Active()
	require.Len(t, active.Skills, 2)
	active.Skills[0].Activations = 999
	assert.Equal(t, 1, s.Active().Skills[0].Activations)

	// Switch active session so a is now inactive, then update a on disk.
	_, err = s.CreateSession("skill-b", "Other", "conductor")
	require.NoError(t, err)
	require.NoError(t, s.AddMessage("user", "other"))
	require.NoError(t, s.RecordSkillUsage(a.ID, SkillUsageDelta{Name: "go", Type: 2, AppliedType: 2, RefsRead: 1}))

	// Sibling storage instance delegates through ownerOf for active session skill-b.
	other, err := NewStorage(dir)
	require.NoError(t, err)
	t.Cleanup(func() { other.Release() })
	require.NoError(t, other.RecordSkillUsage("skill-b", SkillUsageDelta{Name: "code-review", Type: 1, AppliedType: 1, Activations: 1}))

	// Verify persistence via fresh Storage List and Load.
	s2, err := NewStorage(dir)
	require.NoError(t, err)
	t.Cleanup(func() { s2.Release() })
	listed, err := s2.List()
	require.NoError(t, err)
	byID := map[string]*SessionRecord{}
	for _, r := range listed {
		byID[r.ID] = r
	}
	wantA := []SkillSummary{
		{Name: "go", Type: 2, AppliedType: 2, Activations: 1, RefsRead: 3},
		{Name: "deploy", Type: 3, AppliedType: 3, Activations: 1, ScriptsRun: 1, Failures: 1, Meta: true},
	}
	assert.Equal(t, wantA, byID[a.ID].Skills)
	assert.Equal(t, []SkillSummary{{Name: "code-review", Type: 1, AppliedType: 1, Activations: 1}}, byID["skill-b"].Skills)

	// Snapshot carries Skills forward.
	snap, err := s2.Snapshot(a.ID, "snap-skills", false)
	require.NoError(t, err)
	assert.Equal(t, wantA, snap.Skills)
}
