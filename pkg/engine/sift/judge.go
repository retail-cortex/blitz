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
	"slices"
	"strings"

	"github.com/retail-cortex/blitz/pkg/api"
)

const defaultJudgeRenderMaxBytes = 48 * 1024

// SkillRubric holds compact review and stack-idiom guidance derived from the
// active code-review skill and matching language/stack skills (Implements: SIFT-07).
type SkillRubric struct {
	Skills  []string `json:"skills,omitempty"`
	Summary string   `json:"summary,omitempty"`
}

// RenderDiffFiles formats Candidate A and Candidate B using SIFT's full-file
// representation (arXiv:2609.19526v1 §4.3 & §B.2): files byte-identical across
// both candidates are omitted, differing files are rendered in full, and missing
// files are marked explicitly (Implements: SIFT-07).
func RenderDiffFiles(candA, candB map[string]string, maxBytes int) string {
	if maxBytes <= 0 {
		maxBytes = defaultJudgeRenderMaxBytes
	}
	keySet := make(map[string]struct{}, len(candA)+len(candB))
	for k := range candA {
		keySet[k] = struct{}{}
	}
	for k := range candB {
		keySet[k] = struct{}{}
	}
	keys := make([]string, 0, len(keySet))
	for k := range keySet {
		keys = append(keys, k)
	}
	slices.Sort(keys)

	var diffKeys []string
	for _, k := range keys {
		a, okA := candA[k]
		b, okB := candB[k]
		if okA == okB && a == b {
			continue
		}
		diffKeys = append(diffKeys, k)
	}
	if len(diffKeys) == 0 {
		return "(no differing files between Candidate A and Candidate B)"
	}

	perCandBudget := maxBytes / 2
	var b strings.Builder
	writeCandidate := func(label string, files map[string]string) {
		fmt.Fprintf(&b, "## Candidate %s\n", label)
		used := 0
		for _, k := range diffKeys {
			content, ok := files[k]
			if !ok {
				fmt.Fprintf(&b, "### File: %s\n[MISSING IN CANDIDATE %s]\n\n", k, label)
				continue
			}
			header := fmt.Sprintf("### File: %s\n```\n", k)
			footer := "\n```\n\n"
			if used+len(header)+len(content)+len(footer) > perCandBudget {
				avail := max(0, perCandBudget-used-len(header)-len(footer)-20)
				if avail == 0 {
					fmt.Fprintf(&b, "### File: %s\n[OMITTED: SIZE CAP]\n\n", k)
					continue
				}
				content = content[:avail] + "\n...[truncated]"
			}
			b.WriteString(header)
			b.WriteString(content)
			b.WriteString(footer)
			used += len(header) + len(content) + len(footer)
		}
	}
	writeCandidate("A", candA)
	writeCandidate("B", candB)
	return strings.TrimSpace(b.String())
}

// PairwiseJudge asks model to choose between Candidate A and Candidate B using
// full-file diff-filtered context, Workspace HabitProfile, and active
// code-review + stack skill rubrics (Implements: SIFT-07).
//
// Returns winner == 1 for Candidate A, winner == 2 for Candidate B.
func PairwiseJudge(
	ctx context.Context,
	ask AskFunc,
	model string,
	mode string,
	profile HabitProfile,
	rubric SkillRubric,
	candA, candB map[string]string,
) (winner int, reason string, usage api.Usage, err error) {
	if ask == nil {
		return 0, "", api.Usage{}, fmt.Errorf("sift: judge ask callback is nil")
	}

	system := buildJudgeSystemPrompt(mode, rubric)
	var userBuf strings.Builder
	if !profile.IsEmpty() {
		userBuf.WriteString("Workspace Habits & Recurring Issues:\n")
		userBuf.WriteString(profile.Render(2500))
		userBuf.WriteString("\n\n")
	}
	userBuf.WriteString("Compare Candidate A and Candidate B (only differing files shown in full):\n\n")
	userBuf.WriteString(RenderDiffFiles(candA, candB, defaultJudgeRenderMaxBytes))

	raw, usage, err := ask(ctx, model, system, userBuf.String())
	if err != nil {
		return 0, "", usage, err
	}
	w, r, parseErr := parseJudgeVerdict(raw)
	if parseErr != nil {
		return 0, "", usage, parseErr
	}
	return w, r, usage, nil
}

