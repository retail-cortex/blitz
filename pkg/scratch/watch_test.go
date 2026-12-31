// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package scratch

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type watchHarness struct {
	mu     sync.Mutex
	events []WatchEvent
	done   chan error
	cancel context.CancelFunc
}

func startScratchWatch(t *testing.T, mgr *Manager, workspaceID string) *watchHarness {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	ready := make(chan struct{})
	h := &watchHarness{
		done:   make(chan error, 1),
		cancel: cancel,
	}
	go func() {
		h.done <- mgr.watch(ctx, workspaceID, ready, func(ev WatchEvent) error {
			h.mu.Lock()
			defer h.mu.Unlock()
			h.events = append(h.events, ev)
			return nil
		})
	}()
	t.Cleanup(func() { _ = h.stop() })
	select {
	case <-ready:
	case err := <-h.done:
		t.Fatalf("watch exited before ready: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("watch did not become ready in time")
	}
	return h
}

func (h *watchHarness) snapshot() []WatchEvent {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.events)
}

func (h *watchHarness) hasEvent(pred func(WatchEvent) bool) bool {
	for _, ev := range h.snapshot() {
		if pred(ev) {
			return true
		}
	}
	return false
}

func (h *watchHarness) stop() error {
	h.cancel()
	select {
	case err := <-h.done:
		h.done <- err
		return err
	case <-time.After(3 * time.Second):
		return errors.New("watch did not stop in time")
	}
}

// Implements: SCR-01, SCR-02, SCR-03, SCR-05.
func TestWatchNonExistentDirsAndFirstCreate(t *testing.T) {
	mgr, _, ws := newTestFixture(t)

	// Start watching before either global or workspace scratches directories exist.
	h := startScratchWatch(t, mgr, ws)

	wsEntry, err := mgr.Create(ScopeWorkspace, ws, "go", []byte("package first"))
	require.NoError(t, err)
	globalEntry, err := mgr.Create(ScopeGlobal, "", "json", []byte(`{"ok":true}`))
	require.NoError(t, err)

	require.Eventually(t, func() bool {
		return h.hasEvent(func(ev WatchEvent) bool {
			return ev.Type == EventCreated &&
				ev.Entry.Ref == wsEntry.Ref &&
				ev.Entry.Extension == "go" &&
				ev.Entry.LanguageID == "go" &&
				ev.Entry.SizeBytes == int64(len("package first")) &&
				ev.Entry.Path == wsEntry.Path
		})
	}, 3*time.Second, 20*time.Millisecond, "expected EventCreated for first workspace scratch")

	require.Eventually(t, func() bool {
		return h.hasEvent(func(ev WatchEvent) bool {
			return ev.Type == EventCreated &&
				ev.Entry.Ref == globalEntry.Ref &&
				ev.Entry.Extension == "json" &&
				ev.Entry.LanguageID == "json" &&
				ev.Entry.SizeBytes == int64(len(`{"ok":true}`)) &&
				ev.Entry.Path == globalEntry.Path
		})
	}, 3*time.Second, 20*time.Millisecond, "expected EventCreated for first global scratch")

	assert.NoError(t, h.stop())
}

// Implements: SCR-05.
func TestWatchUpdateBurstCoalescing(t *testing.T) {
	mgr, _, ws := newTestFixture(t)

	// Pre-create a scratch file before Watch starts so it is seeded as known.
	existing, err := mgr.Create(ScopeWorkspace, ws, "txt", []byte("initial"))
	require.NoError(t, err)

	h := startScratchWatch(t, mgr, ws)

	for i := range 5 {
		_, err := mgr.Write(existing.Ref, fmt.Appendf(nil, "burst-content-%d", i))
		require.NoError(t, err)
	}
	require.Eventually(t, func() bool {
		return h.hasEvent(func(ev WatchEvent) bool {
			return ev.Type == EventUpdated &&
				ev.Entry.Ref == existing.Ref &&
				ev.Entry.SizeBytes == int64(len("burst-content-4"))
		})
	}, 3*time.Second, 20*time.Millisecond, "expected coalesced EventUpdated")

	for _, ev := range h.snapshot() {
		assert.False(t, isIgnoredName(ev.Entry.Ref.Name), "ignored temp file emitted: %s", ev.Entry.Ref.Name)
		assert.False(t, ev.Type == EventCreated && ev.Entry.Ref.Name == existing.Ref.Name,
			"pre-existing file should not emit EventCreated")
	}
	assert.NoError(t, h.stop())
}

