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

package engine

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/retail-cortex/blitz/pkg/engine/evals"
	"github.com/retail-cortex/blitz/pkg/engine/runtime"
	"github.com/retail-cortex/blitz/pkg/engine/skills"
)

// Drafting an agent's or skill's eval cases (spec_042_evals EV-11;
// Implements: SKEV-01, SKEV-02): the suggestions model proposes cases or
// skill scenarios from what the agent or skill is for and its instructions.

// evalDraftBrief is the brief for drafting agent eval cases.
const evalDraftBrief = `You write test cases (an eval) for an AI agent, from its description and instructions. Propose 5 to 8 cases that show whether it does its job: typical requests, edge cases, and requests it should decline or redirect, as its instructions say. Each case has a self-contained prompt a user would send, and the answer expected, written as the agent should reply (short: the substance that must be there). Use type "exact" only for a reply that must be word for word (a format, a code); otherwise "near", scored by meaning, with threshold 0.8 (0.7 for open-ended answers). Scope "fail" for what the agent must get right, "warn" for tone or style, "info" for what's worth watching. Don't repeat cases it already has. Reply with JSON alone: {"cases": [{"id": "short-kebab-id", "name": "a few words", "prompt": "...", "output": "...", "type": "near" or "exact", "threshold": 0.8, "scope": "fail", "warn" or "info"}]}.`

// skillEvalDraftBrief is the brief for drafting .agents/evals/*.md cases for a skill (Implements: SKEV-01).
const skillEvalDraftBrief = `You write test cases (an eval) for an AI agent skill, from its SKILL.md description, triggers, tools, references, scripts, and instructions. Propose 5 to 8 cases that verify whether an agent using this skill follows its workflow, handles typical requests and edge cases, respects tool/reference/script guidance, and declines or redirects out-of-scope requests. Each case has a self-contained prompt a user would send, and the answer expected (short: the substance that must be there). Use type "exact" only for a reply that must be word for word (a format, a code); otherwise "near", scored by meaning, with threshold 0.8 (0.7 for open-ended answers). Scope "fail" for what must be right, "warn" for tone or style, "info" for what's worth watching. Don't repeat cases it already has. Reply with JSON alone: {"cases": [{"id": "short-kebab-id", "name": "a few words", "prompt": "...", "output": "...", "type": "near" or "exact", "threshold": 0.8, "scope": "fail", "warn" or "info"}]}.`

// skillScenarioDraftBrief is the brief for drafting .agents/skills/<name>/scenarios/*.md (Implements: SKEV-02).
const skillScenarioDraftBrief = `You write behaviour test scenarios for an AI agent skill, from its SKILL.md description, trigger phrases, tools, references, scripts, and instructions. Propose 4 to 6 scenarios covering:
1. Positive-trigger scenarios ("executes": true) where a user request should activate the skill and produce the expected outcome.
2. Negative-trigger scenarios ("executes": false) for plausible near-miss requests where the skill must NOT activate.
3. Outcome and edge-case scenarios ("executes": true) testing specific rules, references, or script workflows in the skill.
Each scenario needs a short kebab-case "name", a brief "description", a self-contained user "prompt", boolean "executes", optional "expected_skills" (omit or include the skill name when executes is true; omit when executes is false), "threshold" (0.8 default, 0.7 for open-ended), and "outcome" (the expected answer substance). Don't repeat scenarios it already has. Reply with JSON alone: {"scenarios": [{"name": "short-kebab-name", "description": "a few words", "prompt": "...", "executes": true, "expected_skills": ["skill-name"], "threshold": 0.8, "outcome": "..."}]}.`

const (
	skillDraftMaxRefBytes   = 1500
	skillDraftMaxTotalRefs  = 4500
	skillDraftMaxInstrBytes = 8000
)

// EvalDraft is the cases drafted, or why there are none. When drafted for a
// skill, Skills is populated with [skill] (Implements: SKEV-01).
type EvalDraft struct {
	Cases   []evals.Case
	Skills  []string
	Problem string
}

// SkillScenarioDraft is the scenarios drafted for a skill, or why there are
// none (Implements: SKEV-02).
type SkillScenarioDraft struct {
	Scenarios []skills.Scenario
	Problem   string
}

