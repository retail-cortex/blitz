// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package tools

import (
	"bufio"
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine/lsp"
	"github.com/retail-cortex/blitz/pkg/engine/lsp/lsptest"
	"github.com/retail-cortex/blitz/pkg/toolchain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLSPTool(t *testing.T) {
	ws, dir := newTestWorkspace(t)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\nfunc Foo() {}\n\nvar _ = Foo\n"), 0o644))
	m := lsp.NewManager(ws.Dir(), []lsp.Server{{Language: "go", Command: []string{"fake"}, Extensions: []string{".go"}}}, lsptest.Launcher())
	t.Cleanup(m.Close)
	ctx := context.Background()

	for _, tt := range []struct {
		name  string
		in    LSPInput
		check func(t *testing.T, out LSPOutput)
	}{
		{"definition", LSPInput{Operation: "definition", Path: "main.go", Line: 4, Column: 9}, func(t *testing.T, out LSPOutput) {
			require.Len(t, out.Locations, 1)
			assert.Equal(t, 2, out.Locations[0].Line)
		}},
		{"references", LSPInput{Operation: "references", Path: "main.go", Line: 2, Column: 6}, func(t *testing.T, out LSPOutput) {
			assert.Len(t, out.Locations, 2)
		}},
		{"hover", LSPInput{Operation: "hover", Path: "main.go", Line: 2, Column: 6}, func(t *testing.T, out LSPOutput) {
			assert.Contains(t, out.Hover, "func Foo()")
		}},
		{"symbols", LSPInput{Operation: "symbols", Path: "main.go", Query: "Foo"}, func(t *testing.T, out LSPOutput) {
			assert.Len(t, out.Symbols, 1)
		}},
		{"outline", LSPInput{Operation: "outline", Path: "main.go"}, func(t *testing.T, out LSPOutput) {
			outline, ok := out.Outline.([]lsp.DocumentSymbol)
			require.True(t, ok)
			require.Len(t, outline, 1)
			assert.Equal(t, "Foo", outline[0].Name)
			assert.Equal(t, 2, outline[0].StartLine)
		}},
		{"symbols without a query", LSPInput{Operation: "symbols", Path: "main.go"}, func(t *testing.T, out LSPOutput) {
			assert.Contains(t, out.Error, "needs a query")
		}},
		{"diagnostics", LSPInput{Operation: "diagnostics", Path: "main.go"}, func(t *testing.T, out LSPOutput) {
			require.Len(t, out.Diagnostics, 1)
			assert.Equal(t, "fake problem", out.Diagnostics[0].Message)
		}},
		{"an unknown operation", LSPInput{Operation: "rename", Path: "main.go"}, func(t *testing.T, out LSPOutput) {
			assert.Contains(t, out.Error, `operation "rename"`)
		}},
		{"a file outside", LSPInput{Operation: "hover", Path: "/etc/hosts", Line: 1, Column: 1}, func(t *testing.T, out LSPOutput) {
			assert.NotEmpty(t, out.Error)
		}},
		{"a language with no server", LSPInput{Operation: "hover", Path: "notes.txt", Line: 1, Column: 1}, func(t *testing.T, out LSPOutput) {
			assert.NotEmpty(t, out.Error)
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if tt.in.Path == "notes.txt" {
				require.NoError(t, os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("hi"), 0o644))
			}
			tt.check(t, runLSP(ctx, ws, m, tt.in))
		})
	}

	// After an edit, the file's new diagnostics (the server runs now).
	r := &Registry{workspace: ws, lsp: m}
	d := r.EditDiagnostics(ctx, "replace_in_file", map[string]any{"path": "main.go"}, map[string]any{"success": true})
	require.Len(t, d, 1)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main // fixed\n"), 0o644))
	assert.Empty(t, r.EditDiagnostics(ctx, "create_file", map[string]any{"path": "main.go"}, map[string]any{}))
	assert.Empty(t, r.EditDiagnostics(ctx, "read_file", map[string]any{"path": "main.go"}, map[string]any{}), "not an edit")
	assert.Empty(t, r.EditDiagnostics(ctx, "create_file", map[string]any{"path": "main.go"}, map[string]any{"error": "no"}), "a failed edit")
}

