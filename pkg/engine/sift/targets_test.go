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
	"testing"

	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestParseArtifactTarget verifies typed artifact target resolution and strict
// default AllowPaths scoping across all Blitz artifact kinds (Implements:
// SIFTA-01, SIFTA-02, SIFTA-03, SIFTA-06).
func TestParseArtifactTarget(t *testing.T) {
	tests := []struct {
		name           string
		raw            string
		includeScripts bool
		wantKind       string
		wantName       string
		wantMode       string
		wantAllow      []string
		wantSkillOwner string
		wantErr        string
	}{
		{
			name:     "empty defaults to habits",
			raw:      "",
			wantKind: KindHabits, wantName: KindHabits, wantMode: ModeHarness,
		},
		{
			name:     "prompts maps to habits",
			raw:      "prompts",
			wantKind: KindHabits, wantName: "prompts", wantMode: ModeHarness,
		},
		{
			name:     "code maps to ModeCode",
			raw:      "code",
			wantKind: KindCode, wantName: KindCode, wantMode: ModeCode,
		},
		{
			name:      "agent target scoped strictly to agent markdown",
			raw:       "agent:reviewer",
			wantKind:  KindAgent,
			wantName:  "reviewer",
			wantMode:  ModeHarness,
			wantAllow: []string{".agents/agents/reviewer.md"},
		},
		{
			name:      "skill target excludes scripts by default",
			raw:       "skill:go-style",
			wantKind:  KindSkill,
			wantName:  "go-style",
			wantMode:  ModeHarness,
			wantAllow: []string{".agents/skills/go-style/SKILL.md", ".agents/skills/go-style/references/**"},
		},
		{
			name:           "skill target includes scripts with opt-in flag",
			raw:            "skill:go-style",
			includeScripts: true,
			wantKind:       KindSkill,
			wantName:       "go-style",
			wantMode:       ModeHarness,
			wantAllow:      []string{".agents/skills/go-style/SKILL.md", ".agents/skills/go-style/references/**", ".agents/skills/go-style/scripts/**"},
		},
		{
			name:      "workspace script target",
			raw:       "script:.agents/scripts/preflight.sh",
			wantKind:  KindScript,
			wantName:  ".agents/scripts/preflight.sh",
			wantMode:  ModeCode,
			wantAllow: []string{".agents/scripts/preflight.sh"},
		},
		{
			name:           "skill script target tracks skill owner",
			raw:            "script:.agents/skills/go/scripts/audit.py",
			wantKind:       KindScript,
			wantName:       ".agents/skills/go/scripts/audit.py",
			wantMode:       ModeCode,
			wantAllow:      []string{".agents/skills/go/scripts/audit.py"},
			wantSkillOwner: "go",
		},
		{
			name:      "rule target",
			raw:       "rule:no-panics",
			wantKind:  KindRule,
			wantName:  "no-panics",
			wantMode:  ModeHarness,
			wantAllow: []string{".agents/rules/no-panics.md"},
		},
		{
			name:      "guardrail target",
			raw:       "guardrail:secrets",
			wantKind:  KindGuardrail,
			wantName:  "secrets",
			wantMode:  ModeHarness,
			wantAllow: []string{".agents/guardrails/secrets.md"},
		},
		{
			name:      "workflow target",
			raw:       "workflow:release",
			wantKind:  KindWorkflow,
			wantName:  "release",
			wantMode:  ModeHarness,
			wantAllow: []string{".agents/workflows/release.*"},
		},
		{
			name:      "worker target",
			raw:       "worker:nightly",
			wantKind:  KindWorker,
			wantName:  "nightly",
			wantMode:  ModeHarness,
			wantAllow: []string{".agents/workers/nightly/WORKER.md", ".agents/workers/nightly.md"},
		},
		{
			name:      "namespaced command target",
			raw:       "command:db:migrate",
			wantKind:  KindCommand,
			wantName:  "db:migrate",
			wantMode:  ModeHarness,
			wantAllow: []string{".agents/commands/db/migrate.md"},
		},
		{
			name:      "meta-eval eval target",
			raw:       "eval:basics",
			wantKind:  KindEval,
			wantName:  "basics",
			wantMode:  ModeMetaEval,
			wantAllow: []string{".agents/evals/basics.md"},
		},
		{
			name:      "meta-eval scenarios target",
			raw:       "scenarios:go-style",
			wantKind:  KindScenarios,
			wantName:  "go-style",
			wantMode:  ModeMetaEval,
			wantAllow: []string{".agents/skills/go-style/scenarios/*.md"},
		},
		{name: "rejects traversal in agent name", raw: "agent:../evil", wantErr: "invalid agent"},
		{name: "rejects script outside .agents/scripts", raw: "script:pkg/main.go", wantErr: "must be under"},
		{name: "rejects traversal escaping root in script path", raw: "script:../etc/passwd", wantErr: "path traversal"},
		{name: "rejects traversal escaping scripts dir", raw: "script:.agents/scripts/../../etc/passwd", wantErr: "must be under"},
		{name: "rejects immutable secret in script path", raw: "script:.agents/scripts/.env", wantErr: "immutable deny-list"},
		{name: "rejects invalid command name", raw: "command:BAD/CMD", wantErr: "invalid command"},
		{name: "rejects unknown artifact kind", raw: "unknown:foo", wantErr: "unknown artifact target kind"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseArtifactTarget(tc.raw, tc.includeScripts)
			if tc.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.wantKind, got.Kind)
			assert.Equal(t, tc.wantName, got.Name)
			assert.Equal(t, tc.wantMode, got.DefaultMode)
			assert.Equal(t, tc.wantAllow, got.DefaultAllowPaths)
			assert.Equal(t, tc.wantSkillOwner, got.SkillOwner)
		})
	}
}

