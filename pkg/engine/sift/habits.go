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
	"math"
	"slices"
	"strings"

	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/engine/evals"
	"github.com/retail-cortex/blitz/pkg/engine/harness"
)

// AskFunc executes a single stateless LLM call under the specified model,
// returning the text output and exact API usage.
type AskFunc func(ctx context.Context, model, system, user string) (string, api.Usage, error)

// HabitInputs supplies deterministic workspace signals for BuildHabitProfile.
type HabitInputs struct {
	Stack       []string
	Preferences []string
	Experience  string
	Evidence    harness.Evidence
}

// HabitFinding summarizes one recurring workspace failure, correction, or
// code-review pattern extracted from HarnessEvidence.
type HabitFinding struct {
	Kind    harness.Kind `json:"kind"`
	Subject string       `json:"subject"`
	Target  string       `json:"target,omitempty"`
	Count   int          `json:"count"`
	Excerpt string       `json:"excerpt,omitempty"`
}

// HabitProfile is a compact, deterministic summary of workspace language
// stacks, user preferences, learned habits, and recurring friction points
// (Implements: SIFT-06).
type HabitProfile struct {
	Stack       []string       `json:"stack,omitempty"`
	Preferences []string       `json:"preferences,omitempty"`
	Experience  string         `json:"experience,omitempty"`
	Findings    []HabitFinding `json:"findings,omitempty"`
}

// IsEmpty reports whether no habit signals were extracted.
func (p HabitProfile) IsEmpty() bool {
	return len(p.Stack) == 0 && len(p.Preferences) == 0 && strings.TrimSpace(p.Experience) == "" && len(p.Findings) == 0
}

// Render formats p concisely for expansion, judging, or case synthesis.
func (p HabitProfile) Render(maxBytes int) string {
	var b strings.Builder
	if len(p.Stack) > 0 {
		b.WriteString("Workspace Stack: " + strings.Join(p.Stack, ", ") + "\n")
	}
	if len(p.Preferences) > 0 {
		b.WriteString("Saved User Preferences:\n")
		for _, pref := range p.Preferences {
			b.WriteString("- " + strings.TrimSpace(pref) + "\n")
		}
	}
	if exp := strings.TrimSpace(p.Experience); exp != "" {
		b.WriteString("Experience Highlights:\n" + exp + "\n")
	}
	if len(p.Findings) > 0 {
		b.WriteString("Recurring Friction / Review Findings:\n")
		for _, f := range p.Findings {
			line := fmt.Sprintf("- [%s x%d] %s", f.Kind, f.Count, f.Subject)
			if f.Target != "" {
				line += " (" + f.Target + ")"
			}
			if f.Excerpt != "" {
				line += ": " + f.Excerpt
			}
			b.WriteString(line + "\n")
		}
	}
	s := strings.TrimSpace(b.String())
	if maxBytes > 0 && len(s) > maxBytes {
		s = s[:maxBytes] + "\n...[truncated]"
	}
	return s
}

// BuildHabitProfile deterministically distills HabitInputs without LLM calls,
// filtering evidence to patterned items (count >= 2 or costly) so one-off
// glitches do not cause prompt drift (Implements: SIFT-06).
func BuildHabitProfile(in HabitInputs) HabitProfile {
	var prof HabitProfile
	for _, s := range in.Stack {
		s = strings.TrimSpace(s)
		if s != "" && !slices.Contains(prof.Stack, s) {
			prof.Stack = append(prof.Stack, s)
		}
	}
	for _, pref := range in.Preferences {
		pref = strings.TrimSpace(pref)
		if pref != "" && !slices.Contains(prof.Preferences, pref) {
			prof.Preferences = append(prof.Preferences, pref)
		}
	}
	prof.Experience = strings.TrimSpace(in.Experience)
	if len(prof.Experience) > 2500 {
		prof.Experience = prof.Experience[:2500] + "\n...[truncated]"
	}
	for _, it := range in.Evidence.Items {
		if !it.Patterned() {
			continue
		}
		var excerpt string
		if len(it.Seen) > 0 {
			excerpt = strings.TrimSpace(it.Seen[0].Excerpt)
			if len(excerpt) > 180 {
				excerpt = excerpt[:180] + "..."
			}
		}
		prof.Findings = append(prof.Findings, HabitFinding{
			Kind:    it.Kind,
			Subject: it.Subject,
			Target:  it.Target,
			Count:   it.Count,
			Excerpt: excerpt,
		})
		if len(prof.Findings) >= 15 {
			break
		}
	}
	return prof
}

