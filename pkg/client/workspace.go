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

package client

import (
	"context"
	"errors"
	"strings"

	"connectrpc.com/connect"
	"github.com/retail-cortex/blitz/pkg/api"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
)

// settings is the service's settings plus whether images are enabled.
type settings struct {
	api.Settings
	ImagesEnabled bool
}

func (r *Remote) getSettings() settings {
	res, err := r.workspaces.GetSettings(context.Background(), connect.NewRequest(&pb.GetSettingsRequest{Workspace: r.dir}))
	if err != nil {
		r.failed("reading settings", err)
		return settings{}
	}
	m := res.Msg
	return settings{Settings: api.Settings{
		Agency: m.Agency,
		Model:  api.ModelInfo{Name: m.Model, Provider: m.Provider}, Agent: m.Agent, Locale: m.Locale,
		PermissionMode: m.PermissionMode, ModeNote: m.ModeNote, Effort: m.Effort, Style: m.Style,
		SpeechModel: m.SpeechModel, SpeechError: m.SpeechError,
		ImageModel: m.ImageModel, ImageError: m.ImageError,
	}, ImagesEnabled: m.ImagesEnabled}
}

// Settings returns the workspace's run settings: agent, model, mode,
// effort, agency, language (WorkspaceService.GetSettings).
func (r *Remote) Settings() api.Settings { return r.getSettings().Settings }

// Set changes one run setting (such as effort or agency) and returns its
// key as applied (WorkspaceService.SetSetting).
func (r *Remote) Set(ctx context.Context, key, value string) (string, error) {
	res, err := r.workspaces.SetSetting(ctx, connect.NewRequest(&pb.SetSettingRequest{Workspace: r.dir, Key: key, Value: value}))
	if err != nil {
		return strings.ToLower(strings.TrimSpace(key)), fromAPI(err)
	}
	return res.Msg.Key, nil
}

// ListCommands lists the workspace's custom slash commands
// (WorkspaceService.ListCommands) (on failure, warn is told and it returns nothing).
func (r *Remote) ListCommands() []api.CommandInfo {
	res, err := r.workspaces.ListCommands(context.Background(), connect.NewRequest(&pb.ListCommandsRequest{Workspace: r.dir}))
	if err != nil {
		r.failed("listing commands", err)
		return nil
	}
	var out []api.CommandInfo
	for _, c := range res.Msg.Commands {
		out = append(out, api.CommandInfo{Name: c.Name, Description: c.Description, ArgumentHint: c.ArgumentHint, Source: c.Source})
	}
	return out
}

// ListPermissionRules lists the allow, ask and deny rules in effect
// (WorkspaceService.ListPermissionRules) (on failure, warn is told and it returns nothing).
func (r *Remote) ListPermissionRules() []api.PermissionRule {
	res, err := r.workspaces.ListPermissionRules(context.Background(), connect.NewRequest(&pb.ListPermissionRulesRequest{Workspace: r.dir}))
	if err != nil {
		r.failed("listing permission rules", err)
		return nil
	}
	var out []api.PermissionRule
	for _, x := range res.Msg.Rules {
		out = append(out, api.PermissionRule{Effect: x.Effect, Rule: x.Rule, Source: x.Source})
	}
	return out
}

// AddPermissionRule adds a rule with its effect (allow, ask or deny), for
// the session or, with save, in the configuration (WorkspaceService.AddPermissionRule).
func (r *Remote) AddPermissionRule(effect, rule string, save api.Scope) (api.PermissionChange, error) {
	res, err := r.workspaces.AddPermissionRule(context.Background(), connect.NewRequest(&pb.AddPermissionRuleRequest{Workspace: r.dir, Effect: effect, Rule: rule, Save: save != api.ScopeSession, Scope: string(save)}))
	if err != nil {
		return api.PermissionChange{}, fromAPI(err)
	}
	return api.PermissionChange{Rule: res.Msg.Rule, NextStart: res.Msg.NextStart, Saved: saved(res.Msg.Saved)}, nil
}

// RemovePermissionRule removes a rule, from the session or, with save, from
// the configuration (WorkspaceService.RemovePermissionRule).
func (r *Remote) RemovePermissionRule(rule string, save api.Scope) (api.PermissionChange, error) {
	res, err := r.workspaces.RemovePermissionRule(context.Background(), connect.NewRequest(&pb.RemovePermissionRuleRequest{Workspace: r.dir, Rule: rule, Save: save != api.ScopeSession, Scope: string(save)}))
	if err != nil {
		return api.PermissionChange{}, fromAPI(err)
	}
	return api.PermissionChange{Rule: res.Msg.Rule, Removed: int(res.Msg.Removed), Saved: saved(res.Msg.Saved)}, nil
}

