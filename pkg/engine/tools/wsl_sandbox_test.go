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
	"slices"
	"strings"
	"testing"

	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testWSLRepoBind = "--bind /mnt/c/Users/ryan/repo /mnt/c/Users/ryan/repo"
	testWSLSSHMask  = "--tmpfs /home/ryan/.ssh --remount-ro /home/ryan/.ssh"
)

func withWSLProbe(t *testing.T, fn func(ctx context.Context, wslPath string, args []string) ([]byte, error)) {
	t.Helper()
	prevProbe, prevFind := wslProbeRunner, findWSLExe
	t.Cleanup(func() {
		wslProbeRunner, findWSLExe = prevProbe, prevFind
	})
	wslProbeRunner = fn
	findWSLExe = func(func(string) (string, error)) (string, error) {
		return `C:\Windows\System32\wsl.exe`, nil
	}
}

// Implements: SEC-01, SEC-08
func TestWSLBwrapArgs(t *testing.T) {
	ws := t.TempDir()
	writeFile(t, filepath.Join(ws, ".git", "config"), "[core]\n")
	writeFile(t, filepath.Join(ws, ".git", "hooks", "pre-commit"), "#!/bin/sh\n")
	wsLinux, ok := translateWSLPath(ws)
	require.True(t, ok, "t.TempDir() must translate to a WSL path")

	spec := OSSandboxSpec{
		WritableDirs: []string{
			`C:\Users\ryan\repo`,
			`C:\Users\ryan\repo`, // duplicate
			`\\wsl.localhost\Ubuntu-24.04\home\ryan\extra`,
			`\\fileserver\share\untranslatable`,
			`relative\path`,
			ws,
		},
		ReadOnlyDirs: []string{
			`C:\Users\ryan\repo\vendor-ro`,
			`\\fileserver\ro\ignored`,
		},
	}

	args := wslBwrapArgs(
		spec,
		"/home/ryan",
		[]string{`C:\Users\ryan\repo\.env`, "/home/ryan/.netrc", "relative.env"},
		[]string{`C:\Users\ryan\.blitz`, `C:\Users\ryan\repo\secrets`},
		[]string{`C:\Users\ryan\.blitz\run\credentials\run-123`},
	)
	joined := strings.Join(args, " ")

	for _, want := range []string{
		"bwrap --die-with-parent --ro-bind / / --dev-bind /dev /dev",
		testWSLRepoBind,
		"--bind /home/ryan/extra /home/ryan/extra",
		"--bind " + wsLinux + " " + wsLinux,
		"--bind /tmp /tmp",
		"--bind /var/tmp /var/tmp",
		"--ro-bind /mnt/c/Users/ryan/repo/vendor-ro /mnt/c/Users/ryan/repo/vendor-ro",
		"--ro-bind " + wsLinux + "/.git/config " + wsLinux + "/.git/config",
		"--ro-bind " + wsLinux + "/.git/hooks " + wsLinux + "/.git/hooks",
		"--ro-bind /dev/null /mnt/c/Users/ryan/repo/.env",
		"--ro-bind /dev/null /home/ryan/.netrc",
		"--tmpfs /mnt/c/Users/ryan/.blitz --ro-bind /mnt/c/Users/ryan/.blitz/run/credentials/run-123 /mnt/c/Users/ryan/.blitz/run/credentials/run-123 --remount-ro /mnt/c/Users/ryan/.blitz",
		"--tmpfs /mnt/c/Users/ryan/repo/secrets --remount-ro /mnt/c/Users/ryan/repo/secrets",
		testWSLSSHMask,
		"--tmpfs /home/ryan/.aws --remount-ro /home/ryan/.aws",
		"--tmpfs /home/ryan/.gnupg --remount-ro /home/ryan/.gnupg",
		"--tmpfs /home/ryan/.config/gcloud --remount-ro /home/ryan/.config/gcloud",
		"--tmpfs /home/ryan/.azure --remount-ro /home/ryan/.azure",
		"--tmpfs /home/ryan/.kube --remount-ro /home/ryan/.kube",
		"--unshare-net",
	} {
		t.Run(want, func(t *testing.T) {
			assert.Contains(t, joined, want)
		})
	}

	assert.Equal(t, "--", args[len(args)-1], "args must end with --")
	assert.NotContains(t, joined, "fileserver")
	assert.NotContains(t, joined, "relative")
	assert.Equal(t, 1, strings.Count(joined, testWSLRepoBind), "duplicate writable dir must be deduplicated")

	// Nested credential extraRO bind must follow --tmpfs and precede --remount-ro
	// so bwrap can create its mountpoint before the tmpfs becomes read-only.
	tmpfsIdx := slices.Index(args, "--tmpfs")
	credBindIdx := slices.Index(args, "/mnt/c/Users/ryan/.blitz/run/credentials/run-123")
	remountIdx := slices.Index(args, "--remount-ro")
	assert.Greater(t, credBindIdx, tmpfsIdx, "nested extraRO must follow --tmpfs")
	assert.Less(t, credBindIdx, remountIdx, "nested extraRO must precede --remount-ro")

	spec.AllowNetwork = true
	netAllowed := strings.Join(wslBwrapArgs(spec, "", nil, nil, nil), " ")
	assert.NotContains(t, netAllowed, "--unshare-net")
}

