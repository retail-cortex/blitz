// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package plugins

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/retail-cortex/blitz/pkg/config"
)

// Loaded is a plugin a run uses, and where it came from.
type Loaded struct {
	*Plugin
	// Installed is its store entry; nil for a --plugin-dir one.
	Installed *Installed
}

// Apply loads the plugins cfg enables and adds what they bring to cfg without
// hash-pinned trust filtering (for unit tests and offline inspection).
// Runtime callers must use ApplyWithTrust to enforce PLG-52 hash-pinned trust.
func Apply(cfg *config.Config, store *Store) ([]Loaded, []string) {
	return ApplyWithTrust(cfg, store, nil)
}

// ApplyWithTrust loads the plugins cfg enables and adds what they bring to cfg:
// the store's enabled plugins (and those [plugins] enable names, from the
// user or a trusted project), less those [plugins] disable names, then
// cfg.Plugins.Dirs (--plugin-dir). A plugin whose files changed since it
// was installed or that contains a symbolic link isn't loaded. When trust is
// non-nil, only plugins globally trusted at their live content hash have their
// skills, agents, commands, hooks, and MCP servers added to cfg; untrusted
// plugins are still returned in []Loaded so Workspace.Plugins(), PluginReview,
// and TrustPlugin can surface them for review (Implements: PLG-45, PLG-48, PLG-52, SEC-01).
// Problems are returned, not fatal. When the organization's policy turns off
// the person's own plugins, none loads, and that's said once if any would have
// (spec_053_enterprise EN-35).
func ApplyWithTrust(cfg *config.Config, store *Store, trust *config.HashTrust) ([]Loaded, []string) {
	var problems []string
	list, err := store.List()
	if err != nil {
		problems = append(problems, err.Error())
	}
	if cfg.Org.PluginsOff() {
		if hasActivePlugins(cfg, list) {
			problems = append(problems, config.ErrOrgPlugins.Error()+": their skills, agents, commands, hooks and MCP servers aren't loaded")
		}
		return nil, problems
	}
	loaded, storeProblems := loadInstalled(cfg, store, list)
	problems = append(problems, storeProblems...)
	dirLoaded, dirProblems := loadPluginDirs(cfg.Plugins.Dirs)
	loaded = append(loaded, dirLoaded...)
	problems = append(problems, dirProblems...)
	for _, l := range loaded {
		if trust != nil && !isTrustedLoaded(l, trust) {
			continue
		}
		problems = append(problems, add(cfg, l.Plugin)...)
	}
	return loaded, problems
}

func isTrustedLoaded(l Loaded, trust *config.HashTrust) bool {
	if l.Plugin == nil || trust == nil || HasSymlink(l.Dir) {
		return false
	}
	liveHash, err := Hash(l.Dir)
	if err != nil || liveHash == "" {
		return false
	}
	if l.Installed != nil && l.Installed.Hash != "" && liveHash != l.Installed.Hash {
		return false
	}
	return trust.Reviewed(l.Dir, liveHash)
}

func isPluginEnabled(cfg *config.Config, i Installed) bool {
	return (i.Enabled || slices.Contains(cfg.Plugins.Enable, i.Name)) && !slices.Contains(cfg.Plugins.Disable, i.Name)
}

func hasActivePlugins(cfg *config.Config, list []Installed) bool {
	return len(cfg.Plugins.Dirs) > 0 || slices.ContainsFunc(list, func(i Installed) bool {
		return isPluginEnabled(cfg, i)
	})
}

func loadInstalled(cfg *config.Config, store *Store, list []Installed) ([]Loaded, []string) {
	var loaded []Loaded
	var problems []string
	for _, i := range list {
		if !isPluginEnabled(cfg, i) {
			continue
		}
		dir := store.PluginDir(i)
		if h, err := Hash(dir); err != nil || h != i.Hash || HasSymlink(dir) {
			problems = append(problems, fmt.Sprintf("plugin %s: its files changed since it was installed (reinstall it: blitz plugin update %s)", i.Name, i.Name))
			continue
		}
		p, err := Read(dir)
		if err != nil {
			problems = append(problems, fmt.Sprintf("plugin %s: %v", i.Name, err))
			continue
		}
		loaded = append(loaded, Loaded{Plugin: p, Installed: &i})
	}
	for _, name := range cfg.Plugins.Enable {
		if !slices.ContainsFunc(list, func(i Installed) bool { return i.Name == name }) {
			problems = append(problems, fmt.Sprintf("plugin %s is enabled but not installed", name))
		}
	}
	return loaded, problems
}

