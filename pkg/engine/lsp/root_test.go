// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package lsp

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// tree makes the files under root (folders end in /).
func tree(t *testing.T, root string, files ...string) {
	t.Helper()
	for _, f := range files {
		p := filepath.Join(root, filepath.FromSlash(f))
		if filepath.ToSlash(f)[len(f)-1] == '/' {
			require.NoError(t, os.MkdirAll(p, 0o755))
			continue
		}
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, nil, 0o644))
	}
}

// A file's server runs in the nearest project root above it inside the
// workspace, by its language's markers, else in the workspace's root
// (FS-61a).
func TestProjectRoot(t *testing.T) {
	outer := t.TempDir()
	tree(t, outer, "tsconfig.json", "go.mod") // above the workspace: never a root
	root := filepath.Join(outer, "ws")
	tree(t, root,
		"frontend/package.json", "frontend/tsconfig.json", "frontend/src/main.tsx",
		"docs/package.json", "docs/site/app.ts",
		"packages/ui/package.json", "packages/ui/src/button.tsx",
		"scripts/build.ts",
		"backend/pyproject.toml", "backend/app/main.py",
		"tools/.venv/", "tools/run.py",
		"go.work", "svc/go.mod", "svc/cmd/main.go", "lib/go.mod", "lib/x.go",
		"crates/core/Cargo.toml", "crates/core/src/lib.rs",
	)
	m := NewManager(root, nil, nil)
	t.Cleanup(m.Close)
	for _, tc := range []struct {
		name, language, path, want string
	}{
		{"a TypeScript project in a folder", "typescript", "frontend/src/main.tsx", "frontend"},
		{"another beside it", "typescript", "docs/site/app.ts", "docs"},
		{"a workspace package", "typescript", "packages/ui/src/button.tsx", "packages/ui"},
		{"no marker below the workspace: its root", "typescript", "scripts/build.ts", "."},
		{"Python by pyproject.toml", "python", "backend/app/main.py", "backend"},
		{"Python by its .venv", "python", "tools/run.py", "tools"},
		{"go.work wins over a nearer go.mod", "go", "svc/cmd/main.go", "."},
		{"Rust by Cargo.toml", "rust", "crates/core/src/lib.rs", "crates/core"},
		{"a language with no markers", "elixir", "frontend/src/main.ex", "."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, filepath.Join(root, filepath.FromSlash(tc.want)), m.projectRoot(tc.language, filepath.Join(root, filepath.FromSlash(tc.path))))
		})
	}

	// Folders by language, several projects in each: every project its
	// own root.
	langs := filepath.Join(outer, "langs")
	tree(t, langs,
		"go/api/go.mod", "go/api/cmd/api/main.go", "go/worker/go.mod", "go/worker/jobs/run.go",
		"python/etl/pyproject.toml", "python/etl/etl/load.py", "python/ml/requirements.txt", "python/ml/train.py",
		"python/notebooks/Pipfile", "python/notebooks/plot.py", "python/scripts/venv/", "python/scripts/tool/clean.py",
		"typescript/web/package.json", "typescript/web/src/app.tsx", "typescript/cli/tsconfig.json", "typescript/cli/index.ts",
	)
	lm := NewManager(langs, nil, nil)
	t.Cleanup(lm.Close)
	for _, tc := range []struct{ language, path, want string }{
		{"go", "go/api/cmd/api/main.go", "go/api"},
		{"go", "go/worker/jobs/run.go", "go/worker"},
		{"python", "python/etl/etl/load.py", "python/etl"},
		{"python", "python/ml/train.py", "python/ml"},
		{"python", "python/notebooks/plot.py", "python/notebooks"},
		{"python", "python/scripts/tool/clean.py", "python/scripts"},
		{"typescript", "typescript/web/src/app.tsx", "typescript/web"},
		{"typescript", "typescript/cli/index.ts", "typescript/cli"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			assert.Equal(t, filepath.Join(langs, filepath.FromSlash(tc.want)), lm.projectRoot(tc.language, filepath.Join(langs, filepath.FromSlash(tc.path))))
		})
	}

	// Without go.work, each module is its own root.
	require.NoError(t, os.Remove(filepath.Join(root, "go.work")))
	assert.Equal(t, filepath.Join(root, "svc"), m.projectRoot("go", filepath.Join(root, "svc", "cmd", "main.go")))
	// Outside the workspace (a code block's scratch folder): the workspace.
	assert.Equal(t, root, m.projectRoot("typescript", filepath.Join(outer, "elsewhere", "a.ts")))
	assert.Equal(t, root, m.projectRoot("typescript", filepath.Join(root, "a.ts")), "the workspace's own files")
}

