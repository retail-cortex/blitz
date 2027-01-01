// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package tools

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"os/exec"
	goruntime "runtime"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testWSLRepoUNC = `\\wsl.localhost\Ubuntu-24.04\home\ryan\repo`

// onOS makes the shell be chosen as on goos, with only found on the PATH.
func onOS(t *testing.T, goos string, found ...string) {
	t.Helper()
	wasOS, wasLook := shellGOOS, lookPath
	t.Cleanup(func() { shellGOOS, lookPath = wasOS, wasLook })
	shellGOOS = goos
	lookPath = func(name string) (string, error) {
		for _, f := range found {
			if f == name {
				return `C:\bin\` + name + ".exe", nil
			}
		}
		return "", exec.ErrNotFound
	}
}

func TestResolveCommandShell(t *testing.T) {
	t.Run("macOS and Linux: bash", func(t *testing.T) {
		onOS(t, "linux")
		sh, err := ResolveCommandShell("")
		require.NoError(t, err)
		assert.Equal(t, bashShell, sh)
	})
	t.Run("Windows: pwsh first", func(t *testing.T) {
		onOS(t, "windows", "pwsh", "powershell")
		sh, err := ResolveCommandShell("")
		require.NoError(t, err)
		assert.Equal(t, CommandShell{Kind: ShellPowerShell, Path: `C:\bin\pwsh.exe`, Name: "PowerShell 7 (pwsh)"}, sh)
	})
	t.Run("Windows: else Windows PowerShell", func(t *testing.T) {
		onOS(t, "windows", "powershell")
		sh, err := ResolveCommandShell("")
		require.NoError(t, err)
		assert.Equal(t, CommandShell{Kind: ShellPowerShell, Path: `C:\bin\powershell.exe`, Name: "Windows PowerShell"}, sh)
	})
	t.Run("Windows: neither", func(t *testing.T) {
		onOS(t, "windows")
		_, err := ResolveCommandShell("")
		assert.ErrorContains(t, err, "neither pwsh nor powershell")
	})
	t.Run("chosen", func(t *testing.T) {
		for setting, want := range map[string]string{
			"cmd": ShellCmd, "pwsh": ShellPowerShell, "powershell": ShellPowerShell, "bash": ShellBash, "sh": ShellBash,
			`C:\Program Files\PowerShell\7\pwsh.exe`: ShellPowerShell, "/usr/local/bin/pwsh": ShellPowerShell, `C:\Windows\System32\cmd.exe`: ShellCmd,
		} {
			onOS(t, "windows", setting)
			sh, err := ResolveCommandShell(" " + setting + " ")
			require.NoError(t, err, setting)
			assert.Equal(t, want, sh.Kind, setting)
			assert.Equal(t, `C:\bin\`+setting+".exe", sh.Path, setting)
		}
	})
	t.Run("unknown or missing", func(t *testing.T) {
		onOS(t, "windows")
		_, err := ResolveCommandShell("fish")
		assert.ErrorContains(t, err, "use bash, sh, pwsh")
		_, err = ResolveCommandShell("pwsh")
		assert.ErrorIs(t, err, exec.ErrNotFound)
	})
}

// decodePowerShell undoes encodePowerShell.
func decodePowerShell(t *testing.T, enc string) string {
	t.Helper()
	b, err := base64.StdEncoding.DecodeString(enc)
	require.NoError(t, err)
	units := make([]uint16, len(b)/2)
	for i := range units {
		units[i] = binary.LittleEndian.Uint16(b[2*i:])
	}
	return string(utf16.Decode(units))
}

func TestCommandShellArgv(t *testing.T) {
	onOS(t, "windows")
	assert.Equal(t, []string{"bash", "-c", "ls"}, CommandShell{}.argv("ls"), "unset: bash")

	ps := CommandShell{Kind: ShellPowerShell, Path: "pwsh.exe"}
	argv := ps.argv(`Write-Output "héllo"; git status`)
	require.Equal(t, []string{"pwsh.exe", "-NoLogo", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-EncodedCommand"}, argv[:7])
	script := decodePowerShell(t, argv[7])
	assert.True(t, strings.HasPrefix(script, powerShellPrelude))
	assert.Contains(t, script, `Write-Output "héllo"; git status`)
	assert.True(t, strings.HasSuffix(script, powerShellPostlude))

	shellGOOS = "linux"
	assert.NotContains(t, ps.argv("x"), "-ExecutionPolicy", "only Windows has execution policies")

	cmd := CommandShell{Kind: ShellCmd, Path: `C:\Windows\System32\cmd.exe`}
	assert.Equal(t, []string{cmd.Path, "/d", "/s", "/c", "dir && echo hi"}, cmd.argv("dir && echo hi"))
	assert.Equal(t, `"C:\Windows\System32\cmd.exe" /d /s /c "dir && echo "a b""`, cmd.cmdLine(`dir && echo "a b"`))
}

func TestCommandShellDescribe(t *testing.T) {
	assert.Contains(t, CommandShell{}.Describe(), "command -v")
	assert.Contains(t, CommandShell{Kind: ShellPowerShell, Name: "PowerShell 7 (pwsh)"}.Describe(), "Get-Command")
	assert.Contains(t, CommandShell{Kind: ShellPowerShell, Name: "PowerShell 7 (pwsh)"}.Describe(), "PowerShell 7 (pwsh)")
	assert.Contains(t, CommandShell{Kind: ShellCmd}.Describe(), "where <name>")
	wslDesc := CommandShell{Kind: ShellWSL, Distro: "Ubuntu-24.04", Name: "WSL (Ubuntu-24.04)"}.Describe()
	assert.Contains(t, wslDesc, "WSL (Ubuntu-24.04)")
	assert.Contains(t, wslDesc, "command -v")
	assert.Contains(t, wslDesc, "/mnt/<drive>/")
	assert.Contains(t, wslDesc, "&&")
	assert.Contains(t, wslDesc, "$VAR")
	assert.Contains(t, CommandShell{Kind: ShellWSL}.Describe(), "Linux bash inside WSL")
	assert.Equal(t, bashShell, shellOf(nil))
	assert.Equal(t, ShellCmd, shellOf(&ExecEnv{Shell: CommandShell{Kind: ShellCmd}}).Kind)
}

// realPowerShell is pwsh on this machine, or the test is skipped.
func realPowerShell(t *testing.T) CommandShell {
	t.Helper()
	p, err := exec.LookPath("pwsh")
	if err != nil {
		if p, err = exec.LookPath("powershell"); err != nil {
			t.Skip("no PowerShell here")
		}
	}
	return CommandShell{Kind: ShellPowerShell, Path: p, Name: "PowerShell"}
}

// runIn runs command in sh as the shell tool does, giving its output and
// exit code.
func runIn(t *testing.T, sh CommandShell, command string) (string, int) {
	t.Helper()
	env := &ExecEnv{Dir: t.TempDir(), Shell: sh}
	cmd, err := env.shellCommand(context.Background(), command)
	require.NoError(t, err)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err = cmd.Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return out.String(), exit.ExitCode()
	}
	require.NoError(t, err)
	return out.String(), 0
}

// PowerShell runs the command as written, its exit code a failed native
// command's own, 1 for a failed last cmdlet, else 0.
func TestPowerShellRunsCommands(t *testing.T) {
	ps := realPowerShell(t)
	out, code := runIn(t, ps, `Write-Output "héllo ""quoted"" 'single' $(1+1)"`)
	assert.Equal(t, 0, code)
	assert.Equal(t, `héllo "quoted" 'single' 2`, strings.TrimSpace(out))

	_, code = runIn(t, ps, "exit 7")
	assert.Equal(t, 7, code)

	native := "sh -c 'exit 3'"
	if goruntime.GOOS == "windows" {
		native = "cmd.exe /c exit 3"
	}
	out, code = runIn(t, ps, native)
	if !assert.Equal(t, 3, code, "a native command's exit code: %s", out) {
		seen, _ := runIn(t, ps, native+"\n\"ok=[$?] lastexitcode=[$LASTEXITCODE] version=[$($PSVersionTable.PSVersion)]\"")
		t.Logf("PowerShell saw: %s", seen)
	}

	_, code = runIn(t, ps, "Get-Item ./does-not-exist")
	assert.Equal(t, 1, code, "a failed cmdlet")

	_, code = runIn(t, ps, "Get-Item ./does-not-exist; Write-Output fine")
	assert.Equal(t, 0, code, "the last command decides, as in bash")
}

// The user's ! commands run in the workspace's shell; bash by default,
// falling back to sh.
func TestUserCommandIn(t *testing.T) {
	cmd := UserCommandIn(context.Background(), bashShell, t.TempDir(), "echo hi")
	assert.Contains(t, []string{"bash", "sh"}, cmd.Args[0], "the fallback stays")
	assert.Equal(t, []string{"-c", "echo hi"}, cmd.Args[1:])

	ps := CommandShell{Kind: ShellPowerShell, Path: "pwsh"}
	cmd = UserCommandIn(context.Background(), ps, "/w", "Get-ChildItem")
	assert.Equal(t, "/w", cmd.Dir)
	assert.Contains(t, decodePowerShell(t, cmd.Args[len(cmd.Args)-1]), "Get-ChildItem")

	cmd = UserCommandIn(context.Background(), CommandShell{Kind: ShellCmd, Path: "cmd.exe"}, "/w", "dir")
	assert.Equal(t, []string{"cmd.exe", "/d", "/s", "/c", "dir"}, cmd.Args)

	wslSh := CommandShell{Kind: ShellWSL, Path: `C:\Windows\System32\wsl.exe`, Name: "WSL"}
	cmd = UserCommandIn(context.Background(), wslSh, `C:\work\repo`, "ls -la")
	assert.Equal(t, `C:\work\repo`, cmd.Dir)
	assert.Equal(t, []string{`C:\Windows\System32\wsl.exe`, "--cd", `C:\work\repo`, "--exec", "bash", "-c", "ls -la"}, cmd.Args)

	cmd = UserCommandIn(context.Background(), wslSh, testWSLRepoUNC, "ls -la")
	assert.Empty(t, cmd.Dir, "UNC dir must not be set on exec.Cmd.Dir for WSL")
	assert.Equal(t, []string{`C:\Windows\System32\wsl.exe`, "-d", "Ubuntu-24.04", "--cd", "/home/ryan/repo", "--exec", "bash", "-c", "ls -la"}, cmd.Args)
}

// A sandbox whose platform readies each process (Windows' token) does so
// for every command, and releases it once the command ends.
func TestSandboxPreparesEachCommand(t *testing.T) {
	wasWrap, wasPrep := platformSandbox, platformPrepare
	t.Cleanup(func() { platformSandbox, platformPrepare = wasWrap, wasPrep })
	platformSandbox = func(OSSandboxSpec) (sandboxWrapper, error) { return prefixWrapper(), nil }
	var prepared, released int
	platformPrepare = func(OSSandboxSpec) func(*exec.Cmd) (func(), error) {
		return func(*exec.Cmd) (func(), error) {
			prepared++
			return func() { released++ }, nil
		}
	}
	osb, err := NewOSSandbox(OSSandboxSpec{Mode: SandboxRequired})
	require.NoError(t, err)
	env := &ExecEnv{Sandbox: osb}
	if goruntime.GOOS == "windows" {
		env.Shell = CommandShell{Kind: ShellCmd, Path: "cmd.exe"}
	}
	cmd, err := env.shellCommand(context.Background(), "exit 0")
	require.NoError(t, err)
	require.NoError(t, cmd.Run())
	assert.Equal(t, 1, prepared)
	assert.Equal(t, 1, released, "released when it ended")

	unsandboxed := *env
	unsandboxed.Sandbox = nil
	_, err = unsandboxed.shellCommand(context.Background(), "exit 0")
	require.NoError(t, err)
	assert.Equal(t, 1, prepared, "not without the sandbox")

	platformPrepare = func(OSSandboxSpec) func(*exec.Cmd) (func(), error) {
		return func(*exec.Cmd) (func(), error) { return nil, errors.New("no token") }
	}
	osb, err = NewOSSandbox(OSSandboxSpec{Mode: SandboxRequired})
	require.NoError(t, err)
	_, err = (&ExecEnv{Sandbox: osb}).shellCommand(context.Background(), "exit 0")
	assert.ErrorContains(t, err, "sandboxing the command: no token")
}

// The policy reads commands in its shell's syntax: PowerShell's aliases
// and blocks for PowerShell; cmd's not at all, so its commands always ask.
func TestCommandPolicyFollowsTheShell(t *testing.T) {
	ps, err := NewCommandPolicy(CommandPolicyConfig{Deny: []string{"Remove-Item"}, AutoApprove: []string{"git status"}, Shell: ShellPowerShell})
	require.NoError(t, err)
	assert.Equal(t, VerdictDeny, ps.Evaluate("Get-ChildItem | ForEach-Object { del $_ }").Verdict)
	assert.Equal(t, VerdictAutoApprove, ps.Evaluate("git status").Verdict)
	d := ps.Evaluate(`Write-Output 'unterminated`)
	assert.Equal(t, VerdictDeny, d.Verdict, "a deny rule can't be checked")
	assert.Contains(t, d.Reason, "Invoke-Expression", "PowerShell's hint")

	bash, err := NewCommandPolicy(CommandPolicyConfig{Deny: []string{"rm"}})
	require.NoError(t, err)
	assert.Equal(t, VerdictDeny, bash.Evaluate("ls | xargs rm").Verdict)
	assert.Contains(t, bash.Evaluate(`echo "unterminated`).Reason, "heredoc", "bash's hint")

	cmd, err := NewCommandPolicy(CommandPolicyConfig{AutoApprove: []string{"dir"}, Shell: ShellCmd})
	require.NoError(t, err)
	d = cmd.Evaluate("dir")
	assert.Equal(t, VerdictNeedsApproval, d.Verdict)
	assert.True(t, d.MustAsk)
	assert.Contains(t, d.Reason, "cmd's syntax isn't checked")

	// Implements: SEC-08 — ShellWSL runs Linux bash and uses POSIX bash AST evaluation.
	wslPol, err := NewCommandPolicy(CommandPolicyConfig{Deny: []string{"rm"}, AutoApprove: []string{"git status"}, Shell: ShellWSL})
	require.NoError(t, err)
	assert.Equal(t, VerdictDeny, wslPol.Evaluate("ls | xargs rm").Verdict)
	assert.Equal(t, VerdictAutoApprove, wslPol.Evaluate("git status").Verdict)
	assert.Contains(t, wslPol.Evaluate(`echo "unterminated`).Reason, "heredoc", "WSL uses bash's parse hint")
}

// Implements: DESK-07, SRV-06
func TestRegistryRunSandboxed(t *testing.T) {
	dir := t.TempDir()
	r := &Registry{exec: &ExecEnv{Dir: dir}}

	out, err := r.RunSandboxed(context.Background(), "", "   ")
	require.NoError(t, err)
	assert.Empty(t, out)

	out, err = r.RunSandboxed(context.Background(), dir, "echo hello-sandbox")
	require.NoError(t, err)
	assert.Equal(t, "hello-sandbox", strings.TrimSpace(out))

	out, err = r.RunSandboxed(context.Background(), dir, "echo boom >&2; exit 2")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "boom")
	assert.Contains(t, out, "boom")

	out, err = r.RunSandboxed(context.Background(), dir, "exit 3")
	require.Error(t, err)
	assert.Empty(t, out)

	// Sandbox prep failure propagates cleanly.
	wasWrap, wasPrep := platformSandbox, platformPrepare
	t.Cleanup(func() { platformSandbox, platformPrepare = wasWrap, wasPrep })
	platformSandbox = func(OSSandboxSpec) (sandboxWrapper, error) { return prefixWrapper(), nil }
	platformPrepare = func(OSSandboxSpec) func(*exec.Cmd) (func(), error) {
		return func(*exec.Cmd) (func(), error) { return nil, errors.New("prep-fail") }
	}
	osb, err := NewOSSandbox(OSSandboxSpec{Mode: SandboxRequired})
	require.NoError(t, err)
	rFail := &Registry{exec: &ExecEnv{Dir: dir, Sandbox: osb}}
	_, err = rFail.RunSandboxed(context.Background(), dir, "echo hi")
	assert.ErrorContains(t, err, "prep-fail")
}

// withShellSeams replaces cmdshell's OS, lookup, fileExists, and findWSLExe
// seams for deterministic cross-platform tests.
func withShellSeams(t *testing.T, goos string, lookup map[string]string, existingFiles []string, wslPath string, wslErr error) {
	t.Helper()
	wasOS, wasLook, wasExists, wasFindWSL := shellGOOS, lookPath, fileExists, findWSLExe
	t.Cleanup(func() {
		shellGOOS, lookPath, fileExists, findWSLExe = wasOS, wasLook, wasExists, wasFindWSL
	})
	shellGOOS = goos
	lookPath = func(name string) (string, error) {
		if p, ok := lookup[name]; ok {
			return p, nil
		}
		return "", exec.ErrNotFound
	}
	existSet := make(map[string]bool, len(existingFiles))
	for _, f := range existingFiles {
		existSet[strings.ToLower(f)] = true
	}
	fileExists = func(p string) bool {
		return existSet[strings.ToLower(p)]
	}
	findWSLExe = func(func(string) (string, error)) (string, error) {
		if wslErr != nil {
			return "", wslErr
		}
		return wslPath, nil
	}
}

// Implements: SEC-08
func TestResolveCommandShellWSL(t *testing.T) {
	const wslExe = `C:\Windows\System32\wsl.exe`

	t.Run("valid specs", func(t *testing.T) {
		cases := []struct {
			setting string
			want    CommandShell
		}{
			{
				setting: "wsl",
				want:    CommandShell{Kind: ShellWSL, Path: wslExe, Distro: "", Name: "WSL"},
			},
			{
				setting: "wsl.exe",
				want:    CommandShell{Kind: ShellWSL, Path: wslExe, Distro: "", Name: "WSL"},
			},
			{
				setting: "wsl:Ubuntu-24.04",
				want:    CommandShell{Kind: ShellWSL, Path: wslExe, Distro: "Ubuntu-24.04", Name: "WSL (Ubuntu-24.04)"},
			},
			{
				setting: "  WSL:Debian  ",
				want:    CommandShell{Kind: ShellWSL, Path: wslExe, Distro: "Debian", Name: "WSL (Debian)"},
			},
		}
		for _, tc := range cases {
			t.Run(tc.setting, func(t *testing.T) {
				withShellSeams(t, "windows", nil, nil, wslExe, nil)
				sh, err := ResolveCommandShell(tc.setting)
				require.NoError(t, err)
				assert.Equal(t, tc.want, sh)
			})
		}
	})

	t.Run("explicit wsl.exe path resolves to ShellWSL", func(t *testing.T) {
		withShellSeams(t, "windows", map[string]string{wslExe: wslExe}, nil, "", exec.ErrNotFound)
		sh, err := ResolveCommandShell(wslExe)
		require.NoError(t, err)
		assert.Equal(t, CommandShell{Kind: ShellWSL, Path: wslExe, Name: "WSL"}, sh)
	})

	t.Run("missing wsl.exe", func(t *testing.T) {
		withShellSeams(t, "windows", nil, nil, "", exec.ErrNotFound)
		_, err := ResolveCommandShell("wsl")
		assert.ErrorIs(t, err, exec.ErrNotFound)
	})

	t.Run("invalid distro rejected and error lists wsl", func(t *testing.T) {
		for _, bad := range []string{"wsl:Ubuntu --user root", "wsl:--exec", "wsl:..", "wsl:", "wsl:foo/bash", "wsl:foo/wsl.exe", "WSL:bad/pwsh.exe"} {
			t.Run(bad, func(t *testing.T) {
				withShellSeams(t, "windows", map[string]string{bad: bad}, nil, wslExe, nil)
				_, err := ResolveCommandShell(bad)
				require.Error(t, err)
				assert.ErrorContains(t, err, "wsl, wsl:<distro>")
			})
		}
	})
}

func TestResolveCommandShellWindowsLegacyBash(t *testing.T) {
	const legacyBash = `C:\Windows\System32\bash.exe`
	const gitBinBash = `C:\Program Files\Git\bin\bash.exe`
	const gitUsrBash = `C:\Program Files\Git\usr\bin\bash.exe`

	t.Run("prefers Git bin bash over legacy System32 bash", func(t *testing.T) {
		withShellSeams(t, "windows", map[string]string{"bash": legacyBash}, []string{gitBinBash}, "", nil)
		sh, err := ResolveCommandShell("bash")
		require.NoError(t, err)
		assert.Equal(t, CommandShell{Kind: ShellBash, Path: gitBinBash, Name: "bash"}, sh)
	})

	t.Run("falls back to Git usr/bin bash", func(t *testing.T) {
		withShellSeams(t, "windows", map[string]string{"bash": legacyBash}, []string{gitUsrBash}, "", nil)
		sh, err := ResolveCommandShell("bash")
		require.NoError(t, err)
		assert.Equal(t, CommandShell{Kind: ShellBash, Path: gitUsrBash, Name: "bash"}, sh)
	})

	t.Run("errors cleanly when only legacy System32 bash exists", func(t *testing.T) {
		withShellSeams(t, "windows", map[string]string{"bash": legacyBash}, nil, "", nil)
		_, err := ResolveCommandShell("bash")
		require.Error(t, err)
		assert.ErrorContains(t, err, "legacy WSL launcher")
		assert.ErrorContains(t, err, `tools.command_shell = "wsl"`)
		assert.ErrorContains(t, err, "Git Bash")
	})

	t.Run("keeps non-System32 bash on PATH", func(t *testing.T) {
		withShellSeams(t, "windows", map[string]string{"bash": gitBinBash}, nil, "", nil)
		sh, err := ResolveCommandShell("bash")
		require.NoError(t, err)
		assert.Equal(t, gitBinBash, sh.Path)
	})
}

// Implements: SEC-08
func TestCommandShellArgvInDirWSL(t *testing.T) {
	const wslExe = `C:\Windows\System32\wsl.exe`

	cases := []struct {
		name  string
		shell CommandShell
		dir   string
		cmd   string
		want  []string
	}{
		{
			name:  "default distro no dir",
			shell: CommandShell{Kind: ShellWSL, Path: wslExe},
			dir:   "",
			cmd:   "echo hi",
			want:  []string{wslExe, "--exec", "bash", "-c", "echo hi"},
		},
		{
			name:  "named distro no dir",
			shell: CommandShell{Kind: ShellWSL, Path: wslExe, Distro: "Ubuntu-24.04"},
			dir:   "",
			cmd:   "echo hi",
			want:  []string{wslExe, "-d", "Ubuntu-24.04", "--exec", "bash", "-c", "echo hi"},
		},
		{
			name:  "default distro Windows drive dir",
			shell: CommandShell{Kind: ShellWSL, Path: wslExe},
			dir:   `C:\Users\ryan\repo`,
			cmd:   "pwd",
			want:  []string{wslExe, "--cd", `C:\Users\ryan\repo`, "--exec", "bash", "-c", "pwd"},
		},
		{
			name:  "named distro Windows drive dir",
			shell: CommandShell{Kind: ShellWSL, Path: wslExe, Distro: "Ubuntu-24.04"},
			dir:   `C:\Users\ryan\repo`,
			cmd:   "pwd",
			want:  []string{wslExe, "-d", "Ubuntu-24.04", "--cd", `C:\Users\ryan\repo`, "--exec", "bash", "-c", "pwd"},
		},
		{
			name:  "default distro UNC WSL dir extracts distro and Linux path",
			shell: CommandShell{Kind: ShellWSL, Path: wslExe},
			dir:   testWSLRepoUNC,
			cmd:   "pwd",
			want:  []string{wslExe, "-d", "Ubuntu-24.04", "--cd", "/home/ryan/repo", "--exec", "bash", "-c", "pwd"},
		},
		{
			name:  "explicit distro overrides UNC WSL dir distro",
			shell: CommandShell{Kind: ShellWSL, Path: wslExe, Distro: "Debian"},
			dir:   `\\wsl$\Ubuntu\home\ryan\repo`,
			cmd:   "pwd",
			want:  []string{wslExe, "-d", "Debian", "--cd", "/home/ryan/repo", "--exec", "bash", "-c", "pwd"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, tc.shell.argvInDir(tc.dir, tc.cmd))
		})
	}
}

func TestExecEnvShellCommandInDirWSL(t *testing.T) {
	const wslExe = `C:\Windows\System32\wsl.exe`

	t.Run("local dir sets cmd.Dir and --cd", func(t *testing.T) {
		env := &ExecEnv{
			Dir:   `C:\Users\ryan\repo`,
			Shell: CommandShell{Kind: ShellWSL, Path: wslExe, Distro: "Ubuntu"},
		}
		cmd, err := env.shellCommandInDir(context.Background(), `C:\Users\ryan\repo\sub`, "pwd")
		require.NoError(t, err)
		defer cmd.abandon()
		assert.Equal(t, `C:\Users\ryan\repo\sub`, cmd.Dir)
		assert.Contains(t, cmd.Args, "--cd")
		assert.Contains(t, cmd.Args, `C:\Users\ryan\repo\sub`)
	})

	t.Run("UNC WSL dir clears cmd.Dir and uses Linux --cd", func(t *testing.T) {
		env := &ExecEnv{
			Dir:   testWSLRepoUNC,
			Shell: CommandShell{Kind: ShellWSL, Path: wslExe},
		}
		cmd, err := env.shellCommandInDir(context.Background(), "", "pwd")
		require.NoError(t, err)
		defer cmd.abandon()
		assert.Empty(t, cmd.Dir)
		assert.Contains(t, cmd.Args, "-d")
		assert.Contains(t, cmd.Args, "Ubuntu-24.04")
		assert.Contains(t, cmd.Args, "--cd")
		assert.Contains(t, cmd.Args, "/home/ryan/repo")
	})
}