func isDeletedEvent(ev WatchEvent, ref Ref, ext, lang, path string) bool {
	return ev.Type == EventDeleted &&
		ev.Entry.Ref == ref &&
		ev.Entry.Extension == ext &&
		ev.Entry.LanguageID == lang &&
		ev.Entry.Path == path
}

// Implements: SCR-06, SCR-08.
func TestWatchRenameDeleteAndIgnoredEntries(t *testing.T) {
	mgr, _, ws := newTestFixture(t)

	existing, err := mgr.Create(ScopeWorkspace, ws, "txt", []byte("SELECT 1;"))
	require.NoError(t, err)

	h := startScratchWatch(t, mgr, ws)

	dir, err := mgr.ResolveDir(ScopeWorkspace, ws)
	require.NoError(t, err)
	require.NoError(t, os.Mkdir(filepath.Join(dir, "ignored-dir"), 0o700))
	require.NoError(t, os.Symlink(existing.Path, filepath.Join(dir, "ignored-link.txt")))

	renamed, err := mgr.Rename(existing.Ref, "renamed.sql")
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		gotDeleted := h.hasEvent(func(ev WatchEvent) bool {
			return isDeletedEvent(ev, existing.Ref, "txt", "plaintext", existing.Path)
		})
		gotCreated := h.hasEvent(func(ev WatchEvent) bool {
			return ev.Type == EventCreated && ev.Entry.Ref == renamed.Ref && ev.Entry.LanguageID == "sql"
		})
		return gotDeleted && gotCreated
	}, 3*time.Second, 20*time.Millisecond, "expected EventDeleted and EventCreated on rename")

	require.NoError(t, mgr.Delete(renamed.Ref))
	require.Eventually(t, func() bool {
		return h.hasEvent(func(ev WatchEvent) bool {
			return isDeletedEvent(ev, renamed.Ref, "sql", "sql", renamed.Path)
		})
	}, 3*time.Second, 20*time.Millisecond, "expected EventDeleted on delete")

	for _, ev := range h.snapshot() {
		assert.NotEqual(t, "ignored-dir", ev.Entry.Ref.Name)
		assert.NotEqual(t, "ignored-link.txt", ev.Entry.Ref.Name)
	}
	assert.NoError(t, h.stop())
}

// Implements: SCR-02, SCR-08.
func TestWatchGlobalOnlyAndPruneRecreate(t *testing.T) {
	mgr, _, ws := newTestFixture(t)

	t.Run("global only", func(t *testing.T) {
		h := startScratchWatch(t, mgr, "")
		e, err := mgr.Create(ScopeGlobal, "", "md", []byte("# hi"))
		require.NoError(t, err)
		require.Eventually(t, func() bool {
			return h.hasEvent(func(ev WatchEvent) bool {
				return ev.Type == EventCreated && ev.Entry.Ref == e.Ref
			})
		}, 3*time.Second, 20*time.Millisecond)
		assert.NoError(t, h.stop())
	})

	t.Run("prune and recreate workspace scratches", func(t *testing.T) {
		e1, err := mgr.Create(ScopeWorkspace, ws, "go", []byte("package a"))
		require.NoError(t, err)

		h := startScratchWatch(t, mgr, ws)

		require.NoError(t, mgr.PruneWorkspace(ws))
		require.Eventually(t, func() bool {
			return h.hasEvent(func(ev WatchEvent) bool {
				return ev.Type == EventDeleted && ev.Entry.Ref == e1.Ref
			})
		}, 3*time.Second, 20*time.Millisecond, "expected EventDeleted when workspace scratches pruned")

		e2, err := mgr.Create(ScopeWorkspace, ws, "rs", []byte("fn main() {}"))
		require.NoError(t, err)
		require.Eventually(t, func() bool {
			return h.hasEvent(func(ev WatchEvent) bool {
				return ev.Type == EventCreated && ev.Entry.Ref == e2.Ref && ev.Entry.LanguageID == "rust"
			})
		}, 3*time.Second, 20*time.Millisecond, "expected EventCreated after scratches dir recreated")

		assert.NoError(t, h.stop())
	})
}