// recording launches fake servers and keeps each one's folder and
// initialize params.
type recording struct {
	mu    sync.Mutex
	dirs  []string
	inits []map[string]any
}

func (r *recording) launcher() Launcher {
	f := &fakeServer{answer: func(_ *fakeServer, method string, params json.RawMessage) (any, string) {
		if method == "initialize" {
			var p map[string]any
			json.Unmarshal(params, &p)
			r.mu.Lock()
			r.inits = append(r.inits, p)
			r.mu.Unlock()
		}
		return map[string]any{}, ""
	}}
	launch := f.launcher()
	return func(ctx context.Context, dir string, argv, env []string) (Process, error) {
		r.mu.Lock()
		r.dirs = append(r.dirs, dir)
		r.mu.Unlock()
		return launch(ctx, dir, argv, env)
	}
}

// Each project root gets its own server, started there and initialized
// with it as the root and workspace folder; files in one root share one;
// TypeScript is told where the project's own is.
func TestServersPerProjectRoot(t *testing.T) {
	root := t.TempDir()
	tree(t, root, "frontend/package.json", "frontend/node_modules/typescript/lib/tsserver.js", "frontend/a.ts", "frontend/src/b.ts",
		"docs/package.json", "docs/c.ts")
	rec := &recording{}
	m := NewManager(root, []Server{{Language: "typescript", Command: []string{"typescript-language-server", "--stdio"}, Extensions: []string{".ts"}}}, rec.launcher())
	t.Cleanup(m.Close)
	ctx := context.Background()
	front, err := m.For(ctx, filepath.Join(root, "frontend", "a.ts"))
	require.NoError(t, err)
	again, err := m.For(ctx, filepath.Join(root, "frontend", "src", "b.ts"))
	require.NoError(t, err)
	assert.Same(t, front, again, "one server for the project")
	docs, err := m.For(ctx, filepath.Join(root, "docs", "c.ts"))
	require.NoError(t, err)
	assert.NotSame(t, front, docs, "its own for another project")
	assert.True(t, m.Running(filepath.Join(root, "docs", "c.ts")))
	assert.False(t, m.Running(filepath.Join(root, "other.ts")), "none yet in the workspace's root")

	rec.mu.Lock()
	defer rec.mu.Unlock()
	require.Len(t, rec.inits, 2)
	assert.Equal(t, []string{filepath.Join(root, "frontend"), filepath.Join(root, "docs")}, rec.dirs, "started in their roots")
	for i, dir := range rec.dirs {
		assert.Equal(t, fileURI(dir), rec.inits[i]["rootUri"])
		assert.Equal(t, []any{map[string]any{"uri": fileURI(dir), "name": filepath.Base(dir)}}, rec.inits[i]["workspaceFolders"])
	}
	assert.Equal(t, map[string]any{"tsserver": map[string]any{"path": filepath.Join(root, "frontend", "node_modules", "typescript", "lib")}}, rec.inits[0]["initializationOptions"])

	// Restart stops both, and Status reports the language once.
	require.NoError(t, m.Restart("typescript"))
	m.mu.Lock()
	assert.Empty(t, m.running)
	m.mu.Unlock()
	assert.Len(t, m.Status(), 1)
}

