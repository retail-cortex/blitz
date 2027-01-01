// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package engine

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine/audit"
	"github.com/retail-cortex/blitz/pkg/engine/memory"
	"github.com/retail-cortex/blitz/pkg/engine/sift"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSessionSelfImproveAndRecommend(t *testing.T) {
	w, _ := openTestWith(t, func(cfg *config.Config) {
		cfg.LLM.Provider = "anthropic"
		cfg.LLM.Anthropic.Model = "claude-opus-5"
		cfg.SelfImprove.CodingModel = "claude-haiku-4-5"
		cfg.SelfImprove.ExpandModel = "claude-sonnet-5"
		cfg.SelfImprove.JudgeModel = "claude-opus-5"
	})
	ctx := context.Background()
	sess, err := w.NewSession()
	require.NoError(t, err)

	got, err := w.SessionSelfImprove(ctx, sess.ID)
	require.NoError(t, err)
	assert.False(t, got.Enabled)
	assert.True(t, got.Nudge)
	assert.True(t, got.UseSkillRubrics)
	assert.InDelta(t, 5.00, got.MaxCostUSD, 1e-6)
	assert.Equal(t, "claude-haiku-4-5", got.CodingModel)

	updated, err := w.SetSessionSelfImprove(ctx, sess.ID, api.SelfImproveSettings{
		Enabled: true, Nudge: true, UseSkillRubrics: true,
		CodingModel: "claude-haiku-4-5", ExpandModel: "claude-sonnet-5", JudgeModel: "claude-opus-5",
		MaxCostUSD: 4.00, MaxNodes: 8, MaxComparisons: 5, ConsistencyTrials: 2, MaxWallTime: "20m",
	})
	require.NoError(t, err)
	assert.True(t, updated.Enabled)
	assert.InDelta(t, 4.00, updated.MaxCostUSD, 1e-6)
	assert.Equal(t, 8, updated.MaxNodes)
	assert.Equal(t, 2, updated.ConsistencyTrials)

	rec, err := w.RecommendSelfImprove(ctx, api.SelfImproveRecommendRequest{SessionID: sess.ID, Target: "habits"})
	require.NoError(t, err)
	assert.Equal(t, "habits", rec.Target)
	assert.Equal(t, "harness", rec.Mode)
	assert.True(t, rec.CodingPriced)
	assert.True(t, rec.ExpandPriced)
	assert.True(t, rec.JudgePriced)
	assert.Greater(t, rec.EstTotalUSD, 0.0)
	assert.Len(t, rec.Presets, 3)
	assert.Contains(t, rec.Command, "/si run habits")
}

func TestSiftSettingsValidationAndDeterministicOrder(t *testing.T) {
	w, _ := openTestWith(t, func(cfg *config.Config) {
		cfg.LLM.Provider = "anthropic"
		cfg.LLM.Anthropic.Model = "claude-opus-5"
	})
	ctx := context.Background()
	sess, err := w.NewSession()
	require.NoError(t, err)

	_, err = w.SessionSelfImprove(ctx, "does-not-exist")
	assert.Error(t, err)
	_, err = w.SetSessionSelfImprove(ctx, "does-not-exist", api.SelfImproveSettings{MaxCostUSD: 1.0})
	assert.Error(t, err)

	invalidCases := []struct {
		name string
		set  api.SelfImproveSettings
	}{
		{name: "negative cost", set: api.SelfImproveSettings{MaxCostUSD: -1}},
		{name: "negative nodes", set: api.SelfImproveSettings{MaxNodes: -1}},
		{name: "negative comparisons", set: api.SelfImproveSettings{MaxComparisons: -1}},
		{name: "too many comparisons", set: api.SelfImproveSettings{MaxComparisons: config.MaxSelfImproveComparisons + 1}},
		{name: "negative consistency trials", set: api.SelfImproveSettings{ConsistencyTrials: -1}},
		{name: "non-positive wall time", set: api.SelfImproveSettings{MaxWallTime: "-5s"}},
		{name: "bad wall time", set: api.SelfImproveSettings{MaxWallTime: "not-a-duration"}},
		{name: "coding model whitespace", set: api.SelfImproveSettings{CodingModel: "bad model"}},
		{name: "expand model leading slash", set: api.SelfImproveSettings{ExpandModel: "/claude"}},
		{name: "judge model trailing slash", set: api.SelfImproveSettings{JudgeModel: "anthropic/"}},
		{name: "frontier model control char", set: api.SelfImproveSettings{FrontierJudgeModel: "claude\n5"}},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			var inv *api.InvalidSettingError
			_, err := w.SetSessionSelfImprove(ctx, sess.ID, tc.set)
			assert.ErrorAs(t, err, &inv)
		})
	}

	// Deterministic role validation order: coding must always be reported first.
	for range 10 {
		_, err := w.SetSessionSelfImprove(ctx, sess.ID, api.SelfImproveSettings{
			CodingModel: "bad coding", ExpandModel: "bad expand", JudgeModel: "bad judge", FrontierJudgeModel: "bad frontier",
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "self_improve.coding")
	}
}

