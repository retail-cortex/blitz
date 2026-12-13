// Copyright 2026 Retail Cortex
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package engine

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine/tools"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWorkspaceReloadExternalDirsInPlace(t *testing.T) {
	ctx := context.Background()
	extA := t.TempDir()
	extB := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(extA, "alpha.go"), []byte("package alpha\n\nfunc AlphaUniqueSymbol() {}\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(extB, "beta.go"), []byte("package beta\n\nfunc BetaUniqueSymbol() {}\n"), 0o644))

	realA, err := filepath.EvalSymlinks(extA)
	require.NoError(t, err)
	realB, err := filepath.EvalSymlinks(extB)
	require.NoError(t, err)

	w, _ := openTestWith(t, func(c *config.Config) {
		write(t, c.Tools.WorkspaceDir, "main.go", "package main\n\nfunc MainEntry() {}\n")
	})

	waitGraph(t, w, func(r api.GraphResult) bool { return r.Stats != nil && r.Stats.Docs >= 1 })

	// Warm the 5s fileIndex cache before adding extA.
	paths, err := w.FindFiles(ctx, "alpha.go", 20)
	require.NoError(t, err)
	assert.Empty(t, paths)

	changes := w.SettingsChanges(ctx)

	// 1. Add extA as read-only in place.
	cfg1 := *w.settings()
	cfg1.Sandbox.ReadOnlyPaths = []string{extA}
	require.NoError(t, w.ReloadExternalDirs(&cfg1))

	select {
	case <-changes:
	case <-time.After(2 * time.Second):
		t.Fatal("expected SettingsChanges notification after ReloadExternalDirs")
	}

	// File tree, file index (cache invalidated immediately), sandbox, and instructions update.
	assert.Equal(t, []tools.ExternalRoot{{Dir: realA, Writable: false}}, w.ExternalRoots())
	listing, err := w.ListDir(ctx, "", false)
	require.NoError(t, err)
	require.Len(t, listing.ExternalRoots, 1)
	assert.Equal(t, realA, listing.ExternalRoots[0].Dir)
	assert.False(t, listing.ExternalRoots[0].Writable)

	paths, err = w.FindFiles(ctx, "alpha.go", 20)
	require.NoError(t, err)
	assert.Contains(t, paths, filepath.ToSlash(filepath.Join(realA, "alpha.go")))

	assert.ErrorIs(t, w.Tools().Workspace().WriteFileAtomic(ctx, filepath.Join(realA, "w.txt"), []byte("x")), tools.ErrReadOnlyPath)
	assert.Contains(t, w.instructions(), realA)
	assert.Contains(t, w.instructions(), `mode="ro"`)

	// Search index and knowledge graph pick up extA.
	require.Eventually(t, func() bool {
		res, serr := w.Search(ctx, api.SearchQuery{Text: "AlphaUniqueSymbol"})
		return serr == nil && len(res.Hits) > 0
	}, 10*time.Second, 25*time.Millisecond)
	require.Eventually(t, func() bool {
		gr, gerr := w.QueryGraph(ctx, api.GraphQuery{Operation: "query", Query: "AlphaUniqueSymbol"})
		return gerr == nil && len(gr.Nodes) > 0
	}, 10*time.Second, 25*time.Millisecond)

	// 2. Toggle extA to read-write and add extB as read-only.
	cfg2 := *w.settings()
	cfg2.Sandbox.AllowedPaths = []string{extA}
	cfg2.Sandbox.ReadOnlyPaths = []string{extB}
	require.NoError(t, w.ReloadExternalDirs(&cfg2))

	assert.Equal(t, []tools.ExternalRoot{
		{Dir: realA, Writable: true},
		{Dir: realB, Writable: false},
	}, w.ExternalRoots())
	require.NoError(t, w.Tools().Workspace().WriteFileAtomic(ctx, filepath.Join(realA, "w.txt"), []byte("ok")))
	assert.Contains(t, w.instructions(), `mode="rw"`)

	require.Eventually(t, func() bool {
		res, serr := w.Search(ctx, api.SearchQuery{Text: "BetaUniqueSymbol"})
		return serr == nil && len(res.Hits) > 0
	}, 10*time.Second, 25*time.Millisecond)
	require.Eventually(t, func() bool {
		gr, gerr := w.QueryGraph(ctx, api.GraphQuery{Operation: "query", Query: "BetaUniqueSymbol"})
		return gerr == nil && len(gr.Nodes) > 0
	}, 10*time.Second, 25*time.Millisecond)

	// 3. Remove extA; search and graph purge AlphaUniqueSymbol while BetaUniqueSymbol remains.
	cfg3 := *w.settings()
	cfg3.Sandbox.AllowedPaths = nil
	cfg3.Sandbox.ReadOnlyPaths = []string{extB}
	require.NoError(t, w.ReloadExternalDirs(&cfg3))

	assert.Equal(t, []tools.ExternalRoot{{Dir: realB, Writable: false}}, w.ExternalRoots())
	paths, err = w.FindFiles(ctx, "alpha.go", 20)
	require.NoError(t, err)
	assert.Empty(t, paths)
	_, err = w.Tools().Workspace().ReadFile(filepath.Join(realA, "alpha.go"))
	assert.ErrorIs(t, err, tools.ErrOutsideWorkspace)

	require.Eventually(t, func() bool {
		res, serr := w.Search(ctx, api.SearchQuery{Text: "AlphaUniqueSymbol"})
		return serr == nil && len(res.Hits) == 0
	}, 10*time.Second, 25*time.Millisecond)
	require.Eventually(t, func() bool {
		gr, gerr := w.QueryGraph(ctx, api.GraphQuery{Operation: "query", Query: "AlphaUniqueSymbol"})
		return gerr == nil && len(gr.Nodes) == 0
	}, 10*time.Second, 25*time.Millisecond)
}

