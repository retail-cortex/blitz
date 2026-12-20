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
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine/agents"
	"github.com/retail-cortex/blitz/pkg/engine/commands"
	"github.com/retail-cortex/blitz/pkg/engine/evals"
	"github.com/retail-cortex/blitz/pkg/engine/flows"
	"github.com/retail-cortex/blitz/pkg/engine/frontmatter"
	"github.com/retail-cortex/blitz/pkg/engine/gates"
	"github.com/retail-cortex/blitz/pkg/engine/sift"
	"github.com/retail-cortex/blitz/pkg/engine/skills"
	"github.com/retail-cortex/blitz/pkg/engine/workers"
	"gopkg.in/yaml.v3"
)

// resolvedSiftTarget is a fully resolved SIFT target carrying its parsed
// artifact kind, mode, strictly scoped default AllowPaths, eval source
// metadata, and optional custom config target (Implements: SIFTA-01, SIFTA-02, SIFTA-04).
type resolvedSiftTarget struct {
	artifact          sift.ArtifactTarget
	target            string
	mode              string
	customTarget      *config.SelfImproveTarget
	defaultAllowPaths []string
	evalSource        string
	requiresEvalCmd   bool
	warnings          []string
	// scriptUsesSkillEval is true when script:<path> belongs to a skill with
	// scenarios or covering evals and no explicit eval_cmd is provided.
	scriptUsesSkillEval bool
}

// resolveSiftArtifact resolves a SIFT target string against workspace config,
// custom targets, typed <kind>:<name> artifact targets, and covering evals or
// scenarios (Implements: SIFTA-01, SIFTA-02, SIFTA-04, SIFTA-06).
func (w *Workspace) resolveSiftArtifact(target, mode string, includeScripts bool) (resolvedSiftTarget, error) {
	cfg := w.siftConfig()
	raw := strings.TrimSpace(target)
	if raw == "" {
		raw = sift.KindHabits
	}
	if name, ok := strings.CutPrefix(raw, "target:"); ok {
		raw = strings.TrimSpace(name)
	}
	if tgt, ok := cfg.SelfImprove.Targets[raw]; ok {
		return w.resolveCustomSiftTarget(raw, mode, tgt, cfg), nil
	}

	at, err := sift.ParseArtifactTarget(raw, includeScripts)
	if err != nil {
		return resolvedSiftTarget{}, err
	}
	resolvedMode := strings.ToLower(strings.TrimSpace(mode))
	if resolvedMode == "" {
		resolvedMode = at.DefaultMode
	}
	if err := sift.ValidateTargetMode(at, resolvedMode); err != nil {
		return resolvedSiftTarget{}, err
	}
	res := resolvedSiftTarget{
		artifact:          at,
		target:            at.Raw,
		mode:              resolvedMode,
		defaultAllowPaths: slices.Clone(at.DefaultAllowPaths),
	}
	w.enrichResolvedSiftTarget(&res, cfg)
	return res, nil
}

func (w *Workspace) resolveCustomSiftTarget(name, mode string, tgt config.SelfImproveTarget, cfg *config.Config) resolvedSiftTarget {
	m := strings.ToLower(strings.TrimSpace(mode))
	if m == "" {
		m = strings.ToLower(strings.TrimSpace(tgt.Mode))
	}
	if m == "" {
		if strings.TrimSpace(tgt.EvalCmd) != "" {
			m = sift.ModeCode
		} else {
			m = sift.ModeHarness
		}
	}
	allow := sift.NormalizeAllowPaths(tgt.AllowPaths)
	if len(allow) == 0 && m == sift.ModeHarness {
		allow = sift.NormalizeAllowPaths(cfg.SelfImprove.Resolve().AllowPaths)
	}
	kind := sift.KindHabits
	evalSource := "synthesized habit cases"
	requiresEval := false
	if m == sift.ModeCode {
		kind = sift.KindCode
		if strings.TrimSpace(tgt.EvalCmd) != "" {
			evalSource = "eval_cmd"
		} else {
			evalSource = "eval_cmd required"
			requiresEval = true
		}
	} else if e, _, err := w.eval(name); err == nil && len(e.Cases) > 0 {
		evalSource = "eval:" + e.Name
	}
	tgtCopy := tgt
	return resolvedSiftTarget{
		artifact:          sift.ArtifactTarget{Raw: name, Kind: kind, Name: name, DefaultMode: m, DefaultAllowPaths: allow},
		target:            name,
		mode:              m,
		customTarget:      &tgtCopy,
		defaultAllowPaths: allow,
		evalSource:        evalSource,
		requiresEvalCmd:   requiresEval,
	}
}

