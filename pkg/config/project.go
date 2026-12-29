// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"
)

// A workspace may carry settings for everyone who works in it, in
// .blitz/settings.toml (committed) and .blitz/settings.local.toml
// (personal). A repository is not trusted, so a project file may set only
// the keys below, in three tiers (spec_031_project_config):
//
//   - tier A only informs or tightens (deny and ask rules, blocked paths,
//     lower limits, stricter skill and worker policy) and applies at once;
//   - tier B runs code or loosens policy (hooks, MCP servers, allow rules,
//     writable paths, models, more worker permissions) and applies only
//     after the person trusts that exact content (Project.Hash);
//   - everything else, credentials and endpoints above all, is ignored
//     with a warning.

// ProjectFiles are a workspace's settings files, relative to it, in the
// order they apply.
var ProjectFiles = []string{".blitz/settings.toml", ".blitz/settings.local.toml"}

// MCPProjectFiles are the MCP server lists other tools keep in a
// repository, read as the project's MCP servers (PAR-MCP-06): Claude
// Code's and Antigravity's.
var MCPProjectFiles = []string{".mcp.json", ".agents/mcp_config.json"}

// maxProjectFileSize bounds a project settings file.
const maxProjectFileSize = 256 << 10

// The kinds of project settings, in ProjectItem.Kind.
const (
	ProjectDeny          = "deny"           // a deny rule (A)
	ProjectAsk           = "ask"            // an ask rule (A)
	ProjectBlockedPath   = "blocked_path"   // a blocked path (A)
	ProjectHiddenPath    = "hidden_path"    // a path kept from the model (A)
	ProjectLimit         = "limit"          // a lower limit (A)
	ProjectSkillPolicy   = "skill_policy"   // a stricter skill policy value (A)
	ProjectWorkerLimit   = "worker_limit"   // a stricter worker policy value (A)
	ProjectHook          = "hook"           // a hook (B)
	ProjectMCP           = "mcp"            // an MCP server (B)
	ProjectAllow         = "allow"          // an allow rule (B)
	ProjectWritable      = "writable"       // a shell-writable path (B)
	ProjectModel         = "model"          // the default model (B)
	ProjectAgentModel    = "agent_model"    // an agent's model (B)
	ProjectWorkerAllow   = "worker_allow"   // a permission kind workers may get (B)
	ProjectPlugin        = "plugin"         // an installed plugin to enable (B)
	ProjectPluginOff     = "plugin_off"     // an installed plugin to disable (A)
	ProjectPluginSetting = "plugin_setting" // a per-plugin dynamic setting override (B)
	ProjectSetting       = "setting"        // any other key (ignored)
)

// Why a project setting was ignored, in ProjectItem.Reason.
const (
	ReasonNever       = "never"        // never taken from a project (credentials, endpoints, loosening the sandbox)
	ReasonUnknown     = "unknown"      // not a project setting
	ReasonNotStricter = "not_stricter" // no stricter than the user's own
	ReasonOutside     = "outside"      // a path outside the workspace
	ReasonProvider    = "provider"     // a model of a provider the user hasn't set up
	ReasonUserSet     = "user_set"     // the user's own settings set it
	ReasonOrgPolicy   = "org_policy"   // the organization's policy doesn't allow it (EN-35)
)

// ProjectItem is one setting from a project file.
type ProjectItem struct {
	File string // relative to the workspace
	Kind string // Project*
	// Key names it: the event of a hook, the MCP server, the agent, the
	// setting's key.
	Key string
	// Value is what it says: a rule, a command, a path, a model, a number.
	Value string
	// Reason is why it was ignored (Reason*), for ignored items.
	Reason string
}

// Project is what a workspace's project files say, and what came of it.
type Project struct {
	// Files are the project files found, relative to the workspace.
	Files []string
	// Applied are the tier A settings in force.
	Applied []ProjectItem
	// Pending are the tier B settings, in force only once trusted
	// (ApplyTrusted).
	Pending []ProjectItem
	// Ignored are settings a project may not set, or that change nothing.
	Ignored []ProjectItem
	// Problems are files that couldn't be read.
	Problems []string

	dir     string
	trusted []projectFile // tier B content, one per file
}

