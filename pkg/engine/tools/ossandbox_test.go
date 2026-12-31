// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package tools

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSeatbeltProfile(t *testing.T) {
	m, _ := NewPathMatcher([]string{".env"}, nil)
	profile := seatbeltProfile(OSSandboxSpec{WritableDirs: []string{`/ws/with "quote"`}, ReadOnlyDirs: []string{"/ws/ro"}, Blocked: m})
	for _, want := range []string{
		"(allow default)",
		"(deny file-write*)",
		`(subpath "/ws/with \"quote\"")`,
		`(regex #"/\.env(/.*)?$")`,
		"(deny network*)",
	} {
		t.Run(want, func(t *testing.T) {
			assert.Contains(t, profile, want, "profile missing %q:\n%s", want, profile)
		})
	}
	// Read-only and blocked rules must come after the writable allowances so they win.
	allowAt := strings.Index(profile, "(allow file-write*")
	assert.GreaterOrEqual(t, strings.Index(profile, "(deny file-read*"), allowAt, "read-only and blocked rules must follow writable allowances")
	assert.GreaterOrEqual(t, strings.Index(profile, "(subpath \"/ws/ro\")"), allowAt, "read-only and blocked rules must follow writable allowances")
	assert.NotContains(t, seatbeltProfile(OSSandboxSpec{AllowNetwork: true}), "(deny network*)", "network should not be denied when allowed")
}

func TestNewOSSandboxModes(t *testing.T) {
	orig := platformSandbox
	t.Cleanup(func() { platformSandbox = orig })

	_, err := NewOSSandbox(OSSandboxSpec{Mode: "sometimes"})
	assert.Error(t, err, "expected error for invalid mode")

	off, _ := NewOSSandbox(OSSandboxSpec{Mode: SandboxOff})
	assert.False(t, off.Active(), "off mode: %s", off.Status())
	assert.Contains(t, off.Status(), "disabled", "off mode: %s", off.Status())
	got, err := off.wrapCtx(context.Background(), []string{"ls"})
	require.NoError(t, err)
	assert.Len(t, got, 1, "inactive sandbox must not wrap: %v", got)

	platformSandbox = func(OSSandboxSpec) (sandboxWrapper, error) { return nil, errors.New("no sandbox here") }
	// Auto degrades gracefully and says why.
	auto, err := NewOSSandbox(OSSandboxSpec{Mode: SandboxAuto})
	assert.NoError(t, err, "auto without platform support: %v %s", err, auto.Status())
	assert.False(t, auto.Active(), "auto without platform support: %v %s", err, auto.Status())
	assert.Contains(t, auto.Status(), "no sandbox here", "auto without platform support: %v %s", err, auto.Status())
	// Required fails closed.
	_, err = NewOSSandbox(OSSandboxSpec{Mode: SandboxRequired})
	assert.Error(t, err, "required without platform support should fail, got")
	assert.Contains(t, err.Error(), "required", "required without platform support should fail, got %v", err)

	platformSandbox = func(OSSandboxSpec) (sandboxWrapper, error) { return prefixWrapper("sbx", "--"), nil }
	on, _ := NewOSSandbox(OSSandboxSpec{Mode: SandboxRequired})
	got, err = on.wrapCtx(context.Background(), []string{"ls", "-l"})
	require.NoError(t, err)
	assert.Equal(t, "sbx -- ls -l", strings.Join(got, " "), "wrap")
}

func TestRegistryFailsClosedWhenSandboxRequired(t *testing.T) {
	orig := platformSandbox
	t.Cleanup(func() { platformSandbox = orig })
	platformSandbox = func(OSSandboxSpec) (sandboxWrapper, error) { return nil, errors.New("unsupported") }

	cfg := config.DefaultConfig()
	cfg.Tools.WorkspaceDir = t.TempDir()
	cfg.Sandbox.Shell = "required"
	_, err := NewRegistry(cfg, nil, nil)
	require.Error(t, err, "expected registry to refuse to start without the required sandbox")

	// Negative config: bad pattern / missing allowed path are startup errors.
	cfg.Sandbox.Shell = "off"
	cfg.Sandbox.BlockedPaths = []string{`x"y`}
	_, err = NewRegistry(cfg, nil, nil)
	assert.Error(t, err, "expected error for invalid blocked pattern")
	cfg.Sandbox.BlockedPaths = nil
	cfg.Sandbox.AllowedPaths = []string{filepath.Join(t.TempDir(), "nope")}
	_, err = NewRegistry(cfg, nil, nil)
	assert.Error(t, err, "expected error for missing allowed path")
}