func TestLSPServersConfig(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.LSP = map[string]config.LSPServerConfig{
		"go":     {Command: []string{"/opt/gopls"}},
		"python": {Disabled: true},
		"zig":    {Command: []string{"zls"}, Extensions: []string{".zig"}},
		"broken": {Command: []string{"x"}},
	}
	var got []string
	for _, s := range lspServers(cfg) {
		got = append(got, s.Language+":"+s.Command[0])
	}
	assert.Equal(t, []string{"go:/opt/gopls", "r:R", "rust:rust-analyzer", "starlark:starpls", "typescript:typescript-language-server", "zig:zls"}, got)
	_, err := lspLauncher(&ExecEnv{})(context.Background(), "", []string{"no-such-language-server"}, nil)
	assert.ErrorContains(t, err, "isn't installed")
}

// TestLSPRSandboxed runs the real R languageserver as the registry does,
// guarded and in the OS sandbox; set BLITZ_TEST_R_LSP=1 with R and the
// languageserver package installed.
func TestLSPRSandboxed(t *testing.T) {
	if os.Getenv("BLITZ_TEST_R_LSP") == "" {
		t.Skip("set BLITZ_TEST_R_LSP=1 to ask R languageserver")
	}
	cfg := config.DefaultConfig()
	cfg.Tools.WorkspaceDir = t.TempDir()
	cfg.Tools.ApprovalsFile = ""
	cfg.Images.Enabled = false
	dir := cfg.Tools.WorkspaceDir
	require.NoError(t, os.WriteFile(filepath.Join(dir, "DESCRIPTION"), []byte("Package: demo\nVersion: 0.1.0\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "main.R"), []byte("greet <- function(name) {\n  paste(\"hello\", name)\n}\ngreet(\"world\")\n"), 0o644))
	r, err := NewRegistry(cfg, nil, nil)
	require.NoError(t, err)
	defer r.Close()
	out := runLSP(context.Background(), r.workspace, r.lsp, LSPInput{Operation: "outline", Path: "main.R"})
	require.Empty(t, out.Error)
	require.NotNil(t, out.Outline, "%+v", out)
	t.Logf("R outline: %+v (sandbox: %s)", out.Outline, cfg.Sandbox.Shell)
}

func TestStderrTail(t *testing.T) {
	for _, tc := range []struct {
		name   string
		writes []string
		want   string
	}{
		{"small writes", []string{"hello ", "world"}, "hello world"},
		{"single write larger than cap", []string{strings.Repeat("a", maxStderrTail) + "tail"}, strings.Repeat("a", maxStderrTail-4) + "tail"},
		{"sliding window keeps tail", []string{strings.Repeat("x", maxStderrTail-2), "12345"}, strings.Repeat("x", maxStderrTail-5) + "12345"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var b stderrTail
			for _, w := range tc.writes {
				n, err := b.Write([]byte(w))
				require.NoError(t, err)
				assert.Equal(t, len(w), n)
			}
			assert.Equal(t, tc.want, b.String())
		})
	}
}

func TestLSPLauncherMissingRPackage(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "main.R")
	require.NoError(t, os.WriteFile(src, []byte("x <- 1\n"), 0o644))
	m := lsp.NewManager(dir, []lsp.Server{{
		Language:   "r",
		Command:    []string{"sh", "-c", "echo \"Error in loadNamespace(x) : there is no package called 'languageserver'\" >&2; exit 1"},
		Extensions: []string{".r"},
	}}, lspLauncher(&ExecEnv{Dir: dir}))
	t.Cleanup(m.Close)

	_, err := m.For(context.Background(), src)
	var missing *lsp.NotInstalledError
	require.ErrorAs(t, err, &missing)
	assert.Equal(t, "R package languageserver", missing.Command)

	info := m.OpenDocument(context.Background(), "w", src, "x <- 1\n", 1)
	assert.Equal(t, lsp.StateMissing, info.State)
	assert.Equal(t, lsp.InstallHint("r"), info.Install)
}

// TestLSPGoplsSandboxed runs the real gopls as the registry does, guarded
// and in the OS sandbox; set BLITZ_TEST_GOPLS=1 with gopls installed.
func TestLSPGoplsSandboxed(t *testing.T) {
	if os.Getenv("BLITZ_TEST_GOPLS") == "" {
		t.Skip("set BLITZ_TEST_GOPLS=1 to ask gopls")
	}
	cfg := config.DefaultConfig()
	cfg.Tools.WorkspaceDir = t.TempDir()
	cfg.Tools.ApprovalsFile = ""
	cfg.Images.Enabled = false
	dir := cfg.Tools.WorkspaceDir
	require.NoError(t, os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/x\n\ngo 1.22\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n\nfunc main() { var x int = \"no\"; _ = x }\n"), 0o644))
	r, err := NewRegistry(cfg, nil, nil)
	require.NoError(t, err)
	defer r.Close()
	out := runLSP(context.Background(), r.workspace, r.lsp, LSPInput{Operation: "diagnostics", Path: "main.go"})
	require.Empty(t, out.Error)
	require.NotEmpty(t, out.Diagnostics, "%+v", out)
	t.Log(out.Diagnostics[0].Message, " (sandbox: ", cfg.Sandbox.Shell, ")")
}