func TestWatchValidationAndSendError(t *testing.T) {
	mgr, prefix, ws := newTestFixture(t)

	t.Run("nil send callback", func(t *testing.T) {
		err := mgr.Watch(context.Background(), "", nil)
		assert.Error(t, err)
	})

	t.Run("invalid workspace rejected", func(t *testing.T) {
		err := mgr.Watch(context.Background(), "relative/path", func(WatchEvent) error { return nil })
		assert.ErrorIs(t, err, ErrInvalidWorkspace)

		scratchWS, err := config.EnsureScratchWorkspace(prefix)
		require.NoError(t, err)
		err = mgr.Watch(context.Background(), scratchWS, func(WatchEvent) error { return nil })
		assert.ErrorIs(t, err, ErrInvalidWorkspace)
	})

	t.Run("send error stops watch", func(t *testing.T) {
		boom := errors.New("stream closed")
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		ready := make(chan struct{})
		done := make(chan error, 1)
		go func() {
			done <- mgr.watch(ctx, ws, ready, func(WatchEvent) error { return boom })
		}()
		select {
		case <-ready:
		case err := <-done:
			t.Fatalf("watch exited before ready: %v", err)
		case <-time.After(5 * time.Second):
			t.Fatal("watch did not become ready in time")
		}
		_, err := mgr.Create(ScopeWorkspace, ws, "txt", []byte("trigger"))
		require.NoError(t, err)

		select {
		case err := <-done:
			assert.ErrorIs(t, err, boom)
		case <-time.After(5 * time.Second):
			t.Fatal("watch did not exit after send error")
		}
	})
}

func TestScratchWatcherInternals(t *testing.T) {
	mgr, _, ws := newTestFixture(t)

	e1, err := mgr.Create(ScopeWorkspace, ws, "go", []byte("v1"))
	require.NoError(t, err)
	e2, err := mgr.Create(ScopeWorkspace, ws, "md", []byte("keep"))
	require.NoError(t, err)
	// Also put an ignored subdir in workspace scratches to exercise filtering during seed/rescan.
	require.NoError(t, os.Mkdir(filepath.Join(filepath.Dir(e1.Path), "sub"), 0o700))

	sw, closeFn, err := mgr.newScratchWatcher(ws)
	require.NoError(t, err)
	defer closeFn()

	// Empty flush is a no-op.
	require.NoError(t, sw.flush(func(WatchEvent) error {
		t.Fatal("unexpected event on empty flush")
		return nil
	}))

	// Chmod-only event is ignored.
	sw.handleEvent(fsnotify.Event{Name: e1.Path, Op: fsnotify.Chmod})
	assert.Empty(t, sw.pending)

	// Non-overflow error is logged and does not panic.
	sw.handleWatchError(errors.New("transient"))

	// Overflow error triggers rescan detecting update, delete, and create.
	_, err = mgr.Write(e1.Ref, []byte("v2-longer"))
	require.NoError(t, err)
	require.NoError(t, mgr.Delete(e2.Ref))
	e3, err := mgr.Create(ScopeWorkspace, ws, "sql", []byte("SELECT 1"))
	require.NoError(t, err)
	eGlobal, err := mgr.Create(ScopeGlobal, "", "txt", []byte("glob"))
	require.NoError(t, err)

	sw.handleWatchError(fsnotify.ErrEventOverflow)

	var got []WatchEvent
	require.NoError(t, sw.flush(func(ev WatchEvent) error {
		got = append(got, ev)
		return nil
	}))

	byKey := make(map[string]EventType, len(got))
	for _, ev := range got {
		byKey[string(ev.Entry.Ref.Scope)+"/"+ev.Entry.Ref.Name] = ev.Type
	}
	assert.Equal(t, EventUpdated, byKey["workspace/"+e1.Ref.Name])
	assert.Equal(t, EventDeleted, byKey["workspace/"+e2.Ref.Name])
	assert.Equal(t, EventCreated, byKey["workspace/"+e3.Ref.Name])
	assert.Equal(t, EventCreated, byKey["global/"+eGlobal.Ref.Name])

	// Re-scanning an unchanged file does not emit a duplicate EventUpdated.
	sw.rescanAll()
	got = nil
	require.NoError(t, sw.flush(func(ev WatchEvent) error {
		got = append(got, ev)
		return nil
	}))
	assert.Empty(t, got)

	// Verify detach when directory is removed directly without fsnotify event.
	require.NoError(t, mgr.PruneWorkspace(ws))
	for _, tgt := range sw.targets {
		if tgt.scope == ScopeWorkspace {
			sw.attachTarget(tgt, true)
			assert.False(t, tgt.attached)
		}
	}
}

