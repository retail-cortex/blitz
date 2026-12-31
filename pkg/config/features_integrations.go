// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package config

import (
	"maps"
	"slices"
	"strings"
)

// HookConfig runs a command at a lifecycle point. The command receives a JSON
// event on stdin. Exit code 2 blocks the action (stderr is the reason); any
// other non-zero exit is reported and ignored unless FailClosed is set.
type HookConfig struct {
	Match string `toml:"match"` // tool-name glob for tool hooks; empty matches all
	// If is a permission rule, "shell(git push *)" say: a tool hook runs
	// only for calls it matches.
	If string `toml:"if"`
	// Type is how the hook runs: "command" (the default), "http" (the event
	// is POSTed to URL) or "prompt" (a model judges it against Prompt).
	Type string `toml:"type"`
	// Command is run with bash; it gets the event as JSON on stdin.
	Command string `toml:"command"`
	// Args, instead of Command, run a program directly, without a shell.
	Args []string `toml:"args"`
	// URL is where an http hook POSTs the event.
	URL string `toml:"url"`
	// Headers go with an http hook's request; $VAR and ${VAR} are replaced
	// by the variables AllowedEnvVars names (others stay as written).
	Headers        map[string]string `toml:"headers"`
	AllowedEnvVars []string          `toml:"allowed_env_vars"`
	// Prompt is what a prompt hook asks the model to judge the event by.
	Prompt string `toml:"prompt"`
	// Model is the prompt hook's model ("provider/model"; empty: the
	// auto mode's reviewer, else the main model).
	Model string `toml:"model"`
	// TimeoutSeconds stops the hook after this long (0: 30).
	TimeoutSeconds int `toml:"timeout_seconds"`
	// FailClosed blocks the action when the hook fails, not only on exit code
	// 2.
	FailClosed bool `toml:"fail_closed"`
	// OAuth lists OAuth provider IDs whose short-lived access tokens are
	// injected into this plugin hook via BLITZ_OAUTH_TOKENS (Implements: OAUTH-09, OAUTH-11).
	OAuth []string `toml:"oauth,omitempty"`
	// Index lists plugin index access levels ("read", "write") granted to this
	// plugin hook via PluginIndexBroker (Implements: PIDX-11, PIDX-13).
	Index []string `toml:"index,omitempty"`

	// Source is the project file a hook came from ("": the user's own
	// settings).
	Source string `toml:"-" json:"-"`
	// Env holds runtime environment variables injected for the hook (such as
	// BLITZ_PLUGIN_CONFIG for plugin hooks; never read from a file).
	Env map[string]string `toml:"-" json:"-"`
	// OAuthScopes maps each declared OAuth provider ID to the required scopes
	// from the owning plugin's [[oauth]] manifest (never read from a file;
	// Implements: OAUTH-09, OAUTH-11).
	OAuthScopes map[string][]string `toml:"-" json:"-"`
	// OAuthRequired records whether each declared OAuth provider is marked
	// required in the owning plugin's [[oauth]] manifest (never read from a
	// file; Implements: OAUTH-09, OAUTH-11).
	OAuthRequired map[string]bool `toml:"-" json:"-"`
	// OAuthPlugin names the owning plugin for OAuth token delivery and live
	// trust checks (never read from a file; Implements: OAUTH-09, OAUTH-11, SEC-01).
	OAuthPlugin string `toml:"-" json:"-"`
	// IndexPlugin names the owning plugin for PluginIndexBroker leases (never
	// read from a file; Implements: PIDX-11, PIDX-13).
	IndexPlugin string `toml:"-" json:"-"`
	// IndexSearch records whether the owning plugin declared [index] search = true
	// (never read from a file; Implements: PIDX-11, PIDX-13).
	IndexSearch bool `toml:"-" json:"-"`
	// IndexGraph records whether the owning plugin declared [index] graph = true
	// (never read from a file; Implements: PIDX-11, PIDX-13).
	IndexGraph bool `toml:"-" json:"-"`
}

// Hook types.
const (
	HookCommand = "command"
	HookHTTP    = "http"
	HookPrompt  = "prompt"
)

// Kind is the hook's type, "command" when unset.
func (h HookConfig) Kind() string {
	if h.Type == "" {
		return HookCommand
	}
	return h.Type
}