func TestParseWSLProbeOutput(t *testing.T) {
	cases := []struct {
		name      string
		raw       string
		wantHome  string
		wantDirs  []string
		wantFiles []string
	}{
		{
			name:      "home with secret dirs and files (CRLF)",
			raw:       "/home/ryan\r\nD:/home/ryan/.ssh\r\nD:/home/ryan/.aws\r\nF:/home/ryan/.netrc\r\nF:/home/ryan/.docker/config.json\r\n",
			wantHome:  "/home/ryan",
			wantDirs:  []string{"/home/ryan/.ssh", "/home/ryan/.aws"},
			wantFiles: []string{"/home/ryan/.netrc", "/home/ryan/.docker/config.json"},
		},
		{
			name:      "home only without secrets",
			raw:       "\n/home/clean\n\n",
			wantHome:  "/home/clean",
			wantDirs:  nil,
			wantFiles: nil,
		},
		{
			name:      "ignores non-absolute noise and deduplicates",
			raw:       "warning line\n/home/ryan/\nD:/home/ryan/.ssh\nD:/home/ryan/.ssh/\nD:relative\nF:bad\n",
			wantHome:  "/home/ryan",
			wantDirs:  []string{"/home/ryan/.ssh"},
			wantFiles: nil,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home, dirs, files := parseWSLProbeOutput([]byte(tc.raw))
			assert.Equal(t, tc.wantHome, home)
			assert.Equal(t, tc.wantDirs, dirs)
			assert.Equal(t, tc.wantFiles, files)
		})
	}
}