func (w *Workspace) enrichResolvedSiftTarget(res *resolvedSiftTarget, cfg *config.Config) {
	at := res.artifact
	switch at.Kind {
	case sift.KindAgent:
		if w.agents != nil && w.agents.IsBuiltin(at.Name) {
			res.warnings = append(res.warnings, fmt.Sprintf("agent %q is a built-in agent and cannot be edited directly; steer it via .agents/rules/ or .agents/AGENTS.md instead", at.Name))
		}
		if len(w.agentCoveringEvals(at.Name)) > 0 {
			res.evalSource = "covering evals"
		} else {
			res.evalSource = "synthesized agent consistency cases"
		}
	case sift.KindSkill:
		hasScenarios := w.skillScenarioCount(at.Name) > 0
		hasEvals := len(w.runnableSkillEvals(at.Name)) > 0
		switch {
		case hasScenarios && hasEvals:
			res.evalSource = "skill scenarios + covering evals"
		case hasScenarios:
			res.evalSource = "skill scenarios"
		case hasEvals:
			res.evalSource = "covering evals"
		default:
			res.evalSource = "synthesized skill cases"
		}
	case sift.KindScript:
		if companion := w.findScriptCompanionTest(at.Name); companion != "" {
			res.defaultAllowPaths = append(res.defaultAllowPaths, companion)
		}
		if at.SkillOwner != "" && (w.skillScenarioCount(at.SkillOwner) > 0 || len(w.runnableSkillEvals(at.SkillOwner)) > 0) {
			res.scriptUsesSkillEval = true
			res.evalSource = "skill scenarios + code-review rubric"
			res.requiresEvalCmd = false
		} else {
			res.evalSource = "eval_cmd"
			res.requiresEvalCmd = true
		}
	case sift.KindRule:
		res.evalSource = "synthesized rule trigger & false-positive cases + pairwise judge"
	case sift.KindGuardrail:
		res.evalSource = "synthesized guardrail trigger & false-positive cases + pairwise judge"
	case sift.KindWorkflow:
		res.evalSource = "workflow dry-run rubric + pairwise judge"
	case sift.KindWorker:
		res.defaultAllowPaths = w.narrowWorkerAllowPaths(at.Name, res.defaultAllowPaths)
		res.evalSource = "worker dry-run rubric + pairwise judge"
	case sift.KindCommand:
		res.evalSource = "command dry-run rubric + pairwise judge"
	case sift.KindEval, sift.KindScenarios:
		res.evalSource = "meta-eval rubric + Bradley-Terry pairwise judge"
	case sift.KindCode:
		res.evalSource = "eval_cmd"
		res.requiresEvalCmd = true
	default:
		if res.mode == sift.ModeCode {
			res.artifact.Kind = sift.KindCode
			res.evalSource = "eval_cmd"
			res.requiresEvalCmd = true
			return
		}
		res.defaultAllowPaths = sift.NormalizeAllowPaths(cfg.SelfImprove.Resolve().AllowPaths)
		if e, _, err := w.eval(res.target); err == nil && len(e.Cases) > 0 {
			res.evalSource = "eval:" + e.Name
		} else {
			res.evalSource = "synthesized habit cases"
		}
	}
}

