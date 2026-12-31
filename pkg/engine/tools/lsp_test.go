// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package tools

import (
	"bufio"
	"context"
	"errors"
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

// TestFindSandboxBinForOSAndLSPToolID verifies Windows candidate extension
// discovery (.exe, .cmd, .bat, base) in findSandboxBinForOS and extension
// stripping in lspToolID (Implements: ENV-02, ENV-04).
func TestFindSandboxBinForOSAndLSPToolID(t *testing.T) {
	t.Parallel()

	binDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(binDir, "pyright-langserver.cmd"), []byte("@echo off\r\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(binDir, "bat-only.bat"), []byte("@echo off\r\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(binDir, "both.exe"), []byte("MZ"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(binDir, "both.cmd"), []byte("@echo off\r\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(binDir, "bare-bin"), []byte("raw"), 0o644))

	cases := []struct {
		name string
		bin  string
		goos string
		want string
	}{
		{name: "windows finds .cmd", bin: "pyright-langserver", goos: "windows", want: filepath.Join(binDir, "pyright-langserver.cmd")},
		{name: "windows finds .bat", bin: "bat-only", goos: "windows", want: filepath.Join(binDir, "bat-only.bat")},
		{name: "windows prefers .exe over .cmd", bin: "both", goos: "windows", want: filepath.Join(binDir, "both.exe")},
		{name: "windows falls back to bare name", bin: "bare-bin", goos: "windows", want: filepath.Join(binDir, "bare-bin")},
		{name: "windows preserves explicit .cmd", bin: "both.cmd", goos: "windows", want: filepath.Join(binDir, "both.cmd")},
		{name: "windows missing returns empty", bin: "nope", goos: "windows", want: ""},
		{name: "empty inputs return empty", bin: "", goos: "windows", want: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, findSandboxBinForOS(binDir, tc.bin, tc.goos))
		})
	}

	toolCases := []struct {
		cmd    string
		wantID toolchain.ToolID
		wantOK bool
	}{
		{cmd: "pyright-langserver.cmd", wantID: toolchain.ToolPyright, wantOK: true},
		{cmd: "PYRIGHT-LANGSERVER.CMD", wantID: toolchain.ToolPyright, wantOK: true},
		{cmd: "typescript-language-server.bat", wantID: toolchain.ToolTypeScriptLS, wantOK: true},
		{cmd: "gopls.exe", wantID: toolchain.ToolGopls, wantOK: true},
		{cmd: `C:\bin\pyright-langserver.cmd`, wantID: "", wantOK: false},
	}
	for _, tc := range toolCases {
		id, ok := lspToolID(tc.cmd)
		assert.Equal(t, tc.wantOK, ok, tc.cmd)
		assert.Equal(t, tc.wantID, id, tc.cmd)
	}
}

// TestLSPLauncherWindowsCmdScript verifies lspLauncher and guardArgv execute a
// Windows .cmd launcher with --stdio over stdin/stdout pipes and terminate
// cleanly via the Windows Job Object (Implements: ENV-02, ENV-04).
func TestLSPLauncherWindowsCmdScript(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows .cmd launcher test")
	}

	dir := t.TempDir()
	script := filepath.Join(dir, "mock-lsp.cmd")
	body := "@echo off\r\nset /p line=\r\necho %1:%line%\r\n"
	require.NoError(t, os.WriteFile(script, []byte(body), 0o755))

	p, err := lspLauncher(&ExecEnv{Dir: dir})(context.Background(), dir, []string{script, "--stdio"}, nil)
	require.NoError(t, err)
	defer p.Stop()

	_, err = p.Stdin().Write([]byte("hello\r\n"))
	require.NoError(t, err)

	line, err := bufio.NewReader(p.Stdout()).ReadString('\n')
	require.NoError(t, err)
	assert.Equal(t, "--stdio:hello", strings.TrimRight(line, "\r\n"))
}

// TestLSPServersCopiesWSL verifies lspServers propagates LSPServerConfig.WSL
// onto lsp.Server entries (Implements: ENV-02, ENV-04).
func TestLSPServersCopiesWSL(t *testing.T) {
	t.Parallel()

	cfg := config.DefaultConfig()
	cfg.LSP = map[string]config.LSPServerConfig{
		"go":     {WSL: "Ubuntu-24.04"},
		"python": {WSL: "default"},
	}
	byLang := map[string]lsp.Server{}
	for _, s := range lspServers(cfg) {
		byLang[s.Language] = s
	}
	assert.Equal(t, "Ubuntu-24.04", byLang["go"].WSL)
	assert.Equal(t, "default", byLang["python"].WSL)
	assert.Empty(t, byLang["rust"].WSL)
}

const testLSPWSLRepoUNC = `\\wsl.localhost\Ubuntu-24.04\home\u\repo`

// TestEffectiveLSPWSL verifies WSL mode and distro resolution from workspace
// path and server WSL settings (Implements: ENV-02, ENV-04).
func TestEffectiveLSPWSL(t *testing.T) {
	t.Parallel()

	const winRepo = `C:\Users\ryan\repo`
	cases := []struct {
		name       string
		wsDir      string
		serverWSL  string
		wantDistro string
		wantUseWSL bool
	}{
		{"native drive path without wsl setting", winRepo, "", "", false},
		{"drive path with true uses default distro", winRepo, "true", "", true},
		{"drive path with default uses default distro", winRepo, "default", "", true},
		{"drive path with explicit distro", winRepo, "Ubuntu-24.04", "Ubuntu-24.04", true},
		{"unc wsl.localhost auto-enables wsl", testLSPWSLRepoUNC, "", "Ubuntu-24.04", true},
		{"unc wsl$ auto-enables wsl", `\\wsl$\Debian\srv\app`, "", "Debian", true},
		{"unc workspace keeps dir distro when serverWSL is true", testLSPWSLRepoUNC, "true", "Ubuntu-24.04", true},
		{"explicit valid distro overrides unc dir distro", testLSPWSLRepoUNC, "Debian", "Debian", true},
		{"invalid distro name rejected on drive path", winRepo, "Ubuntu --user root", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			distro, useWSL := effectiveLSPWSL(tc.wsDir, tc.serverWSL)
			assert.Equal(t, tc.wantDistro, distro)
			assert.Equal(t, tc.wantUseWSL, useWSL)
		})
	}
}