// Describe is what the hook runs, for people. An http hook's says the
// headers it sends and the environment variables they may carry, so
// trusting a project's hook shows what leaves the computer (PRJ-24). Plugin
// OAuth and index grants are also disclosed when declared
// (Implements: PRJ-24, PLG-52, OAUTH-09, PIDX-11).
func (h HookConfig) Describe() string {
	var base string
	switch h.Kind() {
	case HookHTTP:
		var with []string
		if len(h.Headers) > 0 {
			with = append(with, "headers "+strings.Join(slices.Sorted(maps.Keys(h.Headers)), ", "))
		}
		if len(h.AllowedEnvVars) > 0 {
			with = append(with, "environment variables "+strings.Join(h.AllowedEnvVars, ", "))
		}
		base = "POST " + h.URL
		if len(with) > 0 {
			base += " (" + strings.Join(with, "; ") + ")"
		}
	case HookPrompt:
		base = "prompt: " + h.Prompt
	default:
		if len(h.Args) > 0 {
			base = strings.Join(h.Args, " ")
		} else {
			base = h.Command
		}
	}
	var grants []string
	if len(h.OAuth) > 0 {
		grants = append(grants, "oauth: "+strings.Join(h.OAuth, ", "))
	}
	if len(h.Index) > 0 {
		grants = append(grants, "index: "+strings.Join(h.Index, ", "))
	}
	if len(grants) > 0 {
		return base + " [" + strings.Join(grants, ", ") + "]"
	}
	return base
}

// HooksConfig lists hooks per event.
type HooksConfig struct {
	PreTool      []HookConfig `toml:"pre_tool"`
	PostTool     []HookConfig `toml:"post_tool"`
	PromptSubmit []HookConfig `toml:"prompt_submit"`
	// Lifecycle events. session_start and prompt_submit output (plain
	// text, or additional_context) is given to the agent; stop may ask the
	// agent to continue; permission_request may answer an approval. The
	// rest only observe and run in the background.
	SessionStart      []HookConfig `toml:"session_start"`
	SessionEnd        []HookConfig `toml:"session_end"`
	Stop              []HookConfig `toml:"stop"`
	PostToolFailure   []HookConfig `toml:"post_tool_failure"`
	SubagentStart     []HookConfig `toml:"subagent_start"`
	SubagentStop      []HookConfig `toml:"subagent_stop"`
	PreCompact        []HookConfig `toml:"pre_compact"`
	PostCompact       []HookConfig `toml:"post_compact"`
	Notification      []HookConfig `toml:"notification"`
	PermissionRequest []HookConfig `toml:"permission_request"`
}

// Events gives a pointer to each event's hooks, by event name: the one
// list of events that ByEvent, Map and AppendHooks walk (a test holds it
// to HooksConfig's fields).
func (h *HooksConfig) Events() map[string]*[]HookConfig {
	return map[string]*[]HookConfig{
		"pre_tool": &h.PreTool, "post_tool": &h.PostTool, "prompt_submit": &h.PromptSubmit,
		"session_start": &h.SessionStart, "session_end": &h.SessionEnd, "stop": &h.Stop,
		"post_tool_failure": &h.PostToolFailure, "subagent_start": &h.SubagentStart, "subagent_stop": &h.SubagentStop,
		"pre_compact": &h.PreCompact, "post_compact": &h.PostCompact, "notification": &h.Notification,
		"permission_request": &h.PermissionRequest,
	}
}

// ByEvent returns the hooks for each event name.
func (h HooksConfig) ByEvent() map[string][]HookConfig {
	out := make(map[string][]HookConfig)
	for event, list := range h.Events() {
		out[event] = *list
	}
	return out
}

// Map returns h with each event's hooks replaced by fn's result for them.
func (h HooksConfig) Map(fn func([]HookConfig) []HookConfig) HooksConfig {
	for _, list := range h.Events() {
		*list = fn(*list)
	}
	return h
}

// All returns every configured hook.
func (h HooksConfig) All() []HookConfig {
	var out []HookConfig
	for _, list := range h.ByEvent() {
		out = append(out, list...)
	}
	return out
}