// A server that can't start in one project root fails there alone, and
// says where.
func TestStartFailsPerRoot(t *testing.T) {
	root := t.TempDir()
	tree(t, root, "bad/package.json", "bad/a.ts", "good/package.json", "good/b.ts")
	rec := &recording{}
	ok := rec.launcher()
	m := NewManager(root, []Server{{Language: "typescript", Command: []string{"tls"}, Extensions: []string{".ts"}}},
		func(ctx context.Context, dir string, argv, env []string) (Process, error) {
			if filepath.Base(dir) == "bad" {
				return nil, errors.New("Could not find a valid TypeScript installation")
			}
			return ok(ctx, dir, argv, env)
		})
	t.Cleanup(m.Close)
	_, err := m.For(context.Background(), filepath.Join(root, "bad", "a.ts"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "starting the typescript language server (tls) in bad: Could not find")
	_, err = m.For(context.Background(), filepath.Join(root, "good", "b.ts"))
	require.NoError(t, err, "another project isn't held back")
	state, _ := m.stateOf("typescript")
	assert.Equal(t, StateReady, state, "one runs")
}

// The python server is given a virtual environment's interpreter: the
// project's, else one shared in a folder above it in the workspace; and
// asked for its settings, says so (FS-61b).
func TestPythonPath(t *testing.T) {
	outer := t.TempDir()
	tree(t, outer, ".venv/bin/python") // above the workspace: never used
	root := filepath.Join(outer, "ws")
	tree(t, root,
		"python/etl/pyproject.toml", "python/etl/.venv/bin/python",
		"python/ml/requirements.txt", "python/ml/venv/Scripts/python.exe",
		"python/shared/a/pyproject.toml", "python/shared/.venv/bin/python",
		"python/bare/setup.py", "python/bare/.venv/", // a venv without its interpreter
	)
	m := NewManager(root, nil, nil)
	t.Cleanup(m.Close)
	for _, tc := range []struct{ name, root, want string }{
		{"the project's .venv", "python/etl", "python/etl/.venv/bin/python"},
		{"a venv on Windows", "python/ml", "python/ml/venv/Scripts/python.exe"},
		{"one shared above it", "python/shared/a", "python/shared/.venv/bin/python"},
		{"none", "python/bare", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want := tc.want
			if want != "" {
				want = filepath.Join(root, filepath.FromSlash(want))
			}
			assert.Equal(t, want, m.pythonPath(filepath.Join(root, filepath.FromSlash(tc.root))))
		})
	}

	rec := &recording{}
	pm := NewManager(root, []Server{{Language: "python", Command: []string{"pyright-langserver", "--stdio"}, Extensions: []string{".py"}}}, rec.launcher())
	t.Cleanup(pm.Close)
	// Untrusted: pyright starts, but never runs the workspace's Python
	// (VE-43a; security review tools#2).
	s, err := pm.For(context.Background(), filepath.Join(root, "python", "etl", "load.py"))
	require.NoError(t, err)
	assert.Nil(t, s.c.settings, "no interpreter of the workspace's before it's trusted")
	require.NoError(t, pm.Restart("python"))
	pm.TrustRepoCode(func() bool { return true })
	require.NoError(t, pm.Restart("python"))
	s, err = pm.For(context.Background(), filepath.Join(root, "python", "etl", "load.py"))
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"python": map[string]any{"pythonPath": filepath.Join(root, "python", "etl", ".venv", "bin", "python")}}, s.c.settings)
	s, err = pm.For(context.Background(), filepath.Join(root, "python", "bare", "x.py"))
	require.NoError(t, err)
	assert.Nil(t, s.c.settings, "pyright's own choice")
}

