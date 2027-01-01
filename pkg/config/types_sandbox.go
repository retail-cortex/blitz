// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package config

import (
	"runtime"
	"slices"
	"strings"
)

// ToolsConfig configures shell execution, file operations, and permissions.
type ToolsConfig struct {
	// ShellTimeoutSeconds stops a shell command that runs longer than this.
	ShellTimeoutSeconds int `toml:"shell_timeout_seconds"`
	// CommandShell is the shell commands run in: unset, bash (on Windows,
	// PowerShell 7 if installed, else Windows PowerShell); else bash, sh,
	// zsh, pwsh, powershell, cmd, wsl, wsl:<distro>, or the path of one.
	CommandShell string `toml:"command_shell"`
	// TerminalShell is the shell interactive terminals open in: unset, the
	// platform default (on Windows, PowerShell 7 if installed, else Windows
	// PowerShell; on Unix, the user's login shell); else bash, sh, zsh,
	// pwsh, powershell, cmd, wsl, wsl:<distro>, or an executable path.
	TerminalShell string `toml:"terminal_shell"`
	// MaxFileSizeBytes is the largest file the file tools read or write.
	MaxFileSizeBytes int64 `toml:"max_file_size_bytes"`
	// WorkspaceDir is the workspace: the directory the tools work in (the
	// --dir flag, else the current directory).
	WorkspaceDir string `toml:"workspace_dir"`
	// ReadOnly, set by the service (never a setting), makes the workspace
	// read-only for the tools and the editor, saying why: a Viewer's clone
	// of an organization workspace (spec_053 EN-60).
	ReadOnly string `toml:"-"`
	// OrgWorkspace, set by the service (never a setting), is the
	// organization's ID for the workspace when it's one of its workspaces:
	// each model call carries it, so the service applies the workspace's
	// guardrails and limits (spec_053 EN-22).
	OrgWorkspace string `toml:"-"`
	// AutoApproveCommands runs shell commands without asking (the sandbox and
	// deny rules still apply).
	AutoApproveCommands bool `toml:"auto_approve_commands"`
	// UCToolsDir is where the Universal Constructor (helios) keeps the tools
	// it creates.
	UCToolsDir string `toml:"uc_tools_dir"`
	// ApprovalsFile stores "always allow" decisions.
	ApprovalsFile string `toml:"approvals_file"`
	// MaxParallel caps how many tool calls from one model response run at
	// once (0 = unlimited). Nested batches (sub-agents) get their own cap.
	MaxParallel int `toml:"max_parallel"`
	// MaxBackgroundAgents caps how many background tasks
	// (invoke_agent with background: true) run at once in a workspace.
	MaxBackgroundAgents int `toml:"max_background_agents"`
	// BackgroundAgentTimeout stops a background task that runs longer
	// (a Go duration such as "30m").
	BackgroundAgentTimeout string `toml:"background_agent_timeout"`
	// BackgroundAgentMaxTurns caps a background task's model calls, unless
	// its agent sets max_turns.
	BackgroundAgentMaxTurns int `toml:"background_agent_max_turns"`
	// BackgroundAgentMaxCostUSD stops a background task that has cost more
	// (0: no cap).
	BackgroundAgentMaxCostUSD float64 `toml:"background_agent_max_cost_usd"`
	// BackgroundProcessTimeout stops a background shell process that runs longer
	// (a Go duration such as "24h" or "1h"; default "24h").
	BackgroundProcessTimeout string `toml:"background_process_timeout"`
	// Provider lets models use their provider's own tools (web search, web
	// fetch, code execution) in place of Blitz's, where they have them
	// (spec_056 CA-80); false keeps Blitz's. Unset: on.
	Provider *bool `toml:"provider"`
	// Trash is where deleted files go (spec_029_files FIL-37a): "system"
	// (the default: the system's Trash, for the file tree's Delete and the
	// agent's delete_file) or "workspace" (the tree's to .blitz/trash, the
	// agent's for good, as before).
	Trash string `toml:"trash"`
}

// The tools.trash choices (FIL-37a).
const (
	TrashSystem    = "system"
	TrashWorkspace = "workspace"
)

// SystemTrash reports whether deleted files go to the system's Trash
// (tools.trash, "system" unless set "workspace").
func (t ToolsConfig) SystemTrash() bool { return !strings.EqualFold(t.Trash, TrashWorkspace) }

// ProviderToolsOn reports whether models may use their provider's own
// tools ([tools] provider, on unless set false).
func (t ToolsConfig) ProviderToolsOn() bool { return t.Provider == nil || *t.Provider }

