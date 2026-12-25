// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package scratch

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strings"
	"time"

	"github.com/fsnotify/fsnotify"
)

// Timing controls for scratch filesystem watching; variables so tests can tune
// settle/re-attach latency without flaky sleeps.
var (
	watchSettle         = 50 * time.Millisecond
	watchAttachInterval = 100 * time.Millisecond
)

type fileMeta struct {
	size    int64
	modTime time.Time
}

type watchTarget struct {
	scope       Scope
	workspaceID string
	dir         string
	dirKey      string
	attached    bool
	watchedPath string
	dirModTime  time.Time
	known       map[string]fileMeta
}

type pendingKey struct {
	target *watchTarget
	name   string
}

type scratchWatcher struct {
	watcher         *fsnotify.Watcher
	targets         []*watchTarget
	watchedRefCount map[string]int
	pending         map[pendingKey]bool
	settle          *time.Timer
}

// Watch streams coalesced filesystem changes for the global scratches directory
// and, when workspaceID is non-empty, the workspace's scratches directory until
// ctx is canceled or send returns an error. Missing scratches directories are
// tracked via their nearest existing ancestor and re-attached automatically on
// creation so the first created scratch file is observed.
// Implements: SCR-05, SCR-06, SCR-08.
func (m *Manager) Watch(ctx context.Context, workspaceID string, send func(WatchEvent) error) error {
	return m.watch(ctx, workspaceID, nil, send)
}

func (m *Manager) watch(ctx context.Context, workspaceID string, ready chan<- struct{}, send func(WatchEvent) error) error {
	if send == nil {
		return errors.New("watch send callback is required")
	}
	sw, closeFn, err := m.newScratchWatcher(workspaceID)
	if err != nil {
		return err
	}
	defer closeFn()
	if ready != nil {
		close(ready)
	}
	return sw.run(ctx, send)
}

func (m *Manager) newScratchWatcher(workspaceID string) (*scratchWatcher, func(), error) {
	targets, err := m.buildWatchTargets(workspaceID)
	if err != nil {
		return nil, nil, err
	}
	fsw, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, nil, fmt.Errorf("creating scratch watcher: %w", err)
	}
	settle := time.NewTimer(time.Hour)
	settle.Stop()

	sw := &scratchWatcher{
		watcher:         fsw,
		targets:         targets,
		watchedRefCount: make(map[string]int),
		pending:         make(map[pendingKey]bool),
		settle:          settle,
	}
	for _, t := range sw.targets {
		sw.attachTarget(t, false)
	}
	cleanup := func() {
		settle.Stop()
		_ = fsw.Close()
	}
	return sw, cleanup, nil
}

func (sw *scratchWatcher) run(ctx context.Context, send func(WatchEvent) error) error {
	attachTicker := time.NewTicker(watchAttachInterval)
	defer attachTicker.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case ev, ok := <-sw.watcher.Events:
			if !ok {
				return nil
			}
			sw.handleEvent(ev)
		case err, ok := <-sw.watcher.Errors:
			if !ok {
				return nil
			}
			sw.handleWatchError(err)
		case <-attachTicker.C:
			sw.checkUnattached()
		case <-sw.settle.C:
			if err := sw.flush(send); err != nil {
				return err
			}
		}
	}
}

func (sw *scratchWatcher) handleWatchError(err error) {
	if errors.Is(err, fsnotify.ErrEventOverflow) {
		sw.rescanAll()
		return
	}
	slog.Warn("watching scratch directories", "error", err)
}

func (m *Manager) buildWatchTargets(workspaceID string) ([]*watchTarget, error) {
	globalDir, err := m.ResolveDir(ScopeGlobal, "")
	if err != nil {
		return nil, err
	}
	targets := []*watchTarget{newWatchTarget(ScopeGlobal, "", globalDir)}
	if workspaceID != "" {
		wsDir, err := m.ResolveDir(ScopeWorkspace, workspaceID)
		if err != nil {
			return nil, err
		}
		targets = append(targets, newWatchTarget(ScopeWorkspace, workspaceID, wsDir))
	}
	return targets, nil
}