// TypeScript for the typescript server: the project's, a folder's above
// it in the workspace, else a global install's (beside tsc, or beside the
// server), else none.
func TestTsserverLib(t *testing.T) {
	lib := func(dir string) string { return filepath.Join(dir, "node_modules", "typescript", "lib") }
	global := t.TempDir()
	tree(t, global, "lib/node_modules/typescript/lib/tsserver.js", "lib/node_modules/typescript/bin/tsc",
		"lib/node_modules/typescript-language-server/lib/cli.mjs", "bin/")
	require.NoError(t, os.Symlink(filepath.Join(global, "lib", "node_modules", "typescript", "bin", "tsc"), filepath.Join(global, "bin", "tsc")))
	require.NoError(t, os.Symlink(filepath.Join(global, "lib", "node_modules", "typescript-language-server", "lib", "cli.mjs"), filepath.Join(global, "bin", "typescript-language-server")))
	globalLib := filepath.Join(global, "lib", "node_modules", "typescript", "lib")
	look := tsLookPath
	t.Cleanup(func() { tsLookPath = look })
	for _, tc := range []struct {
		name   string
		files  []string
		onPath map[string]string // what tsLookPath finds
		root   string
		want   string
	}{
		{"the project's own", []string{"web/node_modules/typescript/lib/tsserver.js", "node_modules/typescript/lib/tsserver.js"}, nil, "web", "web"},
		{"hoisted to the workspace", []string{"node_modules/typescript/lib/tsserver.js"}, nil, "packages/ui", "."},
		{"beside tsc on PATH", nil, map[string]string{"tsc": filepath.Join(global, "bin", "tsc")}, "web", "global"},
		{"beside the server", nil, map[string]string{"typescript-language-server": filepath.Join(global, "bin", "typescript-language-server")}, "web", "global"},
		{"none", nil, nil, "web", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("USERPROFILE", home)
			ws := t.TempDir()
			tree(t, ws, tc.files...)
			tsLookPath = func(name string) (string, error) {
				if p, ok := tc.onPath[name]; ok {
					return p, nil
				}
				return "", errors.New("not found")
			}
			m := NewManager(ws, nil, nil)
			t.Cleanup(m.Close)
			got := m.tsserverLib(filepath.Join(ws, filepath.FromSlash(tc.root)), "typescript-language-server")
			switch tc.want {
			case "":
				assert.Empty(t, got)
			case "global":
				want, _ := filepath.EvalSymlinks(globalLib)
				got, _ = filepath.EvalSymlinks(got)
				assert.Equal(t, want, got)
			default:
				assert.Equal(t, lib(filepath.Join(ws, filepath.FromSlash(tc.want))), got)
			}
		})
	}

	t.Run("standalone sandbox tsc beats bundled typescript-language-server", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("USERPROFILE", home)
		ws := t.TempDir()

		// Install both a standalone sandbox typescript (tsc) and a sandbox typescript-language-server.
		tree(t, home,
			".blitz/tools/typescript/5.8.3/node_modules/typescript/lib/tsserver.js",
			".blitz/tools/typescript/5.8.3/node_modules/.bin/tsc",
			".blitz/tools/typescript/5.8.3/bin/",
			".blitz/tools/typescript-language-server/4.3.3/node_modules/typescript/lib/tsserver.js",
			".blitz/tools/typescript-language-server/4.3.3/node_modules/.bin/typescript-language-server",
			".blitz/tools/typescript-language-server/4.3.3/bin/",
			".blitz/bin/",
		)
		require.NoError(t, os.Symlink(
			filepath.Join(home, ".blitz", "tools", "typescript", "5.8.3", "node_modules", ".bin", "tsc"),
			filepath.Join(home, ".blitz", "bin", "tsc"),
		))
		require.NoError(t, os.Symlink(
			filepath.Join(home, ".blitz", "tools", "typescript-language-server", "4.3.3", "node_modules", ".bin", "typescript-language-server"),
			filepath.Join(home, ".blitz", "bin", "typescript-language-server"),
		))

		tsLookPath = func(string) (string, error) { return "", errors.New("not found") }
		m := NewManager(ws, nil, nil)
		t.Cleanup(m.Close)

		got := m.tsserverLib(ws, "typescript-language-server")
		want, _ := filepath.EvalSymlinks(filepath.Join(home, ".blitz", "tools", "typescript", "5.8.3", "node_modules", "typescript", "lib"))
		got, _ = filepath.EvalSymlinks(got)
		assert.Equal(t, want, got)
	})
}