func TestSettingsWatchReloadRulesPreservesCLIAddDirs(t *testing.T) {
	cliExt := t.TempDir()
	diskExt := t.TempDir()
	realCLI, err := filepath.EvalSymlinks(cliExt)
	require.NoError(t, err)
	realDisk, err := filepath.EvalSymlinks(diskExt)
	require.NoError(t, err)

	w, _ := openTestWith(t, func(c *config.Config) {
		c.Search.Enabled = false
		c.Sandbox.AllowedPaths = []string{cliExt}
	})

	assert.Equal(t, []tools.ExternalRoot{{Dir: realCLI, Writable: true}}, w.ExternalRoots())

	wsToml := filepath.Join(config.WorkspaceSettingsDir(w.cfg.Dir, w.Dir()), ".env.toml")
	require.NoError(t, os.MkdirAll(filepath.Dir(wsToml), 0o700))
	require.NoError(t, os.WriteFile(wsToml, []byte("[sandbox]\nread_only_paths = ["+strconv.Quote(diskExt)+"]\n"), 0o600))

	w.reloadRules()

	assert.Equal(t, []tools.ExternalRoot{
		{Dir: realCLI, Writable: true},
		{Dir: realDisk, Writable: false},
	}, w.ExternalRoots())
}

func TestConcurrentReloadExternalDirsAndQueries(t *testing.T) {
	ctx := context.Background()
	extA := t.TempDir()
	extB := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(extA, "a.go"), []byte("package a\nfunc Alpha() {}\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(extB, "b.go"), []byte("package b\nfunc Beta() {}\n"), 0o644))

	w, _ := openTestWith(t, func(c *config.Config) {
		write(t, c.Tools.WorkspaceDir, "main.go", "package main\nfunc Main() {}\n")
	})

	base := *w.settings()
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				_, _ = w.FindFiles(ctx, "", 20)
				_, _ = w.ListDir(ctx, "", false)
				_, _ = w.Search(ctx, api.SearchQuery{Text: "Main"})
				_, _ = w.QueryGraph(ctx, api.GraphQuery{Operation: "query", Query: "Main"})
				_ = w.ExternalRoots()
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for j := 0; j < 8; j++ {
			next := base
			if j%2 == 0 {
				next.Sandbox.AllowedPaths = []string{extA}
				next.Sandbox.ReadOnlyPaths = nil
			} else {
				next.Sandbox.AllowedPaths = nil
				next.Sandbox.ReadOnlyPaths = []string{extB}
			}
			_ = w.ReloadExternalDirs(&next)
		}
	}()
	wg.Wait()
}