// NewRegistry passes only workspace roots in ScanDirs, excluding scratch/cache
// writable dirs (such as ~/.cache and /tmp).
func TestRegistrySetsScanDirsToWorkspaceRoots(t *testing.T) {
	orig := platformSandbox
	t.Cleanup(func() { platformSandbox = orig })
	var gotSpec OSSandboxSpec
	platformSandbox = func(spec OSSandboxSpec) (sandboxWrapper, error) {
		gotSpec = spec
		return prefixWrapper("sbx"), nil
	}

	wsDir := t.TempDir()
	cfg := config.DefaultConfig()
	cfg.Tools.WorkspaceDir = wsDir
	cfg.Sandbox.Shell = "required"
	reg, err := NewRegistry(cfg, nil, nil)
	require.NoError(t, err)
	defer reg.Close()

	assert.Equal(t, reg.Workspace().RootDirs(), gotSpec.ScanDirs)
	assert.Greater(t, len(gotSpec.WritableDirs), len(gotSpec.ScanDirs), "WritableDirs includes DefaultShellWritableDirs")
}

// TestOSSandboxEnforcement runs real commands under the platform sandbox
// (Seatbelt on macOS, bubblewrap on Linux) and is skipped where none works.
func TestOSSandboxEnforcement(t *testing.T) {
	f := newSandboxFixture(t)
	// The fixtures live under $TMPDIR, so the default temp allowances are left
	// out here; otherwise every fixture directory would be writable.
	osb, err := NewOSSandbox(OSSandboxSpec{
		Mode: SandboxRequired, WritableDirs: f.ws.WritableDirs(), ReadOnlyDirs: f.ws.ReadOnlyDirs(),
		Blocked: f.ws.Blocked(), AllowNetwork: true,
	})
	if err != nil {
		t.Skipf("no usable OS sandbox on %s: %v", runtime.GOOS, err)
	}
	cfg := ShellConfig{Workspace: f.ws, Hooks: allowAll(), Exec: &ExecEnv{Sandbox: osb}}
	run := func(cmd string) RunShellCommandOutput {
		return runShellCommand(context.Background(), cfg, RunShellCommandInput{Command: cmd})
	}

	// Positive: writes inside the workspace and allowed roots work.
	out := run("echo ok > inside.txt && echo ok > " + filepath.Join(f.shared, "s.txt"))
	assert.Equal(t, 0, out.ExitCode, "allowed writes failed: %+v", out)
	// Negative: writes to read-only roots and outside all roots are denied.
	for _, target := range []string{filepath.Join(f.docs, "x.md"), filepath.Join(f.outside, "x.txt"), filepath.Join(f.work, "vendor-ro", "../vendor-ro/x.go")} {
		t.Run(target, func(t *testing.T) {
			out := run("echo pwned > '" + target + "'")
			assert.NotEqual(t, 0, out.ExitCode, "sandbox allowed write to %s", target)
		})
	}
	b, _ := os.ReadFile(filepath.Join(f.outside, "x.txt"))
	assert.Equal(t, "outside\n", string(b), "file outside the sandbox was modified")
	// Negative: blocked files can't be read by the shell, even inside the
	// workspace. (Seatbelt denies the read; bubblewrap shows an empty file.)
	out = run("cat .env")
	assert.NotContains(t, out.Output, "API_KEY", "shell read a blocked file: %+v", out)
	if caseInsensitiveFS {
		// Another spelling of the same file, as read_file refuses it too.
		// Seatbelt matches its regexes without case on such disks, so the
		// profile needs no (?i) (checked for N26 engine-tools-2#10).
		out = run("cat .ENV")
		assert.NotContains(t, out.Output, "API_KEY", "shell read a blocked file by another case: %+v", out)
	}
	run("cp .env leaked.txt")
	b, _ = os.ReadFile(filepath.Join(f.work, "leaked.txt"))
	assert.NotContains(t, string(b), "API_KEY", "shell copied a blocked file's contents")
	// git's config and hooks stay the person's: what's planted there runs
	// outside the sandbox (SH-23b); git's other files are written as usual.
	for _, cmd := range []string{
		"echo '[core] fsmonitor = touch /tmp/x' >> .git/config",
		"printf '#!/bin/sh\\n' > .git/hooks/pre-commit",
		"mkdir -p .git/info && echo '* filter=x' > .git/info/attributes",
	} {
		out = run(cmd)
		assert.NotEqual(t, 0, out.ExitCode, "sandbox allowed: %s", cmd)
	}
	b, _ = os.ReadFile(filepath.Join(f.work, ".git", "config"))
	assert.Equal(t, "[core]\n", string(b), ".git/config was changed")
	assert.NoFileExists(t, filepath.Join(f.work, ".git", "hooks", "pre-commit"))
	out = run("echo ref: refs/heads/topic > .git/HEAD")
	assert.Equal(t, 0, out.ExitCode, "git's other files are writable: %+v", out)
	out = run("mkdir -p sub/.git && echo '[core]' > sub/.git/config")
	assert.Equal(t, 0, out.ExitCode, "a repository made further down is the agent's: %+v", out)
	// Unsafe mode runs the command outside the sandbox (APR-14e): the
	// blocked file it couldn't read, it reads; back in bypass, it can't.
	unsafe := NewHooks(Policy{Mode: api.ModeUnsafe})
	unsafeCfg := cfg
	unsafeCfg.Hooks = unsafe
	out = runShellCommand(context.Background(), unsafeCfg, RunShellCommandInput{Command: "cat .env"})
	assert.Contains(t, out.Output, "API_KEY", "unsafe mode ran the command in the sandbox: %+v", out)
	out = run("cat .env")
	assert.NotContains(t, out.Output, "API_KEY", "back in the sandbox")
	// A read-only root nested in the writable workspace stays read-only.
	out = run("echo pwned > vendor-ro/lib.go")
	assert.NotEqual(t, 0, out.ExitCode, "shell wrote into a read-only root nested in the workspace")
	// Reads elsewhere still work.
	out = run("cat main.go")
	assert.Contains(t, out.Output, "package main", "normal read failed: %+v", out)
}

