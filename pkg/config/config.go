// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

// Package config loads Blitz's settings: one TOML file, .env.toml, in
// ~/.blitz (or $MODENV_PREFIX, or --config), with a workspace's own
// settings laid over it from ~/.blitz/workspaces, API keys resolved from
// the OS keychain, and environment variables applied last. Nothing is
// read from the workspace itself, so a cloned repository can't redirect
// a key or turn off approvals. It also edits the file in place, a line at
// a time, for the settings the front ends change (spec_002_config).
package config

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/retail-cortex/blitz/pkg/secrets"
)

// AgencyLevel determines how autonomously the agent operates.
type AgencyLevel string

const (
	AgencyLow     AgencyLevel = "low"     // Stop after each meaningful unit of work and ask
	AgencyMedium  AgencyLevel = "medium"  // Complete routine tasks; pause at major milestones
	AgencyHigh    AgencyLevel = "high"    // Complete tasks autonomously; ask only when blocked
	AgencyExtreme AgencyLevel = "extreme" // Maximally autonomous, polling background tasks
)

// Config represents the complete Blitz configuration.
type Config struct {
	Blitz   BlitzConfig   `toml:"blitz"`
	LLM     LLMConfig     `toml:"llm"`
	Skills  SkillsConfig  `toml:"skills"`
	Workers WorkersConfig `toml:"workers"`
	// Suggestions shape the desktop app's welcome tiles.
	Suggestions SuggestionsConfig `toml:"suggestions"`
	// Health is the workspace dashboard's judge and its schedule.
	Health HealthConfig `toml:"health"`
	// Harness is the scheduled reflection on the workspace's runs.
	Harness HarnessConfig `toml:"harness"`
	// Git is what Blitz does with git in a workspace that's a repository.
	Git GitConfig `toml:"git"`
	// Worktree holds optional lifecycle hook commands run when creating or
	// settling git worktrees (Implements: DESK-07, SRV-06).
	Worktree WorktreeConfig `toml:"worktree"`
	Tools    ToolsConfig    `toml:"tools"`
	// Processes say when an agent's background process looks bad
	// (spec_052_processes).
	Processes ProcessesConfig `toml:"processes"`
	Session   SessionConfig   `toml:"session"`
	Sandbox   SandboxConfig   `toml:"sandbox"`
	// Permissions are allow, ask and deny rules for actions, as
	// "kind(pattern)" (see tools.ParsePermissionRule).
	Permissions PermissionsConfig `toml:"permissions"`

	UI          UIConfig         `toml:"ui"`
	Memory      MemoryConfig     `toml:"memory"`
	Context     ContextConfig    `toml:"context"`
	Audit       AuditConfig      `toml:"audit"`
	Checkpoints CheckpointConfig `toml:"checkpoints"`
	Images      ImagesConfig     `toml:"images"`
	PDF         PDFConfig        `toml:"pdf"`
	Search      SearchConfig     `toml:"search"`
	Audio       AudioConfig      `toml:"audio"`
	Voice       VoiceConfig      `toml:"voice"`
	Profile     ProfileConfig    `toml:"profile"`
	Hooks       HooksConfig      `toml:"hooks"`
	MCP         MCPConfig        `toml:"mcp"`
	Web         WebConfig        `toml:"web"`
	Browser     BrowserConfig    `toml:"browser"`
	Plugins     PluginsConfig    `toml:"plugins"`
	Network     NetworkConfig    `toml:"network"`
	// LSP are the language servers the lsp tool uses, by language: the
	// built-in ones (go, typescript, python, rust), changed or turned off,
	// and others.
	LSP map[string]LSPServerConfig `toml:"lsp"`
	// PluginAgentDirs and PluginCommandDirs are what loaded plugins add
	// (package plugins; never read from a file).
	PluginAgentDirs   []string        `toml:"-"`
	PluginCommandDirs []PluginDir     `toml:"-"`
	Log               LogConfig       `toml:"log"`
	Telemetry         TelemetryConfig `toml:"telemetry"`
	// Usage is whether Blitz counts its install as active, once a day it's
	// used (spec_054_active_installs).
	Usage UsageConfig `toml:"usage"`
	// Enterprise is the organization's Blitz service this computer
	// connects to (spec_053_enterprise EN-10). Only the global settings
	// set it: a workspace's can't.
	Enterprise EnterpriseConfig `toml:"enterprise"`
	// Remote configures optional remote-control bridges (Slack Socket Mode,
	// direct mTLS, and org-relay; Implements: REM-01, REM-02, REM-03).
	Remote RemoteConfig `toml:"remote"`
	// Org is the organization's catalog on this computer, set as the
	// settings load (never read from a file).
	Org OrgLayer `toml:"-"`
	// Pricing overrides or adds model prices, keyed by model name, for
	// /cost and cost limits.
	Pricing map[string]ModelPrice `toml:"pricing"`
	// SearchPricing prices web search providers' queries, keyed by
	// provider ("google"), for /cost; DefaultSearchPricing fills the rest.
	SearchPricing map[string]SearchPrice `toml:"search_pricing"`
	// AgentModels pins agents to models: agent name -> "provider/model".
	// A pin wins over the agent's own default_model; unpinned agents use
	// the configured model. Set with /pin_model, removed with /unpin.
	AgentModels map[string]string `toml:"agent_models"`
	// Tiers configures opt-in complexity-based model tiering and
	// Hub-and-Spoke escalation (.agents/specs/009 TIER-01).
	Tiers TiersConfig `toml:"tiers"`
	// SelfImprove configures opt-in SIFT recursive self-improvement
	// (.agents/specs/016 SIFT-09). Only user settings may set it.
	SelfImprove SelfImproveConfig `toml:"self_improve"`
	// ModelSettings are per-model generation settings, keyed by model name
	// (a "provider/" prefix is ignored). They win over the global
	// temperature and max_tokens. Set with /model_settings.
	ModelSettings map[string]ModelSettings `toml:"model_settings"`
	// Scratches configures persistent typed scratch files (.agents/specs/020-scratch-pad.md).
	Scratches ScratchesConfig `toml:"scratches"`
	// Toolchain configures isolated ~/.blitz sandbox tool installation and
	// per-workspace version pinning (.agents/specs/021-environment-toolchain.md;
	// Implements: ENV-02, ENV-04).
	Toolchain ToolchainConfig `toml:"toolchain"`
	// OAuth configures global OAuth 2.0 providers and preset overrides
	// (.agents/specs/022-oauth-providers.md; Implements: OAUTH-03, OAUTH-04).
	// Only global settings (~/.blitz/.env.toml) may set it.
	OAuth OAuthConfig `toml:"oauth,omitempty"`

	// Dir is the settings directory this was loaded from ("" for none).
	Dir string `toml:"-"`
	// Project is what the workspace's project files say
	// (.blitz/settings.toml), for LoadWorkspace; nil otherwise. Its tier
	// A settings are applied; tier B only once trusted (ApplyTrusted).
	Project *Project `toml:"-"`
	// ProjectPermissions are the project files' rules, kept apart from
	// the user's so they're listed as the project's.
	ProjectPermissions PermissionsConfig `toml:"-"`
	// Warnings are what the settings files say that loading didn't use or
	// couldn't read (unknown settings, settings in the wrong file, an
	// organization policy that can't be read), for the person to see when
	// a workspace opens and in blitz doctor.
	Warnings []string `toml:"-"`
}

