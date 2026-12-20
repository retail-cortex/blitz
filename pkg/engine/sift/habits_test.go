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
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/engine/audit"
	"github.com/retail-cortex/blitz/pkg/engine/harness"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBuildHabitProfileAndConsistency(t *testing.T) {
	now := time.Now().UTC()
	in := HabitInputs{
		Stack:       []string{"go", "bazel", "go"},
		Preferences: []string{"Always run bazel test --config=race", "Always run bazel test --config=race"},
		Experience:  "Use table-driven tests.",
		Evidence: harness.Build(harness.Inputs{
			Since: now.Add(-time.Hour),
			Audit: []audit.Entry{
				{Time: now, Kind: audit.KindToolResult, Tool: "run_shell", Decision: "error", Error: "exit 1", Session: "s1"},
				{Time: now, Kind: audit.KindToolResult, Tool: "run_shell", Decision: "error", Error: "exit 1", Session: "s1"},
			},
			Sessions: map[string]harness.Session{"s1": {Title: "t"}},
		}),
	}
	prof := BuildHabitProfile(in)
	assert.Equal(t, []string{"go", "bazel"}, prof.Stack)
	assert.Len(t, prof.Preferences, 1)
	assert.NotEmpty(t, prof.Findings)
	assert.Contains(t, prof.Render(2000), "Workspace Stack: go, bazel")

	// ConsistencyScore penalizes variance across multiple trials.
	assert.InDelta(t, 0.80, ConsistencyScore([]float64{0.80, 0.80}), 1e-6)
	assert.Less(t, ConsistencyScore([]float64{1.0, 0.60}), 0.80)
}

func TestRenderDiffFilesAndPairwiseJudge(t *testing.T) {
	a := map[string]string{
		"same.md":  "identical content",
		"rules.md": "rule A",
		"onlyA.md": "extra A",
	}
	b := map[string]string{
		"same.md":  "identical content",
		"rules.md": "rule B",
	}
	rendered := RenderDiffFiles(a, b, 4096)
	assert.NotContains(t, rendered, "identical content", "byte-identical files must be omitted")
	assert.Contains(t, rendered, "rule A")
	assert.Contains(t, rendered, "rule B")
	assert.Contains(t, rendered, "[MISSING IN CANDIDATE B]")

	var capturedSystem string
	winner, reason, usage, err := PairwiseJudge(
		context.Background(),
		func(_ context.Context, _ string, system, _ string) (string, api.Usage, error) {
			capturedSystem = system
			return `{"winner": "B", "reason": "cleaner consistency"}`, api.Usage{Calls: 1, CostUSD: 0.01, Priced: true}, nil
		},
		"gpt-5.4",
		ModeHarness,
		HabitProfile{Stack: []string{"go"}},
		SkillRubric{Skills: []string{"code-review", "go"}, Summary: "- Use table-driven tests"},
		a, b,
	)
	require.NoError(t, err)
	assert.Equal(t, 2, winner)
	assert.Equal(t, "cleaner consistency", reason)
	assert.Equal(t, 1, usage.Calls)
	assert.Contains(t, capturedSystem, "Cross-template consistency")
	assert.Contains(t, capturedSystem, "Active Skill Rubrics (code-review, go)")

	// Code mode & fallback text parsing + truncation.
	w2, _, _, err := PairwiseJudge(
		context.Background(),
		func(_ context.Context, _ string, _, _ string) (string, api.Usage, error) {
			return "Candidate A is clearly cleaner.", api.Usage{Calls: 1, Priced: true}, nil
		},
		"gpt-5.4",
		ModeCode,
		HabitProfile{},
		SkillRubric{},
		map[string]string{"x.go": strings.Repeat("a", 5000)},
		map[string]string{"x.go": strings.Repeat("b", 5000)},
	)
	require.NoError(t, err)
	assert.Equal(t, 1, w2)

	identical := RenderDiffFiles(map[string]string{"a.go": "same"}, map[string]string{"a.go": "same"}, 100)
	assert.Contains(t, identical, "no differing files")
	trunc := RenderDiffFiles(map[string]string{"a.go": strings.Repeat("x", 400)}, map[string]string{"a.go": strings.Repeat("y", 400)}, 200)
	assert.Contains(t, trunc, "truncated")
}

