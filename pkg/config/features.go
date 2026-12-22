// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package config

import (
	"errors"
	"path/filepath"
	"regexp"
	"strconv"
	"time"
)

// UIConfig controls terminal presentation.
type UIConfig struct {
	// Style is the output style sessions start with: default, concise,
	// explanatory, or one in ~/.blitz/styles.
	Style string `toml:"style"`
	// Personality is how the root agent sounds (spec_064_personality
	// PER-20): default, a built-in (friendly, direct, mentor, cheerful,
	// calm, reviewer), or one in ~/.blitz/personalities.
	Personality string `toml:"personality"`
	Markdown    bool   `toml:"markdown"` // render model output as Markdown (TTY only)
	Spinner     bool   `toml:"spinner"`  // show progress while waiting (TTY only)
	// TerminalTitle shows the session's name in the terminal window title (TTY only).
	TerminalTitle bool   `toml:"terminal_title"`
	HistoryFile   string `toml:"history_file"` // REPL input history
	// HistorySize is how many REPL inputs the history keeps.
	HistorySize int    `toml:"history_size"`
	DiffLines   int    `toml:"diff_lines"`  // max diff lines shown in approval prompts
	Theme       string `toml:"theme"`       // glamour style: auto, dark, light, notty
	Locale      string `toml:"locale"`      // interface language, e.g. en-US, es, fr-CA
	LocalesDir  string `toml:"locales_dir"` // extra translation catalogs (*.json)
	// NotifyAfter makes a turn that runs longer than this many seconds tell
	// you when it ends, or when an approval or question waits (0: never).
	NotifyAfter int `toml:"notify_after"`
	// Notify is how the terminal tells you: both (bell and desktop
	// notification), bell, desktop or off.
	Notify string `toml:"notify"`
	// TaskAlerts is how a workflow's human task reaches you when no app
	// window is open: "notify" (a notification that opens the task's small
	// window), "open" (the window opens at once) or "off".
	TaskAlerts string `toml:"task_alerts"`
	// StatusLine is the line shown above each prompt: "default" (model,
	// mode, context, cost), a shell command that reads the session's state
	// as JSON and prints the line, or "" for none.
	StatusLine string `toml:"status_line"`
	// Editor is how the prompt edits: emacs (the default) or vim.
	Editor string `toml:"editor"`
	// Banner is what the interactive CLI shows when it starts: "full" (the
	// Blitz wordmark, then the workspace, agent, model and mode), "compact"
	// (one line, then the same) or "off" (spec_067_cli_parity CLP-02).
	Banner string `toml:"banner"`
	// Keybindings is the file that rebinds the REPL's keys.
	Keybindings string `toml:"keybindings"`
}

// MemoryConfig controls project instruction files loaded into the prompt.
type MemoryConfig struct {
	// Enabled loads project instruction files (BLITZ.md, AGENTS.md) into the
	// prompt.
	Enabled  bool     `toml:"enabled"`
	Files    []string `toml:"files"`     // names searched from the workspace up to the repo root
	Global   string   `toml:"global"`    // user-wide instructions file
	MaxBytes int      `toml:"max_bytes"` // per file
	// LocalFiles are personal instruction files (not to be committed),
	// loaded after Files in each directory.
	LocalFiles []string `toml:"local_files"`
	// RuleDirs hold rule files (*.md), relative to each directory from the
	// repo root to the workspace; a rule with frontmatter "paths" applies
	// only to matching files. GlobalRules is the user's own rule directory.
	RuleDirs    []string `toml:"rule_dirs"`
	GlobalRules string   `toml:"global_rules"`
	// Auto lets the agent save notes across sessions with its remember
	// tool, loaded into its instructions (nil: on).
	Auto *bool `toml:"auto"`
	// Summaries keeps where each session left off, for later sessions to
	// pick up (nil: on; off when Auto is).
	Summaries *bool `toml:"summaries"`
}

// AutoOn reports whether the agent keeps notes (memory.auto).
func (m MemoryConfig) AutoOn() bool { return m.Auto == nil || *m.Auto }