func (w *Workspace) agentCoveringEvals(agent string) []evals.Eval {
	var out []evals.Eval
	for _, e := range w.Evals() {
		if e.Problem == "" && len(e.Cases) > 0 && slices.Contains(e.Agents, agent) {
			out = append(out, e)
		}
	}
	return out
}

func (w *Workspace) runnableSkillEvals(skill string) []evals.Eval {
	var out []evals.Eval
	for _, e := range w.SkillEvals(skill) {
		if e.Problem == "" && len(e.Cases) > 0 {
			out = append(out, e)
		}
	}
	return out
}

func (w *Workspace) skillScenarioCount(skill string) int {
	if sc, err := w.SkillScenarios(skill); err == nil {
		return len(sc)
	}
	return 0
}

func (w *Workspace) findScriptCompanionTest(relPath string) string {
	dir := filepath.Dir(filepath.FromSlash(relPath))
	base := filepath.Base(relPath)
	ext := filepath.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	candidates := []string{
		stem + "_test" + ext,
		"test_" + stem + ext,
		stem + ".test" + ext,
	}
	for _, cand := range candidates {
		rel := filepath.ToSlash(filepath.Join(dir, cand))
		if info, err := os.Stat(filepath.Join(w.Dir(), filepath.FromSlash(rel))); err == nil && info.Mode().IsRegular() {
			return rel
		}
	}
	return ""
}

func (w *Workspace) narrowWorkerAllowPaths(name string, fallback []string) []string {
	dirFile := ".agents/workers/" + name + "/WORKER.md"
	flatFile := ".agents/workers/" + name + ".md"
	if info, err := os.Stat(filepath.Join(w.Dir(), filepath.FromSlash(dirFile))); err == nil && info.Mode().IsRegular() {
		return []string{dirFile}
	}
	if info, err := os.Stat(filepath.Join(w.Dir(), filepath.FromSlash(flatFile))); err == nil && info.Mode().IsRegular() {
		return []string{flatFile}
	}
	return fallback
}

// collectArtifactFiles reads files matching the targeted artifact from rootDir.
func collectArtifactFiles(rootDir string, at sift.ArtifactTarget) map[string]string {
	out := map[string]string{}
	readRel := func(rel string) {
		if data, err := os.ReadFile(filepath.Join(rootDir, filepath.FromSlash(rel))); err == nil {
			out[rel] = string(data)
		}
	}
	switch at.Kind {
	case sift.KindAgent, sift.KindRule, sift.KindGuardrail, sift.KindCommand, sift.KindEval, sift.KindScript:
		for _, p := range at.DefaultAllowPaths {
			readRel(p)
		}
	case sift.KindSkill:
		readRel(".agents/skills/" + at.Name + "/SKILL.md")
		refDir := filepath.Join(rootDir, ".agents", "skills", at.Name, "references")
		if entries, err := os.ReadDir(refDir); err == nil {
			for _, e := range entries {
				if !e.IsDir() {
					readRel(".agents/skills/" + at.Name + "/references/" + e.Name())
				}
			}
		}
	case sift.KindWorkflow:
		wfDir := filepath.Join(rootDir, ".agents", "workflows")
		if entries, err := os.ReadDir(wfDir); err == nil {
			prefix := at.Name + "."
			for _, e := range entries {
				if !e.IsDir() && strings.HasPrefix(e.Name(), prefix) {
					readRel(".agents/workflows/" + e.Name())
				}
			}
		}
	case sift.KindWorker:
		readRel(".agents/workers/" + at.Name + "/WORKER.md")
		readRel(".agents/workers/" + at.Name + ".md")
	case sift.KindScenarios:
		scDir := filepath.Join(rootDir, ".agents", "skills", at.Name, "scenarios")
		if entries, err := os.ReadDir(scDir); err == nil {
			for _, e := range entries {
				if !e.IsDir() && strings.HasSuffix(e.Name(), ".md") {
					readRel(".agents/skills/" + at.Name + "/scenarios/" + e.Name())
				}
			}
		}
	}
	return out
}