// TestTsserverLibSandboxTSC verifies tsserverLib discovers standalone sandbox
// ~/.blitz/bin/tsc (including tsc.cmd on Windows) before falling back to
// typescript-language-server's bundled copy (Implements: ENV-02, ENV-04).
func TestTsserverLibSandboxTSC(t *testing.T) {
	prev := tsLookPath
	t.Cleanup(func() { tsLookPath = prev })

	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	ws := t.TempDir()
	bundled := t.TempDir()

	// Standalone sandbox tsc.cmd beside ~/.blitz/node_modules/typescript/lib.
	tree(t, home,
		".blitz/bin/tsc.cmd",
		".blitz/node_modules/typescript/lib/tsserver.js",
	)
	// Bundled typescript-language-server on PATH with its own typescript copy.
	tree(t, bundled,
		"bin/typescript-language-server",
		"node_modules/typescript/lib/tsserver.js",
	)

	tsLookPath = func(name string) (string, error) {
		if name == "typescript-language-server" {
			return filepath.Join(bundled, "bin", "typescript-language-server"), nil
		}
		return "", errors.New("not found")
	}

	m := NewManager(ws, nil, nil)
	t.Cleanup(m.Close)

	got := m.tsserverLib(ws, "typescript-language-server")
	want, _ := filepath.EvalSymlinks(filepath.Join(home, ".blitz", "node_modules", "typescript", "lib"))
	got, _ = filepath.EvalSymlinks(got)
	assert.Equal(t, want, got)
}

// R project root detection covers *.Rproj globs, DESCRIPTION, renv.lock,
// packrat.lock, _quarto.yml/_quarto.yaml, .Rprofile, and workspace fallback.
func TestRProjectRoot(t *testing.T) {
	outer := t.TempDir()
	tree(t, outer, "outer.Rproj", "DESCRIPTION") // above the workspace: never a root
	root := filepath.Join(outer, "ws")
	tree(t, root,
		"proj/analysis.Rproj", "proj/R/model.R",
		"pkg/DESCRIPTION", "pkg/R/helpers.R",
		"renvapp/renv.lock", "renvapp/src/run.R",
		"packratapp/packrat.lock", "packratapp/scripts/fit.R",
		"quarto-yml/_quarto.yml", "quarto-yml/chapters/intro.qmd",
		"quarto-yaml/_quarto.yaml", "quarto-yaml/report.qmd",
		"profiled/.Rprofile", "profiled/sub/script.R",
		"loose/plot.R",
	)
	m := NewManager(root, nil, nil)
	t.Cleanup(m.Close)
	for _, tc := range []struct {
		name, path, want string
	}{
		{"Rproj glob", "proj/R/model.R", "proj"},
		{"DESCRIPTION", "pkg/R/helpers.R", "pkg"},
		{"renv.lock", "renvapp/src/run.R", "renvapp"},
		{"packrat.lock", "packratapp/scripts/fit.R", "packratapp"},
		{"_quarto.yml", "quarto-yml/chapters/intro.qmd", "quarto-yml"},
		{"_quarto.yaml", "quarto-yaml/report.qmd", "quarto-yaml"},
		{".Rprofile", "profiled/sub/script.R", "profiled"},
		{"fallback to workspace root", "loose/plot.R", "."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t,
				filepath.Join(root, filepath.FromSlash(tc.want)),
				m.projectRoot("r", filepath.Join(root, filepath.FromSlash(tc.path))),
			)
		})
	}
}