// DraftEvalCases has the suggestions model propose cases for agent or skill,
// beside those it has (existing) and as request asks (optional). The cases
// aren't saved; one the model got wrong is left out. When skill is non-empty,
// cases are drafted from the skill's SKILL.md, triggers, tools, references,
// and scripts (secrets redacted) and EvalDraft.Skills is populated with
// [skill] (Implements: SKEV-01). An unknown agent or skill is an error; a
// model that fails is the draft's problem.
func (w *Workspace) DraftEvalCases(ctx context.Context, agent, skill, request string, existing []evals.Case) (EvalDraft, error) {
	redact := w.secretRedactor().String
	var (
		b           strings.Builder
		brief       = evalDraftBrief
		draftSkills []string
	)
	if skillName := strings.TrimSpace(skill); skillName != "" {
		sk, ok := w.skills.Get(skillName)
		if !ok {
			return EvalDraft{}, fmt.Errorf("%w: %q", skills.ErrUnknownSkill, skillName)
		}
		brief = skillEvalDraftBrief
		draftSkills = []string{sk.Name}
		b.WriteString(w.formatSkillDraftContext(sk))
	} else {
		spec, ok := w.agents.Get(agent)
		if !ok {
			return EvalDraft{}, fmt.Errorf("agent %q isn't defined", agent)
		}
		fmt.Fprintf(&b, "The agent: %s\nWhat it's for: %s\n", spec.Name, cmp.Or(redact(spec.Description), "(not said)"))
		if len(spec.Tools) > 0 {
			fmt.Fprintf(&b, "Its tools: %s\n", strings.Join(spec.Tools, ", "))
		}
		fmt.Fprintf(&b, "\nIts instructions:\n%s\n", cmp.Or(redact(spec.SystemPrompt), "(none)"))
	}
	if len(existing) > 0 {
		b.WriteString("\nThe cases it has:\n")
		for _, c := range existing {
			fmt.Fprintf(&b, "- %s: %s\n", c.ID, strings.Join(strings.Fields(c.Prompt), " "))
		}
	}
	if r := strings.TrimSpace(request); r != "" {
		fmt.Fprintf(&b, "\nWhat the user asks for: %s\n", redact(r))
	}
	llm, err := w.suggestionsModel(ctx)
	if err != nil {
		return EvalDraft{Skills: draftSkills, Problem: ModelErrorSummary(err, w.settings())}, nil
	}
	reply, served, usage, err := runtime.Ask(ctx, llm, brief, b.String())
	if err != nil {
		return EvalDraft{Skills: draftSkills, Problem: ModelErrorSummary(err, w.settings())}, nil
	}
	if usage != nil {
		slog.Info("eval cases drafted", "model", served, "input_tokens", usage.PromptTokenCount, "output_tokens", usage.CandidatesTokenCount)
	}
	cases, err := parseCaseDraft(reply, existing)
	if err != nil {
		return EvalDraft{Skills: draftSkills, Problem: err.Error()}, nil
	}
	return EvalDraft{Cases: cases, Skills: draftSkills}, nil
}

// DraftSkillScenarios has the suggestions model propose positive-trigger
// (executes: true), negative-trigger (executes: false), and outcome scenarios
// for skill's .agents/skills/<name>/scenarios/*.md, beside existing scenarios
// and as request asks, saving nothing (Implements: SKEV-02).
func (w *Workspace) DraftSkillScenarios(ctx context.Context, skill, request string, existing []skills.Scenario) (SkillScenarioDraft, error) {
	skillName := strings.TrimSpace(skill)
	sk, ok := w.skills.Get(skillName)
	if !ok {
		return SkillScenarioDraft{}, fmt.Errorf("%w: %q", skills.ErrUnknownSkill, skillName)
	}
	redact := w.secretRedactor().String
	var b strings.Builder
	b.WriteString(w.formatSkillDraftContext(sk))
	if len(existing) > 0 {
		b.WriteString("\nThe scenarios it already has:\n")
		for _, sc := range existing {
			fmt.Fprintf(&b, "- %s (executes=%t): %s\n", sc.Name, sc.Executes, strings.Join(strings.Fields(redact(sc.Prompt)), " "))
		}
	}
	if r := strings.TrimSpace(request); r != "" {
		fmt.Fprintf(&b, "\nWhat the user asks for: %s\n", redact(r))
	}
	llm, err := w.suggestionsModel(ctx)
	if err != nil {
		return SkillScenarioDraft{Problem: ModelErrorSummary(err, w.settings())}, nil
	}
	reply, served, usage, err := runtime.Ask(ctx, llm, skillScenarioDraftBrief, b.String())
	if err != nil {
		return SkillScenarioDraft{Problem: ModelErrorSummary(err, w.settings())}, nil
	}
	if usage != nil {
		slog.Info("skill scenarios drafted", "skill", sk.Name, "model", served, "input_tokens", usage.PromptTokenCount, "output_tokens", usage.CandidatesTokenCount)
	}
	scenarios, err := parseSkillScenarioDraft(reply, sk.Name, existing)
	if err != nil {
		return SkillScenarioDraft{Problem: err.Error()}, nil
	}
	return SkillScenarioDraft{Scenarios: scenarios}, nil
}

