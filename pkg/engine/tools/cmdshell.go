// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package tools

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"unicode/utf16"

	"github.com/retail-cortex/blitz/pkg/wsl"
)

// Shell kinds: how a command line is handed to the shell, and which
// syntax the command policy reads it in.
const (
	ShellBash       = "bash"
	ShellPowerShell = "powershell"
	ShellCmd        = "cmd"
	// ShellWSL runs commands in Linux bash inside Windows Subsystem for Linux
	// (Implements: SEC-08).
	ShellWSL = "wsl"
)

// CommandShell is the shell the agent's commands, background processes
// and hooks run in: bash on macOS and Linux, PowerShell on Windows, unless
// tools.command_shell says otherwise.
type CommandShell struct {
	// Kind is ShellBash, ShellPowerShell, ShellCmd, or ShellWSL.
	Kind string
	// Path is the executable, as found on the PATH or set.
	Path string
	// Distro is the WSL distribution name when Kind == ShellWSL (empty for
	// the default WSL distribution).
	Distro string
	// Name is the shell as the model is told it.
	Name string
}

// bashShell is the shell where none is chosen: bash, by name.
var bashShell = CommandShell{Kind: ShellBash, Path: "bash", Name: "bash"}

// Testability seams for executable lookup, OS, filesystem, and wsl.exe lookup.
var (
	lookPath   = exec.LookPath
	shellGOOS  = goruntime.GOOS
	fileExists = isExistingFile
	findWSLExe = wsl.FindExe
)

func isExistingFile(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}

// gitBashCandidates are standard Git Bash install locations on Windows, used
// when bare "bash" resolves to the legacy System32\bash.exe WSL launcher.
var gitBashCandidates = []string{
	`C:\Program Files\Git\bin\bash.exe`,
	`C:\Program Files\Git\usr\bin\bash.exe`,
}

func findGitBash() string {
	for _, c := range gitBashCandidates {
		if fileExists(c) {
			return c
		}
	}
	return ""
}

// ResolveCommandShell is the shell setting names (tools.command_shell):
// "" for the platform's (bash; on Windows pwsh, else Windows PowerShell),
// "bash", "sh", "pwsh", "powershell", "cmd", "wsl", "wsl:<distro>", or an
// executable's path, whose name says which of them it is.
func ResolveCommandShell(setting string) (CommandShell, error) {
	setting = strings.TrimSpace(setting)
	if setting == "" {
		return resolveDefaultCommandShell()
	}
	if sh, ok, err := resolveWSLCommandShell(setting); ok || err != nil {
		return sh, err
	}
	sh, err := shellByBaseName(setting)
	if err != nil {
		return CommandShell{}, err
	}
	p, err := lookPath(setting)
	if err != nil {
		return CommandShell{}, fmt.Errorf("tools.command_shell %q: %w", setting, err)
	}
	p, err = resolveWindowsBashPath(setting, p)
	if err != nil {
		return CommandShell{}, err
	}
	sh.Path = p
	return sh, nil
}

func resolveDefaultCommandShell() (CommandShell, error) {
	if shellGOOS != "windows" {
		return bashShell, nil
	}
	if p, err := lookPath("pwsh"); err == nil {
		return CommandShell{Kind: ShellPowerShell, Path: p, Name: "PowerShell 7 (pwsh)"}, nil
	}
	if p, err := lookPath("powershell"); err == nil {
		return CommandShell{Kind: ShellPowerShell, Path: p, Name: "Windows PowerShell"}, nil
	}
	return CommandShell{}, fmt.Errorf("neither pwsh nor powershell is on the PATH: install PowerShell 7, or set tools.command_shell")
}

func resolveWSLCommandShell(setting string) (CommandShell, bool, error) {
	distro, ok := wsl.ParseSpec(setting)
	if !ok {
		if len(setting) >= 4 && strings.EqualFold(setting[:4], "wsl:") {
			return CommandShell{}, true, fmt.Errorf("tools.command_shell %q: invalid WSL distro name (use wsl, wsl:<distro>, or the path of one)", setting)
		}
		return CommandShell{}, false, nil
	}
	p, err := findWSLExe(lookPath)
	if err != nil {
		return CommandShell{}, true, fmt.Errorf("tools.command_shell %q: %w", setting, err)
	}
	name := "WSL"
	if distro != "" {
		name = "WSL (" + distro + ")"
	}
	return CommandShell{Kind: ShellWSL, Path: p, Distro: distro, Name: name}, true, nil
}