// TestBuildWSLLSPArgv verifies wsl.exe argv construction and cmd.Dir handling
// for Windows drive paths and \\wsl.localhost UNC workspaces
// (Implements: ENV-02, ENV-04).
func TestBuildWSLLSPArgv(t *testing.T) {
	t.Parallel()

	const wslExe = `C:\Windows\System32\wsl.exe`
	const winRepo = `C:\Users\ryan\repo`
	cases := []struct {
		name          string
		distro        string
		dir           string
		argv          []string
		wantArgv      []string
		wantSetCmdDir bool
	}{
		{"drive workspace with default distro", "", winRepo, []string{"gopls"}, []string{wslExe, "--cd", winRepo, "--exec", "gopls"}, true},
		{"drive workspace with explicit distro", "Ubuntu-24.04", winRepo, []string{"typescript-language-server", "--stdio"}, []string{wslExe, "-d", "Ubuntu-24.04", "--cd", winRepo, "--exec", "typescript-language-server", "--stdio"}, true},
		{"unc workspace translates --cd and skips cmd.Dir", "", testLSPWSLRepoUNC, []string{"pyright-langserver", "--stdio"}, []string{wslExe, "-d", "Ubuntu-24.04", "--cd", "/home/u/repo", "--exec", "pyright-langserver", "--stdio"}, false},
		{"unc workspace with explicit distro", "Debian", testLSPWSLRepoUNC, []string{"rust-analyzer"}, []string{wslExe, "-d", "Debian", "--cd", "/home/u/repo", "--exec", "rust-analyzer"}, false},
		{"empty dir omits --cd", "Ubuntu-24.04", "", []string{"gopls"}, []string{wslExe, "-d", "Ubuntu-24.04", "--exec", "gopls"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			gotArgv, gotSetDir := buildWSLLSPArgv(wslExe, tc.distro, tc.dir, tc.argv)
			assert.Equal(t, tc.wantArgv, gotArgv)
			assert.Equal(t, tc.wantSetCmdDir, gotSetDir)
		})
	}
}