// Implements: SEC-01, SEC-08, SCR-13
func TestWSLSandboxProbeAndWrap(t *testing.T) {
	ws, err := canonicalDir(t.TempDir())
	require.NoError(t, err)
	writeFile(t, filepath.Join(ws, ".env"), "SECRET=1")
	blitzDir := filepath.Join(ws, ".blitz-cfg")
	wsScratch := config.WorkspaceScratchDir(blitzDir, ws)
	writeFile(t, filepath.Join(wsScratch, "note.sql"), "select 1;")

	m, err := NewPathMatcher([]string{".env", wsScratch}, []string{ws})
	require.NoError(t, err)

	var probeCalls int
	var lastProbeExe string
	var lastProbeArgs []string
	withWSLProbe(t, func(_ context.Context, wslPath string, args []string) ([]byte, error) {
		probeCalls++
		lastProbeExe = wslPath
		lastProbeArgs = slices.Clone(args)
		return []byte("/home/ryan\nD:/home/ryan/.ssh\nF:/home/ryan/.netrc\n"), nil
	})

	shared := &sharedSandbox{}
	spec := OSSandboxSpec{
		Mode:                SandboxRequired,
		WritableDirs:        []string{ws},
		Blocked:             m,
		WorkspaceScratchDir: wsScratch,
		GlobalScratchDir:    filepath.Join(blitzDir, "scratches"),
		ShellKind:           ShellWSL,
		WSLDistro:           "Ubuntu-24.04",
		WSLPath:             `C:\Windows\System32\wsl.exe`,
		shared:              shared,
	}

	wrap, err := wslSandbox(spec)
	require.NoError(t, err)
	assert.Equal(t, 1, probeCalls)
	assert.Equal(t, `C:\Windows\System32\wsl.exe`, lastProbeExe)
	assert.Equal(t, []string{"-d", "Ubuntu-24.04", "--exec", "sh", "-c", wslProbeScript}, lastProbeArgs)

	// Second wslSandbox with same sharedSandbox skips probing and keeps secrets.
	wrap2, err := wslSandbox(spec)
	require.NoError(t, err)
	assert.Equal(t, 1, probeCalls, "shared sandbox must probe only once")

	inArgv := []string{`C:\Windows\System32\wsl.exe`, "-d", "Ubuntu-24.04", "--cd", ws, "--exec", "bash", "-c", "echo hi"}
	ctx := withWSLExtraRO(context.Background(), `C:\Users\ryan\.blitz\run\credentials\run-99`)
	ctx = WithScratchReadOnlyDir(ctx, wsScratch)

	wrapped, err := wrap2(ctx, inArgv)
	require.NoError(t, err)

	execIdx := slices.Index(wrapped, "--exec")
	require.Greater(t, execIdx, 0)
	assert.Equal(t, inArgv[:execIdx+1], wrapped[:execIdx+1], "wsl prefix before --exec stays intact")
	assert.Equal(t, "bwrap", wrapped[execIdx+1], "bwrap must follow --exec directly")
	assert.Equal(t, []string{"--", "bash", "-c", "echo hi"}, wrapped[len(wrapped)-4:])

	joined := strings.Join(wrapped, " ")
	envLinux, ok := translateWSLPath(filepath.Join(ws, ".env"))
	require.True(t, ok)
	scratchLinux, ok := translateWSLPath(wsScratch)
	require.True(t, ok)

	assert.Contains(t, joined, "--ro-bind /dev/null "+envLinux)
	assert.Contains(t, joined, testWSLSSHMask)
	assert.Contains(t, joined, "--ro-bind /dev/null /home/ryan/.netrc")
	assert.Contains(t, joined, "--ro-bind "+scratchLinux+" "+scratchLinux)
	assert.NotContains(t, joined, "--tmpfs "+scratchLinux)
	assert.Contains(t, joined, "--ro-bind /mnt/c/Users/ryan/.blitz/run/credentials/run-99 /mnt/c/Users/ryan/.blitz/run/credentials/run-99")
	assert.Contains(t, joined, "--unshare-net")

	// Non-WSL argv without --exec passes through untouched.
	plain := []string{"/bin/echo", "hi"}
	gotPlain, err := wrap(context.Background(), plain)
	require.NoError(t, err)
	assert.Equal(t, plain, gotPlain)
}