// SummariesOn reports whether session summaries are kept
// (memory.summaries, and memory.auto).
func (m MemoryConfig) SummariesOn() bool { return m.AutoOn() && (m.Summaries == nil || *m.Summaries) }

// ContextConfig controls conversation compaction.
type ContextConfig struct {
	// Compaction summarises older history once a prompt reaches
	// TokenThreshold tokens, keeping the RetainEvents most recent events raw.
	Compaction     bool `toml:"compaction"`
	TokenThreshold int  `toml:"token_threshold"`
	RetainEvents   int  `toml:"retain_events"`
}

// DefaultTokenThreshold is token_threshold's default. Left at it, a
// conversation is compacted at its model's own point instead: its context
// window less its maximum output, less 10% (spec_056 CA-110).
const DefaultTokenThreshold = 120_000

// AuditConfig controls the append-only audit log.
type AuditConfig struct {
	// Enabled records every approval and tool action in the audit log.
	Enabled bool `toml:"enabled"`
	// Dir is where the audit log is kept (owner-only).
	Dir string `toml:"dir"`
}

// LogConfig controls the diagnostic log (<dir>/blitz-YYYY-MM-DD.jsonl).
// Secrets are masked before writing, as in the audit log.
type LogConfig struct {
	Level      string `toml:"level"`       // debug, info, warn, error, or off
	Dir        string `toml:"dir"`         // owner-only
	RetainDays int    `toml:"retain_days"` // older log files are deleted (0 = keep)
	// Levels sets a level per logger, by dotted name ("gateway",
	// "gateway.token"), over Level: a logger takes its most specific
	// name's, as log4j's do. BLITZ_LOG_LEVELS adds to it.
	Levels map[string]string `toml:"levels"`
}

// TelemetryConfig controls OpenTelemetry trace and log export over OTLP/HTTP.
// It is off by default; BLITZ_TELEMETRY=1 also turns it on. Standard
// OTEL_EXPORTER_OTLP_* variables (headers, timeouts) apply.
type TelemetryConfig struct {
	// Enabled exports traces and logs over OTLP/HTTP.
	Enabled bool `toml:"enabled"`
	// Endpoint is the collector's base URL, e.g. http://localhost:4318.
	// Empty uses OTEL_EXPORTER_OTLP_ENDPOINT, then the OTLP default.
	Endpoint string `toml:"endpoint"`
	// CaptureContent exports prompts, model replies, tool arguments and tool
	// results (secrets masked). Off, spans carry only names, timings, token
	// counts and outcomes.
	CaptureContent bool `toml:"capture_content"`
}

// UsageConfig is whether Blitz counts its install as active
// (spec_054_active_installs).
type UsageConfig struct {
	// Count sends a daily ping on a day Blitz is used, which counts the
	// install as active (a random ID, the day, the front end, the version
	// and the platform); false sends nothing. On by default (AI-30).
	Count bool `toml:"count"`
}

// EnterpriseConfig is the organization's service (spec_053_enterprise).
type EnterpriseConfig struct {
	// URL is the service's address, such as https://blitz.acme.com; empty
	// for none. Set it with Settings › Providers › Organization or blitz enterprise
	// connect.
	URL string `toml:"url"`
	// WorkspacesDir is where the organization's workspaces are cloned,
	// each in <workspaces_dir>/<organization>/<handle>; ~/Blitz when unset.
	WorkspacesDir string `toml:"workspaces_dir"`
	// Managed says the machine-wide settings set URL (EN-10): the person
	// can't change or remove it.
	Managed bool `toml:"-"`
}

// SetEnterpriseURL sets [enterprise] url in the global settings, or
// removes it when u is empty; it's never a workspace's. ErrManaged when
// the machine-wide settings set it (EN-10). u is the
// service's address as the caller checked it. It returns the file's path.
func SetEnterpriseURL(prefixDir, u string) (string, error) {
	if Managed() {
		return "", ErrManaged
	}
	return editConfigFile(scopeDir(prefixDir, ""),
		func(doc string) string {
			if u == "" {
				return removeTOMLKey(doc, "enterprise", "url")
			}
			return setTOMLKey(doc, "enterprise", "url", strconv.Quote(u))
		},
		func(check map[string]any) error {
			if got := lookup(check, "enterprise", "url"); (u == "" && got != nil) || (u != "" && got != u) {
				return errors.New("could not set enterprise.url")
			}
			return nil
		})
}