// UsesADC reports whether a provider signs in with Google's Application
// Default Credentials.
func (c *Config) UsesADC() bool { return c.LLM.Gemini.UsesADC() || c.LLM.Anthropic.UsesADC() }

// ModelName returns the model to use: blitz.default_model when set,
// otherwise the active provider's model.
func (c *Config) ModelName() string {
	if c.Blitz.DefaultModel != "" {
		return c.Blitz.DefaultModel
	}
	switch strings.ToLower(c.LLM.Provider) {
	case "openai":
		return cmp.Or(c.LLM.OpenAI.Model, DefaultOpenAIModel)
	case "ollama":
		// Its own, else one older settings set in [llm.openai] (never
		// OpenAI's default); empty picks one Ollama has.
		return cmp.Or(c.LLM.Ollama.Model, c.LLM.OpenAI.Model)
	case "anthropic", "vertex-anthropic":
		return c.LLM.Anthropic.Model
	case "bedrock":
		return c.LLM.Bedrock.Model
	case "azure":
		return c.LLM.Azure.Model
	case "api":
		return c.LLM.API.Model
	case "enterprise":
		return ""
	default:
		return c.LLM.Gemini.Model
	}
}

// DefaultConfig returns a fully initialized Config with sensible production defaults.
func DefaultConfig() *Config {
	homeDir, err := os.UserHomeDir()
	if err != nil {
		homeDir = "."
	}

	cfg := &Config{
		Blitz: BlitzConfig{
			DefaultAgent:     "conductor",
			DefaultModel:     "", // empty: use llm.<provider>.model
			AgencyLevel:      string(AgencyHigh),
			Temperature:      0.2,
			MaxTokens:        65536, // thinking counts against it (Gemini); 8192 cut off long files
			AutoApprove:      false,
			PlanReview:       PlanReviewAgent,
			GoalMaxContinues: DefaultGoalMaxContinues,
		},
		Health:      HealthConfig{Schedule: "every day at 02:00", MaxCostUSD: 1},
		Harness:     HarnessConfig{MaxCostUSD: 0.5, ReflectThreshold: DefaultReflectThreshold},
		LLM:         defaultLLMConfig(),
		Suggestions: SuggestionsConfig{Ideas: true},
		Tiers: TiersConfig{
			Enabled:               false,
			EscalateAfterFailures: DefaultEscalateAfterFailures,
			EscalateBudgetPct:     DefaultEscalateBudgetPct,
			EdgeCompress:          false,
			EdgeCompressBytes:     DefaultEdgeCompressBytes,
			VerifyDiff:            false,
		},
		SelfImprove: defaultSelfImproveConfig(),
		Git:         GitConfig{AutoAdd: true},
		Usage:       UsageConfig{Count: true},
		Workers:     defaultWorkersConfig(),
		Skills:      defaultSkillsConfig(homeDir),
		Tools: ToolsConfig{
			ShellTimeoutSeconds:      DefaultShellTimeoutSeconds,
			MaxFileSizeBytes:         DefaultMaxFileSizeBytes,
			WorkspaceDir:             ".",
			AutoApproveCommands:      false,
			MaxParallel:              8,
			MaxBackgroundAgents:      DefaultMaxBackgroundAgents,
			BackgroundAgentTimeout:   DefaultBackgroundAgentTimeout,
			BackgroundAgentMaxTurns:  DefaultBackgroundAgentMaxTurns,
			BackgroundProcessTimeout: DefaultBackgroundProcessTimeout,
		},
		Session: SessionConfig{
			StorageDir: filepath.Join(homeDir, ".blitz", "sessions"),
			AutoSave:   true,
		},
		// The engine's defaults (tools.DefaultProcessLimits), here so the
		// settings reference shows them.
		Processes: ProcessesConfig{CPUPercent: 90, BusyFor: "2m", MemoryMB: 2048, GrowthWindow: "10m", LeftAfter: "2h"},
		Sandbox:   defaultSandboxConfig(),
	}
	applyFeatureDefaults(cfg)
	return cfg
}