// collectTargetArtifactFiles reads artifact files from rootDir and falls back
// to loaded user/external artifact locations when the artifact lives outside
// the workspace root (e.g. ~/.blitz/ or external directories).
func (w *Workspace) collectTargetArtifactFiles(rootDir string, at sift.ArtifactTarget) map[string]string {
	out := collectArtifactFiles(rootDir, at)
	if len(out) > 0 || w == nil {
		return out
	}
	switch at.Kind {
	case sift.KindSkill:
		if w.skills != nil {
			if sk, ok := w.skills.Get(at.Name); ok && sk.Path != "" && !strings.HasPrefix(sk.Path, "builtin://") {
				if data, err := os.ReadFile(sk.Path); err == nil {
					out[sk.Path] = string(data)
				}
				refDir := filepath.Join(filepath.Dir(sk.Path), "references")
				if entries, err := os.ReadDir(refDir); err == nil {
					for _, e := range entries {
						if !e.IsDir() {
							p := filepath.Join(refDir, e.Name())
							if data, err := os.ReadFile(p); err == nil {
								out[p] = string(data)
							}
						}
					}
				}
			}
		}
	case sift.KindAgent:
		if w.agents != nil {
			if spec, ok := w.agents.Get(at.Name); ok && spec.Path != "" {
				if data, err := os.ReadFile(spec.Path); err == nil {
					out[spec.Path] = string(data)
				}
			}
		}
	case sift.KindEval:
		if e, _, err := w.eval(at.Name); err == nil && e.Path != "" {
			if data, err := os.ReadFile(e.Path); err == nil {
				out[e.Path] = string(data)
			}
		}
	}
	return out
}

// validateArtifactEasyGate runs the schema/parse/graph/cron/check validator
// for a typed artifact target in dir (Implements: SIFTA-01, SIFTA-02).
func (w *Workspace) validateArtifactEasyGate(dir string, at sift.ArtifactTarget) sift.EvalOutcome {
	switch at.Kind {
	case sift.KindRule:
		return validateRuleEasyGate(dir, at.Name)
	case sift.KindGuardrail:
		return validateGuardrailEasyGate(dir, at.Name)
	case sift.KindWorkflow:
		return validateWorkflowEasyGate(dir, at.Name)
	case sift.KindWorker:
		return validateWorkerEasyGate(dir, at.Name)
	case sift.KindCommand:
		return validateCommandEasyGate(dir, at.Name)
	case sift.KindAgent:
		return w.validateAgentEasyGate(dir, at.Name)
	case sift.KindSkill:
		return validateSkillEasyGate(dir, at.Name)
	case sift.KindEval:
		return validateEvalEasyGate(dir, at.Name)
	case sift.KindScenarios:
		return validateScenariosEasyGate(dir, at.Name)
	default:
		return sift.EvalOutcome{Passed: true, Score: 1, Summary: "ok"}
	}
}

func validateRuleEasyGate(dir, name string) sift.EvalOutcome {
	p := filepath.Join(dir, ".agents", "rules", name+".md")
	data, err := os.ReadFile(p)
	if err != nil {
		return failedGateOutcome(fmt.Sprintf("rule %q unreadable: %v", name, err))
	}
	if strings.TrimSpace(string(data)) == "" {
		return failedGateOutcome(fmt.Sprintf("rule %q is empty", name))
	}
	r := gates.Parse(name, p, data)
	if r.Problem != "" {
		return failedGateOutcome(fmt.Sprintf("gates.Parse: %s", r.Problem))
	}
	return sift.EvalOutcome{Passed: true, Score: 1, Summary: "gates.Parse ok"}
}