// Implements: SEC-08
func TestWSLSandboxProbeFailure(t *testing.T) {
	t.Run("probe failure returns install remediation for named and default distro", func(t *testing.T) {
		cases := []struct {
			name     string
			distro   string
			wantHint string
		}{
			{
				name:     "named distro",
				distro:   "Ubuntu-24.04",
				wantHint: "install bubblewrap in WSL: wsl -d Ubuntu-24.04 -- sudo apt-get install -y bubblewrap",
			},
			{
				name:     "default distro",
				distro:   "",
				wantHint: "install bubblewrap in WSL: wsl -- sudo apt-get install -y bubblewrap",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				withWSLProbe(t, func(context.Context, string, []string) ([]byte, error) {
					return []byte("sh: 1: bwrap: not found"), errors.New("exit status 127")
				})
				_, err := wslSandbox(OSSandboxSpec{
					ShellKind: ShellWSL,
					WSLDistro: tc.distro,
				})
				require.Error(t, err)
				assert.ErrorContains(t, err, tc.wantHint)
			})
		}
	})

	t.Run("NewOSSandbox required fails closed and auto falls back cleanly", func(t *testing.T) {
		wasWrap, wasPrep := platformSandbox, platformPrepare
		t.Cleanup(func() { platformSandbox, platformPrepare = wasWrap, wasPrep })
		platformSandbox = wslSandbox
		platformPrepare = func(OSSandboxSpec) func(*exec.Cmd) (func(), error) { return nil }

		withWSLProbe(t, func(context.Context, string, []string) ([]byte, error) {
			return []byte("bwrap: not found"), errors.New("exit status 127")
		})

		_, err := NewOSSandbox(OSSandboxSpec{Mode: SandboxRequired, ShellKind: ShellWSL, WSLDistro: "Ubuntu"})
		require.Error(t, err)
		assert.ErrorIs(t, err, api.ErrSandboxUnavailable)
		assert.ErrorContains(t, err, "apt-get install -y bubblewrap")

		autoBox, err := NewOSSandbox(OSSandboxSpec{Mode: SandboxAuto, ShellKind: ShellWSL, WSLDistro: "Ubuntu"})
		require.NoError(t, err)
		assert.False(t, autoBox.Active())
		assert.Contains(t, autoBox.Status(), "off:")
		assert.Contains(t, autoBox.Status(), "bubblewrap")
	})
}

// Implements: SEC-08
func TestWSLSandboxStatus(t *testing.T) {
	wasWrap, wasPrep := platformSandbox, platformPrepare
	t.Cleanup(func() { platformSandbox, platformPrepare = wasWrap, wasPrep })
	platformSandbox = wslSandbox
	platformPrepare = func(OSSandboxSpec) func(*exec.Cmd) (func(), error) { return nil }

	withWSLProbe(t, func(context.Context, string, []string) ([]byte, error) {
		return []byte("/home/ryan\n"), nil
	})

	blockedBox, err := NewOSSandbox(OSSandboxSpec{
		Mode:         SandboxRequired,
		WritableDirs: []string{t.TempDir()},
		ShellKind:    ShellWSL,
	})
	require.NoError(t, err)
	assert.True(t, blockedBox.Active())
	assert.Contains(t, blockedBox.Status(), "network blocked")
	assert.NotContains(t, blockedBox.Status(), "aren't limited on Windows")

	allowedBox, err := NewOSSandbox(OSSandboxSpec{
		Mode:         SandboxRequired,
		WritableDirs: []string{t.TempDir()},
		AllowNetwork: true,
		ShellKind:    ShellWSL,
	})
	require.NoError(t, err)
	assert.Contains(t, allowedBox.Status(), "network allowed")
}