func defaultLLMConfig() LLMConfig {
	return LLMConfig{
		Provider:            "gemini",
		MaxRetries:          3,
		StallTimeoutSeconds: DefaultStallTimeoutSeconds,
		Gemini: GeminiConfig{
			APIKey: os.Getenv("GEMINI_API_KEY"),
			Model:  "gemini-4-argon",
		},
		OpenAI: OpenAIConfig{
			APIKey:  os.Getenv("OPENAI_API_KEY"),
			BaseURL: "https://api.openai.com/v1", // runtime.defaultOpenAIBaseURL
		},
		Anthropic: AnthropicConfig{
			APIKey:    os.Getenv("ANTHROPIC_API_KEY"),
			Model:     "claude-opus-5",
			Fallbacks: "default",
		},
	}
}

func defaultSelfImproveConfig() SelfImproveConfig {
	return SelfImproveConfig{
		Enabled:           false,
		MaxCostUSD:        DefaultSelfImproveMaxCostUSD,
		MaxNodes:          DefaultSelfImproveMaxNodes,
		MaxComparisons:    DefaultSelfImproveMaxComparisons,
		ConsistencyTrials: DefaultSelfImproveConsistencyTrials,
		MaxWallTime:       DefaultSelfImproveMaxWallTime,
		ExpandConcurrency: DefaultSelfImproveExpandConcurrency,
		EvalConcurrency:   DefaultSelfImproveEvalConcurrency,
		EasyGateCases:     DefaultSelfImproveEasyGateCases,
		BTAlpha:           DefaultSelfImproveBTAlpha,
		BTBeta:            DefaultSelfImproveBTBeta,
		BTEta:             DefaultSelfImproveBTEta,
		BTLambda:          DefaultSelfImproveBTLambda,
		AllowPaths:        slices.Clone(DefaultSelfImproveAllowPaths),
	}
}