// SetPermissionMode sets the permission mode (default, accept-edits,
// plan, auto, dont-ask or bypass) and returns it (WorkspaceService.SetPermissionMode).
func (r *Remote) SetPermissionMode(mode string) (string, error) {
	res, err := r.workspaces.SetPermissionMode(context.Background(), connect.NewRequest(&pb.SetPermissionModeRequest{Workspace: r.dir, Mode: mode}))
	if err != nil {
		return "", fromAPI(err)
	}
	return res.Msg.Mode, nil
}

func (r *Remote) listSkills(query string) []api.SkillInfo {
	res, err := r.workspaces.ListSkills(context.Background(), connect.NewRequest(&pb.ListSkillsRequest{Workspace: r.dir, Query: query}))
	if err != nil {
		r.failed("listing skills", err)
		return nil
	}
	out := make([]api.SkillInfo, len(res.Msg.Skills))
	for i, s := range res.Msg.Skills {
		out[i] = skill(s)
	}
	return out
}

// ListSkills lists the skills the workspace offers (WorkspaceService.ListSkills).
func (r *Remote) ListSkills() []api.SkillInfo { return r.listSkills("") }

// SearchSkills lists the skills matching query (WorkspaceService.ListSkills).
func (r *Remote) SearchSkills(query string) []api.SkillInfo { return r.listSkills(query) }

// Skill returns the named skill, and whether it exists (WorkspaceService.GetSkill).
func (r *Remote) Skill(name string) (api.SkillInfo, bool) {
	res, err := r.workspaces.GetSkill(context.Background(), connect.NewRequest(&pb.GetSkillRequest{Workspace: r.dir, Name: name}))
	if err != nil {
		if connect.CodeOf(err) != connect.CodeNotFound {
			r.failed("reading a skill", err)
		}
		return api.SkillInfo{}, false
	}
	return skill(res.Msg.Skill), true
}

// ListEnvs lists the Python environments skills' scripts use (WorkspaceService.ListEnvs).
func (r *Remote) ListEnvs() ([]api.Env, error) {
	res, err := r.workspaces.ListEnvs(context.Background(), connect.NewRequest(&pb.ListEnvsRequest{Workspace: r.dir}))
	if err != nil {
		return nil, fromAPI(err)
	}
	var out []api.Env
	for _, e := range res.Msg.Envs {
		out = append(out, api.Env{Key: e.Key, Deps: e.Deps, Skills: e.Skills, Size: e.Size, LastUsed: timeOf(e.LastUsed), Ready: e.Ready})
	}
	return out, nil
}

// RemoveEnv deletes one skill environment by key (WorkspaceService.RemoveEnv).
func (r *Remote) RemoveEnv(key string) error {
	_, err := r.workspaces.RemoveEnv(context.Background(), connect.NewRequest(&pb.RemoveEnvRequest{Workspace: r.dir, Key: key}))
	return fromAPI(err)
}

// PruneEnvs deletes the skill environments no skill needs any more
// (WorkspaceService.PruneEnvs).
func (r *Remote) PruneEnvs() (api.PruneResult, error) {
	res, err := r.workspaces.PruneEnvs(context.Background(), connect.NewRequest(&pb.PruneEnvsRequest{Workspace: r.dir}))
	if err != nil {
		return api.PruneResult{}, fromAPI(err)
	}
	out := api.PruneResult{Removed: int(res.Msg.Removed), Freed: res.Msg.Freed}
	for _, f := range res.Msg.Failed {
		out.Failed = append(out.Failed, api.EnvError{Key: f.Key, Err: errors.New(f.Error)})
	}
	return out, nil
}

// ListMCPServers lists the configured MCP servers and their state
// (WorkspaceService.ListMCPServers) (on failure, warn is told and it returns nothing).
func (r *Remote) ListMCPServers() []api.MCPServer {
	res, err := r.workspaces.ListMCPServers(context.Background(), connect.NewRequest(&pb.ListMCPServersRequest{Workspace: r.dir}))
	if err != nil {
		r.failed("listing MCP servers", err)
		return nil
	}
	var out []api.MCPServer
	for _, m := range res.Msg.Servers {
		out = append(out, api.MCPServer{Name: m.Name, Target: m.Target, AutoApprove: m.AutoApprove, Disabled: m.Disabled, State: m.State, Error: m.Error, Tools: int(m.Tools)})
	}
	return out
}

// ActiveAgentTools lists the tools the active agent can call
// (WorkspaceService.ListTools) (on failure, warn is told and it returns nothing).
func (r *Remote) ActiveAgentTools() api.AgentTools {
	res, err := r.workspaces.ListTools(context.Background(), connect.NewRequest(&pb.ListToolsRequest{Workspace: r.dir}))
	if err != nil {
		r.failed("listing tools", err)
		return api.AgentTools{}
	}
	out := api.AgentTools{Agent: res.Msg.Agent}
	for _, t := range res.Msg.Tools {
		out.Tools = append(out.Tools, api.ToolInfo{Name: t.Name, Description: t.Description, PlanAllowed: t.PlanAllowed})
	}
	for _, m := range res.Msg.Mcp {
		out.MCP = append(out.MCP, api.MCPOffer{Server: m.Server, Tools: m.Tools, Prefix: m.Prefix})
	}
	return out
}

