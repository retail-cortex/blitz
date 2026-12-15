// Copyright 2026 Retail Cortex
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package config

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// BlitzConfig controls the core behaviour settings.
type BlitzConfig struct {
	// DefaultAgent is the agent a session starts with.
	DefaultAgent string `toml:"default_agent"`
	// DefaultModel, when set, is the model to use instead of the provider's
	// own (llm.<provider>.model); "provider/model" picks another provider.
	DefaultModel string `toml:"default_model"`
	// AgencyLevel is how far the agent goes before checking in: low, medium,
	// high or extreme.
	AgencyLevel string `toml:"agency_level"`
	// Temperature is the sampling temperature, unless [model_settings] sets
	// one for the model.
	Temperature float64 `toml:"temperature"`
	// MaxTokens caps the tokens in one model response, unless [model_settings]
	// sets it for the model.
	MaxTokens int `toml:"max_tokens"`
	// AutoApprove is the older spelling of PermissionMode = "bypass".
	AutoApprove bool `toml:"auto_approve"`
	// PermissionMode is the starting permission mode: default,
	// accept-edits, plan, auto, dont-ask or bypass (which needs the OS
	// sandbox).
	PermissionMode string `toml:"permission_mode"`
	// PlanReview decides when the agent plans for approval before changing
	// anything: always (every prompt), agent-decides (it may choose to, with
	// enter_plan_mode) or never (only in plan mode and /plan).
	PlanReview string `toml:"plan_review"`
	// TrustWorkspace is deprecated since v0.2.0: it trusts the workspace's project
	// settings (.blitz/settings.toml, its skills' scripts) as they are, for
	// each run, without recording it. Use blitz trust instead. Only the
	// user's own settings or --trust-workspace can set it.
	TrustWorkspace bool `toml:"trust_workspace"`
	// GoalMaxContinues caps how often a /goal sends the agent on before it
	// stops to ask (0: DefaultGoalMaxContinues).
	GoalMaxContinues int `toml:"goal_max_continues"`
}

// DefaultGoalMaxContinues is goal_max_continues' default.
const DefaultGoalMaxContinues = 20

// SkillsConfig controls Agent Skills discovery and paths.
type SkillsConfig struct {
	// Enabled loads Agent Skills.
	Enabled bool `toml:"enabled"`
	// Paths are the directories searched for skills (<name>/SKILL.md).
	Paths []string `toml:"paths"`
	// Policy caps what skills may ask for; a skill can make its own
	// settings stricter but never looser.
	Policy SkillPolicy `toml:"policy"`
}

// GitConfig is what Blitz does with git in a workspace that's a repository.
type GitConfig struct {
	// AutoAdd adds the files the agent creates in a turn to git (git add)
	// when the turn ends, in one batch: not the files it changes, which
	// were there before, nor files git ignores or temporary ones (*.tmp,
	// *.swp, tmp/ and the like).
	AutoAdd bool `toml:"auto_add"`
	// TimeoutSeconds is how long a commit (its hooks included), fetch,
	// pull or push may take before it's stopped (0: two minutes).
	TimeoutSeconds int `toml:"timeout_seconds"`
}

// WorktreeConfig holds optional lifecycle hook commands for isolated git
// worktrees (Implements: DESK-07, SRV-06).
type WorktreeConfig struct {
	// SetupCommand is an optional shell command run inside the OS sandbox
	// when a worktree is created (runOnWorktreeCreate). Project settings
	// must be trusted before this runs (PAR-CFG-03).
	SetupCommand string `toml:"setup_command" json:"setup_command,omitempty"`
	// SettleCommand is an optional shell command run inside the OS sandbox
	// before a worktree is removed during settle (runOnSettle). Project
	// settings must be trusted before this runs (PAR-CFG-03).
	SettleCommand string `toml:"settle_command" json:"settle_command,omitempty"`
}

// SuggestionsConfig shapes the welcome tiles a new chat shows: tiles from
// the workspace's state (the latest chat, uncommitted changes, a failed
// worker, setup when it has no agent instructions), and ideas a model
// writes from the recent conversations.
type SuggestionsConfig struct {
	// Ideas lets a model write up to three tiles from the workspace's
	// recent conversations. They're kept, and written again only after a
	// conversation changes.
	Ideas bool `toml:"ideas"`
	// Model writes the ideas ("provider/model"; empty: the auto mode's
	// reviewer, else the main model).
	Model string `toml:"model"`
}