// projectFile is what a project file may hold. Keys it lacks are
// reported as ignored.
type projectFile struct {
	file        string
	Permissions struct {
		Allow []string `toml:"allow" json:"allow,omitempty"`
		Ask   []string `toml:"ask" json:"-"`
		Deny  []string `toml:"deny" json:"-"`
	} `toml:"permissions" json:"permissions"`
	Sandbox struct {
		BlockedPaths       []string `toml:"blocked_paths" json:"-"`
		HiddenPaths        []string `toml:"hidden_paths" json:"-"`
		ShellWritablePaths []string `toml:"shell_writable_paths" json:"shell_writable_paths,omitempty"`
	} `toml:"sandbox" json:"sandbox"`
	Tools struct {
		ShellTimeoutSeconds int   `toml:"shell_timeout_seconds" json:"-"`
		MaxFileSizeBytes    int64 `toml:"max_file_size_bytes" json:"-"`
		MaxParallel         int   `toml:"max_parallel" json:"-"`
	} `toml:"tools" json:"-"`
	Skills struct {
		Policy struct {
			MinHITLTier       int      `toml:"min_hitl_tier"`
			MaxTimeoutSeconds int      `toml:"max_timeout_seconds"`
			DenyTools         []string `toml:"deny_tools"`
		} `toml:"policy"`
	} `toml:"skills" json:"-"`
	Workers struct {
		Policy struct {
			Allow      []string `toml:"allow" json:"allow,omitempty"`
			MaxTurns   int      `toml:"max_turns" json:"-"`
			MaxCostUSD float64  `toml:"max_cost_usd" json:"-"`
		} `toml:"policy" json:"policy"`
	} `toml:"workers" json:"workers"`
	Blitz struct {
		DefaultModel string `toml:"default_model" json:"default_model,omitempty"`
	} `toml:"blitz" json:"blitz"`
	AgentModels map[string]string `toml:"agent_models" json:"agent_models,omitempty"`
	Plugins     struct {
		Enable   []string                  `toml:"enable" json:"enable,omitempty"`
		Disable  []string                  `toml:"disable" json:"-"`
		Settings map[string]map[string]any `toml:"-" json:"settings,omitempty"`
	} `toml:"plugins" json:"plugins"`
	Hooks HooksConfig `toml:"hooks" json:"hooks"`
	// Worktree holds optional worktree lifecycle hooks gated by project trust
	// (PAR-CFG-03; Implements: DESK-07, SRV-06).
	Worktree WorktreeConfig `toml:"worktree" json:"worktree,omitzero"`
	MCP      struct {
		Servers []projectMCPServer `toml:"servers" json:"servers,omitempty"`
	} `toml:"mcp" json:"mcp"`
	// Referenced are the workspace files the hooks and MCP servers name
	// (their scripts), by path, with a hash of their content: editing
	// one asks for trust again.
	Referenced map[string]string `toml:"-" json:"referenced,omitempty"`
}

// projectMCPServer is an MCP server a project may define: without
// auto_approve, and always sandboxed.
type projectMCPServer struct {
	Name           string            `toml:"name" json:"name"`
	Command        string            `toml:"command" json:"command,omitempty"`
	Args           []string          `toml:"args" json:"args,omitempty"`
	Env            map[string]string `toml:"env" json:"env,omitempty"`
	URL            string            `toml:"url" json:"url,omitempty"`
	Headers        map[string]string `toml:"headers" json:"headers,omitempty"`
	Tools          []string          `toml:"tools" json:"tools,omitempty"`
	Prefix         string            `toml:"prefix" json:"prefix,omitempty"`
	Agents         []string          `toml:"agents" json:"agents,omitempty"`
	TimeoutSeconds int               `toml:"timeout_seconds" json:"timeout_seconds,omitempty"`
}