// rLibPaths finds renv (0.x and 1.x, including symlinked cache packages) and
// packrat libraries from root up to the workspace root, skipping empty renv dirs.
func TestRLibPaths(t *testing.T) {
	outer := t.TempDir()
	tree(t, outer, "renv/library/R-4.3/x86_64-pc-linux-gnu/outerpkg/") // above workspace: ignored
	cachePkg := filepath.Join(outer, "renv-cache", "dplyr")
	require.NoError(t, os.MkdirAll(cachePkg, 0o755))

	root := filepath.Join(outer, "ws")
	tree(t, root,
		"v0/renv/library/R-4.3/aarch64-apple-darwin20/ggplot2/DESCRIPTION",
		"v1/renv/library/macos/R-4.4/aarch64-apple-darwin20/rlang/DESCRIPTION",
		"empty/renv/library/R-4.3/x86_64-pc-linux-gnu/",
		"empty/renv/library/R-4.3/x86_64-pc-linux-gnu/.gitignore",
		"packrat/packrat/lib/x86_64-pc-linux-gnu/4.3.2/MASS/DESCRIPTION",
		"shared/renv/library/linux-ubuntu-jammy/R-4.3/x86_64-pc-linux-gnu/cli/DESCRIPTION",
		"shared/sub/DESCRIPTION",
		"symlinked/renv/library/macos/R-4.4/aarch64-apple-darwin20/",
		"bare/DESCRIPTION",
	)
	require.NoError(t, os.Symlink(cachePkg, filepath.Join(root, "symlinked", "renv", "library", "macos", "R-4.4", "aarch64-apple-darwin20", "dplyr")))

	m := NewManager(root, nil, nil)
	t.Cleanup(m.Close)
	for _, tc := range []struct {
		name, root string
		want       []string
	}{
		{"renv 0.x", "v0", []string{"v0/renv/library/R-4.3/aarch64-apple-darwin20"}},
		{"renv 1.x", "v1", []string{"v1/renv/library/macos/R-4.4/aarch64-apple-darwin20"}},
		{"empty renv platform dir skipped", "empty", nil},
		{"packrat", "packrat", []string{"packrat/packrat/lib/x86_64-pc-linux-gnu/4.3.2"}},
		{"shared above subproject", "shared/sub", []string{"shared/renv/library/linux-ubuntu-jammy/R-4.3/x86_64-pc-linux-gnu"}},
		{"renv symlinked cache package", "symlinked", []string{"symlinked/renv/library/macos/R-4.4/aarch64-apple-darwin20"}},
		{"none", "bare", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var want []string
			for _, w := range tc.want {
				want = append(want, filepath.Join(root, filepath.FromSlash(w)))
			}
			assert.Equal(t, want, m.rLibPaths(filepath.Join(root, filepath.FromSlash(tc.root))))
		})
	}
}

func TestRCommand(t *testing.T) {
	for _, tc := range []struct {
		name    string
		cmd     []string
		trusted bool
		want    []string
	}{
		{
			name: "untrusted R injects --no-init-file",
			cmd:  []string{"R", "--slave", "--no-save", "-e", "languageserver::run()"},
			want: []string{"R", "--no-init-file", "--slave", "--no-save", "-e", "languageserver::run()"},
		},
		{
			name:    "trusted R keeps command unchanged",
			cmd:     []string{"R", "--slave", "-e", "languageserver::run()"},
			trusted: true,
			want:    []string{"R", "--slave", "-e", "languageserver::run()"},
		},
		{
			name: "untrusted full path Rscript injects --no-init-file",
			cmd:  []string{"/usr/local/bin/Rscript", "-e", "languageserver::run()"},
			want: []string{"/usr/local/bin/Rscript", "--no-init-file", "-e", "languageserver::run()"},
		},
		{
			name: "already has --no-init-file",
			cmd:  []string{"R", "--no-init-file", "--slave"},
			want: []string{"R", "--no-init-file", "--slave"},
		},
		{
			name: "already has --vanilla",
			cmd:  []string{"R", "--vanilla", "-e", "languageserver::run()"},
			want: []string{"R", "--vanilla", "-e", "languageserver::run()"},
		},
		{
			name: "non-R command unchanged",
			cmd:  []string{"custom-r-lsp", "--stdio"},
			want: []string{"custom-r-lsp", "--stdio"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			orig := append([]string(nil), tc.cmd...)
			assert.Equal(t, tc.want, rCommand(tc.cmd, tc.trusted))
			assert.Equal(t, orig, tc.cmd, "caller slice not mutated")
		})
	}
}