// ProcessesConfig says when an agent's background process looks bad: the
// processes view, /processes and the tray flag it (spec_052_processes).
// Durations are Go durations ("2m"); unset or 0 keeps the default.
type ProcessesConfig struct {
	// CPUPercent of one core, kept up for BusyFor, flags it as busy
	// (default 90 for "2m").
	CPUPercent float64 `toml:"cpu_percent"`
	BusyFor    string  `toml:"busy_for"`
	// MemoryMB, or memory up by half within GrowthWindow, flags its memory
	// (default 2048, "10m").
	MemoryMB     int    `toml:"memory_mb"`
	GrowthWindow string `toml:"growth_window"`
	// LeftAfter without a turn in the session that started it flags it as
	// left running (default "2h").
	LeftAfter string `toml:"left_after"`
}

// PermissionsConfig lists permission rules. Deny wins over ask, ask over
// allow: an allow rule lets a matching action run without asking; an ask
// rule makes it ask even when a mode or a saved approval would let it
// through; a deny rule refuses it in every mode. (Unlike
// sandbox.commands.allow, which is an allow-list of the only commands
// that may run, permissions.allow only skips the question.)
//
// A workspace's rules add to the global ones (Merge).
type PermissionsConfig struct {
	// Allow rules let matching actions run without asking.
	Allow []string `toml:"allow"`
	// Ask rules make matching actions always ask.
	Ask []string `toml:"ask"`
	// Deny rules refuse matching actions in every mode.
	Deny []string `toml:"deny"`
	// ReadOnlyDefaults allows ReadOnlyCommands without asking (with
	// ReadOnlyGuards asking even so); nil means on. A workspace may set it
	// either way.
	ReadOnlyDefaults *bool `toml:"read_only_defaults"`
	// Auto configures the reviewer of the auto permission mode.
	Auto AutoReviewConfig `toml:"auto"`
}

// AutoReviewConfig is the reviewer model of the auto permission mode: it
// decides what would otherwise ask the user.
type AutoReviewConfig struct {
	// Model reviews the actions ("provider/model"); empty: the session's
	// model. A small, fast model is enough.
	Model string `toml:"model"`
	// Environment tells the reviewer what to trust: repositories, hosts
	// and paths the agent may use freely, and anything else it should
	// know.
	Environment string `toml:"environment"`
}

// ReadOnlyCommands are the commands that read and don't change anything,
// with any arguments: allowed without asking unless read_only_defaults is
// false. Commands that can write through an option (find -delete, sort -o,
// tree -o, git branch -D) or collide with mutating Unix/PowerShell commands
// (bare fc, find, where) aren't among them; a redirection to a file always
// asks.
var ReadOnlyCommands = []string{
	"ls", "pwd", "cat", "head", "tail", "wc", "stat", "du", "df", "which", "grep", "rg", "diff",
	"git status", "git log", "git show", "git diff", "git blame", "git rev-parse",
	"dir", "type", "findstr", "where.exe",
	"Get-ChildItem", "Get-Content", "Get-Location", "Get-Item", "Get-Command",
	"Select-String", "Measure-Object", "Compare-Object", "Test-Path", "Get-FileHash",
}

// ReadOnlyGuards are the options with which ReadOnlyCommands write a file
// or run another program: with read_only_defaults on, they ask even so.
var ReadOnlyGuards = []string{"re:git .*--(output|ext-diff).*", "re:rg .*--pre.*"}

// ReadOnlyGuardLabels say what ReadOnlyGuards cover, for people.
var ReadOnlyGuardLabels = []string{"git … --output", "git … --ext-diff", "rg … --pre"}

// DefaultsOn reports whether the built-in read-only rules apply.
func (p PermissionsConfig) DefaultsOn() bool { return p.ReadOnlyDefaults == nil || *p.ReadOnlyDefaults }

// Merge adds a workspace's rules to these, without repeats; the
// workspace's read_only_defaults, if set, wins.
func (p PermissionsConfig) Merge(ws PermissionsConfig) PermissionsConfig {
	union := func(a, b []string) []string {
		out := slices.Clone(a)
		for _, r := range b {
			if !slices.Contains(out, r) {
				out = append(out, r)
			}
		}
		return out
	}
	out := PermissionsConfig{Allow: union(p.Allow, ws.Allow), Ask: union(p.Ask, ws.Ask), Deny: union(p.Deny, ws.Deny), ReadOnlyDefaults: p.ReadOnlyDefaults, Auto: p.Auto}
	if ws.ReadOnlyDefaults != nil {
		out.ReadOnlyDefaults = ws.ReadOnlyDefaults
	}
	if ws.Auto.Model != "" {
		out.Auto.Model = ws.Auto.Model
	}
	if ws.Auto.Environment != "" {
		out.Auto.Environment = ws.Auto.Environment
	}
	return out
}