func validateGuardrailEasyGate(dir, name string) sift.EvalOutcome {
	p := filepath.Join(dir, ".agents", "guardrails", name+".md")
	data, err := os.ReadFile(p)
	if err != nil {
		return failedGateOutcome(fmt.Sprintf("guardrail %q unreadable: %v", name, err))
	}
	g := gates.ParseGuardrail(name, p, data)
	if g.Problem != "" {
		return failedGateOutcome(fmt.Sprintf("gates.ParseGuardrail: %s", g.Problem))
	}
	return sift.EvalOutcome{Passed: true, Score: 1, Summary: "gates.ParseGuardrail ok"}
}

func validateWorkflowEasyGate(dir, name string) sift.EvalOutcome {
	flowPath := filepath.Join(dir, ".agents", "workflows", name+flows.Suffix)
	if data, err := os.ReadFile(flowPath); err == nil {
		f := flows.Parse(name, flowPath, data)
		if f.Problem != "" {
			return failedGateOutcome(fmt.Sprintf("flows.Parse: %s", f.Problem))
		}
		return sift.EvalOutcome{Passed: true, Score: 1, Summary: "flows.Parse ok"}
	}
	mdPath := filepath.Join(dir, ".agents", "workflows", name+".md")
	data, err := os.ReadFile(mdPath)
	if err != nil {
		return failedGateOutcome(fmt.Sprintf("workflow %q not found (%s or %s)", name, flowPath, mdPath))
	}
	if _, err := commands.Parse(name, "project", mdPath, data); err != nil {
		return failedGateOutcome(fmt.Sprintf("workflow command parse: %v", err))
	}
	return sift.EvalOutcome{Passed: true, Score: 1, Summary: "workflow parse ok"}
}

func validateWorkerEasyGate(dir, name string) sift.EvalOutcome {
	workerDir := filepath.Join(dir, ".agents", "workers", name)
	flowsDir := filepath.Join(dir, ".agents", "workflows")
	if _, err := os.Stat(filepath.Join(workerDir, workers.FileName)); err == nil {
		if _, err := workers.Load(workerDir, flowsDir); err != nil {
			return failedGateOutcome(fmt.Sprintf("workers.Load: %v", err))
		}
		return sift.EvalOutcome{Passed: true, Score: 1, Summary: "workers.Load ok"}
	}
	flatPath := filepath.Join(dir, ".agents", "workers", name+".md")
	data, err := os.ReadFile(flatPath)
	if err != nil {
		return failedGateOutcome(fmt.Sprintf("worker %q not found", name))
	}
	front, body, ok := frontmatter.Split(data)
	if !ok {
		return failedGateOutcome("worker file missing YAML frontmatter")
	}
	var fm struct {
		Schedule string `yaml:"schedule"`
		Timezone string `yaml:"timezone"`
		Workflow string `yaml:"workflow"`
	}
	if err := yaml.Unmarshal(front, &fm); err != nil {
		return failedGateOutcome(fmt.Sprintf("worker frontmatter YAML: %v", err))
	}
	if strings.TrimSpace(fm.Schedule) == "" {
		return failedGateOutcome("worker frontmatter requires schedule")
	}
	if _, err := workers.ParseSchedule(fm.Schedule, fm.Timezone); err != nil {
		return failedGateOutcome(fmt.Sprintf("worker schedule: %v", err))
	}
	if strings.TrimSpace(string(body)) == "" && strings.TrimSpace(fm.Workflow) == "" {
		return failedGateOutcome("worker requires a prompt body or workflow")
	}
	return sift.EvalOutcome{Passed: true, Score: 1, Summary: "worker schema/cron ok"}
}

func validateCommandEasyGate(dir, name string) sift.EvalOutcome {
	rel := ".agents/commands/" + strings.ReplaceAll(name, ":", "/") + ".md"
	p := filepath.Join(dir, filepath.FromSlash(rel))
	data, err := os.ReadFile(p)
	if err != nil {
		return failedGateOutcome(fmt.Sprintf("command %q unreadable: %v", name, err))
	}
	if _, err := commands.Parse(name, "project", p, data); err != nil {
		return failedGateOutcome(fmt.Sprintf("commands.Parse: %v", err))
	}
	return sift.EvalOutcome{Passed: true, Score: 1, Summary: "commands.Parse ok"}
}

