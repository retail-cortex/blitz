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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidatePatchPaths(t *testing.T) {
	isBuiltin := func(name string) bool {
		return name == "coder" || name == "blitz" || name == "qa"
	}
	allow := []string{".agents/AGENTS.md", ".agents/rules/**", ".agents/agents/*.md", ".agents/skills/**/SKILL.md"}

	cases := []struct {
		name    string
		mode    string
		changed []string
		wantErr string
	}{
		{
			name:    "valid harness paths",
			mode:    ModeHarness,
			changed: []string{".agents/AGENTS.md", ".agents/rules/go.md", ".agents/skills/go/SKILL.md"},
		},
		{
			name:    "blocks evals tampering in harness mode",
			mode:    ModeHarness,
			changed: []string{".agents/evals/suite.md"},
			wantErr: "cannot be modified in harness mode",
		},
		{
			name:    "blocks builtin agent collision",
			mode:    ModeHarness,
			changed: []string{".agents/agents/coder.md"},
			wantErr: "collides with built-in agent",
		},
		{
			name:    "allows custom non-builtin agent",
			mode:    ModeHarness,
			changed: []string{".agents/agents/my-reviewer.md"},
		},
		{
			name:    "blocks immutable specs",
			mode:    ModeCode,
			changed: []string{".agents/specs/016-sift-self-improvement.md"},
			wantErr: "immutable deny-list",
		},
		{
			name:    "blocks path traversal",
			mode:    ModeHarness,
			changed: []string{"../etc/passwd"},
			wantErr: "path traversal",
		},
		{
			name:    "blocks outside allow_paths",
			mode:    ModeHarness,
			changed: []string{"pkg/engine/turn.go"},
			wantErr: "outside allow_paths",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidatePatchPaths(tc.mode, tc.changed, allow, nil, isBuiltin)
			if tc.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErr)
		})
	}
}

func TestParseBenchmarkScore(t *testing.T) {
	sc, _, err := ParseBenchmarkScore("auto", `{"passed": 18, "total": 20}`, 1)
	require.NoError(t, err)
	assert.InDelta(t, 0.90, sc, 1e-6)

	sc, _, err = ParseBenchmarkScore("auto", "ok 7/10 tests passed", 1)
	require.NoError(t, err)
	assert.InDelta(t, 0.70, sc, 1e-6)

	sc, _, err = ParseBenchmarkScore("exit", "anything", 0)
	require.NoError(t, err)
	assert.InDelta(t, 1.0, sc, 1e-6)

	_, _, err = ParseBenchmarkScore("json", "no json", 0)
	require.Error(t, err)

	sc, _, err = ParseBenchmarkScore("json", `{"score": 85}`, 0)
	require.NoError(t, err)
	assert.InDelta(t, 0.85, sc, 1e-6)

	sc, _, err = ParseBenchmarkScore("ratio", "score: 92.5%", 0)
	require.NoError(t, err)
	assert.InDelta(t, 0.925, sc, 1e-6)

	_, _, err = ParseBenchmarkScore("ratio", "nothing", 0)
	require.Error(t, err)

	sc, _, err = ParseBenchmarkScore("auto", "plain fail", 2)
	require.NoError(t, err)
	assert.InDelta(t, 0.0, sc, 1e-6)

	_, _, err = ParseBenchmarkScore("bogus", "ok", 0)
	require.Error(t, err)

	allow := []string{".agents/AGENTS.md"}
	require.Error(t, ValidatePatchPaths(ModeHarness, nil, allow, nil, nil))
	require.Error(t, ValidatePatchPaths(ModeHarness, []string{"/etc/passwd"}, allow, nil, nil))
	require.Error(t, ValidatePatchPaths(ModeCode, []string{"bench.sh"}, []string{"**/*.go"}, []string{"bench.sh"}, nil))
	assert.Equal(t, []string{"a.go", "b.go"}, NormalizeAllowPaths([]string{" a.go ", "", "a.go", "b.go"}))
}