func newWatchTarget(scope Scope, workspaceID, dir string) *watchTarget {
	return &watchTarget{
		scope:       scope,
		workspaceID: normalizeWorkspaceID(scope, workspaceID),
		dir:         dir,
		dirKey:      normalizeWatchKey(dir),
		known:       make(map[string]fileMeta),
	}
}

func (sw *scratchWatcher) addPath(path string) error {
	if sw.watchedRefCount[path] == 0 {
		if err := sw.watcher.Add(path); err != nil {
			return err
		}
	}
	sw.watchedRefCount[path]++
	return nil
}

func (sw *scratchWatcher) removePath(path string) {
	if path == "" {
		return
	}
	count := sw.watchedRefCount[path]
	if count <= 1 {
		delete(sw.watchedRefCount, path)
		_ = sw.watcher.Remove(path)
		return
	}
	sw.watchedRefCount[path] = count - 1
}

func (sw *scratchWatcher) switchWatchPath(t *watchTarget, newPath string) bool {
	if newPath == "" || newPath == t.watchedPath {
		return false
	}
	if err := sw.addPath(newPath); err != nil {
		return false
	}
	old := t.watchedPath
	t.watchedPath = newPath
	if old != "" {
		sw.removePath(old)
	}
	return true
}

func (sw *scratchWatcher) attachTarget(t *watchTarget, emitExisting bool) {
	if t.attached {
		if isExistingDir(t.dir) {
			return
		}
		sw.detachTarget(t)
		return
	}
	if isExistingDir(t.dir) && sw.switchWatchPath(t, t.dir) {
		t.attached = true
		sw.seedOrScan(t, emitExisting)
		return
	}
	sw.switchWatchPath(t, deepestExistingAncestor(t.dir))
}

func (sw *scratchWatcher) detachTarget(t *watchTarget) {
	sw.removePath(t.watchedPath)
	t.watchedPath = ""
	t.attached = false
	t.dirModTime = time.Time{}
	for name := range t.known {
		sw.markPending(t, name, false)
	}
	sw.switchWatchPath(t, deepestExistingAncestor(t.dir))
}

func (sw *scratchWatcher) seedOrScan(t *watchTarget, emitExisting bool) {
	if info, err := os.Stat(t.dir); err == nil {
		t.dirModTime = info.ModTime()
	}
	entries, err := os.ReadDir(t.dir)
	if err != nil {
		return
	}
	for _, de := range entries {
		if !isRegularScratchEntry(de) {
			continue
		}
		if emitExisting {
			sw.markPending(t, de.Name(), false)
			continue
		}
		if info, err := de.Info(); err == nil {
			t.known[de.Name()] = fileMeta{size: info.Size(), modTime: info.ModTime()}
		}
	}
}

func (sw *scratchWatcher) checkUnattached() {
	for _, t := range sw.targets {
		if !t.attached {
			sw.attachTarget(t, true)
			continue
		}
		// Fallback for OS watchers (notably macOS kqueue when dirChange aborts on
		// a dangling symlink) that miss creates/deletes inside an attached folder.
		info, err := os.Stat(t.dir)
		if err != nil {
			sw.detachTarget(t)
			continue
		}
		if !info.ModTime().Equal(t.dirModTime) {
			sw.rescanTarget(t)
		}
	}
}

func (sw *scratchWatcher) syncEventTargets(evKey string, removed bool) {
	for _, t := range sw.targets {
		if t.attached && evKey == t.dirKey && removed {
			sw.detachTarget(t)
			continue
		}
		if !t.attached {
			sw.attachTarget(t, true)
		}
	}
}

func (sw *scratchWatcher) handleEvent(ev fsnotify.Event) {
	evKey := normalizeWatchKey(ev.Name)
	parentKey := normalizeWatchKey(filepath.Dir(ev.Name))
	removed := ev.Op&(fsnotify.Remove|fsnotify.Rename) != 0

	sw.syncEventTargets(evKey, removed)

	if ev.Op == fsnotify.Chmod {
		return
	}
	name := filepath.Base(ev.Name)
	if isIgnoredName(name) || ValidateName(name) != nil {
		return
	}
	for _, t := range sw.targets {
		if t.attached && t.dirKey == parentKey {
			sw.markPending(t, name, true)
			// Re-scan on remove/rename so a sibling rename target is still
			// observed if the OS watcher drops its create event (e.g. kqueue
			// dirChange aborting on a dangling symlink in the same folder).
			if removed {
				sw.rescanTarget(t)
			}
		}
	}
}