func stubWSLSeams(t *testing.T) {
	t.Helper()
	origGOOS, origFind, origProbe := lspGOOS, lspFindWSLExe, lspWSLProbe
	t.Cleanup(func() {
		lspGOOS, lspFindWSLExe, lspWSLProbe = origGOOS, origFind, origProbe
	})
	lspGOOS = func() string { return "windows" }
}

func makeMockWSLExe(t *testing.T, dir string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		p := filepath.Join(dir, "mock-wsl.cmd")
		require.NoError(t, os.WriteFile(p, []byte("@echo off\r\necho %*\r\n"), 0o755))
		return p
	}
	p := filepath.Join(dir, "mock-wsl.sh")
	makeExecutableScript(t, p, "#!/bin/sh\nprintf '%s\\n' \"$*\"\n")
	return p
}

// TestLSPLauncherWSLProbeErrors verifies WSL binary probing returns
// *lsp.NotInstalledError when wsl.exe or the Linux server binary is absent
// (Implements: ENV-02, ENV-04).
func TestLSPLauncherWSLProbeErrors(t *testing.T) {
	stubWSLSeams(t)
	cfg := config.DefaultConfig()
	cfg.LSP = map[string]config.LSPServerConfig{"go": {WSL: "Ubuntu-24.04"}}

	t.Run("missing binary in WSL returns NotInstalledError", func(t *testing.T) {
		var probedDistro, probedBin string
		lspFindWSLExe = func(func(string) (string, error)) (string, error) { return `C:\Windows\System32\wsl.exe`, nil }
		lspWSLProbe = func(_ context.Context, _, distro, bin string) (string, error) {
			probedDistro, probedBin = distro, bin
			return "", errors.New("not found")
		}
		launcher := lspLauncherWithConfig(&ExecEnv{}, `C:\Users\ryan\repo`, func() *config.Config { return cfg })
		_, err := launcher(context.Background(), `C:\Users\ryan\repo`, []string{"gopls"}, nil)
		var missing *lsp.NotInstalledError
		require.ErrorAs(t, err, &missing)
		assert.Equal(t, "gopls", missing.Command)
		assert.Equal(t, "Ubuntu-24.04", probedDistro)
		assert.Equal(t, "gopls", probedBin)
	})

	t.Run("missing wsl.exe returns NotInstalledError", func(t *testing.T) {
		lspFindWSLExe = func(func(string) (string, error)) (string, error) { return "", errors.New("wsl.exe missing") }
		launcher := lspLauncherWithConfig(&ExecEnv{}, testLSPWSLRepoUNC, func() *config.Config { return cfg })
		_, err := launcher(context.Background(), testLSPWSLRepoUNC, []string{"gopls"}, nil)
		var missing *lsp.NotInstalledError
		require.ErrorAs(t, err, &missing)
		assert.Equal(t, "wsl.exe", missing.Command)
	})
}