// TestValidateTargetMode proves the opt-in ModeMetaEval and anti-reward-hacking
// mode constraints (Implements: SIFTA-02).
func TestValidateTargetMode(t *testing.T) {
	evalTgt, err := ParseArtifactTarget("eval:basics", false)
	require.NoError(t, err)
	scTgt, err := ParseArtifactTarget("scenarios:notes", false)
	require.NoError(t, err)
	agentTgt, err := ParseArtifactTarget("agent:reviewer", false)
	require.NoError(t, err)

	tests := []struct {
		name    string
		target  ArtifactTarget
		mode    string
		wantErr string
	}{
		{name: "eval in ModeMetaEval allowed", target: evalTgt, mode: ModeMetaEval},
		{name: "scenarios in ModeMetaEval allowed", target: scTgt, mode: ModeMetaEval},
		{name: "eval in ModeHarness blocked", target: evalTgt, mode: ModeHarness, wantErr: "requires mode"},
		{name: "scenarios in ModeCode blocked", target: scTgt, mode: ModeCode, wantErr: "requires mode"},
		{name: "agent in ModeMetaEval blocked", target: agentTgt, mode: ModeMetaEval, wantErr: "only valid for eval"},
		{name: "agent in ModeHarness allowed", target: agentTgt, mode: ModeHarness},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateTargetMode(tc.target, tc.mode)
			if tc.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErr)
		})
	}
}

// TestArtifactRubricsAndSynthesis verifies Meta-Eval Rubric scoring (SIFTA-02),
// dry-run rubric scoring (SIFTA-01), artifact case synthesis (SIFTA-01), and
// ModeMetaEval pairwise judge criteria (SIFTA-02).
func TestArtifactRubricsAndSynthesis(t *testing.T) {
	ctx := context.Background()

	// SynthesizeArtifactCases for rule, agent, and skill.
	for _, kind := range []string{KindRule, KindAgent, KindSkill} {
		var gotSystem string
		ask := func(_ context.Context, _, system, _ string) (string, api.Usage, error) {
			gotSystem = system
			return `{"cases": [{"id": "C-1", "name": "Positive", "prompt": "Test prompt", "output": "Expected", "threshold": 0.85}]}`, api.Usage{Calls: 1}, nil
		}
		cases, usage, err := SynthesizeArtifactCases(ctx, ask, "m", kind, "demo", map[string]string{"f.md": "body"}, HabitProfile{}, 4)
		require.NoError(t, err)
		require.Len(t, cases, 1)
		assert.Equal(t, 1, usage.Calls)
		assert.NotEmpty(t, gotSystem)
	}
	_, _, err := SynthesizeArtifactCases(ctx, nil, "m", KindRule, "demo", nil, HabitProfile{}, 4)
	assert.Error(t, err)

	// ScoreMetaEvalRubric (SIFTA-02): scores 4 rubric dimensions, not pass-rate.
	var metaPrompt string
	metaAsk := func(_ context.Context, _, system, user string) (string, api.Usage, error) {
		metaPrompt = system + "\n" + user
		return `{"coverage": 0.9, "discriminative_power": 0.8, "non_redundancy": 0.7, "clarity": 0.8, "weaknesses": ["Add negative trigger for near-miss prompt"]}`, api.Usage{Calls: 1}, nil
	}
	out, err := ScoreMetaEvalRubric(ctx, metaAsk, "judge", KindEval, "basics", "Agent instructions", map[string]string{".agents/evals/basics.md": "| ID | Prompt | Output |"}, HabitProfile{Stack: []string{"go"}})
	require.NoError(t, err)
	assert.True(t, out.Passed)
	assert.InDelta(t, 0.8, out.Score, 1e-6)
	assert.Equal(t, []float64{0.9, 0.8, 0.7, 0.8}, out.RawScores)
	assert.Contains(t, out.FailureText, "Add negative trigger")
	assert.Contains(t, metaPrompt, "DO NOT score by how easily tests pass")

	// ScoreDryRunRubric (SIFTA-01): workflow/worker/command evaluation.
	dryAsk := func(_ context.Context, _, _, _ string) (string, api.Usage, error) {
		return `{"correctness": 1.0, "clarity": 0.8, "resilience": 0.6, "alignment": 0.8, "findings": ["Handle empty input"]}`, api.Usage{Calls: 1}, nil
	}
	dryOut, err := ScoreDryRunRubric(ctx, dryAsk, "judge", KindWorkflow, "deploy", map[string]string{".agents/workflows/deploy.flow.yaml": "nodes: []"}, HabitProfile{}, SkillRubric{Summary: "Check errors."})
	require.NoError(t, err)
	assert.True(t, dryOut.Passed)
	assert.InDelta(t, 0.8, dryOut.Score, 1e-6)
	assert.Contains(t, dryOut.FailureText, "Handle empty input")

	// PairwiseJudge in ModeMetaEval uses Meta-Eval Rubric criteria (SIFTA-02).
	var judgeSystem string
	judgeAsk := func(_ context.Context, _, system, _ string) (string, api.Usage, error) {
		judgeSystem = system
		return `{"winner": "B", "reason": "Stronger discriminative power"}`, api.Usage{Calls: 1}, nil
	}
	winner, reason, _, err := PairwiseJudge(ctx, judgeAsk, "judge", ModeMetaEval, HabitProfile{}, SkillRubric{},
		map[string]string{".agents/evals/basics.md": "trivial"},
		map[string]string{".agents/evals/basics.md": "discriminative"})
	require.NoError(t, err)
	assert.Equal(t, 2, winner)
	assert.Contains(t, reason, "discriminative")
	assert.Contains(t, judgeSystem, "Meta-Eval Mode")
	assert.Contains(t, judgeSystem, "Discriminative power")
}