// MCPServerConfig describes a Model Context Protocol server. Exactly one of
// Command (stdio) or URL (streamable HTTP) is set.
type MCPServerConfig struct {
	// Name identifies the server, in mcp(server:tool) rules and /mcp.
	Name string `toml:"name"`
	// Command starts a stdio server.
	Command string `toml:"command"`
	// Args are the command's arguments.
	Args []string `toml:"args"`
	// Env are environment variables for the command.
	Env map[string]string `toml:"env"`
	// URL is a streamable HTTP server's address.
	URL string `toml:"url"`
	// Headers are sent with every request to an HTTP server.
	Headers map[string]string `toml:"headers"`
	// Disabled keeps the server configured without starting it
	// (blitz mcp disable).
	Disabled    bool     `toml:"disabled"`
	Tools       []string `toml:"tools"`        // optional allow-list of tool names
	AutoApprove bool     `toml:"auto_approve"` // skip approval for this server's tools
	Sandbox     *bool    `toml:"sandbox"`      // run stdio servers in the OS sandbox (default true)
	// Shared, for a global server (default true), runs one of it for
	// every workspace, from the home directory and with no workspace's
	// write access; false runs one in each workspace, as that workspace's
	// commands run.
	Shared *bool `toml:"shared"`
	// Prefix namespaces the server's tools: prefix "gh" exposes create_issue
	// as gh__create_issue, avoiding collisions with other servers and built-ins.
	Prefix string `toml:"prefix"`
	// Agents lists the agents offered this server's tools: empty means the
	// active primary agent only, "*" means every agent (including ones run
	// through invoke_agent).
	Agents []string `toml:"agents"`
	// TimeoutSeconds bounds one tool call (default 300). A server that fails
	// or times out twice in a row is paused, with growing back-off.
	TimeoutSeconds int `toml:"timeout_seconds"`
	// OAuth lists OAuth provider IDs whose credentials are supplied to this
	// plugin MCP server via BLITZ_OAUTH_TOKENS, loopback TokenBroker leases,
	// or {oauth:<provider>} HTTP headers (Implements: OAUTH-09, OAUTH-11).
	OAuth []string `toml:"oauth,omitempty"`
	// Index lists plugin index access levels ("read", "write") granted to this
	// plugin MCP server via PluginIndexBroker (Implements: PIDX-11, PIDX-13).
	Index []string `toml:"index,omitempty"`
	// Scope is where it's configured: global (the settings every workspace
	// shares), workspace (one workspace's own, in ~/.blitz) or project (a
	// trusted .blitz/settings.toml); "" for one Blitz adds itself.
	Scope string `toml:"-"`
	// OffHere: a global server this workspace turned off (MCPConfig.Off);
	// Disabled is set too.
	OffHere bool `toml:"-"`
	// InProcess names a server Blitz runs inside its own process, in place
	// of a command or URL ("databases", spec_046_databases). Blitz sets it;
	// settings files can't.
	InProcess string `toml:"-"`
	// Fingerprint changes when an in-process server's files do, so a
	// reload restarts it.
	Fingerprint string `toml:"-"`
	// ReadOnlyTools run without asking: tools Blitz knows can't change
	// anything (a read-only database's).
	ReadOnlyTools []string `toml:"-"`
	// FileSettings are an in-process server's settings that name a file,
	// by source type (SQLite's database): a relative one is resolved
	// where its file belongs (spec_046_databases DB-17).
	FileSettings map[string][]string `toml:"-"`
	// WorkspaceOnly are an in-process server's files (of Args) whose
	// ${NAME}s it fills only from the workspace's own secrets, which Env
	// holds apart from the rest (spec_047_connectors CON-09).
	WorkspaceOnly []string `toml:"-"`
	// FileTexts are an in-process server's files (of Args) read as these
	// texts instead: an older connection file brought up to date
	// (spec_046_databases DB-21), its own left as it is.
	FileTexts map[string]string `toml:"-"`
	// OAuthScopes maps each declared OAuth provider ID to the required scopes
	// from the owning plugin's [[oauth]] manifest (never read from a file;
	// Implements: OAUTH-09, OAUTH-11).
	OAuthScopes map[string][]string `toml:"-" json:"-"`
	// OAuthRequired records whether each declared OAuth provider is marked
	// required in the owning plugin's [[oauth]] manifest (never read from a
	// file; Implements: OAUTH-09, OAUTH-11).
	OAuthRequired map[string]bool `toml:"-" json:"-"`
	// OAuthPlugin names the plugin that owns this MCP server for TokenBroker
	// lease attribution (never read from a file; Implements: OAUTH-11).
	OAuthPlugin string `toml:"-" json:"-"`
	// IndexPlugin names the owning plugin for PluginIndexBroker leases (never
	// read from a file; Implements: PIDX-11, PIDX-13).
	IndexPlugin string `toml:"-" json:"-"`
	// IndexSearch records whether the owning plugin declared [index] search = true
	// (never read from a file; Implements: PIDX-11, PIDX-13).
	IndexSearch bool `toml:"-" json:"-"`
	// IndexGraph records whether the owning plugin declared [index] graph = true
	// (never read from a file; Implements: PIDX-11, PIDX-13).
	IndexGraph bool `toml:"-" json:"-"`
}