// TestLSPLauncherAndResolverWSLLaunch verifies lspResolver returns Linux paths
// in WSL mode and lspLauncherWithConfig spawns wsl.exe with --cd and --exec
// (Implements: ENV-02, ENV-04).
func TestLSPLauncherAndResolverWSLLaunch(t *testing.T) {
	stubWSLSeams(t)
	cfg := config.DefaultConfig()
	cfg.LSP = map[string]config.LSPServerConfig{"go": {WSL: "Ubuntu-24.04"}}

	t.Run("resolver reports Linux binary path in WSL mode", func(t *testing.T) {
		lspFindWSLExe = func(func(string) (string, error)) (string, error) { return `C:\Windows\System32\wsl.exe`, nil }
		lspWSLProbe = func(_ context.Context, _, distro, bin string) (string, error) {
			assert.Equal(t, "Ubuntu-24.04", distro)
			assert.Equal(t, "gopls", bin)
			return "/home/u/go/bin/gopls", nil
		}
		p, src, err := lspResolver(`C:\Users\ryan\repo`, func() *config.Config { return cfg })("go", []string{"gopls"})
		require.NoError(t, err)
		assert.Equal(t, "/home/u/go/bin/gopls", p)
		assert.Equal(t, string(toolchain.SourceSystemPath), src)
	})

	t.Run("launch invokes wsl.exe with --cd and --exec argv", func(t *testing.T) {
		dir := t.TempDir()
		mockWSL := makeMockWSLExe(t, dir)
		lspFindWSLExe = func(func(string) (string, error)) (string, error) { return mockWSL, nil }
		lspWSLProbe = func(_ context.Context, _, _, _ string) (string, error) { return "/usr/bin/gopls", nil }

		launcher := lspLauncherWithConfig(&ExecEnv{Dir: dir}, dir, func() *config.Config { return cfg })
		proc, err := launcher(context.Background(), dir, []string{"gopls", "-mode=stdio"}, nil)
		require.NoError(t, err)
		defer proc.Stop()

		line, err := bufio.NewReader(proc.Stdout()).ReadString('\n')
		require.NoError(t, err)
		got := strings.TrimRight(line, "\r\n")
		assert.Contains(t, got, "-d Ubuntu-24.04")
		assert.Contains(t, got, "--cd")
		assert.Contains(t, got, "--exec gopls -mode=stdio")
	})
}

// TestRegistryPreservesLSPConfigForWSL verifies Registry.setToolchainConfig
// (used by NewRegistryWithOptions and ReloadLSP) preserves cfg.LSP so
// lspResolver and lspLauncherWithConfig observe per-server WSL settings
// (Implements: ENV-02, ENV-04).
func TestRegistryPreservesLSPConfigForWSL(t *testing.T) {
	stubWSLSeams(t)
	wsDir := t.TempDir()
	mockWSL := makeMockWSLExe(t, wsDir)
	lspFindWSLExe = func(func(string) (string, error)) (string, error) { return mockWSL, nil }

	var probedDistros []string
	lspWSLProbe = func(_ context.Context, _, distro, bin string) (string, error) {
		probedDistros = append(probedDistros, distro+":"+bin)
		return "/usr/local/bin/" + bin, nil
	}

	cfg := config.DefaultConfig()
	cfg.Tools.WorkspaceDir = wsDir
	cfg.Tools.ApprovalsFile = ""
	cfg.Sandbox.Shell = "off"
	cfg.Images.Enabled = false
	cfg.LSP = map[string]config.LSPServerConfig{
		"go": {WSL: "Ubuntu-24.04"},
	}

	r, err := NewRegistryWithOptions(cfg, nil, nil)
	require.NoError(t, err)
	defer r.Close()

	// Mutate caller's cfg after construction to verify deep cloning.
	cfg.LSP["go"] = config.LSPServerConfig{WSL: "mutated"}

	snap := r.toolchainConfig()
	require.NotNil(t, snap)
	assert.Equal(t, "Ubuntu-24.04", snap.LSPServers()["go"].WSL)

	// Resolver wired to r.toolchainConfig sees Ubuntu-24.04.
	gotPath, gotSrc, err := lspResolver(wsDir, r.toolchainConfig)("go", []string{"gopls"})
	require.NoError(t, err)
	assert.Equal(t, "/usr/local/bin/gopls", gotPath)
	assert.Equal(t, string(toolchain.SourceSystemPath), gotSrc)
	assert.Contains(t, probedDistros, "Ubuntu-24.04:gopls")

	// Launcher wired to r.toolchainConfig launches inside Ubuntu-24.04.
	launcher := lspLauncherWithConfig(&ExecEnv{Dir: wsDir}, wsDir, r.toolchainConfig)
	proc, err := launcher(context.Background(), wsDir, []string{"gopls", "-mode=stdio"}, nil)
	require.NoError(t, err)
	defer proc.Stop()
	line, err := bufio.NewReader(proc.Stdout()).ReadString('\n')
	require.NoError(t, err)
	assert.Contains(t, line, "-d Ubuntu-24.04")

	// ReloadLSP updates r.toolchainConfig with the new WSL distro.
	cfg2 := config.DefaultConfig()
	cfg2.LSP = map[string]config.LSPServerConfig{
		"go": {WSL: "Debian"},
	}
	require.NoError(t, r.ReloadLSP(cfg2))
	assert.Equal(t, "Debian", r.toolchainConfig().LSPServers()["go"].WSL)

	_, _, err = lspResolver(wsDir, r.toolchainConfig)("go", []string{"gopls"})
	require.NoError(t, err)
	assert.Contains(t, probedDistros, "Debian:gopls")
}