// The launcher starts a guarded process whose stdin and stdout are the
// server's; Stop ends it.
func TestLSPLauncher(t *testing.T) {
	p, err := lspLauncher(&ExecEnv{Dir: t.TempDir()})(context.Background(), "", []string{"cat"}, nil)
	require.NoError(t, err)
	_, err = p.Stdin().Write([]byte("hello\n"))
	require.NoError(t, err)
	buf := make([]byte, 6)
	_, err = io.ReadFull(p.Stdout(), buf)
	require.NoError(t, err)
	assert.Equal(t, "hello\n", string(buf))
	p.Stop()
}

// ReloadLSP gives the manager the settings' servers; with no manager
// (none were configured at the start), adding some needs a reopen.
func TestReloadLSP(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.LSP = map[string]config.LSPServerConfig{"argot": {Command: []string{"crucible", "lsp"}, Extensions: []string{".argot"}}}

	assert.ErrorIs(t, (&Registry{}).ReloadLSP(cfg), ErrLSPNeedsRestart)
	none := config.DefaultConfig()
	none.LSP = map[string]config.LSPServerConfig{}
	for lang := range config.DefaultLSPServers {
		none.LSP[lang] = config.LSPServerConfig{Disabled: true}
	}
	assert.NoError(t, (&Registry{}).ReloadLSP(none), "still none")

	m := lsp.NewManager(t.TempDir(), nil, lsptest.Launcher())
	t.Cleanup(m.Close)
	r := &Registry{lsp: m}
	require.NoError(t, r.ReloadLSP(cfg))
	var langs []string
	for _, s := range m.Status() {
		langs = append(langs, s.Language)
	}
	assert.Contains(t, langs, "argot")
}

func makeExecutableScript(t *testing.T, path, body string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(body), 0o755))
}

func lspBoolPtr(v bool) *bool { return &v }