// formatSkillDraftContext builds the redacted skill description, triggers,
// tools, SKILL.md instructions, references, and scripts context shared by
// DraftEvalCases and DraftSkillScenarios (Implements: SKEV-01, SKEV-02).
func (w *Workspace) formatSkillDraftContext(sk *skills.Skill) string {
	redact := w.secretRedactor().String
	var b strings.Builder
	fmt.Fprintf(&b, "The skill: %s\nWhat it's for: %s\n", sk.Name, cmp.Or(redact(sk.Description), "(not said)"))
	if len(sk.TriggerPhrases) > 0 {
		triggers := make([]string, 0, len(sk.TriggerPhrases))
		for _, t := range sk.TriggerPhrases {
			if t = strings.TrimSpace(redact(t)); t != "" {
				triggers = append(triggers, t)
			}
		}
		if len(triggers) > 0 {
			fmt.Fprintf(&b, "Trigger phrases: %s\n", strings.Join(triggers, "; "))
		}
	}
	if toolsLine := formatSkillTools(sk); toolsLine != "" {
		fmt.Fprintf(&b, "Its tools: %s\n", redact(toolsLine))
	}
	if len(sk.Agents) > 0 {
		fmt.Fprintf(&b, "Target agents: %s\n", strings.Join(sk.Agents, ", "))
	}
	instr := redact(strings.TrimSpace(sk.Content))
	if len(instr) > skillDraftMaxInstrBytes {
		instr = instr[:skillDraftMaxInstrBytes] + "\n...[truncated]"
	}
	fmt.Fprintf(&b, "\nIts SKILL.md instructions:\n%s\n", cmp.Or(instr, "(none)"))
	if len(sk.References) > 0 {
		b.WriteString("\nReferences:\n")
		used := 0
		for _, ref := range sk.References {
			fmt.Fprintf(&b, "- %s\n", ref)
			if used >= skillDraftMaxTotalRefs {
				continue
			}
			if data, err := sk.ReadScript(ref); err == nil {
				snippet := strings.TrimSpace(redact(string(data)))
				if len(snippet) > skillDraftMaxRefBytes {
					snippet = snippet[:skillDraftMaxRefBytes] + "\n...[truncated]"
				}
				if snippet != "" {
					fmt.Fprintf(&b, "```\n%s\n```\n", snippet)
					used += len(snippet)
				}
			}
		}
	}
	if len(sk.Scripts) > 0 {
		b.WriteString("\nScripts:\n")
		for _, sc := range sk.Scripts {
			desc := strings.TrimSpace(redact(sc.Description))
			pathPart := cmp.Or(sc.RelativePath, sc.Name)
			lang := cmp.Or(sc.Language, "script")
			if desc != "" {
				fmt.Fprintf(&b, "- %s (%s, %s): %s\n", sc.Name, lang, pathPart, desc)
			} else {
				fmt.Fprintf(&b, "- %s (%s, %s)\n", sc.Name, lang, pathPart)
			}
		}
	}
	return b.String()
}

func formatSkillTools(sk *skills.Skill) string {
	var parts []string
	if t := strings.TrimSpace(cmp.Or(sk.AllowedTools, sk.AllowedToolsLegacy)); t != "" {
		parts = append(parts, t)
	}
	for _, req := range sk.ToolRequirements {
		if n := strings.TrimSpace(req.Name); n != "" && !slices.Contains(parts, n) {
			parts = append(parts, n)
		}
	}
	return strings.Join(parts, ", ")
}