func (w *Workspace) validateAgentEasyGate(dir, name string) sift.EvalOutcome {
	if w.agents != nil && w.agents.IsBuiltin(name) {
		return failedGateOutcome(fmt.Sprintf("agent %q collides with built-in agent", name))
	}
	p := filepath.Join(dir, ".agents", "agents", name+".md")
	data, err := os.ReadFile(p)
	if err != nil {
		return failedGateOutcome(fmt.Sprintf("agent %q unreadable: %v", name, err))
	}
	if _, err := agents.ParseMarkdownSpec(data); err != nil {
		return failedGateOutcome(fmt.Sprintf("agents.ParseMarkdownSpec: %v", err))
	}
	return sift.EvalOutcome{Passed: true, Score: 1, Summary: "agents.ParseMarkdownSpec ok"}
}

func validateSkillEasyGate(dir, name string) sift.EvalOutcome {
	p := filepath.Join(dir, ".agents", "skills", name, "SKILL.md")
	data, err := os.ReadFile(p)
	if err != nil {
		return failedGateOutcome(fmt.Sprintf("skill %q SKILL.md unreadable: %v", name, err))
	}
	sk, err := skills.ParseSkillMD(data, p)
	if err != nil {
		return failedGateOutcome(fmt.Sprintf("skills.ParseSkillMD: %v", err))
	}
	if len(sk.Problems) > 0 {
		return failedGateOutcome("skill problems: " + strings.Join(sk.Problems, "; "))
	}
	return sift.EvalOutcome{Passed: true, Score: 1, Summary: "skills.ParseSkillMD ok"}
}

// validateEvalEasyGate checks .agents/evals/<name>.md with evals.Parse and
// evals.Check for ModeMetaEval (Implements: SIFTA-02).
func validateEvalEasyGate(dir, name string) sift.EvalOutcome {
	p := filepath.Join(dir, ".agents", "evals", name+".md")
	data, err := os.ReadFile(p)
	if err != nil {
		return failedGateOutcome(fmt.Sprintf("eval %q unreadable: %v", name, err))
	}
	e := evals.Parse(name, p, data)
	if e.Problem != "" {
		return failedGateOutcome("evals.Check: " + e.Problem)
	}
	if probs := evals.Check(e); len(probs) > 0 {
		return failedGateOutcome("evals.Check: " + strings.Join(probs, "; "))
	}
	if len(e.Cases) == 0 {
		return failedGateOutcome("eval has no cases")
	}
	return sift.EvalOutcome{Passed: true, Score: 1, Summary: fmt.Sprintf("evals.Check ok (%d cases)", len(e.Cases))}
}

// validateScenariosEasyGate checks .agents/skills/<skill>/scenarios/*.md with
// skills.LoadScenarios and skills.CheckScenario for ModeMetaEval (Implements: SIFTA-02).
func validateScenariosEasyGate(dir, skill string) sift.EvalOutcome {
	scDir := filepath.Join(dir, ".agents", "skills", skill, "scenarios")
	list := skills.LoadScenarios(scDir)
	if len(list) == 0 {
		return failedGateOutcome(fmt.Sprintf("skill %q has no scenarios in %s", skill, scDir))
	}
	var probs []string
	for _, sc := range list {
		if sc.Problem != "" {
			probs = append(probs, fmt.Sprintf("%s: %s", sc.Name, sc.Problem))
		} else if p := skills.CheckScenario(sc); len(p) > 0 {
			probs = append(probs, fmt.Sprintf("%s: %s", sc.Name, strings.Join(p, "; ")))
		}
	}
	if len(probs) > 0 {
		return failedGateOutcome("scenario check failed: " + strings.Join(probs, "; "))
	}
	return sift.EvalOutcome{Passed: true, Score: 1, Summary: fmt.Sprintf("scenarios check ok (%d scenarios)", len(list))}
}