// Implements: SEC-08
func TestWSLExecEnvScrubAndCredentials(t *testing.T) {
	wasWrap, wasPrep := platformSandbox, platformPrepare
	t.Cleanup(func() { platformSandbox, platformPrepare = wasWrap, wasPrep })
	platformSandbox = wslSandbox
	platformPrepare = func(OSSandboxSpec) func(*exec.Cmd) (func(), error) { return nil }

	withWSLProbe(t, func(context.Context, string, []string) ([]byte, error) {
		return []byte("/home/ryan\n"), nil
	})

	credRoot := useCredentialsDir(t)
	src := filepath.Join(t.TempDir(), "adc.json")
	require.NoError(t, os.WriteFile(src, []byte(`{"type":"authorized_user"}`), 0o600))

	t.Setenv("OPENAI_API_KEY", "sk-secret")
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", "/host/original/adc.json")
	t.Setenv("WSLENV", "FOO/u:OPENAI_API_KEY/u:GOOGLE_APPLICATION_CREDENTIALS/p:BAR/u")

	ws := t.TempDir()
	osb, err := NewOSSandbox(OSSandboxSpec{
		Mode:         SandboxRequired,
		WritableDirs: []string{ws},
		ShellKind:    ShellWSL,
		WSLPath:      `C:\Windows\System32\wsl.exe`,
	})
	require.NoError(t, err)

	env := &ExecEnv{
		Sandbox:     osb,
		Dir:         ws,
		Shell:       CommandShell{Kind: ShellWSL, Path: `C:\Windows\System32\wsl.exe`},
		ScrubEnv:    []string{"*_API_KEY", "GOOGLE_APPLICATION_CREDENTIALS"},
		Credentials: []Credential{{Env: "GOOGLE_APPLICATION_CREDENTIALS", Path: func() string { return src }}},
	}

	cmd, err := env.shellCommandInDir(context.Background(), ws, "env")
	require.NoError(t, err)

	vars := envMap(cmd.Env)
	assert.NotContains(t, vars, "OPENAI_API_KEY", "scrubbed variable removed from env")
	copiedPath := vars["GOOGLE_APPLICATION_CREDENTIALS"]
	require.NotEmpty(t, copiedPath)
	assert.True(t, strings.HasPrefix(copiedPath, credRoot), "credential must point to per-command copy")
	assert.Equal(t, "FOO/u:BAR/u:GOOGLE_APPLICATION_CREDENTIALS/p", vars["WSLENV"])

	credDirLinux, ok := translateWSLPath(filepath.Dir(copiedPath))
	require.True(t, ok)
	joined := strings.Join(cmd.Args, " ")
	assert.Contains(t, joined, "--ro-bind "+credDirLinux+" "+credDirLinux, "copied credential dir must be ro-bound in WSL bwrap")

	cmd.abandon()
	left, err := os.ReadDir(credRoot)
	require.NoError(t, err)
	assert.Empty(t, left, "copied credential dir must be removed on release")
}

// Implements: SEC-08
func TestWSLExecEnvCleansUpCredentialsOnWrapFailure(t *testing.T) {
	wasWrap, wasPrep := platformSandbox, platformPrepare
	t.Cleanup(func() { platformSandbox, platformPrepare = wasWrap, wasPrep })
	platformSandbox = func(OSSandboxSpec) (sandboxWrapper, error) {
		return func(context.Context, []string) ([]string, error) {
			return nil, context.Canceled
		}, nil
	}
	platformPrepare = func(OSSandboxSpec) func(*exec.Cmd) (func(), error) { return nil }

	credRoot := useCredentialsDir(t)
	src := filepath.Join(t.TempDir(), "adc.json")
	require.NoError(t, os.WriteFile(src, []byte(`{}`), 0o600))

	osb, err := NewOSSandbox(OSSandboxSpec{Mode: SandboxRequired, ShellKind: ShellWSL})
	require.NoError(t, err)
	env := &ExecEnv{
		Sandbox:     osb,
		Shell:       CommandShell{Kind: ShellWSL, Path: `C:\Windows\System32\wsl.exe`},
		Credentials: []Credential{{Env: "GOOGLE_APPLICATION_CREDENTIALS", Path: func() string { return src }}},
	}

	_, err = env.shellCommandInDir(context.Background(), "", "echo hi")
	require.ErrorIs(t, err, context.Canceled)
	left, readErr := os.ReadDir(credRoot)
	require.NoError(t, readErr)
	assert.Empty(t, left, "copied credential dir must not leak on wrap failure")
}