// neverFromProject are the keys (and their subkeys) a project may never
// set: credentials, endpoints, where logs go, and anything that loosens
// the sandbox or skips approvals.
var neverFromProject = []string{
	"llm", "web", "browser", "network", "lsp", "telemetry", "log", "audit", "checkpoints", "session", "images.dir", "pricing", "search_pricing", "ui.status_line",
	"blitz.auto_approve", "blitz.permission_mode", "blitz.trust_workspace", "permissions.auto",
	"sandbox.shell", "sandbox.allow_network", "sandbox.allowed_paths", "sandbox.read_only_paths",
	"sandbox.scrub_env", "sandbox.commands", "sandbox.share_adc",
	"tools.auto_approve_commands", "tools.approvals_file", "tools.uc_tools_dir", "tools.workspace_dir",
	"mcp.servers.auto_approve", "mcp.servers.sandbox", "mcp.servers.oauth", "mcp.servers.index",
	"skills.policy.trusted_hashes", "skills.policy.allow_hitl_bypass", "skills.policy.network",
	"skills.policy.network_allow", "skills.policy.env_passthrough", "skills.policy.sandbox",
	// Plugin trust and installed.toml global preferences are never settable from a project (PAR-CFG-03; Implements: PLG-52).
	"plugins.review_writes", "plugins.allow_agent_tools", "plugins.trusted_hashes", "plugins.trust", "plugins.dirs",
	"workers.policy.max_concurrent", "workers.paths", "workers.notify", "workers.notify_on", "skills.paths",
	"health", "harness", "self_improve", "suggestions.model", "search.embedding_model", "search.enrich", "search.enrich_model", "search.enrich_daily_limit",
	// OAuth provider endpoints and credentials may only be set in global settings (Implements: OAUTH-04).
	"oauth",
}

// LoadProject reads workspace's project files. A file that can't be read
// is a problem, not an error: the workspace opens without it.
func LoadProject(workspace string) *Project {
	p := &Project{dir: workspace}
	for _, name := range ProjectFiles {
		pf, ignored, err := readProjectFile(workspace, name)
		switch {
		case errors.Is(err, os.ErrNotExist):
			continue
		case err != nil:
			p.Problems = append(p.Problems, fmt.Sprintf("%s: %v", name, err))
			continue
		}
		p.Files = append(p.Files, name)
		p.Ignored = append(p.Ignored, ignored...)
		pf.Referenced = referencedFiles(workspace, pf)
		p.trusted = append(p.trusted, *pf)
		p.Pending = append(p.Pending, pendingItems(workspace, pf)...)
	}
	for _, name := range MCPProjectFiles {
		pf, skipped, err := readMCPJSON(workspace, name)
		switch {
		case errors.Is(err, os.ErrNotExist):
			continue
		case err != nil:
			p.Problems = append(p.Problems, fmt.Sprintf("%s: %v", name, err))
			continue
		}
		for _, why := range skipped {
			p.Problems = append(p.Problems, fmt.Sprintf("%s: %s", name, why))
		}
		p.Files = append(p.Files, name)
		pf.Referenced = referencedFiles(workspace, pf)
		p.trusted = append(p.trusted, *pf)
		p.Pending = append(p.Pending, pendingItems(workspace, pf)...)
	}
	return p
}