func (sw *scratchWatcher) rescanAll() {
	for _, t := range sw.targets {
		sw.rescanTarget(t)
	}
}

func (sw *scratchWatcher) rescanTarget(t *watchTarget) {
	sw.attachTarget(t, true)
	if !t.attached {
		return
	}
	if info, err := os.Stat(t.dir); err == nil {
		t.dirModTime = info.ModTime()
	}
	seen := make(map[string]bool)
	if entries, err := os.ReadDir(t.dir); err == nil {
		for _, de := range entries {
			if !isRegularScratchEntry(de) {
				continue
			}
			seen[de.Name()] = true
			if info, err := de.Info(); err == nil {
				if prev, ok := t.known[de.Name()]; ok && prev.size == info.Size() && prev.modTime.Equal(info.ModTime()) {
					continue
				}
			}
			sw.markPending(t, de.Name(), false)
		}
	}
	for name := range t.known {
		if !seen[name] {
			sw.markPending(t, name, false)
		}
	}
}

func (sw *scratchWatcher) markPending(t *watchTarget, name string, direct bool) {
	key := pendingKey{target: t, name: name}
	if direct {
		sw.pending[key] = true
	} else if _, exists := sw.pending[key]; !exists {
		sw.pending[key] = false
	}
	sw.settle.Reset(watchSettle)
}

func (sw *scratchWatcher) flush(send func(WatchEvent) error) error {
	if len(sw.pending) == 0 {
		return nil
	}
	type item struct {
		key    pendingKey
		direct bool
	}
	items := make([]item, 0, len(sw.pending))
	for k, direct := range sw.pending {
		items = append(items, item{key: k, direct: direct})
	}
	clear(sw.pending)

	slices.SortFunc(items, func(a, b item) int {
		if c := cmp.Compare(a.key.target.scope, b.key.target.scope); c != 0 {
			return c
		}
		return cmp.Compare(a.key.name, b.key.name)
	})

	for _, it := range items {
		if err := sw.flushItem(it.key.target, it.key.name, it.direct, send); err != nil {
			return err
		}
	}
	return nil
}

func (sw *scratchWatcher) flushItem(t *watchTarget, name string, direct bool, send func(WatchEvent) error) error {
	fullPath := filepath.Join(t.dir, name)
	ref := Ref{Scope: t.scope, WorkspaceID: t.workspaceID, Name: name}

	info, err := os.Lstat(fullPath)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		if _, existed := t.known[name]; existed {
			delete(t.known, name)
			return send(WatchEvent{Type: EventDeleted, Entry: deletedEntry(ref, fullPath)})
		}
		return nil
	}

	meta := fileMeta{size: info.Size(), modTime: info.ModTime()}
	prev, existed := t.known[name]
	t.known[name] = meta
	if !existed {
		return send(WatchEvent{Type: EventCreated, Entry: entryFromInfo(ref, fullPath, info)})
	}
	if direct || prev.size != meta.size || !prev.modTime.Equal(meta.modTime) {
		return send(WatchEvent{Type: EventUpdated, Entry: entryFromInfo(ref, fullPath, info)})
	}
	return nil
}

func isExistingDir(dir string) bool {
	info, err := os.Stat(dir)
	return err == nil && info.IsDir()
}

func deepestExistingAncestor(dir string) string {
	cur := filepath.Clean(dir)
	for {
		if isExistingDir(cur) {
			return cur
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return ""
		}
		cur = parent
	}
}

func resolveExistingPrefix(p string) string {
	clean := filepath.Clean(p)
	var tail []string
	cur := clean
	for {
		if real, err := filepath.EvalSymlinks(cur); err == nil {
			for i := len(tail) - 1; i >= 0; i-- {
				real = filepath.Join(real, tail[i])
			}
			return filepath.Clean(real)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return clean
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
}

func normalizeWatchKey(p string) string {
	c := resolveExistingPrefix(p)
	if goruntime.GOOS == "darwin" || goruntime.GOOS == "windows" {
		return strings.ToLower(c)
	}
	return c
}