// WorkersConfig controls workers: scheduled workflows a workspace defines
// in workers/<name>/WORKER.md (see pkg/engine/workers).
type WorkersConfig struct {
	// Enabled lets workers run.
	Enabled bool `toml:"enabled"`
	// Paths are the directories holding worker directories, relative to
	// the workspace; a name in an earlier one wins. New workers go in the
	// first.
	Paths []string `toml:"paths"`
	// Policy caps what any worker may do and spend.
	Policy WorkerPolicy `toml:"policy"`
	// Notify is a command run after each scheduled run whose status is in
	// NotifyOn, with the run record as JSON on stdin: outside the sandbox,
	// like a hook, so only the user's settings may set it.
	Notify   string   `toml:"notify"`
	NotifyOn []string `toml:"notify_on"`
}

// ScriptLanguages are the languages a skill's scripts may be written in
// (skills.policy.languages): javascript runs with node as typescript
// does; shell, cmd and powershell with the system's shells.
var ScriptLanguages = []string{"python", "typescript", "javascript", "shell", "cmd", "powershell"}

// WorkerPolicy is the host's limit on workers. A worker asks for
// permissions and limits; the policy removes what it doesn't allow and
// caps the rest.
type WorkerPolicy struct {
	// Allow are the permission kinds workers may be given: shell, write,
	// delete, web, mcp.
	Allow []string `toml:"allow"`
	// Default limits fill in what a worker leaves out; Max caps them.
	DefaultMaxTurns   int     `toml:"default_max_turns"`
	DefaultMaxCostUSD float64 `toml:"default_max_cost_usd"`
	DefaultTimeout    string  `toml:"default_timeout"`
	MaxTurns          int     `toml:"max_turns"`
	MaxCostUSD        float64 `toml:"max_cost_usd"`
	MaxTimeout        string  `toml:"max_timeout"`
	// MaxConcurrent is how many worker runs may go at once, across
	// workspaces.
	MaxConcurrent int `toml:"max_concurrent"`
}

// DefaultWorkerTimeout is [workers.policy] default_timeout as shipped,
// which a job runs under when the setting can't be read.
const DefaultWorkerTimeout = "30m"

// Problems are the policy's durations that can't be read (a Go duration
// such as 30m or 1h30m, above zero): never "no limit", they're reported
// (spec_023 WK-22a).
func (p WorkerPolicy) Problems() []string {
	var probs []string
	for key, v := range map[string]string{"default_timeout": p.DefaultTimeout, "max_timeout": p.MaxTimeout} {
		if v == "" {
			continue
		}
		if d, err := time.ParseDuration(v); err != nil || d <= 0 {
			probs = append(probs, fmt.Sprintf("workers.policy.%s = %q isn't a duration such as 30m or 1h30m; %s is used", key, v, DefaultWorkerTimeout))
		}
	}
	slices.Sort(probs)
	return probs
}

