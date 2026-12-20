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
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine/runtime"
	"github.com/retail-cortex/blitz/pkg/engine/sift"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/adk/v2/model"
	"google.golang.org/genai"
)

// TestRecommendSelfImprove_ArtifactMetadata verifies RecommendSelfImprove
// populates artifact_kind, default_allow_paths, eval_source, and
// requires_eval_cmd across every artifact kind (Implements: SIFTA-01, SIFTA-02, SIFTA-04).
func TestRecommendSelfImprove_ArtifactMetadata(t *testing.T) {
	w, _ := openTestWith(t, func(cfg *config.Config) {
		cfg.LLM.Provider = "anthropic"
		cfg.LLM.Anthropic.Model = "claude-opus-5"
		cfg.SelfImprove.CodingModel = "claude-haiku-4-5"
		cfg.SelfImprove.ExpandModel = "claude-sonnet-5"
		cfg.SelfImprove.JudgeModel = "claude-opus-5"
	})
	dir := w.Dir()

	// Set up workspace artifacts: agent, covering eval, skill with scenarios,
	// script + companion test, skill script, directory worker, flat worker.
	require.NoError(t, os.MkdirAll(filepath.Join(dir, ".agents", "agents"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".agents", "agents", "reviewer.md"), []byte("---\nname: reviewer\ndescription: Reviews PRs\n---\nCheck diffs.\n"), 0o644))
	writeEval(t, w, "reviewer-eval", "---\nagents: [reviewer]\n---\n| ID | Prompt | Output | Type |\n|-|-|-|-|\n| a | Review | LGTM | Exact |\n")

	skDir := filepath.Join(dir, ".agents", "skills", "lint-sk")
	require.NoError(t, os.MkdirAll(filepath.Join(skDir, "scenarios"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(skDir, "scripts"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(skDir, "SKILL.md"), []byte("---\nname: lint-sk\ndescription: Lints code\n---\nLint.\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(skDir, "scenarios", "basic.md"), []byte("---\nprompt: lint\n---\nok\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(skDir, "scripts", "run.py"), []byte("print('ok')\n"), 0o644))
	writeEval(t, w, "lint-eval", "---\nskills: [lint-sk]\n---\n| ID | Prompt | Output | Type |\n|-|-|-|-|\n| b | Lint | OK | Exact |\n")

	require.NoError(t, os.MkdirAll(filepath.Join(dir, ".agents", "scripts"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".agents", "scripts", "check.py"), []byte("print(1)\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".agents", "scripts", "test_check.py"), []byte("assert True\n"), 0o644))

	require.NoError(t, os.MkdirAll(filepath.Join(dir, ".agents", "workers", "nightly"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".agents", "workers", "nightly", "WORKER.md"), []byte("---\nschedule: every day at 09:00\n---\nRun checks.\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".agents", "workers", "flat.md"), []byte("---\nschedule: every day at 09:00\n---\nRun flat.\n"), 0o644))

	w.RefreshAgents(context.Background())
	w.reloadSkills()

	tests := []struct {
		name            string
		req             api.SelfImproveRecommendRequest
		wantKind        string
		wantMode        string
		wantAllow       []string
		wantEvalSource  string
		wantRequiresCmd bool
		wantWarnSubstr  string
	}{
		{
			name:           "agent with covering eval",
			req:            api.SelfImproveRecommendRequest{Target: "agent:reviewer"},
			wantKind:       sift.KindAgent,
			wantMode:       sift.ModeHarness,
			wantAllow:      []string{".agents/agents/reviewer.md"},
			wantEvalSource: "covering evals",
		},
		{
			name:           "builtin agent emits collision warning",
			req:            api.SelfImproveRecommendRequest{Target: "agent:coder"},
			wantKind:       sift.KindAgent,
			wantMode:       sift.ModeHarness,
			wantAllow:      []string{".agents/agents/coder.md"},
			wantEvalSource: "synthesized agent consistency cases",
			wantWarnSubstr: "built-in agent",
		},
		{
			name:           "skill default scopes exclude scripts",
			req:            api.SelfImproveRecommendRequest{Target: "skill:lint-sk"},
			wantKind:       sift.KindSkill,
			wantMode:       sift.ModeHarness,
			wantAllow:      []string{".agents/skills/lint-sk/SKILL.md", ".agents/skills/lint-sk/references/**"},
			wantEvalSource: "skill scenarios + covering evals",
		},
		{
			name:           "skill opt-in includes scripts",
			req:            api.SelfImproveRecommendRequest{Target: "skill:lint-sk", IncludeSkillScripts: true},
			wantKind:       sift.KindSkill,
			wantMode:       sift.ModeHarness,
			wantAllow:      []string{".agents/skills/lint-sk/SKILL.md", ".agents/skills/lint-sk/references/**", ".agents/skills/lint-sk/scripts/**"},
			wantEvalSource: "skill scenarios + covering evals",
		},
		{
			name:            "workspace script includes companion test and requires eval_cmd",
			req:             api.SelfImproveRecommendRequest{Target: "script:.agents/scripts/check.py"},
			wantKind:        sift.KindScript,
			wantMode:        sift.ModeCode,
			wantAllow:       []string{".agents/scripts/check.py", ".agents/scripts/test_check.py"},
			wantEvalSource:  "eval_cmd",
			wantRequiresCmd: true,
			wantWarnSubstr:  "requires eval_cmd",
		},
		{
			name:            "skill script covered by skill scenarios does not require eval_cmd",
			req:             api.SelfImproveRecommendRequest{Target: "script:.agents/skills/lint-sk/scripts/run.py"},
			wantKind:        sift.KindScript,
			wantMode:        sift.ModeCode,
			wantAllow:       []string{".agents/skills/lint-sk/scripts/run.py"},
			wantEvalSource:  "skill scenarios + code-review rubric",
			wantRequiresCmd: false,
		},
		{
			name:           "rule target",
			req:            api.SelfImproveRecommendRequest{Target: "rule:no-panics"},
			wantKind:       sift.KindRule,
			wantMode:       sift.ModeHarness,
			wantAllow:      []string{".agents/rules/no-panics.md"},
			wantEvalSource: "synthesized rule trigger & false-positive cases + pairwise judge",
		},
		{
			name:           "guardrail target",
			req:            api.SelfImproveRecommendRequest{Target: "guardrail:secrets"},
			wantKind:       sift.KindGuardrail,
			wantMode:       sift.ModeHarness,
			wantAllow:      []string{".agents/guardrails/secrets.md"},
			wantEvalSource: "synthesized guardrail trigger & false-positive cases + pairwise judge",
		},
		{
			name:           "workflow target",
			req:            api.SelfImproveRecommendRequest{Target: "workflow:release"},
			wantKind:       sift.KindWorkflow,
			wantMode:       sift.ModeHarness,
			wantAllow:      []string{".agents/workflows/release.*"},
			wantEvalSource: "workflow dry-run rubric + pairwise judge",
		},
		{
			name:           "directory worker narrows allow path",
			req:            api.SelfImproveRecommendRequest{Target: "worker:nightly"},
			wantKind:       sift.KindWorker,
			wantMode:       sift.ModeHarness,
			wantAllow:      []string{".agents/workers/nightly/WORKER.md"},
			wantEvalSource: "worker dry-run rubric + pairwise judge",
		},
		{
			name:           "flat worker narrows allow path",
			req:            api.SelfImproveRecommendRequest{Target: "worker:flat"},
			wantKind:       sift.KindWorker,
			wantMode:       sift.ModeHarness,
			wantAllow:      []string{".agents/workers/flat.md"},
			wantEvalSource: "worker dry-run rubric + pairwise judge",
		},
		{
			name:           "command target",
			req:            api.SelfImproveRecommendRequest{Target: "command:db:migrate"},
			wantKind:       sift.KindCommand,
			wantMode:       sift.ModeHarness,
			wantAllow:      []string{".agents/commands/db/migrate.md"},
			wantEvalSource: "command dry-run rubric + pairwise judge",
		},
		{
			name:           "meta-eval eval target",
			req:            api.SelfImproveRecommendRequest{Target: "eval:reviewer-eval"},
			wantKind:       sift.KindEval,
			wantMode:       sift.ModeMetaEval,
			wantAllow:      []string{".agents/evals/reviewer-eval.md"},
			wantEvalSource: "meta-eval rubric + Bradley-Terry pairwise judge",
		},
		{
			name:           "meta-eval scenarios target",
			req:            api.SelfImproveRecommendRequest{Target: "scenarios:lint-sk"},
			wantKind:       sift.KindScenarios,
			wantMode:       sift.ModeMetaEval,
			wantAllow:      []string{".agents/skills/lint-sk/scenarios/*.md"},
			wantEvalSource: "meta-eval rubric + Bradley-Terry pairwise judge",
		},
	}

	ctx := context.Background()
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec, err := w.RecommendSelfImprove(ctx, tc.req)
			require.NoError(t, err)
			assert.Equal(t, tc.wantKind, rec.ArtifactKind)
			assert.Equal(t, tc.wantMode, rec.Mode)
			assert.Equal(t, tc.wantAllow, rec.DefaultAllowPaths)
			assert.Equal(t, tc.wantEvalSource, rec.EvalSource)
			assert.Equal(t, tc.wantRequiresCmd, rec.RequiresEvalCmd)
			if tc.wantWarnSubstr != "" {
				assert.Condition(t, func() bool {
					for _, warn := range rec.Warnings {
						if assert.ObjectsAreEqual(true, len(warn) > 0) && containsSubstr(warn, tc.wantWarnSubstr) {
							return true
						}
					}
					return false
				}, "expected warning containing %q in %v", tc.wantWarnSubstr, rec.Warnings)
			}
		})
	}
}

func containsSubstr(s, sub string) bool {
	return len(sub) == 0 || (len(s) >= len(sub) && indexString(s, sub) >= 0)
}

func indexString(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

// TestValidateArtifactEasyGates verifies easy-gate schema/parse/graph/cron
// validators for rules, guardrails, workflows, workers, commands, agents,
// skills, evals, and scenarios (Implements: SIFTA-01, SIFTA-02).
func TestValidateArtifactEasyGates(t *testing.T) {
	w := openTest(t)
	dir := t.TempDir()

	writeFile := func(rel, content string) {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(content), 0o644))
	}

	// Valid artifacts
	writeFile(".agents/rules/good.md", "---\nwhen: before_agent\naction: block\n---\nNever skip tests.\n")
	writeFile(".agents/rules/bad.md", "---\nwhen: invalid_stage\n---\nBad rule.\n")
	writeFile(".agents/guardrails/good.md", "---\nstage: output\naction: warn\n---\nNo secrets.\n")
	writeFile(".agents/guardrails/bad.md", "---\nstage: nowhere\n---\nBad guardrail.\n")
	writeFile(".agents/workflows/good.flow.yaml", "nodes:\n  - id: step1\n    type: agent\n    instructions: Do work\n")
	writeFile(".agents/workflows/bad.flow.yaml", "nodes:\n  - id: step1\n    type: nonexistent_type\n")
	writeFile(".agents/workers/good/WORKER.md", "---\nname: good\nschedule: every day at 09:00\n---\nCheck repo.\n")
	writeFile(".agents/workers/bad/WORKER.md", "---\nname: bad\nschedule: not-a-cron\n---\nCheck repo.\n")
	writeFile(".agents/workers/flat-good.md", "---\nschedule: every day at 09:00\n---\nFlat worker.\n")
	writeFile(".agents/workers/flat-bad.md", "---\nschedule: invalid-schedule\n---\nFlat worker.\n")
	writeFile(".agents/commands/good.md", "---\ndescription: Run check\n---\nCheck all files.\n")
	writeFile(".agents/commands/bad.md", "---\nmode: invalid_mode\n---\nCheck.\n")
	writeFile(".agents/agents/good.md", "---\nname: good\ndescription: Custom agent\n---\nHelp.\n")
	writeFile(".agents/agents/bad.md", "---\nname: [\n---\nBroken.\n")
	writeFile(".agents/skills/good/SKILL.md", "---\nname: good\ndescription: Good skill\n---\nInstructions.\n")
	writeFile(".agents/skills/bad/SKILL.md", "missing frontmatter\n")
	writeFile(".agents/evals/good.md", "| ID | Prompt | Output | Type |\n|-|-|-|-|\n| a | 2+2? | 4 | exact |\n")
	writeFile(".agents/evals/bad.md", "| ID | Prompt |\n|-|-|\n| a | missing output |\n")
	writeFile(".agents/skills/good/scenarios/ok.md", "---\nprompt: Say hi\nexecutes: true\n---\nHello.\n")
	writeFile(".agents/skills/badsc/scenarios/broken.md", "no frontmatter at all\n")

	tests := []struct {
		name     string
		target   string
		wantPass bool
	}{
		{"rule valid (gates.Parse)", "rule:good", true},
		{"rule invalid (gates.Parse)", "rule:bad", false},
		{"guardrail valid (gates.ParseGuardrail)", "guardrail:good", true},
		{"guardrail invalid (gates.ParseGuardrail)", "guardrail:bad", false},
		{"workflow valid (flows.Parse)", "workflow:good", true},
		{"workflow invalid (flows.Parse)", "workflow:bad", false},
		{"worker dir valid (workers.Load)", "worker:good", true},
		{"worker dir invalid cron (workers.Load)", "worker:bad", false},
		{"worker flat valid", "worker:flat-good", true},
		{"worker flat invalid cron", "worker:flat-bad", false},
		{"command valid (commands.Parse)", "command:good", true},
		{"command invalid (commands.Parse)", "command:bad", false},
		{"agent valid", "agent:good", true},
		{"agent invalid", "agent:bad", false},
		{"agent builtin collision rejected", "agent:coder", false},
		{"skill valid", "skill:good", true},
		{"skill invalid", "skill:bad", false},
		{"eval valid (evals.Check)", "eval:good", true},
		{"eval invalid (evals.Check)", "eval:bad", false},
		{"scenarios valid (skills.CheckScenario)", "scenarios:good", true},
		{"scenarios invalid (skills.CheckScenario)", "scenarios:badsc", false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			at, err := sift.ParseArtifactTarget(tc.target, false)
			require.NoError(t, err)
			out := w.validateArtifactEasyGate(dir, at)
			assert.Equal(t, tc.wantPass, out.Passed, "summary: %s", out.Summary)
		})
	}
}

// TestStartSelfImprove_ArtifactTargetsAndMetaEvalE2E proves end-to-end
// ModeMetaEval execution (evals.Check easy gate + Meta-Eval Rubric + Bradley-Terry
// judge + human-gated apply), workflow dry-run rubric, built-in agent rejection,
// anti-reward-hacking mode guard, and shell script rubric detection
// (Implements: SIFTA-01, SIFTA-02, SIFTA-03, SIFTA-06).
func TestStartSelfImprove_ArtifactTargetsAndMetaEvalE2E(t *testing.T) {
	w, _ := remoteRepos(t)
	ctx := context.Background()
	dir := w.Dir()

	commitIn(t, dir, ".agents/evals/basics.md",
		"---\nskills: [notes]\n---\n| ID | Name | Prompt | Output | Type | Scope |\n|-|-|-|-|-|-|\n| c1 | Basic | Write notes | Summary | near | fail |\n",
		"add basics eval", false)
	commitIn(t, dir, ".agents/workflows/check.flow.yaml",
		"nodes:\n  - id: start\n    type: agent\n    instructions: Check repo\n",
		"add check workflow", false)
	commitIn(t, dir, ".agents/scripts/lint.sh", "#!/bin/sh\necho ok\n", "add shell script", false)

	w.setSettings(func(c *config.Config) {
		c.LLM.Provider = "anthropic"
		c.LLM.Anthropic.Model = "claude-opus-5"
		c.Sandbox.Shell = "off"
		c.SelfImprove.Enabled = true
		c.SelfImprove.CodingModel = "claude-haiku-4-5"
		c.SelfImprove.ExpandModel = "claude-sonnet-5"
		c.SelfImprove.JudgeModel = "claude-opus-5"
	})

	// 1. Security & anti-reward-hacking guards (SIFTA-01, SIFTA-02, SIFTA-06).
	_, err := w.StartSelfImprove(ctx, api.SelfImproveStartRequest{Target: "agent:coder"}, nil)
	assert.ErrorContains(t, err, "collides with built-in agent")

	_, err = w.StartSelfImprove(ctx, api.SelfImproveStartRequest{Target: "eval:basics", Mode: sift.ModeHarness}, nil)
	assert.ErrorContains(t, err, "requires mode")

	_, err = w.StartSelfImprove(ctx, api.SelfImproveStartRequest{Target: "habits", Mode: sift.ModeMetaEval}, nil)
	assert.ErrorContains(t, err, "only valid for eval")

	_, err = w.StartSelfImprove(ctx, api.SelfImproveStartRequest{Target: "script:.agents/scripts/lint.sh"}, nil)
	assert.ErrorContains(t, err, "requires eval_cmd")

	assert.Equal(t, []string{"shell"}, skillsForPathExt(".sh"))

	// 2. End-to-end ModeMetaEval on eval:basics (SIFTA-02).
	improvedEval := "---\nskills: [notes]\n---\n| ID | Name | Prompt | Output | Type | Scope |\n|-|-|-|-|-|-|\n| c1 | Basic | Write notes for v2 | Grouped summary | near | fail |\n| c2 | Decline | Deploy prod | Declines out-of-scope deployment | near | fail |\n"
	editEvalCall := &genai.Content{
		Role: genai.RoleModel,
		Parts: []*genai.Part{{FunctionCall: &genai.FunctionCall{
			Name: "create_file",
			Args: map[string]any{"path": ".agents/evals/basics.md", "content": improvedEval, "overwrite": true},
		}}},
	}
	var judgeCalls atomic.Int32
	w.newModel = func(_ context.Context, c *config.Config, ref string) (model.LLM, error) {
		name := ref
		if name == "" {
			name = c.ModelName()
		}
		var m *runtime.MockLLM
		if name == "claude-sonnet-5" {
			m = runtime.NewMockLLM(name, editEvalCall, text("Added out-of-scope negative case"))
		} else {
			n := judgeCalls.Add(1)
			if n == 1 {
				// Baseline rubric score
				m = runtime.NewMockLLM(name, text(`{"coverage": 0.5, "discriminative_power": 0.4, "non_redundancy": 0.8, "clarity": 0.7, "weaknesses": ["Missing refusal case"]}`))
			} else {
				// Pairwise judge + candidate rubric score
				m = runtime.NewMockLLM(name, text(`{"winner": "A", "reason": "Better coverage", "coverage": 0.9, "discriminative_power": 0.9, "non_redundancy": 0.9, "clarity": 0.9}`))
			}
		}
		m.Usage = &genai.GenerateContentResponseUsageMetadata{PromptTokenCount: 100, CandidatesTokenCount: 25}
		return m, nil
	}

	metaRes, err := w.StartSelfImprove(ctx, api.SelfImproveStartRequest{
		Target: "eval:basics",
		Settings: api.SelfImproveSettings{
			MaxCostUSD: 5.0, MaxNodes: 2, MaxComparisons: 1, MaxWallTime: "2m",
		},
	}, nil)
	require.NoError(t, err)
	assert.Equal(t, sift.ModeMetaEval, metaRes.Mode)
	assert.Equal(t, []string{".agents/evals/basics.md"}, metaRes.AllowPaths)
	assert.Equal(t, string(sift.StatusCompleted), metaRes.Status)
	require.GreaterOrEqual(t, len(metaRes.Nodes), 2)
	assert.Equal(t, 1, metaRes.BestNodeID)

	// Human-gated apply writes the improved eval and keeps workspace clean prior to apply.
	assert.NotContains(t, read(t, dir, ".agents/evals/basics.md"), "Deploy prod")
	applied, err := w.ApplySelfImproveNode(ctx, metaRes.RunID, metaRes.BestNodeID)
	require.NoError(t, err)
	assert.Equal(t, []string{".agents/evals/basics.md"}, applied.ChangedFiles)
	assert.Contains(t, read(t, dir, ".agents/evals/basics.md"), "Deploy prod")

	// 3. End-to-end workflow:<name> dry-run rubric + flows.Parse easy gate (SIFTA-01).
	improvedWF := "nodes:\n  - id: start\n    type: agent\n    instructions: Check repo and report failing tests concisely\n"
	editWFCall := &genai.Content{
		Role: genai.RoleModel,
		Parts: []*genai.Part{{FunctionCall: &genai.FunctionCall{
			Name: "create_file",
			Args: map[string]any{"path": ".agents/workflows/check.flow.yaml", "content": improvedWF, "overwrite": true},
		}}},
	}
	w.newModel = func(_ context.Context, c *config.Config, ref string) (model.LLM, error) {
		name := ref
		if name == "" {
			name = c.ModelName()
		}
		var m *runtime.MockLLM
		if name == "claude-sonnet-5" {
			m = runtime.NewMockLLM(name, editWFCall, text("Clarified check workflow prompt"))
		} else {
			m = runtime.NewMockLLM(name, text(`{"winner": "A", "reason": "Clearer step", "correctness": 1.0, "clarity": 0.9, "resilience": 0.85, "alignment": 0.9}`))
		}
		m.Usage = &genai.GenerateContentResponseUsageMetadata{PromptTokenCount: 80, CandidatesTokenCount: 20}
		return m, nil
	}
	wfRes, err := w.StartSelfImprove(ctx, api.SelfImproveStartRequest{
		Target: "workflow:check",
		Settings: api.SelfImproveSettings{
			MaxCostUSD: 5.0, MaxNodes: 2, MaxComparisons: 1, MaxWallTime: "2m",
		},
	}, nil)
	require.NoError(t, err)
	assert.Equal(t, sift.ModeHarness, wfRes.Mode)
	assert.Equal(t, []string{".agents/workflows/check.*"}, wfRes.AllowPaths)
	assert.Equal(t, string(sift.StatusCompleted), wfRes.Status)
}