// MCPConfig lists MCP servers.
type MCPConfig struct {
	Servers []MCPServerConfig `toml:"servers"`
	// Off names global servers turned off in one workspace: read from the
	// workspace's own settings file only (the global file's is ignored),
	// so a workspace never changes what the others run.
	Off []string `toml:"off"`
}

// Where an MCP server is configured (MCPServerConfig.Scope).
const (
	MCPScopeGlobal    = "global"
	MCPScopeWorkspace = "workspace"
	MCPScopeProject   = "project"
)

// BrowserConfig controls the browser tool (spec_027_parity §5.2): a
// Chromium-family browser the agent drives, in its own profile, reaching
// what the web rules allow.
type BrowserConfig struct {
	// Enabled offers the browser tool (with web.enabled and network
	// access).
	Enabled bool `toml:"enabled"`
	// Path is the browser to run; empty finds Chrome, Chromium, Edge or
	// Brave.
	Path string `toml:"path"`
	// Visible shows the browser's window instead of running headless.
	Visible bool `toml:"visible"`
	// AllowLocal lets it reach localhost and private addresses, to test
	// the user's own app.
	AllowLocal bool `toml:"allow_local"`
	// AllowScripts runs the agent's page scripts without asking.
	AllowScripts bool `toml:"allow_scripts"`
	// Width and Height are the viewport (1280×800).
	Width  int `toml:"width"`
	Height int `toml:"height"`
	// Show is how the agent browses while the desktop app is open
	// (spec_050_agent_browser): "watch", in a tab you see; "silent", off
	// screen; or "ask" (the default), the first time in each chat.
	// Without the app, the headless browser.
	Show string `toml:"show"`
	// Open is where a page the user asks to open shows while the desktop
	// app is open (AB-10): "embedded", a web tab of the app's; "system",
	// the system's browser; or "ask" (the default), the first time in
	// each chat. Without the app, the system's browser.
	Open string `toml:"open"`
}

// BrowserShows are browser.show's values.
var BrowserShows = []string{"ask", "watch", "silent"}

// BrowserOpens are browser.open's values.
var BrowserOpens = []string{"ask", "embedded", "system"}

// LSPServerConfig is a language server: the command that runs it (over
// stdio), and the file extensions or filenames it's for.
type LSPServerConfig struct {
	// Command and its arguments, e.g. ["gopls"] or
	// ["typescript-language-server", "--stdio"].
	Command []string `toml:"command"`
	// Extensions are the files it serves, with the dot ([".go"]) or exact
	// base filenames without a leading dot (["BUILD", "WORKSPACE"]).
	Extensions []string `toml:"extensions"`
	// Disabled turns a built-in server off.
	Disabled bool `toml:"disabled"`
	// WSL runs the language server inside Windows Subsystem for Linux:
	// empty uses the host (or auto-detects WSL for \\wsl.localhost
	// workspaces), "true" or "default" uses the default WSL distro, and
	// any other value names a specific WSL distro.
	WSL string `toml:"wsl"`
}

// DefaultLSPServers are the language servers used when installed.
var DefaultLSPServers = map[string]LSPServerConfig{
	"go":         {Command: []string{"gopls"}, Extensions: []string{".go"}},
	"typescript": {Command: []string{"typescript-language-server", "--stdio"}, Extensions: []string{".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs"}},
	"python":     {Command: []string{"pyright-langserver", "--stdio"}, Extensions: []string{".py"}},
	"rust":       {Command: []string{"rust-analyzer"}, Extensions: []string{".rs"}},
	"r":          {Command: []string{"R", "--slave", "--no-save", "--no-restore", "-e", "languageserver::run()"}, Extensions: []string{".r", ".rmd", ".qmd", ".rprofile"}},
	"starlark":   {Command: []string{"starpls"}, Extensions: []string{".bzl", ".star", ".bazel", "BUILD", "WORKSPACE"}},
}