func failedGateOutcome(msg string) sift.EvalOutcome {
	return sift.EvalOutcome{Passed: false, Score: 0, Summary: msg, FailureText: msg}
}

// metaEvalSubjectContext returns read-only context about the agent(s) or
// skill(s) tested by a ModeMetaEval target so the Meta-Eval Rubric can assess
// instruction coverage and discriminative power (Implements: SIFTA-02).
func (w *Workspace) metaEvalSubjectContext(at sift.ArtifactTarget) string {
	redact := w.secretRedactor().String
	var b strings.Builder
	switch at.Kind {
	case sift.KindScenarios:
		if sk, ok := w.skills.Get(at.Name); ok {
			b.WriteString(w.formatSkillDraftContext(sk))
		}
	case sift.KindEval:
		e, _, err := w.eval(at.Name)
		if err != nil {
			return ""
		}
		for _, agName := range e.Agents {
			if spec, ok := w.agents.Get(agName); ok {
				fmt.Fprintf(&b, "Agent %s: %s\n%s\n\n", spec.Name, redact(spec.Description), redact(spec.SystemPrompt))
			}
		}
		for _, skName := range e.Skills {
			if sk, ok := w.skills.Get(skName); ok {
				b.WriteString(w.formatSkillDraftContext(sk) + "\n")
			}
		}
	}
	return strings.TrimSpace(b.String())
}

// siftEvalMetaEvalNode validates and scores a ModeMetaEval candidate via the
// Meta-Eval Rubric (never naive pass-rate; Implements: SIFTA-02).
func (w *Workspace) siftEvalMetaEvalNode(ctx context.Context, node sift.Node, at sift.ArtifactTarget, judgeModel string, profile sift.HabitProfile) (sift.EvalOutcome, error) {
	dir := cmp.Or(node.Worktree, w.Dir())
	gate := w.validateArtifactEasyGate(dir, at)
	if !gate.Passed {
		return gate, nil
	}
	files := collectArtifactFiles(dir, at)
	if len(files) == 0 {
		return failedGateOutcome(fmt.Sprintf("no candidate files found for %s", at.Raw)), nil
	}
	return sift.ScoreMetaEvalRubric(ctx, w.siftAsk, judgeModel, at.Kind, at.Name, w.metaEvalSubjectContext(at), files, profile)
}

// siftEvalDryRunNode validates and scores a workflow, worker, or command
// candidate via its schema/graph/cron validator + dry-run rubric (Implements: SIFTA-01).
func (w *Workspace) siftEvalDryRunNode(ctx context.Context, node sift.Node, at sift.ArtifactTarget, settings sift.Settings, profile sift.HabitProfile) (sift.EvalOutcome, error) {
	dir := cmp.Or(node.Worktree, w.Dir())
	gate := w.validateArtifactEasyGate(dir, at)
	if !gate.Passed {
		return gate, nil
	}
	files := collectArtifactFiles(dir, at)
	if len(files) == 0 {
		return failedGateOutcome(fmt.Sprintf("no candidate files found for %s", at.Raw)), nil
	}
	var rubric sift.SkillRubric
	if settings.UseSkillRubricsEnabled() {
		paths := make([]string, 0, len(files))
		for k := range files {
			paths = append(paths, k)
		}
		rubric = w.buildSiftSkillRubric(paths)
	}
	return sift.ScoreDryRunRubric(ctx, w.siftAsk, settings.JudgeModel, at.Kind, at.Name, files, profile, rubric)
}

func isDryRunArtifactKind(kind string) bool {
	return kind == sift.KindWorkflow || kind == sift.KindWorker || kind == sift.KindCommand
}