// TestOSSandboxIsolationExtras covers home-directory secrets, symlinks to
// blocked files, system paths, and network denial under the real platform
// sandbox; skipped where none is usable.
func TestOSSandboxIsolationExtras(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	writeFile(t, filepath.Join(home, ".ssh", "id_ed25519"), "PRIVATE-KEY-MATERIAL")
	ws, dir := newTestWorkspace(t)
	writeFile(t, filepath.Join(dir, ".env"), "API_KEY=leak")
	require.NoError(t, os.Symlink(".env", filepath.Join(dir, "innocent.txt")))
	blocked, err := NewPathMatcher([]string{".env", "~/.ssh"}, ws.RootDirs())
	require.NoError(t, err)
	osb, err := NewOSSandbox(OSSandboxSpec{Mode: SandboxRequired, WritableDirs: ws.WritableDirs(), Blocked: blocked, AllowNetwork: false})
	if err != nil {
		t.Skipf("no usable OS sandbox on %s: %v", runtime.GOOS, err)
	}
	cfg := ShellConfig{Workspace: ws, Hooks: allowAll(), Exec: &ExecEnv{Sandbox: osb}}
	run := func(cmd string) RunShellCommandOutput {
		return runShellCommand(context.Background(), cfg, RunShellCommandInput{Command: cmd, TimeoutSeconds: 15})
	}

	out := run("cat \"$HOME/.ssh/id_ed25519\"; ls -A \"$HOME/.ssh\"")
	assert.NotContains(t, out.Output, "PRIVATE-KEY", "home secret visible: %q", out.Output)
	assert.NotContains(t, out.Output, "id_ed25519\n", "home secret visible: %q", out.Output)
	out = run("cat innocent.txt")
	assert.NotContains(t, out.Output, "leak", "symlink bypassed blocked path: %q", out.Output)
	out = run("echo x >> .env")
	assert.NotEqual(t, 0, out.ExitCode, "blocked file was writable")
	out = run("echo x > /etc/blitz-sandbox-test")
	assert.NotEqual(t, 0, out.ExitCode, "system path was writable")
	out = run("echo x > \"$HOME/outside.txt\"")
	assert.NotEqual(t, 0, out.ExitCode, "home directory outside the workspace was writable")
	// Network denied: a raw TCP connect must fail (never succeeds offline either).
	out = run("timeout 5 bash -c 'echo > /dev/tcp/1.1.1.1/53' && echo CONNECTED")
	assert.NotContains(t, out.Output, "CONNECTED", "network reachable with allow_network = false")
	b, _ := os.ReadFile(filepath.Join(dir, ".env"))
	assert.Equal(t, "API_KEY=leak", string(b), "blocked file was modified")
}