// readMCPJSON reads an MCP server list in the shape Claude Code and
// Antigravity write: {"mcpServers": {"name": {"command", "args", "env"}
// or {"url"/"httpUrl"/"serverUrl", "headers"}}}. Its servers need trust
// like any project MCP server. An entry Blitz can't start (SSE, which it
// doesn't speak; neither or both of a command and a URL) is skipped, and
// skipped says why.
func readMCPJSON(workspace, name string) (pf *projectFile, skipped []string, err error) {
	path := filepath.Join(workspace, name)
	info, err := os.Lstat(path)
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil, errors.New("not a regular file (a link is not followed)")
	}
	if info.Size() > maxProjectFileSize {
		return nil, nil, fmt.Errorf("larger than %d KB", maxProjectFileSize>>10)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	var doc struct {
		MCPServers map[string]struct {
			Command   string            `json:"command"`
			Args      []string          `json:"args"`
			Env       map[string]string `json:"env"`
			URL       string            `json:"url"`
			HTTPURL   string            `json:"httpUrl"`
			ServerURL string            `json:"serverUrl"`
			Headers   map[string]string `json:"headers"`
			Type      string            `json:"type"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, nil, err
	}
	pf = &projectFile{file: name}
	for _, n := range sortedKeysOf(doc.MCPServers) {
		s := doc.MCPServers[n]
		url := s.URL
		if url == "" {
			url = s.HTTPURL
		}
		if url == "" {
			url = s.ServerURL
		}
		switch {
		case strings.EqualFold(s.Type, "sse"):
			skipped = append(skipped, fmt.Sprintf("MCP server %q uses SSE, which Blitz doesn't speak (stdio and streamable HTTP only); skipped", n))
			continue
		case (s.Command == "") == (url == ""):
			skipped = append(skipped, fmt.Sprintf("MCP server %q needs a command or a URL, not both or neither; skipped", n))
			continue
		}
		pf.MCP.Servers = append(pf.MCP.Servers, projectMCPServer{Name: n, Command: s.Command, Args: s.Args, Env: s.Env, URL: url, Headers: s.Headers})
	}
	return pf, skipped, nil
}

func sortedKeysOf[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// readProjectFile decodes one project file: a regular file (not a link),
// TOML and nothing else.
func readProjectFile(workspace, name string) (*projectFile, []ProjectItem, error) {
	path := filepath.Join(workspace, name)
	info, err := os.Lstat(path)
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil, errors.New("not a regular file (a link is not followed)")
	}
	if info.Size() > maxProjectFileSize {
		return nil, nil, fmt.Errorf("larger than %d KB", maxProjectFileSize>>10)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	pf := &projectFile{file: name}
	md, err := toml.Decode(string(data), pf)
	if err != nil {
		return nil, nil, err
	}
	if extracted := extractProjectPluginSettings(string(data), md); len(extracted) > 0 {
		pf.Plugins.Settings = extracted
	}
	var ignored []ProjectItem
	// Strip plugin-only oauth and index grants from project hooks and record
	// them as never allowed from project settings (Implements: OAUTH-09, PIDX-11, PRJ-24, SEC-01).
	events := pf.Hooks.Events()
	for _, event := range slices.Sorted(maps.Keys(events)) {
		list := *events[event]
		var strippedOAuth, strippedIndex bool
		for i := range list {
			if len(list[i].OAuth) > 0 {
				list[i].OAuth = nil
				strippedOAuth = true
			}
			if len(list[i].Index) > 0 {
				list[i].Index = nil
				strippedIndex = true
			}
		}
		if strippedOAuth {
			ignored = append(ignored, ProjectItem{File: name, Kind: ProjectSetting, Key: "hooks." + event + ".oauth", Reason: ReasonNever})
		}
		if strippedIndex {
			ignored = append(ignored, ProjectItem{File: name, Kind: ProjectSetting, Key: "hooks." + event + ".index", Reason: ReasonNever})
		}
	}
	for _, k := range md.Undecoded() {
		if isProjectPluginSettingsKey(md, k) {
			continue
		}
		key := k.String()
		if md.Type(k...) == "Hash" || md.Type(k...) == "ArrayHash" {
			continue // a table: its keys are reported
		}
		ignored = append(ignored, ProjectItem{File: name, Kind: ProjectSetting, Key: key, Reason: undecodedReason(key)})
	}
	return pf, ignored, nil
}

func undecodedReason(key string) string {
	for _, n := range neverFromProject {
		if key == n || strings.HasPrefix(key, n+".") {
			return ReasonNever
		}
	}
	return ReasonUnknown
}

// WithSource marks each of h's hooks as coming from file.
func WithSource(h HooksConfig, file string) HooksConfig {
	mark := func(list []HookConfig) []HookConfig {
		out := slices.Clone(list)
		for i := range out {
			out[i].Source = file
		}
		return out
	}
	return h.Map(mark)
}

// AppendHooks adds add's hooks after h's, event by event.
func AppendHooks(h, add HooksConfig) HooksConfig {
	more := add.Events()
	for event, list := range h.Events() {
		*list = append(*list, *more[event]...)
	}
	return h
}

func appendNew(list []string, v string) []string {
	if slices.Contains(list, v) {
		return list
	}
	return append(list, v)
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
