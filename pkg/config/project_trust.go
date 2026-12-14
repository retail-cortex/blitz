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
	add := func(kind, key, value string) {
		out = append(out, ProjectItem{File: pf.file, Kind: kind, Key: key, Value: value})
	}
	events := pf.Hooks.ByEvent()
	names := make([]string, 0, len(events))
	for e := range events {
		names = append(names, e)
	}
	sort.Strings(names)
	for _, e := range names {
		for _, h := range events[e] {
			add(ProjectHook, e, h.Describe())
		}
	}
	if cmd := strings.TrimSpace(pf.Worktree.SetupCommand); cmd != "" {
		add(ProjectHook, "worktree.setup_command", cmd)
	}
	if cmd := strings.TrimSpace(pf.Worktree.SettleCommand); cmd != "" {
		add(ProjectHook, "worktree.settle_command", cmd)
	}
	for _, s := range pf.MCP.Servers {
		v := s.URL
		if s.Command != "" {
			v = strings.TrimSpace(s.Command + " " + strings.Join(s.Args, " "))
		}
		add(ProjectMCP, s.Name, v)
	}
	for _, r := range pf.Permissions.Allow {
		add(ProjectAllow, "", r)
	}
	for _, name := range pf.Plugins.Enable {
		add(ProjectPlugin, name, "")
	}
	for _, d := range pf.Sandbox.ShellWritablePaths {
		add(ProjectWritable, "", d)
	}
	if pf.Blitz.DefaultModel != "" {
		add(ProjectModel, "", pf.Blitz.DefaultModel)
	}
	for _, agent := range sortedKeys(pf.AgentModels) {
		add(ProjectAgentModel, agent, pf.AgentModels[agent])
	}
	for _, k := range pf.Workers.Policy.Allow {
		add(ProjectWorkerAllow, "", k)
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
	out := map[string]string{}
	for _, w := range words {
		rel, ok := inWorkspace(workspace, strings.Trim(w, `"'`))
		if !ok {
			continue
		}
		f, err := os.Open(filepath.Join(workspace, rel))
		if err != nil {
			continue
		}
		info, err := f.Stat()
		if err == nil && info.Mode().IsRegular() {
			sum := sha256.New()
			if _, err := io.Copy(sum, io.LimitReader(f, maxHashedBytes)); err == nil {
				if info.Size() > maxHashedBytes {
					// Past what's read, its size and time stand in for the
					// rest, so a change there asks again too.
					fmt.Fprintf(sum, "\x00%d\x00%d", info.Size(), info.ModTime().UnixNano())
				}
				out[filepath.ToSlash(rel)] = hex.EncodeToString(sum.Sum(nil))
			}
		}
		f.Close()
	}
	if len(out) == 0 {
		return nil
	}
	return out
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
		applied := func(kind, key, value string) {
			p.Applied = append(p.Applied, ProjectItem{File: pf.file, Kind: kind, Key: key, Value: value})
		}
		notStricter := func(kind, key, value string) {
			p.Ignored = append(p.Ignored, ProjectItem{File: pf.file, Kind: kind, Key: key, Value: value, Reason: ReasonNotStricter})
		}
		for _, r := range pf.Permissions.Deny {
			cfg.ProjectPermissions.Deny = appendNew(cfg.ProjectPermissions.Deny, r)
			applied(ProjectDeny, "", r)
		}
		for _, name := range pf.Plugins.Disable {
			cfg.Plugins.Disable = appendNew(cfg.Plugins.Disable, name)
			applied(ProjectPluginOff, name, "")
		}
		for _, r := range pf.Permissions.Ask {
			cfg.ProjectPermissions.Ask = appendNew(cfg.ProjectPermissions.Ask, r)
			applied(ProjectAsk, "", r)
		}
		for _, b := range pf.Sandbox.BlockedPaths {
			cfg.Sandbox.BlockedPaths = appendNew(cfg.Sandbox.BlockedPaths, b)
			applied(ProjectBlockedPath, "", b)
		}
		for _, h := range pf.Sandbox.HiddenPaths {
			cfg.Sandbox.HiddenPaths = appendNew(cfg.Sandbox.HiddenPaths, h)
			applied(ProjectHiddenPath, "", h)
		}
		// Lower limits; 0 in the user's settings means none.
		lower := func(key string, v int64, cur *int64) {
			switch {
			case v <= 0:
			case *cur == 0 || v < *cur:
				*cur = v
				applied(ProjectLimit, key, fmt.Sprint(v))
			default:
				notStricter(ProjectLimit, key, fmt.Sprint(v))
			}
		}
		lowerInt := func(key string, v int, cur *int) {
			c := int64(*cur)
			lower(key, int64(v), &c)
			*cur = int(c)
		}
		lowerInt("tools.shell_timeout_seconds", pf.Tools.ShellTimeoutSeconds, &cfg.Tools.ShellTimeoutSeconds)
		lower("tools.max_file_size_bytes", pf.Tools.MaxFileSizeBytes, &cfg.Tools.MaxFileSizeBytes)
		lowerInt("tools.max_parallel", pf.Tools.MaxParallel, &cfg.Tools.MaxParallel)

		sp := pf.Skills.Policy
		switch {
		case sp.MinHITLTier == 0:
		case sp.MinHITLTier > cfg.Skills.Policy.MinHITLTier && sp.MinHITLTier <= 3:
			cfg.Skills.Policy.MinHITLTier = sp.MinHITLTier
			applied(ProjectSkillPolicy, "skills.policy.min_hitl_tier", fmt.Sprint(sp.MinHITLTier))
		default:
			notStricter(ProjectSkillPolicy, "skills.policy.min_hitl_tier", fmt.Sprint(sp.MinHITLTier))
		}
		lowerInt("skills.policy.max_timeout_seconds", sp.MaxTimeoutSeconds, &cfg.Skills.Policy.MaxTimeoutSeconds)
		for _, d := range sp.DenyTools {
			cfg.Skills.Policy.DenyTools = appendNew(cfg.Skills.Policy.DenyTools, d)
			applied(ProjectSkillPolicy, "skills.policy.deny_tools", d)
		}

		wp := pf.Workers.Policy
		lowerInt("workers.policy.max_turns", wp.MaxTurns, &cfg.Workers.Policy.MaxTurns)
		switch {
		case wp.MaxCostUSD <= 0:
		case cfg.Workers.Policy.MaxCostUSD == 0 || wp.MaxCostUSD < cfg.Workers.Policy.MaxCostUSD:
			cfg.Workers.Policy.MaxCostUSD = wp.MaxCostUSD
			applied(ProjectWorkerLimit, "workers.policy.max_cost_usd", fmt.Sprint(wp.MaxCostUSD))
		default:
			notStricter(ProjectWorkerLimit, "workers.policy.max_cost_usd", fmt.Sprint(wp.MaxCostUSD))
		}
	}
}