func loadPluginDirs(dirs []string) ([]Loaded, []string) {
	var loaded []Loaded
	var problems []string
	for _, d := range dirs {
		dir := config.ExpandHome(d)
		// Reject --plugin-dir trees containing symbolic links (Implements: PLG-45, PLG-52, SEC-01).
		if HasSymlink(dir) {
			problems = append(problems, fmt.Sprintf("--plugin-dir %s: contains a symbolic link (not loaded)", d))
			continue
		}
		p, err := Read(dir)
		if err != nil {
			problems = append(problems, fmt.Sprintf("--plugin-dir %s: %v", d, err))
			continue
		}
		loaded = append(loaded, Loaded{Plugin: p})
	}
	return loaded, problems
}

// add puts p's components in cfg.
func add(cfg *config.Config, p *Plugin) []string {
	var problems []string
	source := "plugin " + p.Name
	configJSON := MarshalPluginSettings(ResolvePluginSettings(p.ConfigParams, cfg.Plugins.PluginSettings(p.Name)))
	if len(p.Skills) > 0 {
		cfg.Skills.Paths = append(cfg.Skills.Paths, filepath.Join(p.Dir, SkillsDir))
	}
	if isDir(filepath.Join(p.Dir, AgentsDir)) {
		cfg.PluginAgentDirs = append(cfg.PluginAgentDirs, filepath.Join(p.Dir, AgentsDir))
	}
	if isDir(filepath.Join(p.Dir, CommandsDir)) {
		cfg.PluginCommandDirs = append(cfg.PluginCommandDirs, config.PluginDir{Dir: filepath.Join(p.Dir, CommandsDir), Plugin: p.Name})
	}
	oauthDeclared := p.OAuthByProvider()
	hooks := attachHooksIndex(attachHooksOAuth(rooted(p.Hooks, p.Dir, configJSON), p.Name, oauthDeclared), p.Name, p.Index)
	cfg.Hooks = config.AppendHooks(cfg.Hooks, config.WithSource(hooks, source))
	for _, s := range p.MCP {
		s = attachServerIndex(attachServerOAuth(rootedServer(s, p.Dir, configJSON), p.Name, oauthDeclared), p.Name, p.Index)
		switch err := cfg.AddMCPServer(s); {
		case errors.Is(err, config.ErrOrgMCP):
			problems = append(problems, fmt.Sprintf("plugin %s: MCP server %s isn't used: %v", p.Name, s.Name, err))
		case err != nil:
			problems = append(problems, fmt.Sprintf("plugin %s: an MCP server named %s exists already; the plugin's isn't used", p.Name, s.Name))
		}
	}
	return problems
}

// RootVar in a plugin's hooks and MCP servers is its directory.
const RootVar = "${BLITZ_PLUGIN_ROOT}"

// ConfigVar in a plugin's hooks and MCP servers is its resolved JSON settings.
const ConfigVar = "${BLITZ_PLUGIN_CONFIG}"

// ConfigEnvVar is the environment variable carrying resolved plugin settings JSON.
const ConfigEnvVar = "BLITZ_PLUGIN_CONFIG"

func expandPluginVars(s, dir, configJSON string) string {
	s = strings.ReplaceAll(s, RootVar, dir)
	return strings.ReplaceAll(s, ConfigVar, configJSON)
}