// ConsistencyScore combines mean accuracy with a standard-deviation penalty
// (mean - 0.5 * stddev, clamped to [0, 1]) when multiple trials run
// (Implements: SIFT-07).
func ConsistencyScore(trialScores []float64) float64 {
	if len(trialScores) == 0 {
		return 0
	}
	if len(trialScores) == 1 {
		return clampUnit(trialScores[0])
	}
	sum := 0.0
	for _, s := range trialScores {
		sum += clampUnit(s)
	}
	mean := sum / float64(len(trialScores))
	variance := 0.0
	for _, s := range trialScores {
		d := clampUnit(s) - mean
		variance += d * d
	}
	stddev := math.Sqrt(variance / float64(len(trialScores)))
	return clampUnit(mean - 0.5*stddev)
}

// SynthesizeHabitCases asks the model to produce immutable regression cases
// from profile and current harness files when running /si run habits or
// /si run prompts without an existing .agents/evals/*.md suite
// (Implements: SIFT-04, SIFT-06).
func SynthesizeHabitCases(ctx context.Context, ask AskFunc, model string, profile HabitProfile, promptFiles map[string]string, maxCases int) ([]evals.Case, api.Usage, error) {
	if ask == nil {
		return nil, api.Usage{}, fmt.Errorf("sift: ask callback is nil")
	}
	if maxCases <= 0 {
		maxCases = 6
	}
	var filesBuf strings.Builder
	names := make([]string, 0, len(promptFiles))
	for k := range promptFiles {
		names = append(names, k)
	}
	slices.Sort(names)
	for _, name := range names {
		content := strings.TrimSpace(promptFiles[name])
		if len(content) > 2000 {
			content = content[:2000] + "\n...[truncated]"
		}
		fmt.Fprintf(&filesBuf, "=== %s ===\n%s\n\n", name, content)
		if filesBuf.Len() > 10000 {
			break
		}
	}

	system := `You synthesize concise, verifiable regression test cases for an AI coding agent's prompt templates, language rules, and workspace habits.
Output ONLY a JSON object: {"cases": [{"id": "H-01", "name": "...", "prompt": "...", "output": "...", "threshold": 0.8}]}.
Each case must test adherence to a workspace language/code convention, cross-template consistency, or avoidance of a recurring failure/review issue.`

	user := fmt.Sprintf("Create up to %d regression cases from this workspace habit profile and current harness files.\n\n%s\n\nCurrent harness files:\n%s",
		maxCases, profile.Render(4000), filesBuf.String())

	raw, usage, err := ask(ctx, model, system, user)
	if err != nil {
		return nil, usage, err
	}
	cases, err := parseSynthesizedCases(raw, maxCases)
	return cases, usage, err
}

func parseSynthesizedCases(raw string, maxCases int) ([]evals.Case, error) {
	jsonStr := extractJSONObject(raw)
	if jsonStr == "" {
		return nil, fmt.Errorf("sift: synthesized cases did not return JSON")
	}
	var doc struct {
		Cases []struct {
			ID        string  `json:"id"`
			Name      string  `json:"name"`
			Prompt    string  `json:"prompt"`
			Output    string  `json:"output"`
			Threshold float64 `json:"threshold"`
		} `json:"cases"`
	}
	if err := json.Unmarshal([]byte(jsonStr), &doc); err != nil {
		return nil, fmt.Errorf("sift: parse synthesized cases: %w", err)
	}
	var out []evals.Case
	for i, c := range doc.Cases {
		if strings.TrimSpace(c.Prompt) == "" || strings.TrimSpace(c.Output) == "" {
			continue
		}
		id := strings.TrimSpace(c.ID)
		if id == "" {
			id = fmt.Sprintf("H-%02d", i+1)
		}
		th := c.Threshold
		if th <= 0 || th > 1 {
			th = evals.DefaultThreshold
		}
		out = append(out, evals.Case{
			ID:        id,
			Name:      strings.TrimSpace(c.Name),
			Prompt:    strings.TrimSpace(c.Prompt),
			Output:    strings.TrimSpace(c.Output),
			Type:      evals.Near,
			Threshold: th,
			Scope:     evals.Fail,
		})
		if len(out) >= maxCases {
			break
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("sift: no valid cases synthesized")
	}
	return out, nil
}
