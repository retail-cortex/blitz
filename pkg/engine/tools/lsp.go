// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package tools

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine/lsp"
	"github.com/retail-cortex/blitz/pkg/toolchain"
	"github.com/retail-cortex/blitz/pkg/wsl"
	"google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/functiontool"
)

// Code intelligence (spec_027_parity PAR-TOOL-03): the lsp tool asks the
// workspace's language servers, started when first needed, guarded and in
// the OS sandbox like shell commands; after an edit to a file whose
// language server runs, its new diagnostics come with the edit's result.

// diagnosticsWait is how long an edit waits for the file's diagnostics.
const diagnosticsWait = 3 * time.Second

// lspServers are cfg's language servers whose commands are installed.
func lspServers(cfg *config.Config) []lsp.Server {
	var out []lsp.Server
	for lang, s := range cfg.LSPServers() {
		out = append(out, lsp.Server{Language: lang, Command: s.Command, Extensions: s.Extensions, WSL: s.WSL})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Language < out[j].Language })
	return out
}

// Testability seams for WSL LSP detection, command probing, and launching
// (Implements: ENV-02, ENV-04).
var (
	lspGOOS       = func() string { return runtime.GOOS }
	lspFindWSLExe = wsl.FindExe
	lspWSLProbe   = probeWSLLSPCommand
)

// effectiveLSPWSL determines whether a language server should launch inside
// WSL and which distro to target (empty means the default WSL distro;
// Implements: ENV-02, ENV-04).
func effectiveLSPWSL(wsDir, serverWSL string) (distro string, useWSL bool) {
	_, dirDistro, isUNC := wsl.ToWSLPath(wsDir)
	spec := strings.TrimSpace(serverWSL)
	if isUNC && dirDistro != "" {
		if spec != "" && !strings.EqualFold(spec, "true") && !strings.EqualFold(spec, "default") && wsl.ValidDistro(spec) {
			return spec, true
		}
		return dirDistro, true
	}
	if spec == "" {
		return "", false
	}
	if strings.EqualFold(spec, "true") || strings.EqualFold(spec, "default") {
		return "", true
	}
	if wsl.ValidDistro(spec) {
		return spec, true
	}
	return "", false
}

// serverWSLForCommand returns the configured LSPServerConfig.WSL for argv
// when cfg defines a server with matching command.
func serverWSLForCommand(cfg *config.Config, argv []string) string {
	if cfg == nil || len(argv) == 0 {
		return ""
	}
	servers := cfg.LSPServers()
	langs := make([]string, 0, len(servers))
	for lang := range servers {
		langs = append(langs, lang)
	}
	sort.Strings(langs)
	fallback := ""
	for _, lang := range langs {
		s := servers[lang]
		if len(s.Command) == 0 || s.Command[0] != argv[0] {
			continue
		}
		if slices.Equal(s.Command, argv) {
			return s.WSL
		}
		if fallback == "" && s.WSL != "" {
			fallback = s.WSL
		}
	}
	return fallback
}

func probeWSLLSPCommand(ctx context.Context, wslExe, distro, bin string) (string, error) {
	pctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	args := make([]string, 0, 8)
	if distro != "" {
		args = append(args, "-d", distro)
	}
	args = append(args, "--exec", "sh", "-lc", `command -v "$1"`, "_", bin)
	out, err := exec.CommandContext(pctx, wslExe, args...).Output()
	if err != nil {
		return "", &lsp.NotInstalledError{Command: bin}
	}
	resolved := strings.TrimSpace(string(out))
	if resolved == "" {
		return "", &lsp.NotInstalledError{Command: bin}
	}
	return resolved, nil
}