func defaultWorkersConfig() WorkersConfig {
	return WorkersConfig{
		Enabled:  true,
		Paths:    []string{".agents/workers", "workers"},
		NotifyOn: []string{"failed", "limited"},
		Policy: WorkerPolicy{
			Allow: slices.Clone(WorkerPermissionKinds),
			// Defaults, not caps (v0.8.4): a job may ask for more; a host
			// that wants a cap sets max_*.
			DefaultMaxTurns:   50,
			DefaultMaxCostUSD: 1,
			DefaultTimeout:    DefaultWorkerTimeout,
			MaxConcurrent:     2,
		},
	}
}

func defaultSkillsConfig(homeDir string) SkillsConfig {
	return SkillsConfig{
		Enabled: true,
		Paths: []string{
			filepath.Join(homeDir, ".blitz", "skills"),
			"./skills",
			".agents/skills",
		},
		Policy: SkillPolicy{
			MinHITLTier:       2,
			Languages:         slices.Clone(ScriptLanguages),
			Sandbox:           "auto",
			Network:           "none",
			MaxTimeoutSeconds: 300,
			Packages:          PackagePolicy{Index: "https://pypi.org/simple", WheelsOnly: true, NPM: NPMPolicy{Registry: "https://registry.npmjs.org"}},
		},
	}
}

func defaultSandboxConfig() SandboxConfig {
	return SandboxConfig{
		BlockedPaths:       append([]string(nil), DefaultBlockedPaths...),
		HiddenPaths:        append([]string(nil), DefaultHiddenPaths...),
		ShellWritablePaths: []string{"~/.cache", "~/go/pkg/mod", "~/.npm"},
		Shell:              "auto",
		AllowNetwork:       true,
		ScrubEnv:           append([]string(nil), DefaultScrubEnv...),
		Commands: CommandsConfig{
			Deny: append([]string(nil), DefaultDeniedCommands...),
		},
	}
}

// Load loads configuration from .env.toml in a trusted directory, falling back
// to DefaultConfig with environment variable overrides.
//
// The config directory is, in order: prefixDir (the --config flag), the
// MODENV_PREFIX environment variable, then ~/.blitz. The current working
// directory is deliberately NOT consulted: a cloned repository could otherwise
// ship a .env.toml that redirects llm.openai.base_url to an attacker's server
// and receive the user's API key, or enable auto-approval. Pass --config .
// to opt in to a workspace config explicitly.
func Load(prefixDir string) (*Config, error) { return load(prefixDir, "") }