func buildJudgeSystemPrompt(mode string, rubric SkillRubric) string {
	var b strings.Builder
	b.WriteString("You are an impartial pairwise code & agent-harness judge.\n")
	b.WriteString("Compare Candidate A and Candidate B based strictly on their final implementations and decide which candidate will generalize better with fewer regressions.\n")
	switch mode {
	case ModeMetaEval:
		// Meta-Eval Rubric (Implements: SIFTA-02): never optimize naive pass-rate.
		b.WriteString(`Evaluation criteria (Meta-Eval Mode — DO NOT reward trivial or easy-to-pass tests):
1. Instruction & edge-case coverage: exercises key behaviors, boundaries, refusal/negative triggers, and tool/reference/script constraints of the target artifact.
2. Discriminative power: distinguishes a strong implementation from known failure modes, regressions, or naive baseline behavior; reject trivially passable or overly broad expected outputs.
3. Non-redundancy: each case or scenario tests a distinct capability or failure mode without duplicate prompts.
4. Unambiguous expected outputs: clear, verifiable expected outputs and well-calibrated thresholds/scopes so scoring is deterministic and fair.
`)
	case ModeHarness:
		b.WriteString(`Evaluation criteria (Harness & Prompt-Template Mode):
1. Cross-template consistency: no contradictions, shadowed rules, or conflicting directives across AGENTS.md, EXPERIENCE.md, .agents/rules/*.md, .agents/guardrails/*.md, .agents/skills/*/SKILL.md, .agents/agents/*.md, .agents/workflows/*, .agents/workers/*, and .agents/commands/*.md.
2. Habit & language alignment: clearly encodes workspace stack idioms, user preferences, and fixes for recurring failures/review findings.
3. Conciseness & active-path precision: prefer sharp, minimal, verifiable directives over bloated machinery or vague prose.
`)
	default:
		b.WriteString(`Evaluation criteria (Code-Benchmark Mode):
1. Correctness & edge-case safety on the real execution path (no dead flags, fake persistence, or brittle hacks).
2. Engineering quality: modularity, DRY, KISS/YAGNI, clean error handling, concurrency/race safety, and resource cleanup.
3. Focused scope: prefer targeted fixes over unnecessary complexity or surface area.
`)
	}
	if strings.TrimSpace(rubric.Summary) != "" {
		b.WriteString("\nActive Skill Rubrics (" + strings.Join(rubric.Skills, ", ") + "):\n")
		b.WriteString(strings.TrimSpace(rubric.Summary))
		b.WriteString("\n")
	}
	b.WriteString("\nOutput ONLY valid JSON: {\"winner\": \"A\" or \"B\", \"reason\": \"concise 1-2 sentence rationale\"}.")
	return b.String()
}

func parseJudgeVerdict(raw string) (int, string, error) {
	jsonStr := extractJSONObject(raw)
	if jsonStr != "" {
		var doc struct {
			Winner string `json:"winner"`
			Reason string `json:"reason"`
		}
		if err := json.Unmarshal([]byte(jsonStr), &doc); err == nil {
			switch strings.ToUpper(strings.TrimSpace(doc.Winner)) {
			case "A", "CANDIDATE A":
				return 1, strings.TrimSpace(doc.Reason), nil
			case "B", "CANDIDATE B":
				return 2, strings.TrimSpace(doc.Reason), nil
			}
		}
	}
	up := strings.ToUpper(raw)
	idxA := strings.Index(up, "CANDIDATE A")
	idxB := strings.Index(up, "CANDIDATE B")
	switch {
	case idxA >= 0 && (idxB < 0 || idxA < idxB):
		return 1, strings.TrimSpace(raw), nil
	case idxB >= 0 && (idxA < 0 || idxB < idxA):
		return 2, strings.TrimSpace(raw), nil
	}
	return 0, "", fmt.Errorf("sift: could not parse pairwise judge verdict from %q", truncateStr(raw, 120))
}

func extractJSONObject(s string) string {
	start := strings.IndexByte(s, '{')
	end := strings.LastIndexByte(s, '}')
	if start >= 0 && end > start {
		return s[start : end+1]
	}
	return ""
}

func truncateStr(s string, maxLen int) string {
	s = strings.TrimSpace(s)
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen] + "..."
}