// TestLSPLauncherToolchainResolution verifies ~/.blitz/bin precedence when
// PreferSandbox is enabled, per-workspace version pin selection, R_LIBS_USER
// inclusion of ~/.blitz/tools/r-libs, and backwards compatibility when cfg is
// nil or wsDir is empty (Implements: ENV-02, ENV-04).
func TestLSPLauncherToolchainResolution(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script test binaries use POSIX sh")
	}

	wsDir := t.TempDir()
	sandboxRoot := t.TempDir()
	toolsDir := filepath.Join(sandboxRoot, "tools")
	binDir := filepath.Join(sandboxRoot, "bin")
	sysDir := t.TempDir()

	// Preserve standard /bin:/usr/bin after sysDir so #!/bin/sh works.
	t.Setenv("PATH", sysDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("R_LIBS_USER", "/host/r-libs")

	// System gopls and non-catalog zls.
	makeExecutableScript(t, filepath.Join(sysDir, "gopls"), "#!/bin/sh\necho \"sys:$PATH\"\n")
	makeExecutableScript(t, filepath.Join(sysDir, "zls"), "#!/bin/sh\necho \"sys-zls:$PATH\"\n")

	// Sandbox gopls 0.15.0 (default symlink in ~/.blitz/bin) and 0.16.2 (pinned).
	gopls15 := filepath.Join(toolsDir, "gopls", "0.15.0", "bin", "gopls")
	gopls16 := filepath.Join(toolsDir, "gopls", "0.16.2", "bin", "gopls")
	makeExecutableScript(t, gopls15, "#!/bin/sh\necho \"sandbox-0.15:$PATH\"\n")
	makeExecutableScript(t, gopls16, "#!/bin/sh\necho \"sandbox-0.16:$PATH\"\n")
	require.NoError(t, os.MkdirAll(binDir, 0o755))
	require.NoError(t, os.Symlink(gopls15, filepath.Join(binDir, "gopls")))

	// Non-catalog zls in ~/.blitz/bin.
	makeExecutableScript(t, filepath.Join(binDir, "zls"), "#!/bin/sh\necho \"sandbox-zls:$PATH\"\n")

	// System R binary + sandbox r-libs/languageserver.
	makeExecutableScript(t, filepath.Join(sysDir, "R"), "#!/bin/sh\necho \"r-libs:$R_LIBS_USER\"\n")
	rDesc := filepath.Join(toolsDir, "r-libs", "languageserver", "DESCRIPTION")
	require.NoError(t, os.MkdirAll(filepath.Dir(rDesc), 0o755))
	require.NoError(t, os.WriteFile(rDesc, []byte("Package: languageserver\nVersion: 0.3.16\n"), 0o644))

	runAndReadLine := func(t *testing.T, launcher lsp.Launcher, dir string, argv, extra []string) string {
		t.Helper()
		p, err := launcher(context.Background(), dir, argv, extra)
		require.NoError(t, err)
		defer p.Stop()
		line, err := bufio.NewReader(p.Stdout()).ReadString('\n')
		require.NoError(t, err)
		return strings.TrimRight(line, "\r\n")
	}

	t.Run("sandbox precedes system PATH when PreferSandbox is true", func(t *testing.T) {
		cfg := &config.Config{
			Toolchain: config.ToolchainConfig{
				PreferSandbox: lspBoolPtr(true),
				ToolsDir:      toolsDir,
				BinDir:        binDir,
			},
		}
		launcher := lspLauncherWithConfig(&ExecEnv{Dir: wsDir}, wsDir, func() *config.Config { return cfg })

		goOut := runAndReadLine(t, launcher, wsDir, []string{"gopls"}, nil)
		assert.True(t, strings.HasPrefix(goOut, "sandbox-0.15:"+binDir+string(os.PathListSeparator)), "got %q", goOut)

		zlsOut := runAndReadLine(t, launcher, wsDir, []string{"zls"}, nil)
		assert.True(t, strings.HasPrefix(zlsOut, "sandbox-zls:"+binDir+string(os.PathListSeparator)), "got %q", zlsOut)
	})

	t.Run("system PATH precedes sandbox when PreferSandbox is false", func(t *testing.T) {
		cfg := &config.Config{
			Toolchain: config.ToolchainConfig{
				PreferSandbox: lspBoolPtr(false),
				ToolsDir:      toolsDir,
				BinDir:        binDir,
			},
		}
		launcher := lspLauncherWithConfig(&ExecEnv{Dir: wsDir}, wsDir, func() *config.Config { return cfg })

		goOut := runAndReadLine(t, launcher, wsDir, []string{"gopls"}, nil)
		assert.True(t, strings.HasPrefix(goOut, "sys:"), "got %q", goOut)
		assert.NotContains(t, goOut, binDir)

		zlsOut := runAndReadLine(t, launcher, wsDir, []string{"zls"}, nil)
		assert.True(t, strings.HasPrefix(zlsOut, "sys-zls:"), "got %q", zlsOut)
	})

	t.Run("per-workspace version pin selects pinned binary and prepends its bin dir", func(t *testing.T) {
		cfg := &config.Config{
			Toolchain: config.ToolchainConfig{
				PreferSandbox: lspBoolPtr(true),
				ToolsDir:      toolsDir,
				BinDir:        binDir,
				Versions:      map[string]string{"gopls": "0.16.2"},
			},
		}
		launcher := lspLauncherWithConfig(&ExecEnv{Dir: wsDir}, wsDir, func() *config.Config { return cfg })

		goOut := runAndReadLine(t, launcher, wsDir, []string{"gopls"}, nil)
		wantPrefix := "sandbox-0.16:" + filepath.Dir(gopls16) + string(os.PathListSeparator) + binDir
		assert.True(t, strings.HasPrefix(goOut, wantPrefix), "got %q, want prefix %q", goOut, wantPrefix)
	})

	t.Run("R_LIBS_USER includes sandbox r-libs and preserves project renv path", func(t *testing.T) {
		cfg := &config.Config{
			Toolchain: config.ToolchainConfig{
				PreferSandbox: lspBoolPtr(true),
				ToolsDir:      toolsDir,
				BinDir:        binDir,
			},
		}
		launcher := lspLauncherWithConfig(&ExecEnv{Dir: wsDir}, wsDir, func() *config.Config { return cfg })

		rOut := runAndReadLine(t, launcher, wsDir, []string{"R"}, []string{"R_LIBS_USER=/project/renv:/host/r-libs"})
		wantRLibs := "r-libs:" + strings.Join([]string{
			filepath.Join(toolsDir, "r-libs"),
			"/project/renv",
			"/host/r-libs",
		}, string(os.PathListSeparator))
		assert.Equal(t, wantRLibs, rOut)
	})

	t.Run("backwards compatibility when cfg is nil or wsDir is empty", func(t *testing.T) {
		_, err := lspLauncher(nil)(context.Background(), "", nil, nil)
		assert.ErrorContains(t, err, "isn't installed")

		out := runAndReadLine(t, lspLauncher(&ExecEnv{}), "", []string{"sh", "-c", "echo ok"}, nil)
		assert.Equal(t, "ok", out)
	})
}