// SandboxConfig bounds what tools may touch.
//
// File tools are confined to the workspace plus AllowedPaths (read-write) and
// ReadOnlyPaths, minus BlockedPaths. Shell commands are checked against the
// command policy and, when Shell is "auto" or "required", run under the OS
// sandbox (macOS Seatbelt): writes are limited to the writable roots,
// ShellWritablePaths and temp/cache dirs, blocked paths can't be read, and
// network access follows AllowNetwork. HiddenPaths are kept from the model
// only: its file tools don't read them, and commands use them freely.
type SandboxConfig struct {
	// AllowedPaths are directories outside the workspace the file tools may
	// read and write. Workspace settings add to global AllowedPaths except
	// where ReadOnlyPaths claims the same canonical directory.
	AllowedPaths []string `toml:"allowed_paths"`
	// ReadOnlyPaths are directories outside the workspace the file tools may
	// read. Workspace settings add to global ReadOnlyPaths and take
	// precedence over AllowedPaths on canonical overlap.
	ReadOnlyPaths []string `toml:"read_only_paths"`
	// BlockedPaths (globs) are never read or written, by file tools or, in the
	// OS sandbox, by commands: the secret stores by default.
	BlockedPaths []string `toml:"blocked_paths"`
	// HiddenPaths (globs) are files whose contents the model never gets:
	// its file tools don't read them (they may create them), but commands
	// use them as any program does (a CA bundle for pip, a key for curl,
	// a .env for the app's tests). Private keys in command output are
	// masked either way.
	HiddenPaths []string `toml:"hidden_paths"`
	// ShellWritablePaths are directories sandboxed commands may also write
	// (caches).
	ShellWritablePaths []string `toml:"shell_writable_paths"`
	// Shell is auto, required or off: whether commands the model runs go
	// through the OS sandbox. "required" refuses to run them without it;
	// "auto" runs them unsandboxed then. Unset, it's "required" on Linux,
	// where a stock system often has no sandbox (DefaultShellMode).
	Shell string `toml:"shell"`
	// AllowNetwork lets sandboxed commands use the network.
	AllowNetwork bool `toml:"allow_network"`
	// ScrubEnv are environment variables (globs) withheld from commands the
	// model runs, so they can't read credentials.
	ScrubEnv []string `toml:"scrub_env"`
	// ShareADC gives commands the model runs a copy of Google's ADC
	// sign-in when a provider signs in with it (auth = "adc"), for code
	// that calls Google Cloud. Off, they can't reach it: ~/.config/gcloud
	// is blocked and GOOGLE_APPLICATION_CREDENTIALS withheld. A project
	// can't turn it on.
	ShareADC bool           `toml:"share_adc"`
	Commands CommandsConfig `toml:"commands"`
}

// DefaultShellMode is sandbox.shell when the settings don't set it:
// "required" on Linux, where a stock system often can't run the sandbox
// (Ubuntu restricts the user namespaces bubblewrap needs) and "auto" would
// run commands unsandboxed with only a note in doctor; "auto" elsewhere.
func DefaultShellMode() string {
	if runtime.GOOS == "linux" {
		return "required"
	}
	return "auto"
}

// CommandsConfig holds shell command patterns. Patterns match a whole simple
// command ("git status"); "*" matches anything and a trailing " *" also
// matches the bare command. Deny wins over Allow; if Allow is non-empty only
// matching commands may run; AutoApprove skips the approval prompt.
type CommandsConfig struct {
	// Allow, when set, is the only commands that may run.
	Allow []string `toml:"allow"`
	// Deny are commands that never run, approved or not.
	Deny []string `toml:"deny"`
	// AutoApprove are commands that run without asking.
	AutoApprove []string `toml:"auto_approve"`
}

// DefaultBlockedPaths are the secret stores that neither tools nor the
// commands the model runs read or write: Blitz's own settings, which hold
// its keys, and the credentials of the tools people sign in with.
var DefaultBlockedPaths = []string{
	"~/.blitz/.env.toml", "~/.blitz/.env.*.toml", "~/.blitz/workspaces/*/.env.toml", "~/.blitz/workspaces/*/.env.*.toml",
	"~/.ssh", "~/.aws", "~/.gnupg", "~/.config/gcloud", "~/.azure", "~/.kube",
	"~/.docker/config.json", "~/.netrc",
}

// DefaultHiddenPaths are files whose contents the model never gets, by
// name wherever they are: keys, certificates and .env files. Commands
// still use them (the system's CA bundle is a .pem; a fetched archive may
// hold a .env).
var DefaultHiddenPaths = []string{
	".env", ".env.local", ".env.*.local",
	"*.pem", "*.key", "*.p12", "id_rsa*", "id_ecdsa*", "id_ed25519*",
}

// DefaultScrubEnv are environment variables withheld from commands the model
// runs, so they can't read Blitz's own credentials.
var DefaultScrubEnv = []string{
	"*_API_KEY", "*_API_TOKEN", "*_SECRET", "*_SECRET_KEY", "*_ACCESS_KEY",
	"AWS_SESSION_TOKEN", "GOOGLE_APPLICATION_CREDENTIALS", "MODENV_*",
}

// DefaultDeniedCommands are refused regardless of approval.
var DefaultDeniedCommands = []string{
	"sudo *", "su *", "doas *",
	"shutdown *", "reboot *", "halt *", "mkfs *", "mkfs.*", "diskutil erase*",
}