// SkillPolicy is the host's limit on what skills' scripts may do. For each
// setting the stricter of the skill's request and this policy applies.
type SkillPolicy struct {
	// MinHITLTier is the lowest approval tier a skill gets (0-3): 1 runs
	// automatically with an audit entry, 2 also takes a checkpoint, 3 asks
	// every time. A skill may ask for a higher tier, never a lower one.
	MinHITLTier int `toml:"min_hitl_tier"`
	// AllowHITLBypass lets a skill that declares tier 0 and
	// allow_hitl_bypass skip approval (e.g. in CI). Off: tier 0 is tier 3.
	AllowHITLBypass bool `toml:"allow_hitl_bypass"`
	// Languages are the script languages that may run (ScriptLanguages;
	// all six by default).
	Languages []string `toml:"languages"`
	// Sandbox runs scripts under gvisor, the OS sandbox (os), or whichever
	// is available (auto).
	Sandbox string `toml:"sandbox"`
	// Network is "none" (no script gets the network) or "allowlist" (only
	// skills in NetworkAllow that ask for it).
	Network      string   `toml:"network"`
	NetworkAllow []string `toml:"network_allow"`
	// EnvPassthrough lists the environment variables (globs allowed) a
	// skill may receive from the host when it asks for them. Nothing else
	// is passed.
	EnvPassthrough []string `toml:"env_passthrough"`
	// MaxTimeoutSeconds caps every script's run time.
	MaxTimeoutSeconds int `toml:"max_timeout_seconds"`
	// TrustedHashes, when set, are the only skill contents (ContentHash,
	// "sha256:…") whose scripts may run.
	TrustedHashes []string `toml:"trusted_hashes"`
	// DenyTools refuses tool requirements by tool or "tool:scope" (globs,
	// e.g. "Bash:sudo*"); scripts of a skill that needs one don't run.
	DenyTools []string `toml:"deny_tools"`
	// Packages limits script dependencies.
	Packages PackagePolicy `toml:"packages"`
	// UntrustedRoots are directories whose skills' scripts don't run: the
	// workspace, while its project settings aren't trusted.
	UntrustedRoots []string `toml:"-"`
	// Reviewed reports whether the skill in a folder was reviewed and
	// trusted with a content hash (HashTrust; nil: every skill is). A
	// skill on disk whose scripts weren't is asked about before each run.
	Reviewed func(dir, hash string) bool `toml:"-"`
}

// Problems reports settings the policy can't honour as written.
func (p SkillPolicy) Problems() []string {
	var probs []string
	if p.MinHITLTier < 0 || p.MinHITLTier > 3 {
		probs = append(probs, fmt.Sprintf("skills.policy.min_hitl_tier = %d; use 0-3", p.MinHITLTier))
	}
	switch strings.ToLower(p.Sandbox) {
	case "", "auto", "gvisor", "os":
	default:
		probs = append(probs, fmt.Sprintf("skills.policy.sandbox = %q; use auto, gvisor or os", p.Sandbox))
	}
	switch strings.ToLower(p.Network) {
	case "", "none", "allowlist":
	default:
		probs = append(probs, fmt.Sprintf("skills.policy.network = %q; use none or allowlist", p.Network))
	}
	if len(p.NetworkAllow) > 0 && !strings.EqualFold(p.Network, "allowlist") {
		probs = append(probs, "skills.policy.network_allow is ignored unless network = \"allowlist\"")
	}
	for _, l := range p.Languages {
		if !slices.ContainsFunc(ScriptLanguages, func(k string) bool { return strings.EqualFold(k, l) }) {
			probs = append(probs, fmt.Sprintf("skills.policy.languages: unknown language %q (%s)", l, strings.Join(ScriptLanguages, ", ")))
		}
	}
	if p.MaxTimeoutSeconds < 0 {
		probs = append(probs, "skills.policy.max_timeout_seconds can't be negative")
	}
	return probs
}

// PackagePolicy limits the packages skill scripts may install.
type PackagePolicy struct {
	Index string `toml:"index"` // package index URL
	// WheelsOnly installs pre-built packages only, so no package code runs
	// during installation.
	WheelsOnly bool `toml:"wheels_only"`
	// RequireHashes requires every dependency to be pinned with "==", so
	// installs can be checked against hashes.
	RequireHashes bool     `toml:"require_hashes"`
	Allow         []string `toml:"allow"` // package names (globs); empty allows any not denied
	Deny          []string `toml:"deny"`  // package names (globs)
	// NPM limits TypeScript scripts' packages ([skills.policy.packages.npm]).
	NPM NPMPolicy `toml:"npm"`
}

// NPMPolicy limits the npm packages TypeScript skill scripts may install.
// Installs never run packages' install scripts.
type NPMPolicy struct {
	Registry string `toml:"registry"` // npm registry URL
	// RequireExact requires every dependency to name an exact version
	// (name@1.2.3).
	RequireExact bool     `toml:"require_exact"`
	Allow        []string `toml:"allow"` // package names (globs, @scope/* too); empty allows any not denied
	Deny         []string `toml:"deny"`  // package names (globs)
}

// SessionConfig configures persistence and session storage.
type SessionConfig struct {
	// StorageDir is where sessions are saved.
	StorageDir string `toml:"storage_dir"`
	// AutoSave saves the session after every turn.
	AutoSave bool `toml:"auto_save"`
}