func TestSynthesizeHabitCases(t *testing.T) {
	prof := HabitProfile{
		Stack:       []string{"go"},
		Preferences: []string{"use table-driven tests"},
		Experience:  strings.Repeat("x", 100),
		Findings:    []HabitFinding{{Kind: harness.Review, Subject: "coder", Target: "verify_diff", Count: 2, Excerpt: "missing lock"}},
	}
	assert.False(t, prof.IsEmpty())
	assert.Contains(t, prof.Render(80), "truncated")

	cases, usage, err := SynthesizeHabitCases(
		context.Background(),
		func(_ context.Context, _ string, _, _ string) (string, api.Usage, error) {
			return `{"cases":[{"id":"H-01","name":"tables","prompt":"write test","output":"table-driven","threshold":0.85}]}`, api.Usage{Calls: 1, CostUSD: 0.01, Priced: true}, nil
		},
		"gpt-5",
		prof,
		map[string]string{".agents/AGENTS.md": "Use table-driven tests."},
		4,
	)
	require.NoError(t, err)
	require.Len(t, cases, 1)
	assert.Equal(t, "H-01", cases[0].ID)
	assert.Equal(t, 1, usage.Calls)

	_, _, err = SynthesizeHabitCases(context.Background(), nil, "gpt-5", prof, nil, 2)
	require.Error(t, err)
}

func TestBuildHabitProfileAndConsistencyEdgeCases(t *testing.T) {
	items := []harness.Item{
		// Non-patterned item (Count == 1, not costly) must be skipped.
		{Kind: harness.Review, Subject: "one-off", Count: 1, Seen: []harness.Seen{{Excerpt: "skip me"}}},
	}
	for i := range 20 {
		excerpt := "short"
		if i == 0 {
			excerpt = strings.Repeat("e", 220)
		}
		items = append(items, harness.Item{
			Kind:    harness.Review,
			Subject: fmt.Sprintf("finding-%02d", i),
			Target:  "pkg/foo",
			Count:   2,
			Seen:    []harness.Seen{{Excerpt: excerpt}},
		})
	}

	prof := BuildHabitProfile(HabitInputs{
		Stack:       []string{" go ", "", "go"},
		Preferences: []string{" pref ", ""},
		Experience:  strings.Repeat("a", 2600),
		Evidence:    harness.Evidence{Items: items},
	})
	assert.Equal(t, []string{"go"}, prof.Stack)
	assert.Equal(t, []string{"pref"}, prof.Preferences)
	assert.Contains(t, prof.Experience, "...[truncated]")
	require.Len(t, prof.Findings, 15, "findings must cap at 15 patterned items")
	assert.Equal(t, "finding-00", prof.Findings[0].Subject)
	assert.True(t, strings.HasSuffix(prof.Findings[0].Excerpt, "..."))
	assert.LessOrEqual(t, len(prof.Findings[0].Excerpt), 183)

	assert.True(t, (HabitProfile{}).IsEmpty())

	// ConsistencyScore edge cases: empty, single, out-of-range clamping.
	assert.Zero(t, ConsistencyScore(nil))
	assert.Zero(t, ConsistencyScore([]float64{}))
	assert.InDelta(t, 0.75, ConsistencyScore([]float64{0.75}), 1e-6)
	assert.InDelta(t, 1.0, ConsistencyScore([]float64{1.5}), 1e-6)
	assert.InDelta(t, 0.0, ConsistencyScore([]float64{-0.5}), 1e-6)
}

func TestSynthesizeHabitCasesTruncationAndDefaults(t *testing.T) {
	prof := HabitProfile{Stack: []string{"go"}}
	bigFiles := map[string]string{}
	for i := range 8 {
		bigFiles[fmt.Sprintf("file-%02d.md", i)] = strings.Repeat("z", 2200)
	}

	var capturedUser string
	cases, _, err := SynthesizeHabitCases(
		context.Background(),
		func(_ context.Context, _ string, _, user string) (string, api.Usage, error) {
			capturedUser = user
			return `prefix {"cases":[
				{"id":"","name":"skip blank","prompt":"","output":"x","threshold":0.5},
				{"id":"","name":"auto id","prompt":"p1","output":"o1","threshold":0},
				{"id":"C2","name":"over thresh","prompt":"p2","output":"o2","threshold":1.5},
				{"id":"C3","name":"ok3","prompt":"p3","output":"o3","threshold":0.7},
				{"id":"C4","name":"ok4","prompt":"p4","output":"o4","threshold":0.7},
				{"id":"C5","name":"ok5","prompt":"p5","output":"o5","threshold":0.7},
				{"id":"C6","name":"ok6","prompt":"p6","output":"o6","threshold":0.7},
				{"id":"C7","name":"extra","prompt":"p7","output":"o7","threshold":0.7}
			]} suffix`, api.Usage{Calls: 1}, nil
		},
		"gpt-5", prof, bigFiles, 0,
	)
	require.NoError(t, err)
	assert.Contains(t, capturedUser, "...[truncated]")
	assert.NotContains(t, capturedUser, "file-07.md", "files buffer must stop after 10000 bytes")
	require.Len(t, cases, 6)
	assert.Equal(t, "H-02", cases[0].ID)
	assert.InDelta(t, 0.8, cases[0].Threshold, 1e-6)
	assert.InDelta(t, 0.8, cases[1].Threshold, 1e-6)
}

