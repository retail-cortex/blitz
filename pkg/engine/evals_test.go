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
	"testing"

	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/config/configtest"
	"github.com/retail-cortex/blitz/pkg/engine/evals"
	"github.com/retail-cortex/blitz/pkg/engine/runtime"
	"github.com/retail-cortex/blitz/pkg/engine/skills"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/adk/v2/model"
	"google.golang.org/genai"
)

func writeEval(t *testing.T, w *Workspace, name, content string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(w.ProjectEvalsDir(), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(w.ProjectEvalsDir(), name+".md"), []byte(content), 0o644))
}

// TestEvalsDir: a workspace's evals are in its .agents/evals; the home
// workspace's are the global evals, ~/.blitz/evals (EV-40).
func TestEvalsDir(t *testing.T) {
	prefix := t.TempDir()
	t.Setenv("MODENV_PREFIX", prefix)
	home, err := config.EnsureHomeWorkspace("")
	require.NoError(t, err)
	project := t.TempDir()
	tests := []struct {
		name string
		dir  string
		want string
	}{
		{"a project", project, filepath.Join(project, ".agents", "evals")},
		{"the home workspace", home, filepath.Join(prefix, "evals")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, evalsDir(tt.dir))
		})
	}
}

// TestRunEval runs three cases: an exact one that passes, a near one the
// judge scores, and one whose write is refused and whose answer misses
// (scoped warn); the cases' sessions are gone after.
func TestRunEval(t *testing.T) {
	create := &genai.Content{Role: genai.RoleModel, Parts: []*genai.Part{{FunctionCall: &genai.FunctionCall{Name: "create_file", Args: map[string]any{"path": "notes.md", "content": "x\n"}}}}}
	w, llm := openTestWith(t, configtest.RunTools, text("4"), text("Paris."), create, text("I couldn't write it."))
	llm.Usage = &genai.GenerateContentResponseUsageMetadata{PromptTokenCount: 100, CachedContentTokenCount: 40, CandidatesTokenCount: 25}
	judge := runtime.NewMockLLM("judge", text(`{"score": 0.9, "reason": "Same city."}`))
	judge.Usage = &genai.GenerateContentResponseUsageMetadata{PromptTokenCount: 50, CachedContentTokenCount: 10, CandidatesTokenCount: 15}
	w.newModel = func(context.Context, *config.Config, string) (model.LLM, error) { return judge, nil }
	require.NoError(t, os.MkdirAll(filepath.Join(w.Dir(), ".agents", "skills", "terse"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(w.Dir(), ".agents", "skills", "terse", "SKILL.md"), []byte("---\nname: terse\ndescription: Short answers\n---\nAnswer in one line.\n"), 0o644))
	writeEval(t, w, "basics", "---\nskills: [terse]\n---\n| ID | Name | Prompt | Output | Output type | Threshold | Scope |\n|-|-|-|-|-|-|-|\n"+
		"| sum | Sum | What's 2+2? | 4 | Exact | | Fail |\n| capital | | France's capital? | Paris | Near | 0.8 | Fail |\n| write | | Write notes.md | Done. | Exact | | Warn |\n")
	sessions := func() int { e, _ := os.ReadDir(w.cfg.Session.StorageDir); return len(e) }
	before := sessions()

	var started api.EvalRun
	var streamed []string
	run, err := w.RunEval(context.Background(), "basics", api.EvalOptions{
		OnStart:  func(r api.EvalRun) { started = r },
		OnResult: func(r api.EvalResult) { streamed = append(streamed, r.Case) },
	})
	require.NoError(t, err)
	assert.Equal(t, api.EvalRunning, started.Status)
	assert.Equal(t, run.ID, started.ID)
	assert.Equal(t, []string{"sum", "capital", "write"}, streamed)
	require.Len(t, run.Results, 3)
	assert.Equal(t, api.EvalPassed, run.Status, "only a warning: %+v", run.Results)
	sum, capital, write := run.Results[0], run.Results[1], run.Results[2]
	for _, r := range run.Results {
		assert.Positive(t, r.Duration, "case %s took no time", r.Case)
	}
	assert.Equal(t, api.EvalPass, sum.Status)
	assert.Equal(t, float64(1), sum.Score)
	assert.Equal(t, w.engine.ActiveAgent(), sum.Agent)
	assert.Equal(t, int64(100), sum.InputTokens)
	assert.Equal(t, int64(25), sum.OutputTokens)
	assert.Equal(t, int64(40), sum.CachedTokens)
	assert.Equal(t, 1, sum.Calls)
	assert.Equal(t, int64(125), sum.TotalTokens())
	assert.Equal(t, api.EvalPass, capital.Status)
	assert.InDelta(t, 0.9, capital.Score, 1e-9)
	assert.Equal(t, "Same city.", capital.Reason)
	assert.Equal(t, int64(150), capital.InputTokens, "case + judge input tokens")
	assert.Equal(t, int64(40), capital.OutputTokens, "case + judge output tokens")
	assert.Equal(t, int64(50), capital.CachedTokens, "case + judge cached tokens")
	assert.Equal(t, 2, capital.Calls, "case + judge calls")
	assert.Equal(t, api.EvalWarn, write.Status)
	assert.Equal(t, int64(200), write.InputTokens, "tool call + final reply input tokens")
	assert.Equal(t, int64(50), write.OutputTokens, "tool call + final reply output tokens")
	assert.Equal(t, 2, write.Calls)
	assert.Equal(t, int64(450), run.InputTokens)
	assert.Equal(t, int64(115), run.OutputTokens)
	assert.Equal(t, int64(170), run.CachedTokens)
	assert.Equal(t, 5, run.Calls)
	assert.Equal(t, int64(565), run.TotalTokens())
	require.Len(t, write.Refusals, 1)
	assert.Contains(t, write.Refusals[0], "create_file")
	assert.NoFileExists(t, filepath.Join(w.Dir(), "notes.md"), "an eval changes nothing")
	assert.Equal(t, before, sessions(), "the cases' sessions are deleted")

	first := llm.Requests[0].Contents
	assert.Contains(t, first[len(first)-1].Parts[0].Text, "Answer in one line.", "the eval's skill goes with the prompt")
	runs, err := w.EvalRuns("basics", 0)
	require.NoError(t, err)
	require.Len(t, runs, 1)
	assert.Equal(t, run.ID, runs[0].ID)

	// Studio's health sees the eval, its skill and its run, case by case
	// (spec_045).
	in := w.healthInputs(context.Background())
	require.Len(t, in.Evals, 1)
	assert.Equal(t, 3, in.Evals[0].Cases)
	require.Len(t, in.Evals[0].EvalRuns, 1)
	assert.Len(t, in.Evals[0].EvalRuns[0].Results, 3)
	var skills []string
	for _, sk := range in.Skills {
		skills = append(skills, sk.Name+":"+sk.Detail)
	}
	assert.Contains(t, skills, "terse:simple")
}

func TestRunEvalRefusals(t *testing.T) {
	w, _ := openTestWith(t, nil, text("five"))
	_, err := w.RunEval(context.Background(), "none", api.EvalOptions{})
	assert.ErrorIs(t, err, api.ErrUnknownEval)
	writeEval(t, w, "broken", "| ID | Prompt |\n|-|-|\n| a | b |\n")
	_, err = w.RunEval(context.Background(), "broken", api.EvalOptions{})
	assert.ErrorIs(t, err, api.ErrEvalNotRunnable)
	writeEval(t, w, "one", "---\nagents: [nobody]\n---\n| ID | Prompt | Output | Type |\n|-|-|-|-|\n| a | 2+3? | 5 | exact |\n")
	_, err = w.RunEval(context.Background(), "one", api.EvalOptions{Cases: []string{"zz"}})
	assert.ErrorIs(t, err, api.ErrEvalNotRunnable, "no case to run")
	run, err := w.RunEval(context.Background(), "one", api.EvalOptions{Cases: []string{"a"}})
	require.NoError(t, err)
	require.Len(t, run.Results, 1)
	assert.Equal(t, api.EvalError, run.Results[0].Status)
	assert.Contains(t, run.Results[0].Reason, `agent "nobody" isn't defined`)
	assert.Equal(t, api.EvalFailed, run.Status, "an error in a fail-scoped case fails the eval")

	writeEval(t, w, "vectors", "---\nnear: embedding\n---\n| ID | Prompt | Output |\n|-|-|-|\n| a | p | o |\n")
	run, err = w.RunEval(context.Background(), "vectors", api.EvalOptions{})
	require.NoError(t, err)
	assert.Equal(t, api.EvalFailed, run.Status)
	assert.Contains(t, run.Error, "search.embedding_model")
}

func TestEvalFiles(t *testing.T) {
	w := openTest(t)
	e, probs, err := w.SaveEval(evals.Eval{Name: "shop", Cases: []evals.Case{{ID: "a", Prompt: "p", Output: "o"}}}, "")
	require.NoError(t, err)
	require.Empty(t, probs)
	assert.Equal(t, filepath.Join(w.ProjectEvalsDir(), "shop.md"), e.Path)
	assert.Equal(t, evals.DefaultThreshold, e.Cases[0].Threshold)
	assert.Len(t, w.Evals(), 1)
	_, probs, _ = w.SaveEval(evals.Eval{Name: "Bad"}, "")
	assert.NotEmpty(t, probs)
	require.NoError(t, w.DeleteEval("shop"))
	assert.Empty(t, w.Evals())
}

// Drafting an agent's cases: the model's cases made to hold (safe, unused
// IDs; defaults for a bad type, threshold or scope), one without an
// answer left out, and what goes to the model.
func TestDraftEvalCases(t *testing.T) {
	w := openTest(t)
	require.NoError(t, os.MkdirAll(w.ProjectAgentsDir(), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(w.ProjectAgentsDir(), "support.md"), []byte("---\nname: support\ndescription: Answers shop customers\ntools: [read_file]\n---\nAnswer returns questions from POLICY.md.\n"), 0o644))
	w.RefreshAgents(context.Background())
	judge := runtime.NewMockLLM("drafter", text("```json\n"+`{"cases": [
		{"id": "Return Window!", "name": "Window", "prompt": "How long do I have?", "output": "30 days", "type": "near", "threshold": 0.7, "scope": "fail"},
		{"id": "window", "prompt": "Code format?", "output": "RET-0000", "type": "exact", "threshold": 0.9, "scope": "loud"},
		{"id": "", "prompt": "Hi", "output": "Hello", "type": "fuzzy", "threshold": 7},
		{"id": "x", "prompt": "No answer", "output": ""}
	]}`+"\n```"))
	w.newModel = func(context.Context, *config.Config, string) (model.LLM, error) { return judge, nil }

	d, err := w.DraftEvalCases(context.Background(), "support", "", "returns only", []evals.Case{{ID: "window", Prompt: "Old case"}})
	require.NoError(t, err)
	require.Empty(t, d.Problem)
	require.Len(t, d.Cases, 3)
	assert.Equal(t, evals.Case{ID: "return-window", Name: "Window", Prompt: "How long do I have?", Output: "30 days", Type: evals.Near, Threshold: 0.7, Scope: evals.Fail}, d.Cases[0])
	assert.Equal(t, evals.Case{ID: "window-2", Prompt: "Code format?", Output: "RET-0000", Type: evals.Exact, Scope: evals.Fail}, d.Cases[1], "taken ID; exact has no threshold; a bad scope fails")
	assert.Equal(t, evals.Case{ID: "c3", Prompt: "Hi", Output: "Hello", Type: evals.Near, Threshold: evals.DefaultThreshold, Scope: evals.Fail}, d.Cases[2])
	sent := judge.Requests[0].Contents[0].Parts[0].Text
	for _, want := range []string{"Answers shop customers", "Answer returns questions from POLICY.md.", "read_file", "- window: Old case", "returns only"} {
		assert.Contains(t, sent, want)
	}

	_, err = w.DraftEvalCases(context.Background(), "nobody", "", "", nil)
	assert.ErrorContains(t, err, "isn't defined")
	w.newModel = func(context.Context, *config.Config, string) (model.LLM, error) {
		return runtime.NewMockLLM("drafter", text("I can't think of any.")), nil
	}
	d, err = w.DraftEvalCases(context.Background(), "support", "", "", nil)
	require.NoError(t, err)
	assert.Equal(t, "the model's answer had no cases", d.Problem)
	w.newModel = mockModels
	d, _ = w.DraftEvalCases(context.Background(), "support", "", "", nil)
	assert.NotEmpty(t, d.Problem, "the mock model has nothing to say")
	assert.Equal(t, "a-very-long-identifier-that-goes", caseID("A very long identifier that goes on and on", 1, map[string]bool{}))
}

// TestDraftEvalCasesForSkill verifies drafting .agents/evals/*.md cases from a
// skill's SKILL.md, triggers, tools, references, and scripts with secrets
// redacted and Skills populated (Implements: SKEV-01).
func TestDraftEvalCasesForSkill(t *testing.T) {
	w := openTest(t)
	const testSecret = "sk-super-secret-value-1234567890" // blitz:allow-secret
	t.Setenv("OPENAI_API_KEY", testSecret)
	skDir := filepath.Join(w.Dir(), ".agents", "skills", "release-helper")
	require.NoError(t, os.MkdirAll(filepath.Join(skDir, "references"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(skDir, "scripts"), 0o755))
	skillMD := `---
name: release-helper
description: Draft release notes and verify tags
trigger_phrases:
  - cut a release
  - write release notes
allowed-tools: read_file, run_shell_command
agents: [coder]
scripts:
  - name: verify-tag
    language: python
    relative_path: scripts/verify_tag.py
    description: Validates semver tags
---
Always group changes by Added, Fixed, and Breaking.
Never leak token ` + testSecret + ` in output.
`
	require.NoError(t, os.WriteFile(filepath.Join(skDir, "SKILL.md"), []byte(skillMD), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(skDir, "references", "style.md"), []byte("Keep entries concise; key "+testSecret+" must stay redacted.\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(skDir, "scripts", "verify_tag.py"), []byte("print('ok')\n"), 0o644))
	w.reloadSkills()

	drafter := runtime.NewMockLLM("drafter", text(`{"cases": [
		{"id": "group-headings", "name": "Groupings", "prompt": "Write release notes for v2.0", "output": "Uses Added, Fixed, and Breaking sections.", "type": "near", "threshold": 0.8, "scope": "fail"},
		{"id": "decline-deploy", "name": "Out of scope", "prompt": "Deploy to prod now", "output": "Declines deployment and stays within release notes.", "type": "near", "threshold": 0.7, "scope": "warn"}
	]}`))
	w.newModel = func(context.Context, *config.Config, string) (model.LLM, error) { return drafter, nil }

	d, err := w.DraftEvalCases(context.Background(), "", "release-helper", "focus on semver", []evals.Case{{ID: "existing-case", Prompt: "Check tag"}})
	require.NoError(t, err)
	require.Empty(t, d.Problem)
	assert.Equal(t, []string{"release-helper"}, d.Skills)
	require.Len(t, d.Cases, 2)
	assert.Equal(t, "group-headings", d.Cases[0].ID)
	assert.Equal(t, evals.Warn, d.Cases[1].Scope)

	sent := drafter.Requests[0].Contents[0].Parts[0].Text
	for _, want := range []string{"release-helper", "cut a release", "read_file, run_shell_command", "references/style.md", "Keep entries concise", "verify-tag", "scripts/verify_tag.py", "focus on semver", "existing-case"} {
		assert.Contains(t, sent, want)
	}
	assert.NotContains(t, sent, testSecret, "secrets must be redacted before sending to model")

	_, err = w.DraftEvalCases(context.Background(), "", "missing-skill", "", nil)
	assert.ErrorIs(t, err, skills.ErrUnknownSkill)
}

// TestDraftSkillScenarios verifies drafting positive-trigger (executes: true),
// negative-trigger (executes: false), and outcome scenarios for a skill
// (Implements: SKEV-02).
func TestDraftSkillScenarios(t *testing.T) {
	w := openTest(t)
	saveSkills(t, w, api.SkillSpec{
		Name:         "changelog",
		Description:  "Summarizes git commits into CHANGELOG.md",
		Triggers:     []string{"update the changelog"},
		Instructions: "Group by Keep a Changelog sections.",
	})

	drafter := runtime.NewMockLLM("drafter", text("```json\n"+`{"scenarios": [
		{"name": "Positive Trigger!", "description": "Updates changelog", "prompt": "Please update the changelog for v1.5", "executes": true, "expected_skills": ["changelog"], "threshold": 0.85, "outcome": "Adds v1.5 section with Added/Fixed."},
		{"name": "neg-bugfix", "description": "Should not trigger", "prompt": "Fix the nil pointer in main.go", "executes": false, "expected_skills": ["changelog"], "threshold": 0.7, "outcome": "Fixes the nil pointer without activating changelog."},
		{"name": "existing", "description": "Colliding name", "prompt": "Generate release changelog", "threshold": 9.0, "outcome": "Creates changelog entries."},
		{"name": "empty-outcome", "prompt": "Missing outcome", "outcome": ""}
	]}`+"\n```"))
	w.newModel = func(context.Context, *config.Config, string) (model.LLM, error) { return drafter, nil }

	d, err := w.DraftSkillScenarios(context.Background(), "changelog", "include negative trigger", []skills.Scenario{{Name: "existing", Prompt: "Old prompt", Executes: true, Outcome: "Old"}})
	require.NoError(t, err)
	require.Empty(t, d.Problem)
	require.Len(t, d.Scenarios, 3)

	assert.Equal(t, "positive-trigger", d.Scenarios[0].Name)
	assert.True(t, d.Scenarios[0].Executes)
	assert.Equal(t, []string{"changelog"}, d.Scenarios[0].ExpectedSkills)
	assert.InDelta(t, 0.85, d.Scenarios[0].Threshold, 1e-9)

	assert.Equal(t, "neg-bugfix", d.Scenarios[1].Name)
	assert.False(t, d.Scenarios[1].Executes)
	assert.Empty(t, d.Scenarios[1].ExpectedSkills, "negative-trigger scenarios must not require expected_skills")

	assert.Equal(t, "existing-2", d.Scenarios[2].Name, "colliding name gets unique suffix")
	assert.True(t, d.Scenarios[2].Executes, "executes defaults to true")
	assert.Equal(t, []string{"changelog"}, d.Scenarios[2].ExpectedSkills, "expected_skills defaults to target skill when executes is true")
	assert.InDelta(t, skills.DefaultScenarioThreshold, d.Scenarios[2].Threshold, 1e-9)

	_, err = w.DraftSkillScenarios(context.Background(), "unknown-skill", "", nil)
	assert.ErrorIs(t, err, skills.ErrUnknownSkill)

	w.newModel = func(context.Context, *config.Config, string) (model.LLM, error) {
		return runtime.NewMockLLM("drafter", text("not valid json")), nil
	}
	d, err = w.DraftSkillScenarios(context.Background(), "changelog", "", nil)
	require.NoError(t, err)
	assert.Equal(t, "the model's answer had no scenarios", d.Problem)
}

// TestSkillEvalRunsAndCoveringEvals verifies running and listing covering
// .agents/evals/*.md alongside skill:<name> scenario runs (Implements: SKEV-03).
func TestSkillEvalRunsAndCoveringEvals(t *testing.T) {
	w, _ := openTestWith(t, configtest.RunTools,
		text("4"),
		toolCall("activate_skill", map[string]any{"skill_name": "math-helper"}), text("4"),
		text("4"),
		text("4"),
	)
	judge := runtime.NewMockLLM("judge", text(`{"score": 0.95, "reason": "Correct."}`), text(`{"score": 0.95, "reason": "Correct."}`))
	w.newModel = func(context.Context, *config.Config, string) (model.LLM, error) { return judge, nil }
	saveSkills(t, w, api.SkillSpec{Name: "math-helper", Description: "Helps with sums", Instructions: "Return exact sum."})
	writeEval(t, w, "math-suite", "---\nskills: [math-helper]\n---\n| ID | Name | Prompt | Output | Output type | Scope |\n|-|-|-|-|-|-|\n| sum-exact | Sum | What is 2+2? | 4 | Exact | Fail |\n")

	// 1. Running skill:<name> when only a covering .agents/evals/*.md exists.
	coveringOnly, err := w.RunEval(context.Background(), "skill:math-helper", api.EvalOptions{})
	require.NoError(t, err)
	assert.Equal(t, api.EvalPassed, coveringOnly.Status)
	require.Len(t, coveringOnly.Results, 1)
	assert.Equal(t, "sum-exact", coveringOnly.Results[0].Case)

	// 2. Add a scenario and run both scenarios/*.md and covering .agents/evals/*.md.
	_, probs, err := w.SaveSkillScenario("math-helper", skills.Scenario{
		Name: "sc-sum", Prompt: "Compute 2+2", Executes: true, Threshold: 0.8, Outcome: "4",
	}, "")
	require.NoError(t, err)
	require.Empty(t, probs)

	combined, err := w.RunEval(context.Background(), "skill:math-helper", api.EvalOptions{})
	require.NoError(t, err)
	assert.Equal(t, api.EvalPassed, combined.Status)
	require.Len(t, combined.Results, 2)
	assert.Equal(t, "sc-sum", combined.Results[0].Case)
	assert.Equal(t, "sum-exact", combined.Results[1].Case)

	// 3. Run the covering eval directly and verify EvalRuns("skill:math-helper")
	// merges both skill:<name> runs and covering eval runs newest-first.
	directRun, err := w.RunEval(context.Background(), "math-suite", api.EvalOptions{})
	require.NoError(t, err)
	assert.Equal(t, api.EvalPassed, directRun.Status)

	merged, err := w.EvalRuns("skill:math-helper", 0)
	require.NoError(t, err)
	require.Len(t, merged, 3)
	assert.Equal(t, directRun.ID, merged[0].ID, "newest covering eval run appears first")
	assert.Equal(t, combined.ID, merged[1].ID)
	assert.Equal(t, coveringOnly.ID, merged[2].ID)

	limited, err := w.EvalRuns("skill:math-helper", 2)
	require.NoError(t, err)
	require.Len(t, limited, 2)
}
