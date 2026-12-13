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

package tools

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWorkspaceUpdateExternalRootsLifecycleAndRollback(t *testing.T) {
	ctx := context.Background()
	primary := t.TempDir()
	extA := t.TempDir()
	extB := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(primary, "main.txt"), []byte("main"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(extA, "a.txt"), []byte("a"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(extB, "b.txt"), []byte("b"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(extB, ".env"), []byte("SECRET=1"), 0o644))

	realA, err := filepath.EvalSymlinks(extA)
	require.NoError(t, err)
	realB, err := filepath.EvalSymlinks(extB)
	require.NoError(t, err)

	ws, err := OpenWorkspace(WorkspaceOptions{
		Dir:          primary,
		BlockedPaths: []string{".env"},
	})
	require.NoError(t, err)
	t.Cleanup(func() { ws.Close() })

	// Initially only primary is mounted.
	assert.Empty(t, ws.ExternalRoots())
	_, err = ws.ReadFile(filepath.Join(extA, "a.txt"))
	assert.ErrorIs(t, err, ErrOutsideWorkspace)

	// Add extA (ro) and extB (rw), plus overlap dedup (RO wins over RW).
	require.NoError(t, ws.UpdateExternalRoots([]string{extA, extB, extB}, []string{extA}, []string{".env"}, nil))
	assert.Equal(t, []ExternalRoot{
		{Dir: realB, Writable: true},
		{Dir: realA, Writable: false},
	}, ws.ExternalRoots())

	data, err := ws.ReadFile(filepath.Join(extA, "a.txt"))
	require.NoError(t, err)
	assert.Equal(t, "a", string(data))
	assert.ErrorIs(t, ws.WriteFileAtomic(ctx, filepath.Join(extA, "new.txt"), []byte("nope")), ErrReadOnlyPath)
	require.NoError(t, ws.WriteFileAtomic(ctx, filepath.Join(extB, "new.txt"), []byte("ok")))
	_, err = ws.ReadFile(filepath.Join(extB, ".env"))
	assert.ErrorIs(t, err, ErrBlockedPath)

	// Failed update leaves existing roots intact and primary untouched.
	err = ws.UpdateExternalRoots([]string{filepath.Join(primary, "does-not-exist")}, nil, []string{".env"}, nil)
	require.Error(t, err)
	assert.Equal(t, []ExternalRoot{
		{Dir: realB, Writable: true},
		{Dir: realA, Writable: false},
	}, ws.ExternalRoots())
	assert.Equal(t, "blocked", ws.AgentRule(filepath.Join(extB, ".env")))

	// Switch extA to rw and remove extB.
	require.NoError(t, ws.UpdateExternalRoots([]string{extA}, nil, []string{".env"}, nil))
	assert.Equal(t, []ExternalRoot{{Dir: realA, Writable: true}}, ws.ExternalRoots())
	require.NoError(t, ws.WriteFileAtomic(ctx, filepath.Join(extA, "new.txt"), []byte("now-rw")))
	_, err = ws.ReadFile(filepath.Join(extB, "b.txt"))
	assert.ErrorIs(t, err, ErrOutsideWorkspace)

	// Remove all external roots; primary remains readable and writable.
	require.NoError(t, ws.UpdateExternalRoots(nil, nil, []string{".env"}, nil))
	assert.Empty(t, ws.ExternalRoots())
	mainData, err := ws.ReadFile("main.txt")
	require.NoError(t, err)
	assert.Equal(t, "main", string(mainData))
}

func TestWorkspaceUpdateExternalRootsConcurrentRace(t *testing.T) {
	primary := t.TempDir()
	extA := t.TempDir()
	extB := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(primary, "p.txt"), []byte("p"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(extA, "a.txt"), []byte("a"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(extB, "b.txt"), []byte("b"), 0o644))

	ws, err := OpenWorkspace(WorkspaceOptions{Dir: primary, AllowedPaths: []string{extA}})
	require.NoError(t, err)
	t.Cleanup(func() { ws.Close() })

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 40; j++ {
				_, _ = ws.ReadFile("p.txt")
				_, _ = ws.ReadFile(filepath.Join(extA, "a.txt"))
				_, _ = ws.UserReadDir("")
				_ = ws.AgentRule(filepath.Join(extB, "b.txt"))
				_ = ws.ExternalRoots()
				_ = ws.RootDirs()
				_ = ws.Describe()
				_ = ws.Walk("", func(WalkEntry) error { return nil })
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for j := 0; j < 20; j++ {
			if j%2 == 0 {
				_ = ws.UpdateExternalRoots([]string{extB}, []string{extA}, []string{".env"}, nil)
			} else {
				_ = ws.UpdateExternalRoots([]string{extA}, nil, []string{".env"}, nil)
			}
		}
	}()
	wg.Wait()
}

func TestRegistryReloadExternalRootsUpdatesSandboxAndRunners(t *testing.T) {
	primary := t.TempDir()
	extA := t.TempDir()
	extB := t.TempDir()
	realA, err := filepath.EvalSymlinks(extA)
	require.NoError(t, err)
	realB, err := filepath.EvalSymlinks(extB)
	require.NoError(t, err)

	cfg := config.DefaultConfig()
	cfg.Tools.WorkspaceDir = primary
	cfg.Sandbox.Shell = string(SandboxOff)
	cfg.Sandbox.ReadOnlyPaths = []string{extA}
	cfg.Checkpoints.Enabled = false
	cfg.Images.Enabled = false

	reg, err := NewRegistry(cfg, nil, nil)
	require.NoError(t, err)
	t.Cleanup(func() { reg.Close() })

	assert.Contains(t, reg.Workspace().ReadOnlyDirs(), realA)
	assert.NotContains(t, reg.Workspace().WritableDirs(), realB)

	next := *cfg
	next.Sandbox.ReadOnlyPaths = nil
	next.Sandbox.AllowedPaths = []string{extB}
	next.Sandbox.BlockedPaths = append(cfg.Sandbox.BlockedPaths, "*.secret")
	require.NoError(t, reg.ReloadExternalRoots(&next))

	assert.Equal(t, []ExternalRoot{{Dir: realB, Writable: true}}, reg.Workspace().ExternalRoots())
	assert.Contains(t, reg.Workspace().WritableDirs(), realB)
	assert.NotContains(t, reg.Workspace().RootDirs(), realA)
	_, blocked := reg.Workspace().Blocked().Match(filepath.Join(realB, "foo.secret"))
	assert.True(t, blocked)

	// Verify ShellSandbox spec reflects new dirs and concurrent reads stay race-free.
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				_ = reg.SandboxSummary()
				_ = reg.SandboxWarnings()
				_ = reg.ShellSandbox().Status()
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for j := 0; j < 10; j++ {
			toggle := next
			if j%2 == 0 {
				toggle.Sandbox.AllowedPaths = []string{extA}
			} else {
				toggle.Sandbox.AllowedPaths = []string{extB}
			}
			_ = reg.ReloadExternalRoots(&toggle)
		}
	}()
	wg.Wait()
}