func TestSynthesizeHabitCasesErrors(t *testing.T) {
	prof := HabitProfile{Stack: []string{"go"}}
	errCases := []struct {
		name    string
		ask     AskFunc
		wantErr string
	}{
		{
			name: "ask error propagated",
			ask: func(_ context.Context, _, _, _ string) (string, api.Usage, error) {
				return "", api.Usage{Calls: 1}, errors.New("boom")
			},
			wantErr: "boom",
		},
		{
			name: "no JSON in response",
			ask: func(_ context.Context, _, _, _ string) (string, api.Usage, error) {
				return "plain text without braces", api.Usage{}, nil
			},
			wantErr: "did not return JSON",
		},
		{
			name: "malformed JSON",
			ask: func(_ context.Context, _, _, _ string) (string, api.Usage, error) {
				return `{not valid json}`, api.Usage{}, nil
			},
			wantErr: "parse synthesized cases",
		},
		{
			name: "no valid cases",
			ask: func(_ context.Context, _, _, _ string) (string, api.Usage, error) {
				return `{"cases":[{"prompt":"","output":""}]}`, api.Usage{}, nil
			},
			wantErr: "no valid cases synthesized",
		},
	}

	for _, tc := range errCases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := SynthesizeHabitCases(context.Background(), tc.ask, "gpt-5", prof, nil, 3)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErr)
		})
	}
}

func TestJudgeRenderAndAskErrors(t *testing.T) {
	defaultRendered := RenderDiffFiles(map[string]string{"a.go": "1"}, map[string]string{"a.go": "2"}, 0)
	assert.Contains(t, defaultRendered, "### File: a.go")

	omitted := RenderDiffFiles(
		map[string]string{"a.go": strings.Repeat("a", 50), "b.go": strings.Repeat("b", 50)},
		map[string]string{"a.go": strings.Repeat("x", 50), "b.go": strings.Repeat("y", 50)},
		40,
	)
	assert.Contains(t, omitted, "[OMITTED: SIZE CAP]")

	_, _, _, err := PairwiseJudge(context.Background(), nil, "gpt-5", ModeCode, HabitProfile{}, SkillRubric{}, nil, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "judge ask callback is nil")

	_, _, u, err := PairwiseJudge(
		context.Background(),
		func(_ context.Context, _, _, _ string) (string, api.Usage, error) {
			return "", api.Usage{Calls: 1}, errors.New("api timeout")
		},
		"gpt-5", ModeCode, HabitProfile{}, SkillRubric{},
		map[string]string{"a.go": "1"}, map[string]string{"a.go": "2"},
	)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "api timeout")
	assert.Equal(t, 1, u.Calls)
}

func TestJudgeVerdictParsing(t *testing.T) {
	const fallbackVerdictB = "Candidate B is more idiomatic than Candidate A."
	okCases := []struct {
		name       string
		raw        string
		wantWinner int
		wantReason string
	}{
		{name: "json winner A", raw: `{"winner": "A", "reason": "better error handling"}`, wantWinner: 1, wantReason: "better error handling"},
		{name: "json winner Candidate B", raw: `{"winner": "Candidate B", "reason": "cleaner"}`, wantWinner: 2, wantReason: "cleaner"},
		{name: "fallback text prefers Candidate B", raw: fallbackVerdictB, wantWinner: 2, wantReason: fallbackVerdictB},
	}
	for _, tc := range okCases {
		t.Run(tc.name, func(t *testing.T) {
			w, r, _, err := PairwiseJudge(
				context.Background(),
				func(_ context.Context, _, _, _ string) (string, api.Usage, error) {
					return tc.raw, api.Usage{Calls: 1}, nil
				},
				"gpt-5", ModeCode, HabitProfile{}, SkillRubric{},
				map[string]string{"a.go": "1"}, map[string]string{"a.go": "2"},
			)
			require.NoError(t, err)
			assert.Equal(t, tc.wantWinner, w)
			assert.Equal(t, tc.wantReason, r)
		})
	}

	errCases := []struct {
		name    string
		raw     string
		wantErr string
	}{
		{name: "unparseable short verdict", raw: "neither looks great", wantErr: "could not parse pairwise judge verdict"},
		{name: "unparseable long verdict truncates", raw: strings.Repeat("x", 200), wantErr: "..."},
	}
	for _, tc := range errCases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, _, err := PairwiseJudge(
				context.Background(),
				func(_ context.Context, _, _, _ string) (string, api.Usage, error) {
					return tc.raw, api.Usage{Calls: 1}, nil
				},
				"gpt-5", ModeCode, HabitProfile{}, SkillRubric{},
				map[string]string{"a.go": "1"}, map[string]string{"a.go": "2"},
			)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErr)
		})
	}
}