// Untrusted R servers receive --no-init-file, trusted ones do not, RepoCode
// surfaces .Rprofile and renv/activate.R (VE-43a), and R_LIBS_USER carries
// project libraries ahead of any existing R_LIBS_USER.
func TestRStartupTrustAndEnv(t *testing.T) {
	root := t.TempDir()
	tree(t, root,
		".Rprofile",
		"renv/activate.R",
		"renv/library/macos/R-4.4/aarch64-apple-darwin20/dplyr/DESCRIPTION",
		"main.R",
	)
	var mu sync.Mutex
	var argvs [][]string
	var envs [][]string
	rec := &recording{}
	baseLaunch := rec.launcher()
	launch := func(ctx context.Context, dir string, argv, env []string) (Process, error) {
		mu.Lock()
		argvs = append(argvs, append([]string(nil), argv...))
		envs = append(envs, append([]string(nil), env...))
		mu.Unlock()
		return baseLaunch(ctx, dir, argv, env)
	}
	rSrv := Server{
		Language:   "r",
		Command:    []string{"R", "--slave", "--no-save", "--no-restore", "-e", "languageserver::run()"},
		Extensions: []string{".r", ".rmd", ".qmd", ".rprofile"},
	}
	m := NewManager(root, []Server{rSrv}, launch)
	t.Cleanup(m.Close)

	assert.Equal(t, []string{".Rprofile", "renv/activate.R"}, m.RepoCode())

	t.Setenv("R_LIBS_USER", "/global/r/lib")
	_, err := m.For(context.Background(), filepath.Join(root, "main.R"))
	require.NoError(t, err)

	m.TrustRepoCode(func() bool { return true })
	require.NoError(t, m.Restart("r"))
	t.Setenv("R_LIBS_USER", "")
	_, err = m.For(context.Background(), filepath.Join(root, "main.R"))
	require.NoError(t, err)

	mu.Lock()
	defer mu.Unlock()
	require.Len(t, argvs, 2)
	assert.Equal(t, []string{"R", "--no-init-file", "--slave", "--no-save", "--no-restore", "-e", "languageserver::run()"}, argvs[0], "untrusted injects --no-init-file")
	assert.Equal(t, rSrv.Command, argvs[1], "trusted leaves command unchanged")
	wantLib := filepath.Join(root, "renv", "library", "macos", "R-4.4", "aarch64-apple-darwin20")
	assert.Equal(t, []string{"R_LIBS_USER=" + wantLib + string(filepath.ListSeparator) + "/global/r/lib"}, envs[0])
	assert.Equal(t, []string{"R_LIBS_USER=" + wantLib}, envs[1])
}

// Starlark project root detection covers MODULE.bazel, WORKSPACE.bazel,
// WORKSPACE, REPO.bazel, nested Bazel workspaces, and workspace fallback.
func TestStarlarkProjectRoot(t *testing.T) {
	outer := t.TempDir()
	tree(t, outer, "MODULE.bazel", "WORKSPACE") // above the workspace: never a root
	root := filepath.Join(outer, "ws")
	tree(t, root,
		"bzlmod/MODULE.bazel", "bzlmod/pkg/BUILD.bazel",
		"wsbazel/WORKSPACE.bazel", "wsbazel/defs/rules.bzl",
		"legacy/WORKSPACE", "legacy/app/BUILD",
		"repo/REPO.bazel", "repo/sub/defs.bzl",
		"nested/MODULE.bazel", "nested/examples/WORKSPACE", "nested/examples/sub/BUILD.bazel",
		"loose/script.star",
	)
	m := NewManager(root, nil, nil)
	t.Cleanup(m.Close)
	for _, tc := range []struct {
		name, path, want string
	}{
		{"MODULE.bazel", "bzlmod/pkg/BUILD.bazel", "bzlmod"},
		{"WORKSPACE.bazel", "wsbazel/defs/rules.bzl", "wsbazel"},
		{"WORKSPACE", "legacy/app/BUILD", "legacy"},
		{"REPO.bazel", "repo/sub/defs.bzl", "repo"},
		{"nested workspace wins over parent module", "nested/examples/sub/BUILD.bazel", "nested/examples"},
		{"fallback to workspace root", "loose/script.star", "."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t,
				filepath.Join(root, filepath.FromSlash(tc.want)),
				m.projectRoot("starlark", filepath.Join(root, filepath.FromSlash(tc.path))),
			)
		})
	}
}