// LSPServers are the language servers in force: the built-in ones with
// the settings' changes, then those the settings add (by language name).
func (c *Config) LSPServers() map[string]LSPServerConfig {
	out := map[string]LSPServerConfig{}
	for lang, d := range DefaultLSPServers {
		out[lang] = d
	}
	for lang, s := range c.LSP {
		d := out[lang]
		if len(s.Command) > 0 {
			d.Command = s.Command
		}
		if len(s.Extensions) > 0 {
			d.Extensions = s.Extensions
		}
		if s.WSL != "" {
			d.WSL = s.WSL
		}
		d.Disabled = s.Disabled
		if d.Disabled || len(d.Command) == 0 || len(d.Extensions) == 0 {
			delete(out, lang)
			continue
		}
		out[lang] = d
	}
	return out
}

// NetworkConfig is how Blitz reaches the network. Proxies come from the
// environment (HTTPS_PROXY, HTTP_PROXY, NO_PROXY).
type NetworkConfig struct {
	// CAFile is a PEM file of certificate authorities to trust besides the
	// system's (a company's TLS-inspecting proxy).
	CAFile string `toml:"ca_file"`
}

// PluginsConfig chooses plugins beyond those enabled in the store
// (blitz plugin enable): Enable turns installed ones on (from the user, or
// a trusted project), Disable off (the user, or any project), and Settings
// holds per-plugin dynamic configuration from [plugins.<plugin-name>] tables.
type PluginsConfig struct {
	// Enable turns installed plugins on, by name.
	Enable []string `toml:"enable"`
	// Disable turns installed plugins off, by name; it wins over Enable.
	Disable []string `toml:"disable"`
	// Dirs are plugins loaded from directories for a run (--plugin-dir).
	Dirs []string `toml:"-"`
	// Settings holds per-plugin configuration tables decoded from
	// [plugins.<plugin-name>], keyed by plugin name then parameter key.
	Settings map[string]map[string]any `toml:"-"`
}

// PluginSettings returns a defensive copy of the configured settings map for
// plugin name, or nil when no settings are configured for that plugin.
func (p PluginsConfig) PluginSettings(name string) map[string]any {
	raw := p.Settings[name]
	if len(raw) == 0 {
		return nil
	}
	out := make(map[string]any, len(raw))
	for k, v := range raw {
		out[k] = clonePluginValue(v)
	}
	return out
}

// PluginDir is a plugin's command directory.
type PluginDir struct {
	Dir, Plugin string
}

// WebConfig controls the web_fetch tool.
type WebConfig struct {
	// Enabled offers the web_fetch tool.
	Enabled      bool     `toml:"enabled"`
	AllowDomains []string `toml:"allow_domains"` // fetched without approval (globs like *.go.dev)
	// DenyDomains are never fetched (globs).
	DenyDomains  []string `toml:"deny_domains"`
	AllowPrivate bool     `toml:"allow_private"` // permit localhost/private network targets
	// MaxBytes is the most of a page web_fetch reads.
	MaxBytes int64 `toml:"max_bytes"`
	// TimeoutSeconds stops a fetch or search that takes longer.
	TimeoutSeconds int `toml:"timeout_seconds"`
	// BrowserFallback has web_fetch load a page in the browser when a
	// plain request gets a bot check or a page that needs JavaScript (with
	// [browser] enabled; spec_008_web WEB-09).
	BrowserFallback bool `toml:"browser_fallback"`
	// SearchProvider enables web_search and /search web: "brave",
	// "tavily", "searxng" (self-hosted, needs SearchURL), or "google"
	// (Gemini's grounding with Google Search; uses the Gemini API key).
	// Empty disables it.
	SearchProvider string `toml:"search_provider"`
	SearchAPIKey   string `toml:"search_api_key"` // or BRAVE_API_KEY / TAVILY_API_KEY / GEMINI_API_KEY
	// SearchURL is a SearXNG instance's address, for search_provider
	// "searxng".
	SearchURL string `toml:"search_url"`
	// SearchModel is the Gemini model that runs "google" searches
	// (default: llm.gemini.model, else gemini-4-argon).
	SearchModel string `toml:"search_model"`
	// SearchMaxResults is how many results a web search returns (0: 5).
	SearchMaxResults int `toml:"search_max_results"`
}