// CountsUsage is the global settings' [usage] count, for what marks a
// day's use (the service, the CLI, the desktop app's host): false when
// the settings can't be read.
func CountsUsage() bool {
	cfg, err := Load("")
	return err == nil && cfg.Usage.Count
}

// NetworkCAFile is the global settings' [network] ca_file, its ~
// expanded: "" for none, or when the settings can't be read.
func NetworkCAFile() string {
	cfg, err := Load("")
	if err != nil || cfg.Network.CAFile == "" {
		return ""
	}
	return ExpandHome(cfg.Network.CAFile)
}

// CheckpointConfig controls file snapshots used by /undo and /rewind.
type CheckpointConfig struct {
	// Enabled keeps file snapshots for /undo and /rewind.
	Enabled  bool  `toml:"enabled"`
	MaxBytes int64 `toml:"max_bytes"` // total snapshot size before the oldest turns are dropped
	// Dir keeps checkpoints between runs, one directory per workspace ("":
	// in memory only).
	Dir string `toml:"dir"`
	// MaxAgeDays drops kept checkpoints older than this.
	MaxAgeDays int `toml:"max_age_days"`
}

// RemoteConfig configures remote-control access to blitzd over outbound Slack
// Socket Mode, direct mTLS, or an org-relay stream (Implements: REM-01, REM-02, REM-03).
type RemoteConfig struct {
	// Enabled activates configured remote-control transports in blitzd.
	Enabled bool `toml:"enabled"`
	// AllowDecisionAlways allows remote clients to grant DECISION_ALWAYS when
	// true; defaults to false so remote clients cannot persist approvals (REM-01).
	AllowDecisionAlways bool `toml:"allow_decision_always"`
	// TokenStorePath overrides the JSON file storing hashed remote-control tokens
	// (default ~/.blitz/remote-tokens.json).
	TokenStorePath string `toml:"token_store_path"`
	// Slack configures outbound-only Slack Socket Mode remote control (REM-02).
	Slack SlackRemoteConfig `toml:"slack"`
	// MTLS configures direct mutual-TLS remote control without Tailscale (REM-02).
	MTLS MTLSRemoteConfig `toml:"mtls"`
	// Relay configures an outbound-only org-relay WebSocket stream (REM-02).
	Relay RelayRemoteConfig `toml:"relay"`
}

// SlackRemoteConfig configures the outbound-only Slack Socket Mode bridge.
// Slack tokens (BLITZ_SLACK_APP_TOKEN, BLITZ_SLACK_BOT_TOKEN) are read from
// the OS keychain or environment, never stored plaintext in config (REM-02).
type SlackRemoteConfig struct {
	// Enabled activates the outbound Slack Socket Mode bridge.
	Enabled bool `toml:"enabled"`
	// AllowedUserIDs is the strict Slack user_id allowlist permitted to interact
	// with blitzd; an empty list denies all Slack users fail-closed.
	AllowedUserIDs []string `toml:"allowed_user_ids"`
	// ChannelID is the default Slack channel for outbound approval notifications.
	ChannelID string `toml:"channel_id"`
	// APIBaseURL overrides the Slack Web API base URL (default https://slack.com/api).
	APIBaseURL string `toml:"api_base_url"`
}

// MTLSRemoteConfig configures direct mTLS remote control in blitzd (REM-02).
type MTLSRemoteConfig struct {
	// Enabled activates the direct mTLS network listener in blitzd.
	Enabled bool `toml:"enabled"`
	// ListenAddr is the TCP address the mTLS listener binds to (e.g. "127.0.0.1:8443").
	ListenAddr string `toml:"listen_addr"`
	// CertFile is the PEM server certificate path.
	CertFile string `toml:"cert_file"`
	// KeyFile is the PEM server private key path.
	KeyFile string `toml:"key_file"`
	// ClientCAFile is the PEM client CA bundle verifying remote client certificates.
	ClientCAFile string `toml:"client_ca_file"`
	// RevokedSerials lists hex serial numbers of revoked client certificates (REM-03).
	RevokedSerials []string `toml:"revoked_serials"`
	// AllowedSubjects optionally restricts verified client certificate CN/SANs.
	AllowedSubjects []string `toml:"allowed_subjects"`
}