// load is Load with, for a workspace, its own settings over the global ones
// (LoadWorkspace), and keychain references resolved.
func load(prefixDir, workspace string) (*Config, error) {
	cfg := DefaultConfig()
	cfg.Sandbox.Shell = DefaultShellMode() // the settings may say otherwise

	dir := ConfigDir(prefixDir)
	if dir == "" {
		applyEnvOverrides(cfg)
		return cfg, nil
	}
	if err := os.Setenv("MODENV_PREFIX", dir); err != nil {
		return nil, fmt.Errorf("failed to set MODENV_PREFIX: %w", err)
	}

	if path := filepath.Join(dir, ".env.toml"); exists(path) {
		md, err := decodeSettings(path, cfg)
		if err != nil {
			return nil, fmt.Errorf("failed to load configuration: %w", err)
		}
		cfg.Warnings = append(cfg.Warnings, unknownSettings(path, md)...)
		if md.IsDefined("mcp", "off") {
			cfg.Warnings = append(cfg.Warnings, fmt.Sprintf("%s: [mcp] off is ignored here: only a workspace's settings turn servers off", path))
		}
	}
	for i := range cfg.MCP.Servers {
		cfg.MCP.Servers[i].Scope = MCPScopeGlobal
	}
	cfg.MCP.Off = nil // only a workspace turns servers off
	if err := overlay(cfg, prefixDir, workspace); err != nil {
		return nil, err
	}
	resolveSecrets(cfg, secrets.Default(dir))

	// Apply direct environment variable fallbacks if not populated
	applyEnvOverrides(cfg)
	cfg.Warnings = append(cfg.Warnings, fixChoices(cfg, true)...)

	cfg.Dir = dir
	if workspace != "" {
		if real, err := CanonicalWorkspace(workspace); err == nil {
			cfg.Project = LoadProject(real)
			cfg.Project.ApplyTightening(cfg)
		}
	}
	// Device management's machine-wide settings over the person's (EN-10),
	// then the organization's last: its locked items and policy apply over
	// the workspace's and the person's.
	applyManaged(cfg)
	applyOrg(cfg, prefixDir)
	return cfg, nil
}

// exists reports whether there's a file at path.
func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// Plan review policies ([blitz] plan_review).
const (
	PlanReviewAlways = "always"
	PlanReviewAgent  = "agent-decides"
	PlanReviewNever  = "never"
)

// choices are the settings that take one of a few words, with the words
// (the first is the default).
var choices = []struct {
	key   string
	words []string
	field func(*Config) *string
}{
	{"blitz.plan_review", []string{PlanReviewAgent, PlanReviewAlways, PlanReviewNever}, func(c *Config) *string { return &c.Blitz.PlanReview }},
	{"ui.notify", []string{"both", "bell", "desktop", "off"}, func(c *Config) *string { return &c.UI.Notify }},
	{"ui.task_alerts", []string{"notify", "open", "off"}, func(c *Config) *string { return &c.UI.TaskAlerts }},
	{"ui.editor", []string{"emacs", "vim"}, func(c *Config) *string { return &c.UI.Editor }},
	{"ui.banner", []string{"full", "compact", "off"}, func(c *Config) *string { return &c.UI.Banner }},
	{"tools.trash", []string{TrashSystem, TrashWorkspace}, func(c *Config) *string { return &c.Tools.Trash }},
}

// fixChoices checks the settings that take one of a few words: a word in
// another case is taken as it, and one that isn't among them gives way to
// the default, with a warning, rather than acting as whatever the code
// compares it against last (plan_review = "Always" meaning never). With
// fix false it only reports.
func fixChoices(c *Config, fix bool) []string {
	var out []string
	for _, ch := range choices {
		p := ch.field(c)
		if *p == "" {
			continue
		}
		if i := slices.IndexFunc(ch.words, func(w string) bool { return strings.EqualFold(w, *p) }); i >= 0 {
			if fix {
				*p = ch.words[i]
			}
			continue
		}
		out = append(out, fmt.Sprintf("%s = %q isn't one of %s: %q is used", ch.key, *p, strings.Join(ch.words, ", "), ch.words[0]))
		if fix {
			*p = ch.words[0]
		}
	}
	return out
}