// ApplyTrusted puts the project's tier B settings in cfg, once the person
// has trusted them. The user's own settings win: their hooks run first,
// their MCP server of the same name and their model choices stay.
// Writable paths outside the workspace, and models of providers the user
// hasn't set up, are ignored.
func (p *Project) ApplyTrusted(cfg *Config) {
	ignore := func(pf projectFile, kind, key, value, reason string) {
		p.Ignored = append(p.Ignored, ProjectItem{File: pf.file, Kind: kind, Key: key, Value: value, Reason: reason})
	}
	userModel := cfg.Blitz.DefaultModel
	userPins := cfg.AgentModels
	userWorktreeSetup := cfg.Worktree.SetupCommand
	userWorktreeSettle := cfg.Worktree.SettleCommand
	for _, pf := range p.trusted {
		cfg.Hooks = AppendHooks(cfg.Hooks, WithSource(pf.Hooks, pf.file))
		if cmd := strings.TrimSpace(pf.Worktree.SetupCommand); cmd != "" {
			if userWorktreeSetup != "" {
				ignore(pf, ProjectHook, "worktree.setup_command", cmd, ReasonUserSet)
			} else {
				cfg.Worktree.SetupCommand = cmd
			}
		}
		if cmd := strings.TrimSpace(pf.Worktree.SettleCommand); cmd != "" {
			if userWorktreeSettle != "" {
				ignore(pf, ProjectHook, "worktree.settle_command", cmd, ReasonUserSet)
			} else {
				cfg.Worktree.SettleCommand = cmd
			}
		}
		for _, s := range pf.MCP.Servers {
			err := cfg.AddMCPServer(MCPServerConfig{
				Name: s.Name, Command: s.Command, Args: s.Args, Env: s.Env, URL: s.URL, Headers: s.Headers, Tools: s.Tools,
				Prefix: s.Prefix, Agents: s.Agents, TimeoutSeconds: s.TimeoutSeconds, Scope: MCPScopeProject,
			})
			switch {
			case errors.Is(err, ErrOrgMCP):
				ignore(pf, ProjectMCP, s.Name, "", ReasonOrgPolicy)
			case err != nil:
				ignore(pf, ProjectMCP, s.Name, "", ReasonUserSet)
			}
		}
		for _, r := range pf.Permissions.Allow {
			cfg.ProjectPermissions.Allow = appendNew(cfg.ProjectPermissions.Allow, r)
		}
		for _, name := range pf.Plugins.Enable {
			cfg.Plugins.Enable = appendNew(cfg.Plugins.Enable, name)
		}
		for _, d := range pf.Sandbox.ShellWritablePaths {
			if _, ok := inWorkspace(p.dir, d); !ok {
				ignore(pf, ProjectWritable, "", d, ReasonOutside)
				continue
			}
			cfg.Sandbox.ShellWritablePaths = appendNew(cfg.Sandbox.ShellWritablePaths, d)
		}
		if m := pf.Blitz.DefaultModel; m != "" {
			switch {
			case userModel != "":
				ignore(pf, ProjectModel, "", m, ReasonUserSet)
			case !cfg.providerReady(m):
				ignore(pf, ProjectModel, "", m, ReasonProvider)
			default:
				cfg.Blitz.DefaultModel = m
			}
		}
		for _, agent := range sortedKeys(pf.AgentModels) {
			m := pf.AgentModels[agent]
			switch {
			case userPins[agent] != "":
				ignore(pf, ProjectAgentModel, agent, m, ReasonUserSet)
			case !cfg.providerReady(m):
				ignore(pf, ProjectAgentModel, agent, m, ReasonProvider)
			default:
				if cfg.AgentModels == nil {
					cfg.AgentModels = map[string]string{}
				}
				cfg.AgentModels[agent] = m
			}
		}
		for _, k := range pf.Workers.Policy.Allow {
			cfg.Workers.Policy.Allow = appendNew(cfg.Workers.Policy.Allow, k)
		}
	}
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
	switch strings.ToLower(provider) {
	case "gemini", "google":
		return c.LLM.Gemini.APIKey != "" || c.LLM.Gemini.APIKeyCommand != "" || c.LLM.Gemini.UsesADC()
	case "anthropic":
		return c.LLM.Anthropic.APIKey != "" || c.LLM.Anthropic.APIKeyCommand != "" || c.LLM.Anthropic.UsesOAuth() || c.LLM.Anthropic.UsesADC()
	case "openai":
		return c.LLM.OpenAI.APIKey != "" || c.LLM.OpenAI.APIKeyCommand != ""
	case "bedrock":
		return c.LLM.Bedrock.Model != "" || c.LLM.Bedrock.Region != "" || c.LLM.Bedrock.Auth != ""
	case "azure":
		return c.LLM.Azure.Resource != "" || c.LLM.Azure.BaseURL != "" || c.LLM.Azure.AnthropicBaseURL != "" || c.LLM.Azure.Auth != ""
	case "api":
		return c.LLM.API.BaseURL != ""
	case "enterprise":
		return c.Enterprise.URL != ""
	}
	return false
}