// Implements: SEC-08 — wslSandbox only splices bwrap into genuine wsl.exe
// --exec invocations, never into non-WSL commands that happen to pass --exec.
func TestIsWSLExecArgvAndNonWSLPassthrough(t *testing.T) {
	const wslExe = `C:\Windows\System32\wsl.exe`

	cases := []struct {
		name    string
		argv    []string
		wslPath string
		wantIdx int
		wantOK  bool
	}{
		{"full wsl.exe path with --exec", []string{wslExe, "-d", "Ubuntu-24.04", "--exec", "bash", "-c", "echo hi"}, wslExe, 3, true},
		{"bare wsl.exe with --exec", []string{"wsl.exe", "--exec", "sh"}, "", 1, true},
		{"bare wsl with --exec", []string{"WSL", "--exec", "sh"}, "", 1, true},
		{"custom wslPath matched case-insensitively", []string{`c:\custom\mock-wsl.cmd`, "--exec", "bash"}, `C:\custom\mock-wsl.cmd`, 1, true},
		{"non-wsl tool passing --exec rejected", []string{"mytool.exe", "--exec", "foo"}, wslExe, -1, false},
		{"non-wsl unix path passing --exec rejected", []string{"/usr/bin/mytool", "--exec", "foo"}, wslExe, -1, false},
		{"wsl.exe with trailing --exec and no inner cmd rejected", []string{wslExe, "--exec"}, wslExe, -1, false},
		{"wsl.exe without --exec rejected", []string{wslExe, "--", "bash", "-c", "id"}, wslExe, -1, false},
		{"empty argv rejected", nil, wslExe, -1, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			idx, ok := isWSLExecArgv(tc.argv, tc.wslPath)
			assert.Equal(t, tc.wantOK, ok)
			assert.Equal(t, tc.wantIdx, idx)
		})
	}

	withWSLProbe(t, func(context.Context, string, []string) ([]byte, error) {
		return []byte("/home/ryan\n"), nil
	})
	wrap, err := wslSandbox(OSSandboxSpec{
		WritableDirs: []string{t.TempDir()},
		ShellKind:    ShellWSL,
		WSLPath:      wslExe,
	})
	require.NoError(t, err)

	nonWSL := []string{"mytool.exe", "--exec", "foo"}
	got, err := wrap(context.Background(), nonWSL)
	require.NoError(t, err)
	assert.Equal(t, nonWSL, got, "non-WSL tool with --exec must not get bwrap spliced into its argv")
}

// Implements: SEC-01, SEC-08 — wslProbeScript preserves bwrap's exit status,
// exits 0 when $HOME/.netrc does not exist, and discovers Linux-side
// $HOME/.blitz/.env*.toml secrets for masking.
func TestWSLProbeScriptSemantics(t *testing.T) {
	assert.Contains(t, wslProbeScript, "|| exit $?")
	assert.Contains(t, wslProbeScript, `if [ -d "$p" ]; then printf "D:%s\n" "$p"; elif [ -f "$p" ]; then printf "F:%s\n" "$p"; fi`)
	assert.Contains(t, wslProbeScript, `"$HOME/.blitz/.env.toml"`)
	assert.Contains(t, wslProbeScript, `"$HOME/.blitz"/.env.*.toml`)

	// Verify parseWSLProbeOutput + wslBwrapArgs mask Linux-side Blitz secrets.
	raw := "/home/ryan\nD:/home/ryan/.ssh\nF:/home/ryan/.blitz/.env.toml\nF:/home/ryan/.blitz/.env.prod.toml\n"
	home, dirs, files := parseWSLProbeOutput([]byte(raw))
	assert.Equal(t, "/home/ryan", home)
	assert.Equal(t, []string{"/home/ryan/.ssh"}, dirs)
	assert.Equal(t, []string{"/home/ryan/.blitz/.env.toml", "/home/ryan/.blitz/.env.prod.toml"}, files)

	args := wslBwrapArgs(OSSandboxSpec{WritableDirs: []string{`C:\Users\ryan\repo`}}, "", files, dirs, nil)
	joined := strings.Join(args, " ")
	assert.Contains(t, joined, "--ro-bind /dev/null /home/ryan/.blitz/.env.toml")
	assert.Contains(t, joined, "--ro-bind /dev/null /home/ryan/.blitz/.env.prod.toml")
	assert.Contains(t, joined, testWSLSSHMask)

	if runtime.GOOS == "windows" {
		return
	}
	shPath, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("sh not on PATH")
	}

	t.Run("exits 0 without .netrc and discovers .blitz env files", func(t *testing.T) {
		fakeHome := t.TempDir()
		binDir := t.TempDir()
		writeFile(t, filepath.Join(fakeHome, ".ssh", "id_ed25519"), "key")
		writeFile(t, filepath.Join(fakeHome, ".blitz", ".env.toml"), "secret=1\n")
		writeFile(t, filepath.Join(fakeHome, ".blitz", ".env.prod.toml"), "secret=2\n")
		require.NoError(t, os.WriteFile(filepath.Join(binDir, "bwrap"), []byte("#!/bin/sh\nexit 0\n"), 0o755))

		cmd := exec.Command(shPath, "-c", wslProbeScript)
		cmd.Env = []string{"HOME=" + fakeHome, "PATH=" + binDir + ":/usr/bin:/bin"}
		out, runErr := cmd.CombinedOutput()
		require.NoError(t, runErr, "probe must exit 0 even when $HOME/.netrc is absent: %s", out)

		gotHome, gotDirs, gotFiles := parseWSLProbeOutput(out)
		assert.Equal(t, fakeHome, gotHome)
		assert.Equal(t, []string{filepath.Join(fakeHome, ".ssh")}, gotDirs)
		assert.Contains(t, gotFiles, filepath.Join(fakeHome, ".blitz", ".env.toml"))
		assert.Contains(t, gotFiles, filepath.Join(fakeHome, ".blitz", ".env.prod.toml"))
	})

	t.Run("preserves non-zero bwrap exit status", func(t *testing.T) {
		fakeHome := t.TempDir()
		binDir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(binDir, "bwrap"), []byte("#!/bin/sh\nexit 42\n"), 0o755))

		cmd := exec.Command(shPath, "-c", wslProbeScript)
		cmd.Env = []string{"HOME=" + fakeHome, "PATH=" + binDir + ":/usr/bin:/bin"}
		_, runErr := cmd.CombinedOutput()
		var exitErr *exec.ExitError
		require.ErrorAs(t, runErr, &exitErr)
		assert.Equal(t, 42, exitErr.ExitCode())
	})
}

