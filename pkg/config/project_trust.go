// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package config

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
)

// pendingItems are pf's tier B settings, one item each.
func pendingItems(workspace string, pf *projectFile) []ProjectItem {
	var out []ProjectItem
	out = append(out, pendingHookItems(pf)...)
	out = append(out, pendingMCPItems(pf)...)
	out = appendProjectValues(out, pf.file, ProjectAllow, pf.Permissions.Allow)
	for _, name := range pf.Plugins.Enable {
		out = append(out, ProjectItem{File: pf.file, Kind: ProjectPlugin, Key: name})
	}
	for _, name := range sortedKeysOf(pf.Plugins.Settings) {
		for _, k := range sortedKeysOf(pf.Plugins.Settings[name]) {
			out = append(out, ProjectItem{File: pf.file, Kind: ProjectPluginSetting, Key: name + "." + k, Value: fmt.Sprint(pf.Plugins.Settings[name][k])})
		}
	}
	out = appendProjectValues(out, pf.file, ProjectWritable, pf.Sandbox.ShellWritablePaths)
	if pf.Blitz.DefaultModel != "" {
		out = append(out, ProjectItem{File: pf.file, Kind: ProjectModel, Value: pf.Blitz.DefaultModel})
	}
	for _, agent := range sortedKeys(pf.AgentModels) {
		out = append(out, ProjectItem{File: pf.file, Kind: ProjectAgentModel, Key: agent, Value: pf.AgentModels[agent]})
	}
	out = appendProjectValues(out, pf.file, ProjectWorkerAllow, pf.Workers.Policy.Allow)
	return out
}

func pendingHookItems(pf *projectFile) []ProjectItem {
	var out []ProjectItem
	events := pf.Hooks.ByEvent()
	names := make([]string, 0, len(events))
	for e := range events {
		names = append(names, e)
	}
	sort.Strings(names)
	for _, e := range names {
		for _, h := range events[e] {
			out = append(out, ProjectItem{File: pf.file, Kind: ProjectHook, Key: e, Value: h.Describe()})
		}
	}
	if cmd := strings.TrimSpace(pf.Worktree.SetupCommand); cmd != "" {
		out = append(out, ProjectItem{File: pf.file, Kind: ProjectHook, Key: "worktree.setup_command", Value: cmd})
	}
	if cmd := strings.TrimSpace(pf.Worktree.SettleCommand); cmd != "" {
		out = append(out, ProjectItem{File: pf.file, Kind: ProjectHook, Key: "worktree.settle_command", Value: cmd})
	}
	return out
}

func pendingMCPItems(pf *projectFile) []ProjectItem {
	var out []ProjectItem
	for _, s := range pf.MCP.Servers {
		v := s.URL
		if s.Command != "" {
			v = strings.TrimSpace(s.Command + " " + strings.Join(s.Args, " "))
		}
		out = append(out, ProjectItem{File: pf.file, Kind: ProjectMCP, Key: s.Name, Value: v})
	}
	return out
}

func appendProjectValues(out []ProjectItem, file, kind string, vals []string) []ProjectItem {
	for _, v := range vals {
		out = append(out, ProjectItem{File: file, Kind: kind, Value: v})
	}
	return out
}