func TestSiftTargetResolutionAndEvalCaseCounts(t *testing.T) {
	w, _ := openTestWith(t, func(cfg *config.Config) {
		cfg.LLM.Provider = "anthropic"
		cfg.LLM.Anthropic.Model = "claude-opus-5"
		cfg.SelfImprove.Targets = map[string]config.SelfImproveTarget{
			"code-inferred":    {EvalCmd: "echo 1"},
			"harness-inferred": {},
			"explicit-mode":    {Mode: "code"},
		}
	})

	usd, ok := w.modelCallEstimateUSD("   ", 1000, 1000)
	assert.False(t, ok)
	assert.Zero(t, usd)
	usd, ok = w.modelCallEstimateUSD("totally-unpriced-model-xyz", 1000, 1000)
	assert.False(t, ok)
	assert.Zero(t, usd)

	unknownCfg := config.DefaultConfig()
	unknownCfg.LLM.Provider = "unknown-provider"
	unknownCfg.Blitz.DefaultModel = "fallback-model"
	assert.Equal(t, "fallback-model", w.resolveSiftRoleModel(unknownCfg, "auto", "lightweight"))
	assert.Equal(t, "explicit-model", w.resolveSiftRoleModel(unknownCfg, "explicit-model", "lightweight"))

	targetCases := []struct {
		name     string
		target   string
		mode     string
		wantTgt  string
		wantMode string
		wantCust bool
	}{
		{name: "empty defaults to habits", target: "", mode: "", wantTgt: "habits", wantMode: sift.ModeHarness},
		{name: "target prefix inferred code", target: "target:code-inferred", mode: "", wantTgt: "code-inferred", wantMode: sift.ModeCode, wantCust: true},
		{name: "custom target inferred harness", target: "harness-inferred", mode: "", wantTgt: "harness-inferred", wantMode: sift.ModeHarness, wantCust: true},
		{name: "custom target explicit mode", target: "explicit-mode", mode: "", wantTgt: "explicit-mode", wantMode: sift.ModeCode, wantCust: true},
		{name: "plain code mode", target: "bench", mode: "CODE", wantTgt: "bench", wantMode: sift.ModeCode},
	}
	for _, tc := range targetCases {
		t.Run(tc.name, func(t *testing.T) {
			gotTgt, gotMode, cust := w.resolveSelfImproveTarget(tc.target, tc.mode)
			assert.Equal(t, tc.wantTgt, gotTgt)
			assert.Equal(t, tc.wantMode, gotMode)
			assert.Equal(t, tc.wantCust, cust != nil)
		})
	}

	skillDir := filepath.Join(w.Dir(), ".agents", "skills", "custom-sk")
	require.NoError(t, os.MkdirAll(filepath.Join(skillDir, "scenarios"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("---\nname: custom-sk\ndescription: Custom skill\n---\nInstructions.\n"), 0o644))
	for _, sc := range []string{"s1", "s2"} {
		require.NoError(t, os.WriteFile(filepath.Join(skillDir, "scenarios", sc+".md"), []byte("---\nprompt: say hi\n---\nhi\n"), 0o644))
	}
	w.reloadSkills()
	writeEval(t, w, "my-suite", "| ID | Prompt | Output |\n|-|-|-|\n| a | p1 | o1 |\n| b | p2 | o2 |\n| c | p3 | o3 |\n| d | p4 | o4 |\n")

	assert.Equal(t, 1, w.evalCaseCountForTarget("anything", sift.ModeCode))
	assert.Equal(t, 2, w.evalCaseCountForTarget(api.SkillEvalPrefix+"custom-sk", sift.ModeHarness))
	assert.Equal(t, 3, w.evalCaseCountForTarget(api.SkillEvalPrefix+"missing-sk", sift.ModeHarness))
	assert.Equal(t, 6, w.evalCaseCountForTarget("habits", sift.ModeHarness))
	assert.Equal(t, 6, w.evalCaseCountForTarget("prompts", sift.ModeHarness))
	assert.Equal(t, 4, w.evalCaseCountForTarget("my-suite", sift.ModeHarness))
	assert.Equal(t, 5, w.evalCaseCountForTarget("unknown-eval", sift.ModeHarness))
}

func TestRecommendSelfImproveWarningsDeterministicAndNilCfg(t *testing.T) {
	w, _ := openTestWith(t, func(cfg *config.Config) {
		cfg.LLM.Provider = "anthropic"
		cfg.LLM.Anthropic.Model = "claude-opus-5"
		cfg.Org = config.OrgLayer{Defaults: t.TempDir()}
		cfg.Org.Policy.Models.Own = map[string]config.OwnProvider{
			"ollama": {Allowed: true, Models: []string{"llama3*"}},
		}
	})
	ctx := context.Background()
	req := api.SelfImproveRecommendRequest{
		Target: "habits",
		Mode:   sift.ModeHarness,
		Overrides: api.SelfImproveSettings{
			CodingModel:        "ollama/unpriced-coding",
			ExpandModel:        "ollama/unpriced-expand",
			JudgeModel:         "ollama/unpriced-judge",
			FrontierJudgeModel: "ollama/unpriced-frontier",
			MaxCostUSD:         0.001,
			MaxNodes:           4,
			MaxComparisons:     3,
			ConsistencyTrials:  2,
		},
	}

	firstRec, err := w.RecommendSelfImprove(ctx, req)
	require.NoError(t, err)
	assert.False(t, firstRec.CodingPriced)
	assert.False(t, firstRec.ExpandPriced)
	assert.False(t, firstRec.JudgePriced)
	assert.False(t, firstRec.FrontierPriced)
	require.GreaterOrEqual(t, len(firstRec.Warnings), 4)
	assert.Contains(t, firstRec.Warnings[0], "coding model")
	assert.Contains(t, firstRec.Warnings[1], "expand model")
	assert.Contains(t, firstRec.Warnings[2], "judge model")
	assert.Contains(t, firstRec.Warnings[3], "frontier_judge model")

	for range 9 {
		rec, err := w.RecommendSelfImprove(ctx, req)
		require.NoError(t, err)
		assert.Equal(t, firstRec.Warnings, rec.Warnings, "warnings must be deterministically ordered")
	}

	rec2, err := w.RecommendSelfImprove(ctx, api.SelfImproveRecommendRequest{
		Target: "habits",
		Overrides: api.SelfImproveSettings{
			CodingModel: "claude-haiku-4-5", ExpandModel: "claude-sonnet-5", JudgeModel: "claude-opus-5",
			MaxCostUSD: 0.0001, MaxNodes: 6,
		},
	})
	require.NoError(t, err)
	assert.Contains(t, strings.Join(rec2.Warnings, "\n"), "exceeds max_cost_usd")

	// Nil cfg guard: RecommendSelfImprove and StartSelfImprove fall back to DefaultConfig without panicking.
	w.cfgMu.Lock()
	origCfg := w.cfg
	w.cfg = nil
	w.cfgMu.Unlock()
	defer func() {
		w.cfgMu.Lock()
		w.cfg = origCfg
		w.cfgMu.Unlock()
	}()
	recNil, err := w.RecommendSelfImprove(ctx, api.SelfImproveRecommendRequest{Target: "habits"})
	require.NoError(t, err)
	assert.Equal(t, "habits", recNil.Target)
	_, err = w.StartSelfImprove(ctx, api.SelfImproveStartRequest{Target: "bench", Mode: sift.ModeCode}, nil)
	assert.ErrorContains(t, err, "requires eval_cmd")
}

func TestBuildSiftSkillRubricAndHabitProfile(t *testing.T) {
	w, _ := openTestWith(t, func(cfg *config.Config) { cfg.Audit.Enabled = true })
	require.NoError(t, os.WriteFile(filepath.Join(w.Dir(), "go.mod"), []byte("module example.com/test\n"), 0o644))
	rubric := w.buildSiftSkillRubric([]string{"pkg/engine/sift.go"})
	assert.Contains(t, rubric.Skills, "code-review")
	assert.Contains(t, rubric.Skills, "go")
	assert.NotEmpty(t, rubric.Summary)

	sess, err := w.NewSession()
	require.NoError(t, err)
	require.NoError(t, w.Storage().AddMessage("user", "fix bug"))
	w.audit.Log(audit.Entry{Session: sess.ID, Kind: audit.KindPrompt, Detail: "fix bug"})
	w.audit.Log(audit.Entry{Session: sess.ID, Kind: audit.KindReview, Tool: "verify_diff", Agent: "coder", Decision: "issues", Detail: "missing lock"})
	w.audit.Log(audit.Entry{Session: sess.ID, Kind: audit.KindReview, Tool: "verify_diff", Agent: "coder", Decision: "issues", Detail: "missing lock"})

	prof := w.buildHabitProfile()
	assert.Contains(t, prof.Stack, "go")
	assert.NotEmpty(t, prof.Findings)
}

func TestSiftHabitProfileAndSkillRubricBranches(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	var emptyWS Workspace
	assert.Empty(t, emptyWS.buildSiftSkillRubric([]string{"a.go"}).Skills)

	w, _ := openTestWith(t, nil)
	require.NoError(t, os.WriteFile(filepath.Join(w.Dir(), "pyproject.toml"), []byte("[project]\nname='x'\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(w.Dir(), "package.json"), []byte("{}\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(w.Dir(), "Cargo.toml"), []byte("[package]\nname='x'\n"), 0o644))
	require.NoError(t, os.MkdirAll(filepath.Join(w.Dir(), ".agents"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(w.Dir(), ".agents", "EXPERIENCE.md"), []byte("- Always use Bazel.\n"), 0o644))

	_, err := memory.SaveNote(memory.NotesDir(w.Dir()), memory.NotePreference, "Prefer table-driven tests")
	require.NoError(t, err)
	_, err = memory.SaveNote(memory.NotesDir(w.Dir()), memory.NoteCorrection, "Avoid host go command")
	require.NoError(t, err)
	_, err = memory.SaveNote(memory.NotesDir(w.Dir()), memory.NoteFact, "Repo uses Apache 2.0")
	require.NoError(t, err)

	prof := w.buildHabitProfile()
	assert.Contains(t, prof.Stack, "python")
	assert.Contains(t, prof.Stack, "typescript")
	assert.Contains(t, prof.Stack, "rust")
	assert.Contains(t, prof.Experience, "Always use Bazel.")
	assert.Len(t, prof.Preferences, 2)
	assert.Contains(t, w.buildSiftSkillRubric(nil).Skills, "code-review")

	w2, _ := openTestWith(t, nil)
	rPaths := w2.buildSiftSkillRubric([]string{"main.go", "script.py", "App.tsx", "util.ts", "query.sql", "README.md"})
	assert.Contains(t, rPaths.Skills, "go")

	bigDesc := strings.Repeat("Check every error return and context cancellation. ", 120)
	for _, name := range []string{"custom-one", "custom-two"} {
		sdir := filepath.Join(w2.Dir(), ".agents", "skills", name)
		require.NoError(t, os.MkdirAll(sdir, 0o755))
		content := fmt.Sprintf("---\nname: %s\ndescription: %q\n---\nBody.\n", name, bigDesc)
		require.NoError(t, os.WriteFile(filepath.Join(sdir, "SKILL.md"), []byte(content), 0o644))
	}
	w2.reloadSkills()
	assert.Contains(t, w2.buildSiftSkillRubric(nil).Summary, "...[truncated]")
}

func TestOfferSelfImproveNudgeAndSnooze(t *testing.T) {
	w, _ := openTestWith(t, func(cfg *config.Config) {
		cfg.Audit.Enabled = true
		cfg.Harness.ReflectThreshold = 1
		cfg.LLM.Provider = "anthropic"
		cfg.LLM.Anthropic.Model = "claude-opus-5"
	})
	ctx := context.Background()
	sess, err := w.NewSession()
	require.NoError(t, err)
	require.NoError(t, w.Storage().AddMessage("user", "run tests"))

	var events []api.Event
	on := func(e api.Event) { events = append(events, e) }
	now := time.Now()

	w.offerSelfImprove("", on, now)
	w.offerSelfImprove(sess.ID, nil, now)
	w.offerSelfImprove(sess.ID, on, now)
	assert.Empty(t, events)

	_, err = w.SetSessionSelfImprove(ctx, sess.ID, api.SelfImproveSettings{
		Enabled: true, Nudge: true, MaxCostUSD: 5.00,
		CodingModel: "claude-haiku-4-5", ExpandModel: "claude-sonnet-5", JudgeModel: "claude-opus-5",
	})
	require.NoError(t, err)
	w.audit.Log(audit.Entry{Session: sess.ID, Kind: audit.KindPrompt, Detail: "run tests"})
	w.audit.Log(audit.Entry{Session: sess.ID, Kind: audit.KindReview, Tool: "verify_diff", Agent: "coder", Decision: "issues", Detail: "race in map"})
	w.audit.Log(audit.Entry{Session: sess.ID, Kind: audit.KindReview, Tool: "verify_diff", Agent: "coder", Decision: "issues", Detail: "race in map"})

	w.offerSelfImprove(sess.ID, on, now)
	require.Len(t, events, 1)
	require.NotNil(t, events[0].SelfImprove)
	assert.Contains(t, events[0].SelfImprove.Reason, "verify_diff")
	assert.InDelta(t, 5.00, events[0].SelfImprove.MaxCostUSD, 1e-6)
	assert.Contains(t, events[0].SelfImprove.Command, "/si run habits")

	w.offerSelfImprove(sess.ID, on, now.Add(time.Hour))
	assert.Len(t, events, 1)

	w.SnoozeSelfImprove(now.Add(time.Hour))
	w.offerSelfImprove(sess.ID, on, now.Add(48*time.Hour))
	assert.Len(t, events, 1)
}

func TestSelfImproveDueAndScheduled(t *testing.T) {
	w, _ := openTestWith(t, func(cfg *config.Config) {
		cfg.Audit.Enabled = true
		cfg.Harness.ReflectThreshold = 5
		cfg.LLM.Provider = "anthropic"
		cfg.LLM.Anthropic.Model = "claude-opus-5"
	})
	ctx := context.Background()
	sess, err := w.NewSession()
	require.NoError(t, err)
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	// Recheck guard when enabled but below threshold.
	_, err = w.SetSessionSelfImprove(ctx, sess.ID, api.SelfImproveSettings{Enabled: true, Nudge: true, MaxCostUSD: 5})
	require.NoError(t, err)
	var events []api.Event
	w.offerSelfImprove(sess.ID, func(e api.Event) { events = append(events, e) }, now)
	w.offerSelfImprove(sess.ID, func(e api.Event) { events = append(events, e) }, now.Add(time.Second))
	assert.Empty(t, events)

	// Schedule parsing and due checks.
	assert.False(t, w.SelfImproveDue(now))
	w.setSettings(func(c *config.Config) { c.SelfImprove.Enabled = true; c.SelfImprove.Schedule = "off" })
	assert.False(t, w.SelfImproveDue(now))

	w.setSettings(func(c *config.Config) { c.SelfImprove.Schedule = "not a valid schedule" })
	assert.False(t, w.SelfImproveDue(now))
	assert.Contains(t, w.siftState().Skipped, "self_improve.schedule can't be read")
	assert.False(t, w.SelfImproveDue(now))

	w.setSettings(func(c *config.Config) { c.SelfImprove.Schedule = "@hourly" })
	assert.False(t, w.SelfImproveDue(now))
	assert.False(t, w.SelfImproveDue(now.Add(10*time.Minute)))
	assert.True(t, w.SelfImproveDue(now.Add(2*time.Hour)))

	// ScheduledSelfImprove branches.
	w.setSettings(func(c *config.Config) { c.SelfImprove.Enabled = false })
	require.NoError(t, w.ScheduledSelfImprove(ctx))
	assert.Equal(t, "self_improve is disabled", w.siftState().Skipped)

	wNoAudit, _ := openTestWith(t, func(cfg *config.Config) { cfg.Audit.Enabled = false; cfg.SelfImprove.Enabled = true })
	require.NoError(t, wNoAudit.ScheduledSelfImprove(ctx))
	assert.Equal(t, "the audit log is off", wNoAudit.siftState().Skipped)

	w.setSettings(func(c *config.Config) { c.SelfImprove.Enabled = true })
	w.updateSiftState(func(st *siftState) { st.LastScheduled = time.Now().Add(time.Minute) })
	require.NoError(t, w.ScheduledSelfImprove(ctx))
	assert.Contains(t, w.siftState().Skipped, "nothing new to improve")

	w.updateSiftState(func(st *siftState) { st.LastScheduled = time.Now().Add(-time.Hour) })
	w.setSettings(func(c *config.Config) {
		c.SelfImprove.CodingModel = "unpriced-scheduled-model"
		c.SelfImprove.ExpandModel = "unpriced-scheduled-model"
		c.SelfImprove.JudgeModel = "unpriced-scheduled-model"
	})
	require.NoError(t, w.Storage().AddMessage("user", "fix bug"))
	w.audit.Log(audit.Entry{Session: sess.ID, Kind: audit.KindPrompt, Detail: "fix bug"})
	w.audit.Log(audit.Entry{Session: sess.ID, Kind: audit.KindReview, Tool: "verify_diff", Agent: "coder", Decision: "issues", Detail: "missing nil check"})
	w.audit.Log(audit.Entry{Session: sess.ID, Kind: audit.KindReview, Tool: "verify_diff", Agent: "coder", Decision: "issues", Detail: "missing nil check"})
	err = w.ScheduledSelfImprove(ctx)
	require.ErrorIs(t, err, sift.ErrUnpricedModel)
	assert.Contains(t, w.siftState().Skipped, "it stopped:")
}

func TestBlitzCommandSIAndSchedule(t *testing.T) {
	w, _ := openTestWith(t, func(cfg *config.Config) {
		cfg.LLM.Provider = "anthropic"
		cfg.LLM.Anthropic.Model = "claude-opus-5"
	})
	ctx := context.Background()
	assert.False(t, w.SelfImproveDue(time.Now()))

	res, err := w.RunBlitzCommand(ctx, "si status", nil, false, nil)
	require.NoError(t, err)
	assert.NotNil(t, res.Result)

	recRes, err := w.RunBlitzCommand(ctx, "si recommend", map[string]any{"target": "habits", "budget": 3.0}, false, nil)
	require.NoError(t, err)
	rec, ok := recRes.Result.(api.SelfImproveRecommendation)
	require.True(t, ok)
	assert.InDelta(t, 3.0, rec.MaxCostUSD, 1e-6)
}

func TestDetectWorkspaceStack(t *testing.T) {
	tests := []struct {
		name  string
		files []string
		want  []string
	}{
		{name: "empty", want: nil},
		{name: "r DESCRIPTION", files: []string{"DESCRIPTION"}, want: []string{"r"}},
		{name: "r NAMESPACE", files: []string{"NAMESPACE"}, want: []string{"r"}},
		{name: "r renv.lock", files: []string{"renv.lock"}, want: []string{"r"}},
		{name: "r .Rprofile", files: []string{".Rprofile"}, want: []string{"r"}},
		{name: "r Rproj glob", files: []string{"analysis.Rproj"}, want: []string{"r"}},
		{name: "r deduped", files: []string{"DESCRIPTION", "NAMESPACE", "renv.lock", ".Rprofile", "pkg.Rproj"}, want: []string{"r"}},
		{name: "mixed go and r", files: []string{"go.mod", "analysis.Rproj"}, want: []string{"go", "r"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			w, _ := openTestWith(t, func(cfg *config.Config) {
				for _, f := range tc.files {
					require.NoError(t, os.WriteFile(filepath.Join(cfg.Tools.WorkspaceDir, f), []byte(""), 0o644))
				}
			})
			assert.Equal(t, tc.want, w.detectWorkspaceStack())
		})
	}
}