func (r *Remote) memory(ctx context.Context) (*pb.ReloadMemoryResponse, error) {
	res, err := r.workspaces.ReloadMemory(ctx, connect.NewRequest(&pb.ReloadMemoryRequest{Workspace: r.dir}))
	if err != nil {
		return nil, fromAPI(err)
	}
	return res.Msg, nil
}

// MemoryFiles lists the project memory files loaded (AGENTS.md and the
// like) (WorkspaceService.ReloadMemory) (on failure, warn is told and it returns nothing).
func (r *Remote) MemoryFiles() []string {
	m, err := r.memory(context.Background())
	if err != nil {
		r.failed("reading project memory", err)
		return nil
	}
	return m.Files
}

// ReloadMemory reads the project memory files again and lists them
// (WorkspaceService.ReloadMemory).
func (r *Remote) ReloadMemory(ctx context.Context) ([]string, error) {
	m, err := r.memory(ctx)
	if err != nil {
		return nil, err
	}
	return m.Paths, nil
}

// Reload reads the agents, skills, instruction files and rules again
// (WorkspaceService.ReloadAgentFiles).
func (r *Remote) Reload(ctx context.Context) (api.ReloadResult, error) {
	res, err := r.workspaces.ReloadAgentFiles(ctx, connect.NewRequest(&pb.ReloadAgentFilesRequest{Workspace: r.dir}))
	if err != nil {
		return api.ReloadResult{}, fromAPI(err)
	}
	return api.ReloadResult{Agents: int(res.Msg.Agents), Skills: int(res.Msg.Skills), Files: res.Msg.Files, Problems: res.Msg.Problems}, nil
}

// AddMemory appends a note to the project's memory file and returns the
// file (WorkspaceService.AddMemory).
func (r *Remote) AddMemory(ctx context.Context, text string) (string, error) {
	res, err := r.workspaces.AddMemory(ctx, connect.NewRequest(&pb.AddMemoryRequest{Workspace: r.dir, Text: text}))
	if err != nil {
		return "", fromAPI(err)
	}
	return res.Msg.Path, nil
}

// AvailableLocales lists the languages the model can reply in, and the
// folder of extra translations (WorkspaceService.ListLocales) (on failure, warn is told and it returns nothing).
func (r *Remote) AvailableLocales() ([]api.LocaleInfo, string) {
	res, err := r.workspaces.ListLocales(context.Background(), connect.NewRequest(&pb.ListLocalesRequest{Workspace: r.dir}))
	if err != nil {
		r.failed("listing languages", err)
		return nil, ""
	}
	var out []api.LocaleInfo
	for _, l := range res.Msg.Locales {
		out = append(out, api.LocaleInfo{Tag: l.Tag, Name: l.Name})
	}
	return out, res.Msg.CustomDir
}

// SetLocale sets the language the model replies in from input (a tag or a
// name) (WorkspaceService.SetLocale).
func (r *Remote) SetLocale(ctx context.Context, input string) (api.LocaleChange, error) {
	res, err := r.workspaces.SetLocale(ctx, connect.NewRequest(&pb.SetLocaleRequest{Workspace: r.dir, Input: input}))
	if err != nil {
		return api.LocaleChange{}, fromAPI(err)
	}
	m := res.Msg
	return api.LocaleChange{Tag: m.Tag, NativeName: m.NativeName, LanguageName: m.LanguageName, HasCatalog: m.HasCatalog, Saved: saved(m.Saved)}, nil
}

// SandboxSummary describes the workspace's file, command and OS sandbox
// policy, a line each (WorkspaceService.GetSandbox) (on failure, warn is told and it returns nothing).
func (r *Remote) SandboxSummary() []string {
	res, err := r.workspaces.GetSandbox(context.Background(), connect.NewRequest(&pb.GetSandboxRequest{Workspace: r.dir}))
	if err != nil {
		r.failed("describing the sandbox", err)
		return nil
	}
	return res.Msg.Summary
}

// RepoCodeTrust is whether the workspace's language servers may run its
// own code, and what it is (spec_037 VE-43a; LanguageService
// GetLanguageStatus): "" when they'd run none.
func (r *Remote) RepoCodeTrust() (string, []string, error) {
	res, err := r.languages.GetLanguageStatus(context.Background(), connect.NewRequest(&pb.GetLanguageStatusRequest{Workspace: r.dir}))
	if err != nil {
		return "", nil, fromAPI(err)
	}
	return res.Msg.RepoCode, res.Msg.RepoCodeFiles, nil
}

// TrustRepoCode records whether the workspace's language servers may run
// its own code (LanguageService.TrustLanguageCode).
func (r *Remote) TrustRepoCode(trusted bool) error {
	_, err := r.languages.TrustLanguageCode(context.Background(), connect.NewRequest(&pb.TrustLanguageCodeRequest{Workspace: r.dir, Trusted: trusted}))
	return fromAPI(err)
}