func shellByBaseName(setting string) (CommandShell, error) {
	base := strings.ToLower(filepath.Base(strings.ReplaceAll(setting, `\`, "/")))
	base = strings.TrimSuffix(base, ".exe")
	switch base {
	case "bash", "sh", "zsh":
		return CommandShell{Kind: ShellBash, Name: base}, nil
	case "pwsh":
		return CommandShell{Kind: ShellPowerShell, Name: "PowerShell 7 (pwsh)"}, nil
	case "powershell":
		return CommandShell{Kind: ShellPowerShell, Name: "Windows PowerShell"}, nil
	case "cmd":
		return CommandShell{Kind: ShellCmd, Name: "cmd"}, nil
	case "wsl":
		return CommandShell{Kind: ShellWSL, Name: "WSL"}, nil
	default:
		return CommandShell{}, fmt.Errorf("tools.command_shell %q: use bash, sh, pwsh, powershell, cmd, wsl, wsl:<distro>, or the path of one", setting)
	}
}

func resolveWindowsBashPath(setting, resolved string) (string, error) {
	if shellGOOS != "windows" || (!strings.EqualFold(setting, "bash") && !strings.EqualFold(setting, "bash.exe")) {
		return resolved, nil
	}
	norm := strings.ToLower(strings.ReplaceAll(resolved, "/", `\`))
	if !strings.HasSuffix(norm, `\system32\bash.exe`) {
		return resolved, nil
	}
	if gb := findGitBash(); gb != "" {
		return gb, nil
	}
	return "", fmt.Errorf("tools.command_shell %q resolved to %s, which is the legacy WSL launcher; set tools.command_shell = \"wsl\" (or \"wsl:<distro>\") or install Git Bash", setting, resolved)
}

// orDefault is s, or bash when none was chosen (an ExecEnv made without
// one).
func (s CommandShell) orDefault() CommandShell {
	if s.Kind == "" {
		return bashShell
	}
	return s
}

// powerShellPrelude makes PowerShell's output UTF-8 and quiet, and its exit
// code the command's: Windows PowerShell exits 1 for any failure, and
// neither says a native command's own code unless told. The encoding is
// set only in FullLanguage mode: PowerShell under the sandbox's restricted
// token runs in ConstrainedLanguage mode, which refuses it.
const (
	powerShellPrelude  = "$ProgressPreference = 'SilentlyContinue'\nif ($ExecutionContext.SessionState.LanguageMode -eq 'FullLanguage') { [Console]::OutputEncoding = [System.Text.Encoding]::UTF8; $OutputEncoding = [System.Text.Encoding]::UTF8 }\n"
	powerShellPostlude = "\n$blitzOK = $?\nif ($LASTEXITCODE) { exit $LASTEXITCODE }\nif (-not $blitzOK) { exit 1 }\n"
)

// argv is the command line running command in s. PowerShell gets it
// encoded, so no quoting of Windows' command line can change it.
func (s CommandShell) argv(command string) []string {
	return s.argvInDir("", command)
}

// argvInDir is the command line running command in s with dir as the working
// directory. For ShellWSL, dir is passed via wsl.exe --cd (translating UNC
// \\wsl.localhost\<distro>\... paths to their Linux path and inferring -d when
// s.Distro is empty); other shells rely on exec.Cmd.Dir.
func (s CommandShell) argvInDir(dir, command string) []string {
	s = s.orDefault()
	switch s.Kind {
	case ShellPowerShell:
		args := []string{s.Path, "-NoLogo", "-NoProfile", "-NonInteractive"}
		if shellGOOS == "windows" {
			args = append(args, "-ExecutionPolicy", "Bypass")
		}
		return append(args, "-EncodedCommand", encodePowerShell(powerShellPrelude+command+powerShellPostlude))
	case ShellCmd:
		return []string{s.Path, "/d", "/s", "/c", command}
	case ShellWSL:
		args := []string{s.Path}
		distro := s.Distro
		targetDir := dir
		if dir != "" {
			if wslDir, dirDistro, ok := wsl.ToWSLPath(dir); ok && dirDistro != "" {
				targetDir = wslDir
				if distro == "" {
					distro = dirDistro
				}
			}
		}
		if distro != "" {
			args = append(args, "-d", distro)
		}
		if targetDir != "" {
			args = append(args, "--cd", targetDir)
		}
		return append(args, "--exec", "bash", "-c", command)
	default:
		return []string{s.Path, "-c", command}
	}
}

// cmdLine is cmd's whole command line for command: cmd reads its own
// command line rather than its arguments, so it's given as typed.
func (s CommandShell) cmdLine(command string) string {
	return `"` + s.Path + `" /d /s /c "` + command + `"`
}

// encodePowerShell is script as -EncodedCommand takes it: base64 of its
// UTF-16LE bytes.
func encodePowerShell(script string) string {
	units := utf16.Encode([]rune(script))
	b := make([]byte, 2*len(units))
	for i, u := range units {
		binary.LittleEndian.PutUint16(b[2*i:], u)
	}
	return base64.StdEncoding.EncodeToString(b)
}

// Describe is what the model is told about the shell its commands run in.
func (s CommandShell) Describe() string {
	switch s = s.orDefault(); s.Kind {
	case ShellPowerShell:
		return "Commands run in " + s.Name + " on Windows: use PowerShell syntax (`;` or a new line between commands, `$env:NAME` for environment variables, `Get-Command <name>` to find an executable, `Get-ChildItem` to list files). Native tools (git, go, python, node, npm) run as usual."
	case ShellCmd:
		return "Commands run in cmd.exe on Windows: use cmd syntax (`&&` between commands, `%NAME%` for environment variables, `where <name>` to find an executable)."
	case ShellWSL:
		name := s.Name
		if name == "" {
			name = "WSL"
		}
		return "Commands run in Linux bash inside " + name + ": use Unix syntax (`&&` between commands, `$VAR` for environment variables, `command -v <name>` to find an executable; never `find` from / or the home folder). Windows drives are mounted at `/mnt/<drive>/`."
	default:
		return "To find an executable use `command -v <name>` or `which <name>`, never `find`: a search of / or the home folder is refused."
	}
}

// shellOf is the shell env runs commands in.
func shellOf(env *ExecEnv) CommandShell {
	if env == nil {
		return bashShell
	}
	return env.Shell.orDefault()
}

// isUNCPath reports whether p is a UNC path (\\server\... or //server/...).
func isUNCPath(p string) bool {
	return strings.HasPrefix(p, `\\`) || strings.HasPrefix(p, "//")
}

// shellCommand prepares command to run in the environment's shell under
// ctx in e.Dir, as command prepares an argv.
func (e *ExecEnv) shellCommand(ctx context.Context, command string) (*guardedCmd, error) {
	var dir string
	if e != nil {
		dir = e.Dir
	}
	return e.shellCommandInDir(ctx, dir, command)
}

// shellCommandInDir prepares command to run in the environment's shell under
// ctx with dir as its working directory. For ShellWSL, working directory
// selection is handed to wsl.exe via --cd and cmd.Dir is skipped for UNC paths
// (which can fail in Windows CreateProcess).
func (e *ExecEnv) shellCommandInDir(ctx context.Context, dir, command string) (*guardedCmd, error) {
	var sh CommandShell
	if e != nil {
		sh = e.Shell
		if dir == "" {
			dir = e.Dir
		}
	}
	sh = sh.orDefault()
	cmd, err := e.command(ctx, sh.argvInDir(dir, command))
	if err != nil {
		return nil, err
	}
	if sh.Kind == ShellCmd {
		setCmdLine(cmd.Cmd, sh.cmdLine(command))
	}
	if sh.Kind == ShellWSL && isUNCPath(dir) {
		cmd.Dir = ""
	} else if dir != "" {
		cmd.Dir = dir
	}
	return cmd, nil
}