// Implements: SEC-01, SEC-08 — nested extraRO binds under a blockedDir must
// appear after --tmpfs and before --remount-ro so bwrap does not fail with EROFS.
func TestWSLBwrapNestedExtraROOrder(t *testing.T) {
	args := wslBwrapArgs(
		OSSandboxSpec{WritableDirs: []string{`C:\Users\u\repo`}},
		"",
		nil,
		[]string{"/mnt/c/Users/u/.blitz", "/mnt/c/Users/u/other-blocked"},
		[]string{"/mnt/c/Users/u/.blitz/run/credentials/run-1", "/mnt/d/external/cred"},
	)

	const blitzDir = "/mnt/c/Users/u/.blitz"
	const nestedCred = "/mnt/c/Users/u/.blitz/run/credentials/run-1"
	const extCred = "/mnt/d/external/cred"

	tmpfsIdx := -1
	nestedBindIdx := -1
	remountIdx := -1
	extBindIdx := -1
	nestedCount := 0

	for i := 0; i < len(args); i++ {
		if args[i] == "--tmpfs" && i+1 < len(args) && args[i+1] == blitzDir {
			tmpfsIdx = i
		}
		if args[i] == "--ro-bind" && i+2 < len(args) && args[i+1] == nestedCred && args[i+2] == nestedCred {
			nestedBindIdx = i
			nestedCount++
		}
		if args[i] == "--remount-ro" && i+1 < len(args) && args[i+1] == blitzDir {
			remountIdx = i
		}
		if args[i] == "--ro-bind" && i+2 < len(args) && args[i+1] == extCred && args[i+2] == extCred {
			extBindIdx = i
		}
	}

	require.GreaterOrEqual(t, tmpfsIdx, 0, "expected --tmpfs %s", blitzDir)
	require.GreaterOrEqual(t, nestedBindIdx, 0, "expected --ro-bind %s", nestedCred)
	require.GreaterOrEqual(t, remountIdx, 0, "expected --remount-ro %s", blitzDir)
	require.GreaterOrEqual(t, extBindIdx, 0, "expected --ro-bind %s", extCred)
	assert.Equal(t, 1, nestedCount, "nested extraRO must not be emitted twice")
	assert.Less(t, tmpfsIdx, nestedBindIdx, "--ro-bind for nested extraRO must come after --tmpfs")
	assert.Less(t, nestedBindIdx, remountIdx, "--ro-bind for nested extraRO must come before --remount-ro")
	assert.Greater(t, extBindIdx, remountIdx, "non-nested extraRO appears after blockedDirs masks")
}