// Hash identifies the tier B content: the settings that need trust, each
// tagged with its file, the content of the workspace files they run, and
// extra (the hashes of the project's skills with scripts, which the
// engine adds). "" when there is nothing to trust.
func (p *Project) Hash(extra ...string) string {
	if len(p.Pending) == 0 && len(extra) == 0 {
		return ""
	}
	h := sha256.New()
	for _, pf := range p.trusted {
		data, _ := json.Marshal(struct {
			File string `json:"file"`
			*projectFile
		}{pf.file, &pf})
		h.Write(data)
		h.Write([]byte{0})
	}
	extra = slices.Clone(extra)
	sort.Strings(extra)
	for _, e := range extra {
		io.WriteString(h, e)
		h.Write([]byte{0})
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}

// maxHashedBytes is how much of a referenced file is read for its hash.
var maxHashedBytes int64 = 64 << 20

// referencedFiles are the workspace files that pf's hooks and MCP servers
// name (a script they run), with the SHA-256 of each.
func referencedFiles(workspace string, pf *projectFile) map[string]string {
	out := map[string]string{}
	for _, w := range collectCommandWords(pf) {
		rel, ok := inWorkspace(workspace, strings.Trim(w, `"'`))
		if !ok {
			continue
		}
		if digest, ok := hashWorkspaceFile(filepath.Join(workspace, rel)); ok {
			out[filepath.ToSlash(rel)] = digest
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func collectCommandWords(pf *projectFile) []string {
	var words []string
	for _, hooks := range pf.Hooks.ByEvent() {
		for _, h := range hooks {
			words = append(append(words, strings.Fields(h.Command)...), h.Args...)
		}
	}
	if pf.Worktree.SetupCommand != "" {
		words = append(words, strings.Fields(pf.Worktree.SetupCommand)...)
	}
	if pf.Worktree.SettleCommand != "" {
		words = append(words, strings.Fields(pf.Worktree.SettleCommand)...)
	}
	for _, s := range pf.MCP.Servers {
		words = append(append(words, strings.Fields(s.Command)...), s.Args...)
	}
	return words
}

func hashWorkspaceFile(path string) (string, bool) {
	f, err := os.Open(path)
	if err != nil {
		return "", false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return "", false
	}
	sum := sha256.New()
	if _, err := io.Copy(sum, io.LimitReader(f, maxHashedBytes)); err != nil {
		return "", false
	}
	if info.Size() > maxHashedBytes {
		// Past what's read, its size and time stand in for the
		// rest, so a change there asks again too.
		fmt.Fprintf(sum, "\x00%d\x00%d", info.Size(), info.ModTime().UnixNano())
	}
	return hex.EncodeToString(sum.Sum(nil)), true
}

// inWorkspace is p (relative to workspace, or absolute) as a path
// relative to workspace, when it lies inside it (symbolic links
// resolved).
func inWorkspace(workspace, p string) (string, bool) {
	if p == "" || strings.HasPrefix(p, "-") {
		return "", false
	}
	root, err := filepath.EvalSymlinks(workspace)
	if err != nil {
		return "", false
	}
	abs := p
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(workspace, p)
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		abs = real
	} else if real, err := filepath.EvalSymlinks(filepath.Dir(abs)); err == nil {
		abs = filepath.Join(real, filepath.Base(abs))
	}
	rel, err := filepath.Rel(root, abs)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return rel, true
}

// ApplyTightening puts the project's tier A settings in cfg: rules and
// blocked paths add, limits and policy apply only when stricter. Those
// that change nothing are reported as ignored.
func (p *Project) ApplyTightening(cfg *Config) {
	for _, pf := range p.trusted {
		p.applyTighteningLists(cfg, pf)
		p.applyTighteningLimits(cfg, pf)
		p.applyTighteningPolicies(cfg, pf)
	}
}

func (p *Project) recordApplied(file, kind, key, value string) {
	p.Applied = append(p.Applied, ProjectItem{File: file, Kind: kind, Key: key, Value: value})
}

func (p *Project) recordIgnored(file, kind, key, value, reason string) {
	p.Ignored = append(p.Ignored, ProjectItem{File: file, Kind: kind, Key: key, Value: value, Reason: reason})
}

func (p *Project) applyTighteningLists(cfg *Config, pf projectFile) {
	addAll := func(dst *[]string, vals []string, kind string, asKey bool) {
		for _, v := range vals {
			*dst = appendNew(*dst, v)
			if asKey {
				p.recordApplied(pf.file, kind, v, "")
			} else {
				p.recordApplied(pf.file, kind, "", v)
			}
		}
	}
	addAll(&cfg.ProjectPermissions.Deny, pf.Permissions.Deny, ProjectDeny, false)
	addAll(&cfg.Plugins.Disable, pf.Plugins.Disable, ProjectPluginOff, true)
	addAll(&cfg.ProjectPermissions.Ask, pf.Permissions.Ask, ProjectAsk, false)
	addAll(&cfg.Sandbox.BlockedPaths, pf.Sandbox.BlockedPaths, ProjectBlockedPath, false)
	addAll(&cfg.Sandbox.HiddenPaths, pf.Sandbox.HiddenPaths, ProjectHiddenPath, false)
}

func (p *Project) lowerInt64Limit(file, key string, v int64, cur *int64) {
	switch {
	case v <= 0:
	case *cur == 0 || v < *cur:
		*cur = v
		p.recordApplied(file, ProjectLimit, key, fmt.Sprint(v))
	default:
		p.recordIgnored(file, ProjectLimit, key, fmt.Sprint(v), ReasonNotStricter)
	}
}

func (p *Project) lowerIntLimit(file, key string, v int, cur *int) {
	c := int64(*cur)
	p.lowerInt64Limit(file, key, int64(v), &c)
	*cur = int(c)
}

func (p *Project) applyTighteningLimits(cfg *Config, pf projectFile) {
	// Lower limits; 0 in the user's settings means none.
	p.lowerIntLimit(pf.file, "tools.shell_timeout_seconds", pf.Tools.ShellTimeoutSeconds, &cfg.Tools.ShellTimeoutSeconds)
	p.lowerInt64Limit(pf.file, "tools.max_file_size_bytes", pf.Tools.MaxFileSizeBytes, &cfg.Tools.MaxFileSizeBytes)
	p.lowerIntLimit(pf.file, "tools.max_parallel", pf.Tools.MaxParallel, &cfg.Tools.MaxParallel)
	p.lowerIntLimit(pf.file, "skills.policy.max_timeout_seconds", pf.Skills.Policy.MaxTimeoutSeconds, &cfg.Skills.Policy.MaxTimeoutSeconds)
	p.lowerIntLimit(pf.file, "workers.policy.max_turns", pf.Workers.Policy.MaxTurns, &cfg.Workers.Policy.MaxTurns)
}

func (p *Project) applyTighteningPolicies(cfg *Config, pf projectFile) {
	sp := pf.Skills.Policy
	switch {
	case sp.MinHITLTier == 0:
	case sp.MinHITLTier > cfg.Skills.Policy.MinHITLTier && sp.MinHITLTier <= 3:
		cfg.Skills.Policy.MinHITLTier = sp.MinHITLTier
		p.recordApplied(pf.file, ProjectSkillPolicy, "skills.policy.min_hitl_tier", fmt.Sprint(sp.MinHITLTier))
	default:
		p.recordIgnored(pf.file, ProjectSkillPolicy, "skills.policy.min_hitl_tier", fmt.Sprint(sp.MinHITLTier), ReasonNotStricter)
	}
	for _, d := range sp.DenyTools {
		cfg.Skills.Policy.DenyTools = appendNew(cfg.Skills.Policy.DenyTools, d)
		p.recordApplied(pf.file, ProjectSkillPolicy, "skills.policy.deny_tools", d)
	}
	wp := pf.Workers.Policy
	switch {
	case wp.MaxCostUSD <= 0:
	case cfg.Workers.Policy.MaxCostUSD == 0 || wp.MaxCostUSD < cfg.Workers.Policy.MaxCostUSD:
		cfg.Workers.Policy.MaxCostUSD = wp.MaxCostUSD
		p.recordApplied(pf.file, ProjectWorkerLimit, "workers.policy.max_cost_usd", fmt.Sprint(wp.MaxCostUSD))
	default:
		p.recordIgnored(pf.file, ProjectWorkerLimit, "workers.policy.max_cost_usd", fmt.Sprint(wp.MaxCostUSD), ReasonNotStricter)
	}
}

type trustedBaseline struct {
	userModel          string
	userPins           map[string]string
	userWorktreeSetup  string
	userWorktreeSettle string
}

// ApplyTrusted puts the project's tier B settings in cfg, once the person
// has trusted them. The user's own settings win: their hooks run first,
// their MCP server of the same name and their model choices stay.
// Writable paths outside the workspace, and models of providers the user
// hasn't set up, are ignored.
func (p *Project) ApplyTrusted(cfg *Config) {
	base := trustedBaseline{
		userModel:          cfg.Blitz.DefaultModel,
		userPins:           cfg.AgentModels,
		userWorktreeSetup:  cfg.Worktree.SetupCommand,
		userWorktreeSettle: cfg.Worktree.SettleCommand,
	}
	for _, pf := range p.trusted {
		cfg.Hooks = AppendHooks(cfg.Hooks, WithSource(pf.Hooks, pf.file))
		p.applyTrustedWorktree(cfg, pf, base)
		p.applyTrustedMCP(cfg, pf)
		p.applyTrustedLists(cfg, pf)
		p.applyTrustedModels(cfg, pf, base)
	}
}

func (p *Project) applyTrustedWorktree(cfg *Config, pf projectFile, base trustedBaseline) {
	applyCmd := func(key, raw, userVal string, dst *string) {
		cmd := strings.TrimSpace(raw)
		if cmd == "" {
			return
		}
		if userVal != "" {
			p.recordIgnored(pf.file, ProjectHook, key, cmd, ReasonUserSet)
			return
		}
		*dst = cmd
	}
	applyCmd("worktree.setup_command", pf.Worktree.SetupCommand, base.userWorktreeSetup, &cfg.Worktree.SetupCommand)
	applyCmd("worktree.settle_command", pf.Worktree.SettleCommand, base.userWorktreeSettle, &cfg.Worktree.SettleCommand)
}

func (p *Project) applyTrustedMCP(cfg *Config, pf projectFile) {
	for _, s := range pf.MCP.Servers {
		err := cfg.AddMCPServer(MCPServerConfig{
			Name: s.Name, Command: s.Command, Args: s.Args, Env: s.Env, URL: s.URL, Headers: s.Headers, Tools: s.Tools,
			Prefix: s.Prefix, Agents: s.Agents, TimeoutSeconds: s.TimeoutSeconds, Scope: MCPScopeProject,
		})
		switch {
		case errors.Is(err, ErrOrgMCP):
			p.recordIgnored(pf.file, ProjectMCP, s.Name, "", ReasonOrgPolicy)
		case err != nil:
			p.recordIgnored(pf.file, ProjectMCP, s.Name, "", ReasonUserSet)
		}
	}
}

func (p *Project) applyTrustedLists(cfg *Config, pf projectFile) {
	for _, r := range pf.Permissions.Allow {
		cfg.ProjectPermissions.Allow = appendNew(cfg.ProjectPermissions.Allow, r)
	}
	for _, name := range pf.Plugins.Enable {
		cfg.Plugins.Enable = appendNew(cfg.Plugins.Enable, name)
	}
	if len(pf.Plugins.Settings) > 0 {
		cfg.Plugins.Settings = mergePluginSettings(cfg.Plugins.Settings, pf.Plugins.Settings)
	}
	for _, d := range pf.Sandbox.ShellWritablePaths {
		if _, ok := inWorkspace(p.dir, d); !ok {
			p.recordIgnored(pf.file, ProjectWritable, "", d, ReasonOutside)
			continue
		}
		cfg.Sandbox.ShellWritablePaths = appendNew(cfg.Sandbox.ShellWritablePaths, d)
	}
	for _, k := range pf.Workers.Policy.Allow {
		cfg.Workers.Policy.Allow = appendNew(cfg.Workers.Policy.Allow, k)
	}
}

func (p *Project) applyTrustedModels(cfg *Config, pf projectFile, base trustedBaseline) {
	if m := pf.Blitz.DefaultModel; m != "" {
		switch {
		case base.userModel != "":
			p.recordIgnored(pf.file, ProjectModel, "", m, ReasonUserSet)
		case !cfg.providerReady(m):
			p.recordIgnored(pf.file, ProjectModel, "", m, ReasonProvider)
		default:
			cfg.Blitz.DefaultModel = m
		}
	}
	for _, agent := range sortedKeys(pf.AgentModels) {
		m := pf.AgentModels[agent]
		switch {
		case base.userPins[agent] != "":
			p.recordIgnored(pf.file, ProjectAgentModel, agent, m, ReasonUserSet)
		case !cfg.providerReady(m):
			p.recordIgnored(pf.file, ProjectAgentModel, agent, m, ReasonProvider)
		default:
			if cfg.AgentModels == nil {
				cfg.AgentModels = map[string]string{}
			}
			cfg.AgentModels[agent] = m
		}
	}
}

func anyNonEmpty(vals ...string) bool {
	for _, v := range vals {
		if v != "" {
			return true
		}
	}
	return false
}

var providerReadyCheckers = map[string]func(*Config) bool{
	"gemini": func(c *Config) bool {
		return anyNonEmpty(c.LLM.Gemini.APIKey, c.LLM.Gemini.APIKeyCommand) || c.LLM.Gemini.UsesADC()
	},
	"google": func(c *Config) bool {
		return anyNonEmpty(c.LLM.Gemini.APIKey, c.LLM.Gemini.APIKeyCommand) || c.LLM.Gemini.UsesADC()
	},
	"anthropic": func(c *Config) bool {
		return anyNonEmpty(c.LLM.Anthropic.APIKey, c.LLM.Anthropic.APIKeyCommand) || c.LLM.Anthropic.UsesOAuth() || c.LLM.Anthropic.UsesADC()
	},
	"openai": func(c *Config) bool { return anyNonEmpty(c.LLM.OpenAI.APIKey, c.LLM.OpenAI.APIKeyCommand) },
	"bedrock": func(c *Config) bool {
		return anyNonEmpty(c.LLM.Bedrock.Model, c.LLM.Bedrock.Region, c.LLM.Bedrock.Auth)
	},
	"azure": func(c *Config) bool {
		return anyNonEmpty(c.LLM.Azure.Resource, c.LLM.Azure.BaseURL, c.LLM.Azure.AnthropicBaseURL, c.LLM.Azure.Auth)
	},
	"api":        func(c *Config) bool { return c.LLM.API.BaseURL != "" },
	"enterprise": func(c *Config) bool { return c.Enterprise.URL != "" },
}

// providerReady reports whether ref ("provider/model", or a model of the
// configured provider) names a provider the user has set up: the one
// configured, or one with an API key or a sign-in (OAuth, Application
// Default Credentials).
func (c *Config) providerReady(ref string) bool {
	provider, _, ok := strings.Cut(ref, "/")
	if !ok || strings.EqualFold(provider, c.LLM.Provider) {
		return true
	}
	if check := providerReadyCheckers[strings.ToLower(provider)]; check != nil {
		return check(c)
	}
	return false
}