// The folders macOS guards with a prompt can't be read inside or listed,
// though their own metadata can; a root inside one stays readable.
func TestSeatbeltProfilePrivateDirs(t *testing.T) {
	var sb strings.Builder
	denyPrivateDirs(&sb, []string{"/Users/me/Music", "/Users/me/Documents"}, []string{"/Users/me/Documents/proj", "/Users/me/Projects/x", "/tmp"})
	p := sb.String()
	tests := []struct {
		name string
		want string
		in   bool
	}{
		{"inside denied", `(regex #"^/Users/me/Music/")`, true},
		{"listing denied", `(deny file-read-data` + "\n" + `  (literal "/Users/me/Music")`, true},
		{"a workspace inside one stays readable", `(allow file-read*` + "\n" + `  (subpath "/Users/me/Documents/proj")`, true},
		{"roots elsewhere aren't named", `"/Users/me/Projects/x"`, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.in {
				assert.Contains(t, p, tt.want)
			} else {
				assert.NotContains(t, p, tt.want)
			}
		})
	}
	sb.Reset()
	denyPrivateDirs(&sb, nil, []string{"/x"})
	assert.Empty(t, sb.String())
	assert.Contains(t, privateDirs(), "/Volumes")
}

// Under the real macOS sandbox, a command sweeping the disk skips the
// private folders (no prompt for Blitz) and still reads the workspace,
// even one inside a private folder.
func TestSeatbeltSkipsPrivateDirs(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS only")
	}
	base, err := canonicalDir(t.TempDir())
	require.NoError(t, err)
	music := filepath.Join(base, "Music")
	docs := filepath.Join(base, "Documents")
	ws := filepath.Join(docs, "proj")
	for _, d := range []string{music, ws} {
		require.NoError(t, os.MkdirAll(d, 0o755))
	}
	require.NoError(t, os.WriteFile(filepath.Join(music, "song.txt"), []byte("la"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(docs, "letter.txt"), []byte("dear"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(ws, "main.go"), []byte("package main"), 0o644))
	old := privateDirs
	privateDirs = func() []string { return []string{music, docs} }
	t.Cleanup(func() { privateDirs = old })

	osb, err := NewOSSandbox(OSSandboxSpec{Mode: SandboxRequired, WritableDirs: []string{ws}, AllowNetwork: true})
	if err != nil {
		t.Skipf("no usable OS sandbox: %v", err)
	}
	argv, err := osb.wrapCtx(context.Background(), []string{"/bin/sh", "-c",
		"cat " + filepath.Join(music, "song.txt") + "; ls " + music + "; cat " + filepath.Join(docs, "letter.txt") +
			"; echo ---; stat -f %N " + music + "; cat " + filepath.Join(ws, "main.go")})
	require.NoError(t, err)
	out, _ := exec.Command(argv[0], argv[1:]...).CombinedOutput()
	got := string(out)
	before, after, _ := strings.Cut(got, "---")
	assert.NotContains(t, before, "la\n", "read inside a private folder: %s", got)
	assert.NotContains(t, before, "song.txt\n", "listed a private folder: %s", got)
	assert.NotContains(t, before, "dear", "read a private folder around the workspace: %s", got)
	assert.Contains(t, after, music, "a private folder's own metadata: %s", got)
	assert.Contains(t, after, "package main", "the workspace inside a private folder: %s", got)
}

// A Blitz worktree (<repo>/.blitz/worktrees/<name>) can run git add and git
// commit under the real OS sandbox while git's config, hooks, and attributes
// remain protected in both the worktree gitdir and parent .git directory.
func TestOSSandboxBlitzWorktreeGitCommit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	base, err := canonicalDir(t.TempDir())
	require.NoError(t, err)
	repo := filepath.Join(base, "repo")
	require.NoError(t, os.MkdirAll(repo, 0o755))

	gitRun := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "git %v failed: %s", args, string(out))
	}
	gitRun(repo, "init")
	gitRun(repo, "config", "user.email", "test@example.com")
	gitRun(repo, "config", "user.name", "Test")
	writeFile(t, filepath.Join(repo, "README.md"), "init\n")
	gitRun(repo, "add", "README.md")
	gitRun(repo, "commit", "-m", "initial")

	wtRoot := filepath.Join(repo, ".blitz", "worktrees", "wt-1")
	require.NoError(t, os.MkdirAll(filepath.Dir(wtRoot), 0o755))
	gitRun(repo, "worktree", "add", wtRoot, "-b", "blitz/wt-1")

	ws, err := OpenWorkspace(WorkspaceOptions{Dir: wtRoot})
	require.NoError(t, err)
	defer ws.Close()
	osb, err := NewOSSandbox(OSSandboxSpec{
		Mode:         SandboxRequired,
		WritableDirs: append(ws.WritableDirs(), blitzWorktreeGitWritableDirs(ws.Dir())...),
		ScanDirs:     ws.RootDirs(),
		Blocked:      ws.Blocked(),
	})
	if err != nil {
		t.Skipf("no usable OS sandbox on %s: %v", runtime.GOOS, err)
	}
	cfg := ShellConfig{Workspace: ws, Hooks: allowAll(), Exec: &ExecEnv{Sandbox: osb}}
	run := func(cmd string) RunShellCommandOutput {
		return runShellCommand(context.Background(), cfg, RunShellCommandInput{Command: cmd})
	}

	writeFile(t, filepath.Join(wtRoot, "change.txt"), "hello\n")
	out := run("git -c user.name=Test -c user.email=test@example.com add change.txt && git -c user.name=Test -c user.email=test@example.com commit -m 'worktree commit'")
	assert.Equal(t, 0, out.ExitCode, "git commit in sandboxed Blitz worktree failed: %+v", out)

	// Control files in both parent .git and worktree gitdir remain unwritable.
	wtGitDir := filepath.Join(repo, ".git", "worktrees", "wt-1")
	mainGit := filepath.Join(repo, ".git")
	for _, protected := range []string{
		filepath.Join(wtRoot, ".git"),
		filepath.Join(wtGitDir, "config"),
		filepath.Join(wtGitDir, "hooks", "pre-commit"),
		filepath.Join(mainGit, "config"),
		filepath.Join(mainGit, "hooks", "pre-commit"),
	} {
		res := run("echo pwned >> '" + protected + "'")
		assert.NotEqual(t, 0, res.ExitCode, "sandbox allowed write to %s", protected)
	}
}