// buildWSLLSPArgv constructs the wsl.exe invocation for a language server and
// reports whether exec.Cmd.Dir should be set on the host process (skipped for
// UNC paths; Implements: ENV-02, ENV-04).
func buildWSLLSPArgv(wslExe, distro, dir string, argv []string) (launchArgv []string, setCmdDir bool) {
	targetDir := dir
	if dir != "" {
		if wslDir, dirDistro, ok := wsl.ToWSLPath(dir); ok && dirDistro != "" {
			targetDir = wslDir
			if distro == "" {
				distro = dirDistro
			}
		}
	}
	launchArgv = make([]string, 0, len(argv)+6)
	launchArgv = append(launchArgv, wslExe)
	if distro != "" {
		launchArgv = append(launchArgv, "-d", distro)
	}
	if targetDir != "" {
		launchArgv = append(launchArgv, "--cd", targetDir)
	}
	launchArgv = append(launchArgv, "--exec")
	launchArgv = append(launchArgv, argv...)
	return launchArgv, dir != "" && !isUNCPath(dir)
}

func stripWindowsExecExt(name string) string {
	lower := strings.ToLower(name)
	for _, ext := range []string{".exe", ".cmd", ".bat"} {
		if strings.HasSuffix(lower, ext) {
			return name[:len(name)-len(ext)]
		}
	}
	return name
}