// RelayRemoteConfig configures an outbound-only org-relay stream (REM-02).
type RelayRemoteConfig struct {
	// Enabled activates the outbound org-relay WebSocket stream.
	Enabled bool `toml:"enabled"`
	// URL is the org-relay WebSocket endpoint (wss://...).
	URL string `toml:"url"`
	// ClientCertFile optionally supplies a client certificate for mTLS to the relay.
	ClientCertFile string `toml:"client_cert_file"`
	// ClientKeyFile optionally supplies the client private key for mTLS to the relay.
	ClientKeyFile string `toml:"client_key_file"`
	// CAFile optionally supplies a custom CA bundle for the relay endpoint.
	CAFile string `toml:"ca_file"`
}

func applyFeatureDefaults(c *Config) {
	dir := Dir()
	c.UI = UIConfig{
		Markdown:      true,
		Spinner:       true,
		TerminalTitle: true,
		HistoryFile:   filepath.Join(dir, "history"),
		HistorySize:   1000,
		DiffLines:     120,
		Theme:         "auto",
		Locale:        "en-US",
		LocalesDir:    filepath.Join(dir, "locales"),
		NotifyAfter:   30,
		Notify:        "both",
		TaskAlerts:    "notify",
		Editor:        "emacs",
		Banner:        "full",
		Keybindings:   filepath.Join(dir, "keybindings.toml"),
	}
	c.Memory = MemoryConfig{
		Enabled: true,
		// CLAUDE.md and GEMINI.md too, so a repository set up for another
		// agent works unchanged. BLITZ.md stays last: /memory add appends to
		// the last file.
		Files:       []string{"AGENTS.md", "CLAUDE.md", "GEMINI.md", "BLITZ.md"},
		LocalFiles:  []string{"CLAUDE.local.md", "BLITZ.local.md"},
		RuleDirs:    []string{".blitz/rules", ".agents/rules", ".claude/rules"},
		Global:      filepath.Join(dir, "BLITZ.md"),
		GlobalRules: filepath.Join(dir, "rules"),
		MaxBytes:    32 * 1024,
	}
	c.Context = ContextConfig{Compaction: true, TokenThreshold: DefaultTokenThreshold, RetainEvents: 20}
	c.Tools.ApprovalsFile = filepath.Join(dir, "approvals.json")
	c.Audit = AuditConfig{Enabled: true, Dir: filepath.Join(dir, "audit")}
	c.Log = LogConfig{Level: "info", Dir: filepath.Join(dir, "logs"), RetainDays: 14}
	c.Checkpoints = CheckpointConfig{Enabled: true, MaxBytes: 64 * 1024 * 1024, Dir: "~/.blitz/checkpoints", MaxAgeDays: 30}
	c.Images = ImagesConfig{Enabled: true, Dir: filepath.Join(dir, "images"), MaxDimension: 1568, MaxInputMB: 20, RetainDays: 30}
	c.PDF = PDFConfig{PageSize: "auto"}
	c.Search = SearchConfig{Enabled: true, Sources: []string{"files", "documents"}, EnrichDailyLimit: 200, Graph: true, GraphMaxNodes: 50000}
	c.Audio = AudioConfig{MaxChars: DefaultAudioMaxChars}
	c.Web = WebConfig{Enabled: true, MaxBytes: DefaultWebMaxBytes, TimeoutSeconds: DefaultWebTimeoutSeconds, BrowserFallback: true}
	c.Browser = BrowserConfig{Enabled: true, Width: 1280, Height: 800, Show: "ask", Open: "ask"}
	// Prices in effect when the configuration loads: a service running
	// across a price change picks the new price up at its next restart.
	c.Pricing = DefaultPricingAt(time.Now())
}