// TestSeatbeltProfileScratchIsolation verifies Seatbelt blocks global and
// workspace scratches by default, permits opt-in read-only access ONLY to the
// current workspace's scratches directory, and rejects global or other
// workspaces' scratch directories (Implements: SCR-13).
func TestSeatbeltProfileScratchIsolation(t *testing.T) {
	base, err := canonicalDir(t.TempDir())
	require.NoError(t, err)
	blitzDir := filepath.Join(base, ".blitz")
	wsDir := filepath.Join(base, "proj-a")
	otherDir := filepath.Join(base, "proj-b")
	require.NoError(t, os.MkdirAll(wsDir, 0o755))
	require.NoError(t, os.MkdirAll(otherDir, 0o755))

	cfg := config.DefaultConfig()
	cfg.Dir = blitzDir
	cfg.Tools.WorkspaceDir = wsDir

	globalScratch := config.GlobalScratchDir(cfg.Dir, cfg.Scratches.GlobalDir)
	wsScratch := config.WorkspaceScratchDir(cfg.Dir, wsDir)
	otherScratch := config.WorkspaceScratchDir(cfg.Dir, otherDir)

	blocked := blockedPathsForConfig(cfg, nil)
	m, err := NewPathMatcher(blocked, []string{wsDir})
	require.NoError(t, err)

	// PathMatcher blocks global scratches and every workspace's scratches by default.
	_, ok := m.Match(filepath.Join(globalScratch, "secret.txt"))
	assert.True(t, ok, "global scratch file must be blocked by default")
	_, ok = m.Match(filepath.Join(wsScratch, "notes.sql"))
	assert.True(t, ok, "workspace scratch file must be blocked by default")
	_, ok = m.Match(filepath.Join(otherScratch, "other.sql"))
	assert.True(t, ok, "other workspace scratch file must be blocked by default")

	baseSpec := OSSandboxSpec{
		WritableDirs:        []string{wsDir},
		Blocked:             m,
		WorkspaceScratchDir: wsScratch,
		GlobalScratchDir:    globalScratch,
	}

	// Default profile denies both global and workspace scratches, with no read-only scratch allow.
	defProfile := seatbeltProfile(baseSpec)
	assert.Contains(t, defProfile, "(deny file-read* file-write*")
	assert.NotContains(t, defProfile, "(allow file-read*\n  (subpath "+sbplString(wsScratch)+")")
	assert.NotContains(t, defProfile, "(allow file-read*\n  (subpath "+sbplString(globalScratch)+")")

	// Opt-in read-only mount for this workspace's scratches directory only.
	optInSpec := baseSpec
	optInSpec.ScratchReadOnlyDir = wsScratch
	optInProfile := seatbeltProfile(optInSpec)
	denyAt := strings.Index(optInProfile, "(deny file-read* file-write*")
	allowRO := "(allow file-read*\n  (subpath " + sbplString(wsScratch) + ")\n)"
	denyWrite := "(deny file-write*\n  (subpath " + sbplString(wsScratch) + ")\n)"
	assert.Contains(t, optInProfile, allowRO)
	assert.Contains(t, optInProfile, denyWrite)
	assert.Greater(t, strings.Index(optInProfile, allowRO), denyAt, "opt-in read-only allow must follow blocked deny")
	assert.Greater(t, strings.Index(optInProfile, denyWrite), strings.Index(optInProfile, allowRO), "write deny must follow read allow")
	assert.NotContains(t, optInProfile, "(allow file-read*\n  (subpath "+sbplString(globalScratch)+")")

	// Global scratches and other workspaces' scratches are never mounted read-only.
	for name, rejected := range map[string]string{
		"global scratch dir":          globalScratch,
		"file under global scratches": filepath.Join(globalScratch, "sub"),
		"other workspace scratches":   otherScratch,
		"relative path":               "relative/scratches",
	} {
		t.Run(name, func(t *testing.T) {
			badSpec := baseSpec
			badSpec.ScratchReadOnlyDir = rejected
			p := seatbeltProfile(badSpec)
			assert.NotContains(t, p, "(allow file-read*\n  (subpath "+sbplString(rejected)+")")
		})
	}

	assert.Nil(t, scratchBlocked(nil))
	assert.Equal(t, context.Background(), WithScratchReadOnlyDir(context.Background(), ""))
	assert.Equal(t, wsScratch, effectiveScratchReadOnlyDir(optInSpec, context.Background()))
	assert.Empty(t, scratchReadOnlyDirFrom(context.Background()))
}