// TestWithSandboxNodePathPrependsStandaloneTypeScript verifies that when a
// standalone sandbox-installed ToolTypeScript is resolved, its node_modules
// directory is prepended ahead of typescript-language-server's co-located
// node_modules and any existing NODE_PATH (Implements: ENV-02, ENV-04).
func TestWithSandboxNodePathPrependsStandaloneTypeScript(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	ws := t.TempDir()
	toolsDir := filepath.Join(root, "tools")
	binDir := filepath.Join(root, "bin")

	tsBinName := "tsc"
	tslsBinName := "typescript-language-server"
	if runtime.GOOS == "windows" {
		tsBinName = "tsc.cmd"
		tslsBinName = "typescript-language-server.cmd"
	}

	tsDir := filepath.Join(toolsDir, "typescript", "5.8.3")
	tsBin := filepath.Join(tsDir, "bin", tsBinName)
	tsNM := filepath.Join(tsDir, "node_modules")
	require.NoError(t, os.MkdirAll(filepath.Join(tsNM, "typescript", "lib"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Dir(tsBin), 0o755))
	require.NoError(t, os.WriteFile(tsBin, []byte("tsc"), 0o755))

	tslsDir := filepath.Join(toolsDir, "typescript-language-server", "4.3.3")
	tslsBin := filepath.Join(tslsDir, "bin", tslsBinName)
	tslsNM := filepath.Join(tslsDir, "node_modules")
	require.NoError(t, os.MkdirAll(filepath.Join(tslsNM, "typescript", "lib"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Dir(tslsBin), 0o755))
	require.NoError(t, os.WriteFile(tslsBin, []byte("tsls"), 0o755))

	prefer := true
	cfg := &config.Config{
		Toolchain: config.ToolchainConfig{
			PreferSandbox: &prefer,
			ToolsDir:      toolsDir,
			BinDir:        binDir,
			Versions:      map[string]string{"typescript": "5.8.3"},
		},
	}

	env := withSandboxNodePath([]string{"NODE_PATH=/existing/node_modules"}, ws, cfg, tslsBin)
	var gotNodePath string
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok && strings.EqualFold(k, "NODE_PATH") {
			gotNodePath = v
			break
		}
	}
	wantTSNM, _ := filepath.EvalSymlinks(tsNM)
	wantTSLSNM, _ := filepath.EvalSymlinks(tslsNM)
	parts := strings.Split(gotNodePath, string(os.PathListSeparator))
	require.Len(t, parts, 3)
	gotFirst, _ := filepath.EvalSymlinks(parts[0])
	gotSecond, _ := filepath.EvalSymlinks(parts[1])
	assert.Equal(t, wantTSNM, gotFirst)
	assert.Equal(t, wantTSLSNM, gotSecond)
	assert.Equal(t, "/existing/node_modules", parts[2])
}