// HealthConfig is the workspace dashboard's judge (spec_044_health): it
// rates each agent, skill, rule, guardrail, eval, workflow and worker on
// the evidence, when asked and on a schedule. Only the user's settings
// (global or a workspace's own) set it: a project may not spend the
// user's money.
type HealthConfig struct {
	// Model judges ("provider/model"; empty: the auto mode's reviewer,
	// else the default model).
	Model string `toml:"model"`
	// Schedule is when the workspace's items that changed are judged again,
	// in words or as cron ("off" or empty: only when asked). It waits for
	// a first check made by hand.
	Schedule string `toml:"schedule"`
	// MaxCostUSD is the most a scheduled check may cost, estimated
	// beforehand: one that would cost more doesn't run, and says why.
	MaxCostUSD float64 `toml:"max_cost_usd"`
}

// HarnessConfig is what the harness learns from the workspace's runs
// (spec_048_harness_learning). As [health], only the user's settings set
// it: a project may not spend the user's money.
type HarnessConfig struct {
	// ReflectSchedule is when the reflector reads the evidence on its own
	// and keeps its proposals for /reflect, in words or as cron ("off" or
	// empty, the default: only /reflect). It never changes the workspace.
	ReflectSchedule string `toml:"reflect_schedule"`
	// MaxCostUSD stops a scheduled reflection that has cost this much.
	MaxCostUSD float64 `toml:"max_cost_usd"`
	// ReflectThreshold is the evidence's score that suggests /reflect: its
	// patterns, the costly ones twice (default DefaultReflectThreshold; 0
	// never suggests it).
	ReflectThreshold int `toml:"reflect_threshold"`
}

// DefaultReflectThreshold is [harness] reflect_threshold's default.
const DefaultReflectThreshold = 5

// Defaults the tools fall back on for a setting left at 0, the same as
// DefaultConfig's, so each is defined once.
const (
	// DefaultShellTimeoutSeconds is tools.shell_timeout_seconds'.
	DefaultShellTimeoutSeconds = 120
	// DefaultMaxFileSizeBytes is tools.max_file_size_bytes'.
	DefaultMaxFileSizeBytes = 10 << 20
	// DefaultWebMaxBytes is web.max_bytes'.
	DefaultWebMaxBytes = 2 << 20
	// DefaultWebTimeoutSeconds is web.timeout_seconds', and web search's.
	DefaultWebTimeoutSeconds = 20
)

// MaxPersonalityName is how long a personality's name may be.
const MaxPersonalityName = 40

var personalityName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// ValidPersonalityName reports whether name can name a personality
// (spec_064_personality PER-11): lower-case letters, digits and -, at most
// MaxPersonalityName.
func ValidPersonalityName(name string) bool {
	return len(name) <= MaxPersonalityName && personalityName.MatchString(name)
}

// ProfileConfig is what the person tells Blitz about themselves
// (spec_064_personality PER-05): how the agent and the voice address and
// refer to them. The person's only; empty, they use gender-neutral words.
type ProfileConfig struct {
	// Name is what Blitz calls the person.
	Name string `toml:"name"`
	// Gender is the person's, as they put it; empty, it isn't assumed.
	Gender string `toml:"gender"`
	// Pronouns are the person's: "he/him", "she/her", "they/them", …
	Pronouns string `toml:"pronouns"`
}

// MaxProfileField is how long each of the profile's fields may be.
const MaxProfileField = 60

// DefaultScratchMaxAttachBytes is [scratches] max_attach_bytes' default (5 MiB).
const DefaultScratchMaxAttachBytes = 5 << 20

// ScratchesConfig controls persistent typed scratch files
// (.agents/specs/020-scratch-pad.md).
type ScratchesConfig struct {
	// GlobalDir overrides the default ~/.blitz/scratches/ directory for
	// cross-project scratch files. Overridable via $BLITZ_SCRATCH_DIR.
	GlobalDir string `toml:"global_dir"`
	// MaxAttachBytes is the soft-warning threshold (in bytes) when attaching
	// a scratch file to an agent session (SCR-12).
	MaxAttachBytes int64 `toml:"max_attach_bytes"`
}