// parseSkillScenarioDraft reads the model's scenarios JSON (fences and
// surrounding text tolerated), keeping valid scenarios with unique safe names
// (Implements: SKEV-02).
func parseSkillScenarioDraft(reply, skillName string, existing []skills.Scenario) ([]skills.Scenario, error) {
	i, j := strings.Index(reply, "{"), strings.LastIndex(reply, "}")
	if i < 0 || j < i {
		return nil, errors.New("the model's answer had no scenarios")
	}
	var v struct {
		Scenarios []struct {
			Name           string   `json:"name"`
			Description    string   `json:"description"`
			Prompt         string   `json:"prompt"`
			Executes       *bool    `json:"executes"`
			ExpectedSkills []string `json:"expected_skills"`
			Threshold      float64  `json:"threshold"`
			Outcome        string   `json:"outcome"`
		} `json:"scenarios"`
	}
	if err := json.Unmarshal([]byte(reply[i:j+1]), &v); err != nil {
		return nil, errors.New("the model's answer had no scenarios")
	}
	taken := map[string]bool{}
	for _, sc := range existing {
		taken[sc.Name] = true
	}
	var out []skills.Scenario
	for n, d := range v.Scenarios {
		executes := d.Executes == nil || *d.Executes
		th := d.Threshold
		if th <= 0 || th > 1 {
			th = skills.DefaultScenarioThreshold
		}
		var expected []string
		if executes {
			for _, name := range d.ExpectedSkills {
				name = strings.TrimSpace(name)
				if skills.ValidName(name) && !slices.Contains(expected, name) {
					expected = append(expected, name)
				}
			}
			if len(expected) == 0 && skills.ValidName(skillName) {
				expected = []string{skillName}
			}
		}
		sc := skills.Scenario{
			Name:           caseID(d.Name, n+1, taken),
			Description:    strings.TrimSpace(d.Description),
			Prompt:         strings.TrimSpace(d.Prompt),
			Executes:       executes,
			ExpectedSkills: expected,
			Threshold:      th,
			Outcome:        strings.TrimSpace(d.Outcome),
		}
		if sc.Prompt == "" || sc.Outcome == "" || len(skills.CheckScenario(sc)) > 0 {
			continue
		}
		taken[sc.Name] = true
		out = append(out, sc)
	}
	if len(out) == 0 {
		return nil, errors.New("the model's answer had no scenarios")
	}
	return out, nil
}

// parseCaseDraft reads the model's cases (fences and text around them
// tolerated), keeping those that hold, each with an ID of its own.
func parseCaseDraft(reply string, existing []evals.Case) ([]evals.Case, error) {
	i, j := strings.Index(reply, "{"), strings.LastIndex(reply, "}")
	if i < 0 || j < i {
		return nil, errors.New("the model's answer had no cases")
	}
	var v struct {
		Cases []struct {
			ID, Name, Prompt, Output, Type, Scope string
			Threshold                             float64
		} `json:"cases"`
	}
	if err := json.Unmarshal([]byte(reply[i:j+1]), &v); err != nil {
		return nil, errors.New("the model's answer had no cases")
	}
	taken := map[string]bool{}
	for _, c := range existing {
		taken[c.ID] = true
	}
	var out []evals.Case
	for n, d := range v.Cases {
		c := evals.Case{ID: caseID(d.ID, n+1, taken), Name: strings.TrimSpace(d.Name), Prompt: strings.TrimSpace(d.Prompt), Output: strings.TrimSpace(d.Output),
			Type: strings.ToLower(strings.TrimSpace(d.Type)), Threshold: d.Threshold, Scope: strings.ToLower(strings.TrimSpace(d.Scope))}
		if c.Type != evals.Exact {
			c.Type = evals.Near
			if c.Threshold <= 0 || c.Threshold > 1 {
				c.Threshold = evals.DefaultThreshold
			}
		} else {
			c.Threshold = 0
		}
		if !slices.Contains([]string{evals.Fail, evals.Warn, evals.Info}, c.Scope) {
			c.Scope = evals.Fail
		}
		if c.Prompt == "" || c.Output == "" {
			continue
		}
		taken[c.ID] = true
		out = append(out, c)
	}
	if len(out) == 0 {
		return nil, errors.New("the model's answer had no cases")
	}
	return out, nil
}

// caseID is the model's ID for a case made safe (lowercase, hyphens,
// short) and unused, else c<n>.
func caseID(id string, n int, taken map[string]bool) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(id)) {
		switch {
		case r >= 'a' && r <= 'z' || r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '-' || r == '_' || r == ' ':
			if b.Len() > 0 && !strings.HasSuffix(b.String(), "-") {
				b.WriteByte('-')
			}
		}
	}
	base := strings.Trim(b.String(), "-")
	if len(base) > 32 {
		base = strings.Trim(base[:32], "-")
	}
	if base == "" {
		base = fmt.Sprintf("c%d", n)
	}
	id = base
	for k := 2; taken[id]; k++ {
		id = fmt.Sprintf("%s-%d", base, k)
	}
	return id
}
