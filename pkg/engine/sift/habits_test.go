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