// lspToolID maps an LSP executable name (such as "gopls", "pyright-langserver",
// or "R") to its catalog toolchain.ToolID when managed by pkg/toolchain
// (Implements: ENV-02, ENV-04).
func lspToolID(cmd string) (toolchain.ToolID, bool) {
	if cmd == "" || strings.ContainsAny(cmd, `/\`) {
		return "", false
	}
	base := stripWindowsExecExt(cmd)
	if spec, ok := toolchain.LookupTool(base); ok {
		return spec.ID, true
	}
	for _, spec := range toolchain.Catalog() {
		if strings.EqualFold(spec.BinaryName, base) {
			return spec.ID, true
		}
	}
	return "", false
}

// resolveLSPCommand locates the executable for cmd in wsDir according to
// workspace version pins, ~/.blitz/bin, and cfg.Toolchain.PreferSandboxEnabled()
// (Implements: ENV-02, ENV-04).
func resolveLSPCommand(wsDir string, cfg *config.Config, cmd string) (string, toolchain.ToolSource, error) {
	if cmd == "" {
		return "", toolchain.SourceNone, &lsp.NotInstalledError{Command: cmd}
	}
	if strings.ContainsAny(cmd, `/\`) {
		p, err := exec.LookPath(cmd)
		if err != nil {
			return "", toolchain.SourceNone, &lsp.NotInstalledError{Command: cmd}
		}
		return p, sourceForPath(p, cfg), nil
	}
	if toolID, ok := lspToolID(cmd); ok {
		if p, src := toolchain.LookPath(string(toolID), wsDir, cfg); p != "" && src != toolchain.SourceNone {
			return p, src, nil
		}
		if toolID == toolchain.ToolRLanguageServer {
			if _, err := exec.LookPath(cmd); err == nil {
				return "", toolchain.SourceNone, &lsp.NotInstalledError{Command: "R package languageserver"}
			}
		}
		return "", toolchain.SourceNone, &lsp.NotInstalledError{Command: cmd}
	}
	return resolveNonCatalogCommand(cfg, cmd)
}

func resolveNonCatalogCommand(cfg *config.Config, cmd string) (string, toolchain.ToolSource, error) {
	preferSandbox := cfg == nil || cfg.Toolchain.PreferSandboxEnabled()
	binCandidate := findSandboxBin(config.BinDir(cfg), cmd)
	sysPath, sysErr := exec.LookPath(cmd)
	hasSys := sysErr == nil && sysPath != ""

	if preferSandbox {
		if binCandidate != "" {
			return binCandidate, toolchain.SourceBlitzSandbox, nil
		}
		if hasSys {
			return sysPath, toolchain.SourceSystemPath, nil
		}
		return "", toolchain.SourceNone, &lsp.NotInstalledError{Command: cmd}
	}
	if hasSys {
		return sysPath, toolchain.SourceSystemPath, nil
	}
	if binCandidate != "" {
		return binCandidate, toolchain.SourceBlitzSandbox, nil
	}
	return "", toolchain.SourceNone, &lsp.NotInstalledError{Command: cmd}
}

func findSandboxBin(binDir, name string) string {
	return findSandboxBinForOS(binDir, name, runtime.GOOS)
}

func findSandboxBinForOS(binDir, name, goos string) string {
	if binDir == "" || name == "" {
		return ""
	}
	candidates := []string{name}
	if goos == "windows" {
		lower := strings.ToLower(name)
		if !strings.HasSuffix(lower, ".exe") && !strings.HasSuffix(lower, ".cmd") && !strings.HasSuffix(lower, ".bat") {
			candidates = []string{name + ".exe", name + ".cmd", name + ".bat", name}
		}
	}
	for _, binName := range candidates {
		candidate := filepath.Join(binDir, binName)
		info, err := os.Stat(candidate)
		if err != nil || info.IsDir() {
			continue
		}
		if goos != "windows" && info.Mode()&0o111 == 0 {
			continue
		}
		return candidate
	}
	return ""
}

func sourceForPath(p string, cfg *config.Config) toolchain.ToolSource {
	abs, err := filepath.Abs(p)
	if err != nil {
		return toolchain.SourceSystemPath
	}
	for _, root := range []string{config.BinDir(cfg), config.ToolsDir(cfg)} {
		if root == "" {
			continue
		}
		if rel, err := filepath.Rel(root, abs); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return toolchain.SourceBlitzSandbox
		}
	}
	return toolchain.SourceSystemPath
}

func mergeEnvVars(base, extra []string) []string {
	out := slices.Clone(base)
	caseInsensitive := runtime.GOOS == "windows"
	for _, kv := range extra {
		k, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		replaced := false
		for i, existing := range out {
			ek, _, eok := strings.Cut(existing, "=")
			if eok && (ek == k || (caseInsensitive && strings.EqualFold(ek, k))) {
				out[i] = kv
				replaced = true
				break
			}
		}
		if !replaced {
			out = append(out, kv)
		}
	}
	return out
}

// lspResolver returns a proactive lsp.BinaryResolver backed by
// resolveLSPCommand and the live workspace toolchain configuration
// (Implements: ENV-02, ENV-04).
func lspResolver(wsDir string, getCfg func() *config.Config) lsp.BinaryResolver {
	return func(language string, command []string) (string, string, error) {
		if len(command) == 0 {
			return "", string(toolchain.SourceNone), &lsp.NotInstalledError{}
		}
		var cfg *config.Config
		if getCfg != nil {
			cfg = getCfg()
		}
		if lspGOOS() == "windows" {
			var serverWSL string
			if cfg != nil {
				if s, ok := cfg.LSPServers()[language]; ok {
					serverWSL = s.WSL
				}
			}
			if distro, useWSL := effectiveLSPWSL(wsDir, serverWSL); useWSL {
				wslExe, err := lspFindWSLExe(lookPath)
				if err != nil {
					return "", string(toolchain.SourceNone), &lsp.NotInstalledError{Command: "wsl.exe"}
				}
				resolved, err := lspWSLProbe(context.Background(), wslExe, distro, command[0])
				if err != nil {
					return "", string(toolchain.SourceNone), &lsp.NotInstalledError{Command: command[0]}
				}
				return resolved, string(toolchain.SourceSystemPath), nil
			}
		}
		resolved, src, err := resolveLSPCommand(wsDir, cfg, command[0])
		return resolved, string(src), err
	}
}

// lspLauncher starts language servers as shell commands run: guarded, in
// the OS sandbox, with the scrubbed environment plus extra (a Bazel
// workspace's package driver), in dir (the server's project root in the
// workspace). Backwards-compatible wrapper with default toolchain resolution
// (Implements: ENV-02, ENV-04).
func lspLauncher(env *ExecEnv) lsp.Launcher {
	wsDir := ""
	if env != nil {
		wsDir = env.Dir
	}
	return lspLauncherWithConfig(env, wsDir, nil)
}

func launchWSLLSP(ctx context.Context, env *ExecEnv, dir, distro string, argv []string) (lsp.Process, error) {
	wslExe, err := lspFindWSLExe(lookPath)
	if err != nil {
		return nil, &lsp.NotInstalledError{Command: "wsl.exe"}
	}
	if _, err := lspWSLProbe(ctx, wslExe, distro, argv[0]); err != nil {
		var notInstalled *lsp.NotInstalledError
		if errors.As(err, &notInstalled) {
			return nil, notInstalled
		}
		return nil, &lsp.NotInstalledError{Command: argv[0]}
	}
	launchArgv, setCmdDir := buildWSLLSPArgv(wslExe, distro, dir, argv)
	cmd, err := env.withoutSandbox().command(ctx, launchArgv)
	if err != nil {
		return nil, err
	}
	if setCmdDir {
		cmd.Dir = dir
	}
	return startLSPCommand(cmd)
}

func startLSPCommand(cmd *guardedCmd) (lsp.Process, error) {
	stdin, err := cmd.StdinPipe()
	if err != nil {
		cmd.abandon()
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		stdin.Close()
		cmd.abandon()
		return nil, err
	}
	stderr := &stderrTail{}
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	p := &lspProcess{cmd: cmd, stdin: stdin, stdout: stdout, stderr: stderr, done: make(chan struct{})}
	go func() { cmd.Wait(); close(p.done) }()
	return p, nil
}

// lspLauncherWithConfig starts language servers resolving argv[0] through
// toolchain.LookPath (honoring workspace version pins, ~/.blitz/bin, and
// PreferSandboxEnabled) and preparing child PATH and R_LIBS_USER via
// toolchain.BuildEnv, or launching inside WSL when configured or targeting a
// WSL UNC workspace (Implements: ENV-02, ENV-04).
func lspLauncherWithConfig(env *ExecEnv, wsDir string, getCfg func() *config.Config) lsp.Launcher {
	return func(ctx context.Context, dir string, argv, extra []string) (lsp.Process, error) {
		if len(argv) == 0 {
			return nil, &lsp.NotInstalledError{}
		}
		var cfg *config.Config
		if getCfg != nil {
			cfg = getCfg()
		}
		effectiveDir := wsDir
		if effectiveDir == "" {
			effectiveDir = dir
		}
		if lspGOOS() == "windows" {
			serverWSL := serverWSLForCommand(cfg, argv)
			if distro, useWSL := effectiveLSPWSL(effectiveDir, serverWSL); useWSL {
				return launchWSLLSP(ctx, env, dir, distro, argv)
			}
		}
		resolved, _, err := resolveLSPCommand(effectiveDir, cfg, argv[0])
		if err != nil {
			return nil, err
		}
		launchArgv := slices.Clone(argv)
		launchArgv[0] = resolved
		cmd, err := env.withoutSandbox().command(ctx, launchArgv)
		if err != nil {
			return nil, err
		}
		if dir != "" {
			cmd.Dir = dir
		}
		baseEnv := cmd.Env
		if baseEnv == nil {
			baseEnv = os.Environ()
		}
		mergedEnv := mergeEnvVars(baseEnv, extra)
		cmd.Env = toolchain.BuildEnv(effectiveDir, cfg, mergedEnv)
		if id, ok := lspToolID(argv[0]); ok && id == toolchain.ToolTypeScriptLS {
			cmd.Env = withSandboxNodePath(cmd.Env, effectiveDir, cfg, resolved)
		}
		return startLSPCommand(cmd)
	}
}

// maxStderrTail caps captured language server stderr at 4 KB so long-lived
// servers cannot accumulate unbounded memory while startup errors remain readable.
const maxStderrTail = 4096

type stderrTail struct {
	mu  sync.Mutex
	buf []byte
}

func (b *stderrTail) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := len(p)
	if n >= maxStderrTail {
		b.buf = append(b.buf[:0], p[n-maxStderrTail:]...)
		return n, nil
	}
	if excess := len(b.buf) + n - maxStderrTail; excess > 0 {
		copy(b.buf, b.buf[excess:])
		b.buf = b.buf[:len(b.buf)-excess]
	}
	b.buf = append(b.buf, p...)
	return n, nil
}

func (b *stderrTail) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.buf)
}

type lspProcess struct {
	cmd    *guardedCmd
	stdin  io.WriteCloser
	stdout io.ReadCloser
	stderr *stderrTail
	done   chan struct{}
}

func (p *lspProcess) Stdin() io.WriteCloser { return p.stdin }
func (p *lspProcess) Stdout() io.ReadCloser { return p.stdout }
func (p *lspProcess) Stderr() string        { return p.stderr.String() }

// Stop closes its stdin and, if it doesn't exit, kills its process group.
func (p *lspProcess) Stop() {
	p.stdin.Close()
	select {
	case <-p.done:
	case <-time.After(2 * time.Second):
		killProcessGroup(p.cmd.Cmd)
	}
}

// LSPInput is what the lsp tool takes.
type LSPInput struct {
	Operation string `json:"operation" jsonschema:"definition, references, hover, symbols (in the workspace, by query), outline (file AST/symbol tree) or diagnostics (of a file)"`
	Path      string `json:"path" jsonschema:"The file: for symbols, any file of the language to ask"`
	Line      int    `json:"line,omitempty" jsonschema:"1-based line (definition, references, hover)"`
	Column    int    `json:"column,omitempty" jsonschema:"1-based column, in characters, on the symbol (definition, references, hover)"`
	Query     string `json:"query,omitempty" jsonschema:"symbols: the name, or part of it"`
}

// LSPOutput is what it returns.
type LSPOutput struct {
	Locations   []lsp.Location   `json:"locations,omitempty"`
	Hover       string           `json:"hover,omitempty"`
	Symbols     []lsp.Symbol     `json:"symbols,omitempty"`
	Outline     any              `json:"outline,omitempty"`
	Diagnostics []lsp.Diagnostic `json:"diagnostics,omitempty"`
	Note        string           `json:"note,omitempty"`
	Error       string           `json:"error,omitempty"`
}

// NewLSPTool is lsp: go to definitions, find references, hover, search
// symbols and read diagnostics through the workspace's language servers.
func NewLSPTool(ws *Workspace, m *lsp.Manager) (tool.Tool, error) {
	return functiontool.New(
		functiontool.Config{
			Name:        "lsp",
			Description: "Code intelligence from the language's server (gopls, typescript-language-server, pyright, rust-analyzer, R languageserver, starpls…): a symbol's definition, its references, hover documentation, workspace symbols by name, a file's outline (AST/symbol tree of types, interfaces, functions, methods and line ranges), or a file's diagnostics. Positions are 1-based lines and columns, as read_file shows them.",
		},
		func(ctx agent.Context, in LSPInput) (LSPOutput, error) {
			return runLSP(ctx, ws, m, in), nil
		})
}

func runLSP(ctx context.Context, ws *Workspace, m *lsp.Manager, in LSPInput) (out LSPOutput) {
	fail := func(err error) LSPOutput { out.Error = err.Error(); return out }
	rel, err := ws.Rel(in.Path)
	if err != nil {
		return fail(err)
	}
	f, err := ws.Open(rel) // blocked, missing, outside the workspace
	if err != nil {
		return fail(err)
	}
	f.Close()
	if filepath.IsAbs(rel) || IsAbsExternalPath(rel) {
		return fail(errors.New("lsp is only available for files inside the primary workspace"))
	}
	path := filepath.Join(ws.Dir(), rel)
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	switch strings.ToLower(in.Operation) {
	case "definition":
		out.Locations, err = m.Definition(ctx, path, in.Line, in.Column)
	case "references":
		out.Locations, err = m.References(ctx, path, in.Line, in.Column)
	case "hover":
		out.Hover, err = m.Hover(ctx, path, in.Line, in.Column)
	case "symbols":
		if strings.TrimSpace(in.Query) == "" {
			return fail(errors.New("symbols needs a query"))
		}
		out.Symbols, err = m.Symbols(ctx, path, in.Query)
	case "outline":
		var outline []lsp.DocumentSymbol
		outline, err = m.DocumentSymbols(ctx, path)
		if err == nil && outline != nil {
			out.Outline = outline
		}
	case "diagnostics":
		out.Diagnostics, err = m.Diagnostics(ctx, path, 10*time.Second)
		if err == nil && len(out.Diagnostics) == 0 {
			out.Note = "No problems reported."
		}
	default:
		return fail(fmt.Errorf("operation %q: definition, references, hover, symbols, outline or diagnostics", in.Operation))
	}
	if err != nil {
		return fail(err)
	}
	if out.Locations == nil && out.Hover == "" && out.Symbols == nil && out.Outline == nil && out.Diagnostics == nil && out.Note == "" {
		out.Note = "Nothing found."
	}
	return out
}

// editDiagnostics are the problems in an edited file, when its language
// server already runs (nil otherwise, or when there are none).
func editDiagnostics(ctx context.Context, m *lsp.Manager, ws *Workspace, rel string) []lsp.Diagnostic {
	if m == nil || rel == "" || filepath.IsAbs(rel) || IsAbsExternalPath(rel) {
		return nil
	}
	path := filepath.Join(ws.Dir(), rel)
	if !m.Running(path) {
		return nil
	}
	d, err := m.Diagnostics(ctx, path, diagnosticsWait)
	if err != nil {
		return nil
	}
	var out []lsp.Diagnostic
	for _, x := range d {
		if x.Severity == "error" || x.Severity == "warning" {
			out = append(out, x)
		}
		if len(out) == 20 {
			break
		}
	}
	return out
}

// withSandboxNodePath prepends the co-located node_modules directory (and any
// standalone sandbox-installed ToolTypeScript's node_modules directory) to
// NODE_PATH when launching a sandbox-installed typescript-language-server so
// it can resolve TypeScript even in workspaces without a local node_modules
// (e.g. Bazel workspaces).
func withSandboxNodePath(env []string, effectiveDir string, cfg *config.Config, resolved string) []string {
	var dirs []string
	if tsBin, tsSrc := toolchain.LookPath(string(toolchain.ToolTypeScript), effectiveDir, cfg); tsBin != "" && tsSrc == toolchain.SourceBlitzSandbox {
		if nm := sandboxTypeScriptNodeModules(tsBin); nm != "" {
			dirs = append(dirs, nm)
		}
	}
	if nm := sandboxTypeScriptNodeModules(resolved); nm != "" && !slices.Contains(dirs, nm) {
		dirs = append(dirs, nm)
	}
	if len(dirs) == 0 {
		return env
	}
	prefix := strings.Join(dirs, string(os.PathListSeparator))
	for i, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok && strings.EqualFold(k, "NODE_PATH") {
			if v == "" {
				env[i] = k + "=" + prefix
			} else {
				env[i] = k + "=" + prefix + string(os.PathListSeparator) + v
			}
			return env
		}
	}
	return append(env, "NODE_PATH="+prefix)
}

func sandboxTypeScriptNodeModules(resolved string) string {
	real, err := filepath.EvalSymlinks(resolved)
	if err != nil {
		real = resolved
	}
	dir := filepath.Dir(real)
	for range 4 {
		candidate := filepath.Join(dir, "node_modules")
		if info, err := os.Stat(filepath.Join(candidate, "typescript")); err == nil && info.IsDir() {
			return candidate
		}
		if filepath.Base(dir) == "node_modules" {
			if info, err := os.Stat(filepath.Join(dir, "typescript")); err == nil && info.IsDir() {
				return dir
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return ""
}