// rooted puts the plugin's directory and resolved settings in its hooks.
// Shell-evaluated Command expands only ${BLITZ_PLUGIN_ROOT} (never
// ${BLITZ_PLUGIN_CONFIG}) to prevent shell metacharacter injection via
// settings values; command hooks read settings from the BLITZ_PLUGIN_CONFIG
// environment variable (Implements: PLG-52, SEC-01).
func rooted(h config.HooksConfig, dir, configJSON string) config.HooksConfig {
	return h.Map(func(list []config.HookConfig) []config.HookConfig {
		out := slices.Clone(list)
		for i := range out {
			out[i].Command = strings.ReplaceAll(out[i].Command, RootVar, dir)
			out[i].Args = replaceAll(out[i].Args, dir, configJSON)
			env := make(map[string]string, len(out[i].Env)+1)
			for k, v := range out[i].Env {
				env[k] = expandPluginVars(v, dir, configJSON)
			}
			env[ConfigEnvVar] = configJSON
			out[i].Env = env
		}
		return out
	})
}

func attachHooksOAuth(h config.HooksConfig, pluginName string, oauthDeclared map[string]OAuthRequirement) config.HooksConfig {
	if len(oauthDeclared) == 0 {
		return h
	}
	return h.Map(func(list []config.HookConfig) []config.HookConfig {
		out := slices.Clone(list)
		for i := range out {
			if len(out[i].OAuth) > 0 {
				out[i].OAuth = slices.Clone(out[i].OAuth)
				out[i].OAuthScopes, out[i].OAuthRequired = filterOAuthMetadata(oauthDeclared, out[i].OAuth)
				out[i].OAuthPlugin = pluginName
			}
		}
		return out
	})
}

func rootedServer(s config.MCPServerConfig, dir, configJSON string) config.MCPServerConfig {
	s.Command = expandPluginVars(s.Command, dir, configJSON)
	s.Args = replaceAll(s.Args, dir, configJSON)
	if len(s.Env) > 0 || s.Command != "" {
		env := make(map[string]string, len(s.Env)+1)
		for k, v := range s.Env {
			env[k] = expandPluginVars(v, dir, configJSON)
		}
		if s.Command != "" {
			if _, exists := env[ConfigEnvVar]; !exists {
				env[ConfigEnvVar] = configJSON
			}
		}
		s.Env = env
	}
	return s
}

func attachServerOAuth(s config.MCPServerConfig, pluginName string, oauthDeclared map[string]OAuthRequirement) config.MCPServerConfig {
	if len(s.OAuth) == 0 {
		return s
	}
	s.OAuth = slices.Clone(s.OAuth)
	s.OAuthScopes, s.OAuthRequired = filterOAuthMetadata(oauthDeclared, s.OAuth)
	s.OAuthPlugin = pluginName
	return s
}

func attachHooksIndex(h config.HooksConfig, pluginName string, cap *IndexCapability) config.HooksConfig {
	if !cap.Enabled() {
		return h
	}
	return h.Map(func(list []config.HookConfig) []config.HookConfig {
		out := slices.Clone(list)
		for i := range out {
			if len(out[i].Index) > 0 {
				out[i].Index = slices.Clone(out[i].Index)
				out[i].IndexPlugin = pluginName
				out[i].IndexSearch = cap.Search
				out[i].IndexGraph = cap.Graph
			}
		}
		return out
	})
}

func attachServerIndex(s config.MCPServerConfig, pluginName string, cap *IndexCapability) config.MCPServerConfig {
	if len(s.Index) == 0 || !cap.Enabled() {
		return s
	}
	s.Index = slices.Clone(s.Index)
	s.IndexPlugin = pluginName
	s.IndexSearch = cap.Search
	s.IndexGraph = cap.Graph
	return s
}

func replaceAll(list []string, dir, configJSON string) []string {
	if list == nil {
		return nil
	}
	out := make([]string, len(list))
	for i, v := range list {
		out[i] = expandPluginVars(v, dir, configJSON)
	}
	return out
}

// HasSymlink reports whether dir holds a symbolic link (spec_033_plugins
// PLG-45, PLG-52). Installing copies only regular files, and Hash skips links,
// so one added later would change what loads while the hash still matched.
// Implements: PLG-52
func HasSymlink(dir string) bool {
	found := false
	_ = filepath.WalkDir(dir, func(_ string, d os.DirEntry, err error) error {
		if err == nil && d.Type()&os.ModeSymlink != 0 {
			found = true
			return filepath.SkipAll
		}
		return nil
	})
	return found
}

func isDir(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}