func TestScratchWatcherRenameDiscoversTargetWithoutCreateEvent(t *testing.T) {
	mgr, _, ws := newTestFixture(t)

	orig, err := mgr.Create(ScopeWorkspace, ws, "txt", []byte("SELECT 1;"))
	require.NoError(t, err)

	sw, closeFn, err := mgr.newScratchWatcher(ws)
	require.NoError(t, err)
	defer closeFn()

	renamed, err := mgr.Rename(orig.Ref, "renamed.sql")
	require.NoError(t, err)

	// Simulate kqueue emitting only the Rename event for the old name (for
	// example when dirChange aborts on a dangling symlink before seeing the
	// renamed file).
	sw.handleEvent(fsnotify.Event{Name: orig.Path, Op: fsnotify.Rename})

	var got []WatchEvent
	require.NoError(t, sw.flush(func(ev WatchEvent) error {
		got = append(got, ev)
		return nil
	}))

	byKey := make(map[string]EventType, len(got))
	for _, ev := range got {
		byKey[ev.Entry.Ref.Name] = ev.Type
	}
	assert.Equal(t, EventDeleted, byKey[orig.Ref.Name])
	assert.Equal(t, EventCreated, byKey[renamed.Ref.Name])
}

func TestScratchWatcherEdgeGuards(t *testing.T) {
	mgr, _, ws := newTestFixture(t)
	sw, closeFn, err := mgr.newScratchWatcher(ws)
	require.NoError(t, err)
	defer closeFn()

	// Rescan with unattached targets skips them safely.
	sw.rescanAll()

	// Helper guards: empty removePath, failed addPath/switchWatchPath, and missing seed dir.
	sw.removePath("")
	assert.Error(t, sw.addPath(filepath.Join(t.TempDir(), "does-not-exist")))
	assert.False(t, sw.switchWatchPath(sw.targets[0], filepath.Join(t.TempDir(), "does-not-exist")))
	sw.seedOrScan(&watchTarget{dir: filepath.Join(t.TempDir(), "missing"), known: map[string]fileMeta{}}, false)

	// Unresolved global dir fails buildWatchTargets.
	t.Setenv("HOME", "")
	t.Setenv("USERPROFILE", "")
	t.Setenv("MODENV_PREFIX", "")
	t.Setenv("BLITZ_SCRATCH_DIR", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	_, err = NewManager("", "").buildWatchTargets("")
	assert.ErrorIs(t, err, ErrInvalidScope)
}