// Implements: SEC-08 — probeWSLBwrap validates distro names defensively and
// sharedSandbox caches probe results per distro.
func TestWSLProbeDistroValidationAndCache(t *testing.T) {
	var probeCalls []string
	withWSLProbe(t, func(_ context.Context, _ string, args []string) ([]byte, error) {
		distro := "<default>"
		if len(args) >= 2 && args[0] == "-d" {
			distro = args[1]
		}
		probeCalls = append(probeCalls, distro)
		return []byte("/home/" + distro + "\nD:/home/" + distro + "/.ssh\n"), nil
	})

	for _, bad := range []string{"Ubuntu --user root", "--exec", ".."} {
		_, _, err := probeWSLBwrap(OSSandboxSpec{WSLDistro: bad}, `C:\Windows\System32\wsl.exe`)
		require.Error(t, err)
		assert.ErrorContains(t, err, "invalid WSL distro")
	}
	assert.Empty(t, probeCalls, "invalid distros must fail before invoking wsl.exe")

	shared := &sharedSandbox{}
	dirsU, _, err := probeWSLBwrap(OSSandboxSpec{WSLDistro: "Ubuntu-24.04", shared: shared}, `C:\Windows\System32\wsl.exe`)
	require.NoError(t, err)
	assert.Equal(t, []string{"/home/Ubuntu-24.04/.ssh"}, dirsU)

	// Case-insensitive cache hit for Ubuntu-24.04.
	dirsU2, _, err := probeWSLBwrap(OSSandboxSpec{WSLDistro: "ubuntu-24.04", shared: shared}, `C:\Windows\System32\wsl.exe`)
	require.NoError(t, err)
	assert.Equal(t, []string{"/home/Ubuntu-24.04/.ssh"}, dirsU2)

	// Different distro probes separately and gets its own cached secrets.
	dirsD, _, err := probeWSLBwrap(OSSandboxSpec{WSLDistro: "Debian", shared: shared}, `C:\Windows\System32\wsl.exe`)
	require.NoError(t, err)
	assert.Equal(t, []string{"/home/Debian/.ssh"}, dirsD)

	assert.Equal(t, []string{"Ubuntu-24.04", "Debian"}, probeCalls)
}

// Implements: SEC-08 — pre-existing host WSLENV entry for a credential variable
// without /p is replaced with /p even when ScrubEnv does not mention it.
func TestWSLExecEnvReplacesPreexistingCredentialWSLENV(t *testing.T) {
	credRoot := useCredentialsDir(t)
	src := filepath.Join(t.TempDir(), "adc.json")
	require.NoError(t, os.WriteFile(src, []byte(`{"type":"authorized_user"}`), 0o600))

	t.Setenv("WSLENV", "FOO/u:GOOGLE_APPLICATION_CREDENTIALS/u:BAR/u")

	env := &ExecEnv{
		Dir:         t.TempDir(),
		Shell:       CommandShell{Kind: ShellWSL, Path: `C:\Windows\System32\wsl.exe`},
		Credentials: []Credential{{Env: "GOOGLE_APPLICATION_CREDENTIALS", Path: func() string { return src }}},
	}

	cmd, err := env.shellCommandInDir(context.Background(), env.Dir, "env")
	require.NoError(t, err)
	defer cmd.abandon()

	vars := envMap(cmd.Env)
	assert.True(t, strings.HasPrefix(vars["GOOGLE_APPLICATION_CREDENTIALS"], credRoot))
	assert.Equal(t, "FOO/u:BAR/u:GOOGLE_APPLICATION_CREDENTIALS/p", vars["WSLENV"])
}