// TestOSSandboxScratchIsolation exercises real OS sandbox enforcement
// (Seatbelt on macOS, bubblewrap on Linux) for SCR-13: scratches are denied
// by default, opt-in per-turn context grants read-only access ONLY to the
// current workspace's scratches, writes stay denied, and global/other
// workspace scratches stay inaccessible.
func TestOSSandboxScratchIsolation(t *testing.T) {
	base, err := canonicalDir(t.TempDir())
	require.NoError(t, err)
	blitzDir := filepath.Join(base, ".blitz")
	wsDir := filepath.Join(base, "proj-a")
	otherDir := filepath.Join(base, "proj-b")
	require.NoError(t, os.MkdirAll(wsDir, 0o755))
	require.NoError(t, os.MkdirAll(otherDir, 0o755))

	cfg := config.DefaultConfig()
	cfg.Dir = blitzDir
	cfg.Tools.WorkspaceDir = wsDir

	globalScratch := config.GlobalScratchDir(cfg.Dir, cfg.Scratches.GlobalDir)
	wsScratch := config.WorkspaceScratchDir(cfg.Dir, wsDir)
	otherScratch := config.WorkspaceScratchDir(cfg.Dir, otherDir)

	writeFile(t, filepath.Join(globalScratch, "global.txt"), "GLOBAL-SCRATCH-SECRET\n")
	writeFile(t, filepath.Join(wsScratch, "ws.txt"), "WORKSPACE-SCRATCH-DATA\n")
	writeFile(t, filepath.Join(otherScratch, "other.txt"), "OTHER-WORKSPACE-SECRET\n")

	ws, err := OpenWorkspace(WorkspaceOptions{
		Dir:          wsDir,
		BlockedPaths: blockedPathsForConfig(cfg, nil),
	})
	require.NoError(t, err)
	defer ws.Close()

	osb, err := NewOSSandbox(OSSandboxSpec{
		Mode:                SandboxRequired,
		WritableDirs:        ws.WritableDirs(),
		ReadOnlyDirs:        ws.ReadOnlyDirs(),
		ScanDirs:            ws.RootDirs(),
		Blocked:             ws.Blocked(),
		AllowNetwork:        true,
		WorkspaceScratchDir: wsScratch,
		GlobalScratchDir:    globalScratch,
	})
	if err != nil {
		t.Skipf("no usable OS sandbox on %s: %v", runtime.GOOS, err)
	}
	scfg := ShellConfig{Workspace: ws, Hooks: allowAll(), Exec: &ExecEnv{Sandbox: osb, Dir: ws.Dir()}}
	run := func(ctx context.Context, cmd string) RunShellCommandOutput {
		return runShellCommand(ctx, scfg, RunShellCommandInput{Command: cmd})
	}

	// Default-deny: no scratch scope is readable or writable.
	out := run(context.Background(), "cat '"+filepath.Join(wsScratch, "ws.txt")+"'")
	assert.NotContains(t, out.Output, "WORKSPACE-SCRATCH-DATA", "workspace scratch must be denied by default")
	out = run(context.Background(), "cat '"+filepath.Join(globalScratch, "global.txt")+"'")
	assert.NotContains(t, out.Output, "GLOBAL-SCRATCH-SECRET", "global scratch must be denied by default")
	out = run(context.Background(), "cat '"+filepath.Join(otherScratch, "other.txt")+"'")
	assert.NotContains(t, out.Output, "OTHER-WORKSPACE-SECRET", "other workspace scratch must be denied by default")

	// Per-turn opt-in read-only mount for this workspace's scratches only.
	optInCtx := WithScratchReadOnlyDir(context.Background(), wsScratch)
	out = run(optInCtx, "cat '"+filepath.Join(wsScratch, "ws.txt")+"'")
	assert.Equal(t, 0, out.ExitCode, "opt-in read of workspace scratch failed: %+v", out)
	assert.Contains(t, out.Output, "WORKSPACE-SCRATCH-DATA")

	// Writes to workspace scratches remain denied even with read-only opt-in.
	out = run(optInCtx, "echo pwned >> '"+filepath.Join(wsScratch, "ws.txt")+"'")
	assert.NotEqual(t, 0, out.ExitCode, "workspace scratch must stay read-only")
	data, err := os.ReadFile(filepath.Join(wsScratch, "ws.txt"))
	require.NoError(t, err)
	assert.Equal(t, "WORKSPACE-SCRATCH-DATA\n", string(data))

	// Global and other workspace scratches remain denied even during opt-in turn.
	out = run(optInCtx, "cat '"+filepath.Join(globalScratch, "global.txt")+"'")
	assert.NotContains(t, out.Output, "GLOBAL-SCRATCH-SECRET", "global scratch must never be readable")
	out = run(optInCtx, "cat '"+filepath.Join(otherScratch, "other.txt")+"'")
	assert.NotContains(t, out.Output, "OTHER-WORKSPACE-SECRET", "other workspace scratch must never be readable")

	// Requesting global or other workspace scratches via context is rejected.
	out = run(WithScratchReadOnlyDir(context.Background(), globalScratch), "cat '"+filepath.Join(globalScratch, "global.txt")+"'")
	assert.NotContains(t, out.Output, "GLOBAL-SCRATCH-SECRET", "global scratch opt-in must be rejected")
	out = run(WithScratchReadOnlyDir(context.Background(), otherScratch), "cat '"+filepath.Join(otherScratch, "other.txt")+"'")
	assert.NotContains(t, out.Output, "OTHER-WORKSPACE-SECRET", "other workspace scratch opt-in must be rejected")
}