// TestResolveLSPCommandAndResolver verifies catalog mapping, explicit paths,
// missing R package reporting, and lspResolver outputs (Implements: ENV-02, ENV-04).
func TestResolveLSPCommandAndResolver(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX executable permission bits test")
	}

	wsDir := t.TempDir()
	root := t.TempDir()
	toolsDir := filepath.Join(root, "tools")
	binDir := filepath.Join(root, "bin")
	sysDir := t.TempDir()
	t.Setenv("PATH", sysDir)

	cfg := &config.Config{
		Toolchain: config.ToolchainConfig{
			PreferSandbox: lspBoolPtr(true),
			ToolsDir:      toolsDir,
			BinDir:        binDir,
		},
	}

	// pyright-langserver maps to toolchain.ToolPyright.
	pyrightBin := filepath.Join(toolsDir, "pyright", "1.1.0", "bin", "pyright-langserver")
	makeExecutableScript(t, pyrightBin, "#!/bin/sh\nexit 0\n")
	require.NoError(t, os.MkdirAll(binDir, 0o755))
	require.NoError(t, os.Symlink(pyrightBin, filepath.Join(binDir, "pyright-langserver")))

	resolver := lspResolver(wsDir, func() *config.Config { return cfg })
	gotPath, gotSrc, err := resolver("python", []string{"pyright-langserver", "--stdio"})
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(binDir, "pyright-langserver"), gotPath)
	assert.Equal(t, string(toolchain.SourceBlitzSandbox), gotSrc)

	// Explicit path inside sandbox vs outside sandbox vs missing.
	gotPath, gotSrc, err = resolver("python", []string{pyrightBin})
	require.NoError(t, err)
	assert.Equal(t, pyrightBin, gotPath)
	assert.Equal(t, string(toolchain.SourceBlitzSandbox), gotSrc)

	extBin := filepath.Join(sysDir, "custom-lsp")
	makeExecutableScript(t, extBin, "#!/bin/sh\nexit 0\n")
	gotPath, gotSrc, err = resolver("custom", []string{extBin})
	require.NoError(t, err)
	assert.Equal(t, extBin, gotPath)
	assert.Equal(t, string(toolchain.SourceSystemPath), gotSrc)

	_, gotSrc, err = resolver("custom", []string{"/no/such/binary"})
	assert.ErrorContains(t, err, "isn't installed")
	assert.Equal(t, string(toolchain.SourceNone), gotSrc)

	// R on PATH without languageserver reports missing R package languageserver.
	makeExecutableScript(t, filepath.Join(sysDir, "R"), "#!/bin/sh\nexit 0\n")
	_, gotSrc, err = resolver("r", []string{"R"})
	var missing *lsp.NotInstalledError
	require.ErrorAs(t, err, &missing)
	assert.Equal(t, "R package languageserver", missing.Command)
	assert.Equal(t, string(toolchain.SourceNone), gotSrc)

	// Non-executable file in binDir is ignored; PreferSandbox=false falls back to sandbox when missing on PATH.
	nonExec := filepath.Join(binDir, "not-exec")
	require.NoError(t, os.WriteFile(nonExec, []byte("plain"), 0o644))
	assert.Empty(t, findSandboxBin(binDir, "not-exec"))

	onlySandbox := filepath.Join(binDir, "only-sandbox")
	makeExecutableScript(t, onlySandbox, "#!/bin/sh\nexit 0\n")
	cfgOff := &config.Config{
		Toolchain: config.ToolchainConfig{
			PreferSandbox: lspBoolPtr(false),
			ToolsDir:      toolsDir,
			BinDir:        binDir,
		},
	}
	p, src, err := resolveLSPCommand(wsDir, cfgOff, "only-sandbox")
	require.NoError(t, err)
	assert.Equal(t, onlySandbox, p)
	assert.Equal(t, toolchain.SourceBlitzSandbox, src)

	// Empty command returns NotInstalledError.
	_, _, err = resolver("go", nil)
	assert.Error(t, err)
}
