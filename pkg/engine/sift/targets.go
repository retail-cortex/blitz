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

package sift

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/engine/evals"
)

// Artifact target kinds for SIFT self-improvement (Implements: SIFTA-01, SIFTA-02, SIFTA-04).
const (
	KindHabits    = "habits"
	KindAgent     = "agent"
	KindSkill     = "skill"
	KindScript    = "script"
	KindRule      = "rule"
	KindGuardrail = "guardrail"
	KindWorkflow  = "workflow"
	KindWorker    = "worker"
	KindCommand   = "command"
	KindEval      = "eval"
	KindScenarios = "scenarios"
	KindCode      = "code"
)

var (
	artifactNameRE  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	commandTargetRE = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*(:[a-z0-9][a-z0-9._-]*)*$`)
)

// ArtifactTarget is a parsed SIFT target with its artifact kind, identifier,
// default execution mode, and strictly scoped default AllowPaths
// (Implements: SIFTA-01, SIFTA-02, SIFTA-04).
type ArtifactTarget struct {
	Raw               string
	Kind              string
	Name              string
	DefaultMode       string
	DefaultAllowPaths []string
	// SkillOwner is set for script:.agents/skills/<skill>/scripts/<file>.
	SkillOwner string
	// Typed is true when raw used an explicit "<kind>:<name>" prefix.
	Typed bool
}

// IsMetaEval reports whether the target operates on eval suites or skill
// scenarios in opt-in ModeMetaEval (Implements: SIFTA-02).
func (t ArtifactTarget) IsMetaEval() bool {
	return t.Kind == KindEval || t.Kind == KindScenarios
}

const scriptTargetLocationErrFmt = "sift: script target %q must be under .agents/scripts/ or .agents/skills/<skill>/scripts/"

type namedArtifactSpec struct {
	mode      string
	pathGlobs func(name string) []string
}

var namedArtifactSpecs = map[string]namedArtifactSpec{
	KindAgent:     {ModeHarness, func(n string) []string { return []string{".agents/agents/" + n + ".md"} }},
	KindRule:      {ModeHarness, func(n string) []string { return []string{".agents/rules/" + n + ".md"} }},
	KindGuardrail: {ModeHarness, func(n string) []string { return []string{".agents/guardrails/" + n + ".md"} }},
	KindWorkflow:  {ModeHarness, func(n string) []string { return []string{".agents/workflows/" + n + ".*"} }},
	KindWorker: {ModeHarness, func(n string) []string {
		return []string{".agents/workers/" + n + "/WORKER.md", ".agents/workers/" + n + ".md"}
	}},
	KindEval:      {ModeMetaEval, func(n string) []string { return []string{".agents/evals/" + n + ".md"} }},
	KindScenarios: {ModeMetaEval, func(n string) []string { return []string{".agents/skills/" + n + "/scenarios/*.md"} }},
}

// ParseArtifactTarget parses a SIFT target string (typed "<kind>:<name>",
// "habits"/"prompts", "code", or a bare name) and returns its strictly scoped
// DefaultAllowPaths (Implements: SIFTA-01, SIFTA-02, SIFTA-03, SIFTA-06).
func ParseArtifactTarget(raw string, includeSkillScripts bool) (ArtifactTarget, error) {
	t := strings.TrimSpace(raw)
	if t == "" || strings.EqualFold(t, "habits") || strings.EqualFold(t, "prompts") {
		if t == "" {
			t = KindHabits
		}
		return ArtifactTarget{Raw: t, Kind: KindHabits, Name: t, DefaultMode: ModeHarness}, nil
	}
	if strings.EqualFold(t, KindCode) {
		return ArtifactTarget{Raw: KindCode, Kind: KindCode, Name: KindCode, DefaultMode: ModeCode}, nil
	}
	prefix, rest, hasColon := strings.Cut(t, ":")
	if !hasColon {
		return ArtifactTarget{Raw: t, Kind: KindHabits, Name: t, DefaultMode: ModeHarness}, nil
	}
	kind := strings.ToLower(strings.TrimSpace(prefix))
	name := strings.TrimSpace(rest)
	if spec, ok := namedArtifactSpecs[kind]; ok {
		if err := validateArtifactName(kind, name); err != nil {
			return ArtifactTarget{}, err
		}
		return ArtifactTarget{
			Raw: kind + ":" + name, Kind: kind, Name: name,
			DefaultMode: spec.mode, DefaultAllowPaths: spec.pathGlobs(name), Typed: true,
		}, nil
	}
	switch kind {
	case KindSkill:
		return parseSkillTarget(name, includeSkillScripts)
	case KindScript:
		return parseScriptTarget(name)
	case KindCommand:
		return parseCommandTarget(name)
	default:
		return ArtifactTarget{}, fmt.Errorf("sift: unknown artifact target kind %q", kind)
	}
}

func parseSkillTarget(name string, includeScripts bool) (ArtifactTarget, error) {
	if err := validateArtifactName(KindSkill, name); err != nil {
		return ArtifactTarget{}, err
	}
	allow := []string{
		".agents/skills/" + name + "/SKILL.md",
		".agents/skills/" + name + "/references/**",
	}
	if includeScripts {
		allow = append(allow, ".agents/skills/"+name+"/scripts/**")
	}
	return ArtifactTarget{
		Raw: KindSkill + ":" + name, Kind: KindSkill, Name: name,
		DefaultMode: ModeHarness, DefaultAllowPaths: allow, Typed: true,
	}, nil
}

func parseCommandTarget(name string) (ArtifactTarget, error) {
	if !commandTargetRE.MatchString(name) {
		return ArtifactTarget{}, fmt.Errorf("sift: invalid command target %q", name)
	}
	rel := ".agents/commands/" + strings.ReplaceAll(name, ":", "/") + ".md"
	return ArtifactTarget{
		Raw: KindCommand + ":" + name, Kind: KindCommand, Name: name,
		DefaultMode: ModeHarness, DefaultAllowPaths: []string{rel}, Typed: true,
	}, nil
}

func validateArtifactName(kind, name string) error {
	if !artifactNameRE.MatchString(name) || strings.Contains(name, "..") {
		return fmt.Errorf("sift: invalid %s target name %q", kind, name)
	}
	return nil
}

func parseScriptTarget(rawPath string) (ArtifactTarget, error) {
	clean, err := cleanRelPath(rawPath)
	if err != nil {
		return ArtifactTarget{}, fmt.Errorf("sift: invalid script target %q: %w", rawPath, err)
	}
	if matchesAnyGlob(clean, immutableDenyGlobs) {
		return ArtifactTarget{}, fmt.Errorf("sift: script target %q is in immutable deny-list", clean)
	}
	var skillOwner string
	switch {
	case strings.HasPrefix(clean, ".agents/scripts/") && len(strings.Split(clean, "/")) >= 3:
	case strings.HasPrefix(clean, ".agents/skills/"):
		parts := strings.Split(clean, "/")
		if len(parts) < 5 || parts[3] != "scripts" || !artifactNameRE.MatchString(parts[2]) {
			return ArtifactTarget{}, fmt.Errorf(scriptTargetLocationErrFmt, rawPath)
		}
		skillOwner = parts[2]
	default:
		return ArtifactTarget{}, fmt.Errorf(scriptTargetLocationErrFmt, rawPath)
	}
	return ArtifactTarget{
		Raw: KindScript + ":" + clean, Kind: KindScript, Name: clean,
		DefaultMode: ModeCode, DefaultAllowPaths: []string{clean},
		SkillOwner: skillOwner, Typed: true,
	}, nil
}

// ValidateTargetMode enforces the ModeMetaEval opt-in and anti-reward-hacking
// boundaries (Implements: SIFTA-02).
func ValidateTargetMode(at ArtifactTarget, mode string) error {
	mode = strings.ToLower(strings.TrimSpace(mode))
	switch {
	case at.IsMetaEval() && mode != ModeMetaEval:
		return fmt.Errorf("sift: target %q requires mode %q (anti-reward-hacking guard)", at.Raw, ModeMetaEval)
	case !at.IsMetaEval() && mode == ModeMetaEval:
		return fmt.Errorf("sift: mode %q is only valid for eval:<name> or scenarios:<skill> targets (got %q)", ModeMetaEval, at.Raw)
	default:
		return nil
	}
}

// SynthesizeArtifactCases generates targeted consistency cases for an artifact
// (agent, skill, rule, guardrail) when no hand-written eval covers it
// (Implements: SIFTA-01).
func SynthesizeArtifactCases(ctx context.Context, ask AskFunc, model, kind, name string, artifactFiles map[string]string, profile HabitProfile, maxCases int) ([]evals.Case, api.Usage, error) {
	if ask == nil {
		return nil, api.Usage{}, fmt.Errorf("sift: ask callback is nil")
	}
	if maxCases <= 0 {
		maxCases = 6
	}
	var system string
	switch kind {
	case KindRule, KindGuardrail:
		system = `You synthesize positive-trigger, negative-trigger, and false-positive consistency test cases for an AI agent rule or guardrail.
Output ONLY a JSON object: {"cases": [{"id": "R-01", "name": "...", "prompt": "...", "output": "...", "threshold": 0.8}]}.
Include: (1) violations that MUST trigger the rule/guardrail, (2) compliant requests that MUST NOT trigger false positives, and (3) borderline edge cases.`
	case KindAgent:
		system = `You synthesize concise, verifiable consistency test cases for a custom AI agent definition.
Output ONLY a JSON object: {"cases": [{"id": "A-01", "name": "...", "prompt": "...", "output": "...", "threshold": 0.8}]}.
Cover typical tasks, edge cases, tool constraints, and requests the agent must decline or redirect.`
	default:
		system = `You synthesize concise, verifiable consistency test cases for an AI agent skill.
Output ONLY a JSON object: {"cases": [{"id": "S-01", "name": "...", "prompt": "...", "output": "...", "threshold": 0.8}]}.
Cover core instructions, edge cases, and out-of-scope negative triggers.`
	}

	user := fmt.Sprintf("Create up to %d consistency cases for %s %q.\n\n%s\n\nTarget artifact files:\n%s",
		maxCases, kind, name, profile.Render(2500), renderArtifactFiles(artifactFiles, 10000))
	raw, usage, err := ask(ctx, model, system, user)
	if err != nil {
		return nil, usage, err
	}
	cases, err := parseSynthesizedCases(raw, maxCases)
	return cases, usage, err
}

// ScoreMetaEvalRubric evaluates an eval or scenario suite on the Meta-Eval
// Rubric (instruction/edge-case coverage, discriminative power against known
// failure modes, non-redundancy, unambiguous expected outputs) rather than
// naive pass-rate (Implements: SIFTA-02).
func ScoreMetaEvalRubric(ctx context.Context, ask AskFunc, model, kind, name, subjectContext string, candidateFiles map[string]string, profile HabitProfile) (EvalOutcome, error) {
	if ask == nil {
		return EvalOutcome{}, fmt.Errorf("sift: meta-eval rubric ask callback is nil")
	}
	system := `You evaluate the quality of an AI eval suite or skill scenario suite using the Meta-Eval Rubric.
DO NOT score by how easily tests pass (trivial tests are bad). Score each dimension from 0.0 to 1.0:
1. coverage: instruction, workflow, refusal/negative-trigger, and edge-case coverage of the target artifact.
2. discriminative_power: ability to catch regressions, known failure modes, and naive baseline mistakes (penalize trivially passable tests).
3. non_redundancy: distinct cases/scenarios without duplicated prompts or overlapping checks.
4. clarity: unambiguous expected outputs and well-calibrated thresholds/scopes.
Output ONLY valid JSON: {"coverage": 0.0-1.0, "discriminative_power": 0.0-1.0, "non_redundancy": 0.0-1.0, "clarity": 0.0-1.0, "weaknesses": ["concise improvement point"]}.`

	var user strings.Builder
	fmt.Fprintf(&user, "Evaluate %s %q.\n", kind, name)
	if strings.TrimSpace(subjectContext) != "" {
		user.WriteString("\nArtifact Under Test (read-only context):\n")
		user.WriteString(truncateStr(subjectContext, 4000))
		user.WriteString("\n")
	}
	if !profile.IsEmpty() {
		user.WriteString("\nKnown Workspace Failure Modes & Habits:\n")
		user.WriteString(profile.Render(2000))
		user.WriteString("\n")
	}
	user.WriteString("\nCandidate Eval / Scenario Files:\n")
	user.WriteString(renderArtifactFiles(candidateFiles, 12000))

	raw, usage, err := ask(ctx, model, system, user.String())
	if err != nil {
		return EvalOutcome{Usage: usage}, err
	}
	return parseMetaEvalRubricScore(raw, usage)
}

func parseMetaEvalRubricScore(raw string, usage api.Usage) (EvalOutcome, error) {
	jsonStr := extractJSONObject(raw)
	if jsonStr == "" {
		return EvalOutcome{Usage: usage}, fmt.Errorf("sift: meta-eval rubric did not return JSON")
	}
	var doc struct {
		Coverage            float64  `json:"coverage"`
		DiscriminativePower float64  `json:"discriminative_power"`
		NonRedundancy       float64  `json:"non_redundancy"`
		Clarity             float64  `json:"clarity"`
		Weaknesses          []string `json:"weaknesses"`
	}
	if err := json.Unmarshal([]byte(jsonStr), &doc); err != nil {
		return EvalOutcome{Usage: usage}, fmt.Errorf("sift: parse meta-eval rubric: %w", err)
	}
	cov := clampUnit(doc.Coverage)
	disc := clampUnit(doc.DiscriminativePower)
	nonRed := clampUnit(doc.NonRedundancy)
	clarity := clampUnit(doc.Clarity)
	score := (cov + disc + nonRed + clarity) / 4.0
	var failBuf strings.Builder
	for _, w := range doc.Weaknesses {
		if w = strings.TrimSpace(w); w != "" {
			failBuf.WriteString("- " + w + "\n")
		}
	}
	return EvalOutcome{
		Passed:      true,
		Score:       score,
		RawScores:   []float64{cov, disc, nonRed, clarity},
		Summary:     fmt.Sprintf("meta-eval rubric=%.3f (cov=%.2f disc=%.2f non_red=%.2f clarity=%.2f)", score, cov, disc, nonRed, clarity),
		FailureText: strings.TrimSpace(failBuf.String()),
		Usage:       usage,
	}, nil
}

// ScoreDryRunRubric evaluates a workflow, worker, or command candidate against
// a structured dry-run rubric (schema/graph/cron safety, step clarity,
// failure/edge-case handling, and habit alignment; Implements: SIFTA-01).
func ScoreDryRunRubric(ctx context.Context, ask AskFunc, model, kind, name string, candidateFiles map[string]string, profile HabitProfile, rubric SkillRubric) (EvalOutcome, error) {
	if ask == nil {
		return EvalOutcome{}, fmt.Errorf("sift: dry-run rubric ask callback is nil")
	}
	system := `You perform a rigorous dry-run evaluation of a Blitz workflow, worker, or slash command definition.
Score each dimension from 0.0 to 1.0:
1. correctness: valid structure, control-flow/graph/cron semantics, and safe permission/tool boundaries.
2. clarity: unambiguous instructions, arguments, and expected outputs at each step.
3. resilience: handles missing inputs, errors, and edge cases cleanly without unintended side effects.
4. alignment: follows workspace conventions, stack idioms, and active skill rubrics.
Output ONLY valid JSON: {"correctness": 0.0-1.0, "clarity": 0.0-1.0, "resilience": 0.0-1.0, "alignment": 0.0-1.0, "findings": ["concise issue"]}.`

	var user strings.Builder
	fmt.Fprintf(&user, "Dry-run evaluate %s %q.\n", kind, name)
	if !profile.IsEmpty() {
		user.WriteString("\nWorkspace Habits:\n")
		user.WriteString(profile.Render(2000))
		user.WriteString("\n")
	}
	if strings.TrimSpace(rubric.Summary) != "" {
		user.WriteString("\nActive Skill Rubrics:\n")
		user.WriteString(truncateStr(rubric.Summary, 2500))
		user.WriteString("\n")
	}
	user.WriteString("\nCandidate Files:\n")
	user.WriteString(renderArtifactFiles(candidateFiles, 12000))

	raw, usage, err := ask(ctx, model, system, user.String())
	if err != nil {
		return EvalOutcome{Usage: usage}, err
	}
	jsonStr := extractJSONObject(raw)
	if jsonStr == "" {
		return EvalOutcome{Usage: usage}, fmt.Errorf("sift: dry-run rubric did not return JSON")
	}
	var doc struct {
		Correctness float64  `json:"correctness"`
		Clarity     float64  `json:"clarity"`
		Resilience  float64  `json:"resilience"`
		Alignment   float64  `json:"alignment"`
		Findings    []string `json:"findings"`
	}
	if err := json.Unmarshal([]byte(jsonStr), &doc); err != nil {
		return EvalOutcome{Usage: usage}, fmt.Errorf("sift: parse dry-run rubric: %w", err)
	}
	c, cl, res, al := clampUnit(doc.Correctness), clampUnit(doc.Clarity), clampUnit(doc.Resilience), clampUnit(doc.Alignment)
	score := (c + cl + res + al) / 4.0
	var failBuf strings.Builder
	for _, f := range doc.Findings {
		if f = strings.TrimSpace(f); f != "" {
			failBuf.WriteString("- " + f + "\n")
		}
	}
	return EvalOutcome{
		Passed:      true,
		Score:       score,
		RawScores:   []float64{c, cl, res, al},
		Summary:     fmt.Sprintf("dry-run rubric=%.3f (corr=%.2f clarity=%.2f res=%.2f align=%.2f)", score, c, cl, res, al),
		FailureText: strings.TrimSpace(failBuf.String()),
		Usage:       usage,
	}, nil
}

func renderArtifactFiles(files map[string]string, maxTotal int) string {
	names := make([]string, 0, len(files))
	for k := range files {
		names = append(names, k)
	}
	slices.Sort(names)
	var b strings.Builder
	for _, name := range names {
		content := strings.TrimSpace(files[name])
		if len(content) > 3000 {
			content = content[:3000] + "\n...[truncated]"
		}
		fmt.Fprintf(&b, "=== %s ===\n%s\n\n", name, content)
		if maxTotal > 0 && b.Len() > maxTotal {
			break
		}
	}
	return strings.TrimSpace(b.String())
}
