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

func TestAllowlistEdgeCases(t *testing.T) {
	cases := []struct {
		name    string
		mode    string
		changed []string
		allow   []string
		deny    []string
		wantErr string
	}{
		{
			name:    "empty patch path",
			mode:    ModeHarness,
			changed: []string{"   "},
			allow:   []string{".agents/**"},
			wantErr: "empty patch path",
		},
		{
			name:    "dot path rejected as traversal",
			mode:    ModeHarness,
			changed: []string{"."},
			allow:   []string{"**"},
			wantErr: "path traversal",
		},
		{
			name:    "skips empty and dot globs in allow list",
			mode:    ModeHarness,
			changed: []string{".agents/AGENTS.md"},
			allow:   []string{"", " ", ".", ".agents/AGENTS.md"},
		},
		{
			name:    "collapses consecutive double stars",
			mode:    ModeHarness,
			changed: []string{".agents/skills/go/SKILL.md"},
			allow:   []string{".agents/**/**/SKILL.md"},
		},
		{
			name:    "double star non-matching suffix returns false",
			mode:    ModeHarness,
			changed: []string{".agents/skills/go/README.md"},
			allow:   []string{".agents/**/SKILL.md"},
			wantErr: "outside allow_paths",
		},
		{
			name:    "pattern longer than candidate path segments",
			mode:    ModeHarness,
			changed: []string{"a/b"},
			allow:   []string{"a/b/c"},
			wantErr: "outside allow_paths",
		},
		{
			name:    "code mode permits evals when allowed",
			mode:    ModeCode,
			changed: []string{".agents/evals/suite.md"},
			allow:   []string{".agents/evals/**"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidatePatchPaths(tc.mode, tc.changed, tc.allow, tc.deny, nil)
			if tc.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErr)
		})
	}
}

func TestParseBenchmarkScoreEdgeCases(t *testing.T) {
	okCases := []struct {
		name      string
		format    string
		stdout    string
		exitCode  int
		wantScore float64
		wantSum   string
	}{
		{name: "empty format defaults to auto with exit 0", format: "", stdout: "all good", exitCode: 0, wantScore: 1.0, wantSum: "exit 0"},
		{name: "exit format with non-zero code", format: "exit", stdout: "failed", exitCode: 3, wantScore: 0.0, wantSum: "exit 3"},
		{name: "auto format falls back to exit 0", format: "auto", stdout: "plain ok output", exitCode: 0, wantScore: 1.0, wantSum: "exit 0"},
		{name: "json skips malformed lines before valid json", format: "json", stdout: "{\"score\": 0.75}\n{not valid json}\n", exitCode: 0, wantScore: 0.75, wantSum: "score=0.750"},
		{name: "json clamps negative score to 0", format: "json", stdout: `{"score": -0.5}`, exitCode: 0, wantScore: 0.0, wantSum: "score=0.000"},
		{name: "json clamps score above 100 to 1", format: "json", stdout: `{"score": 150}`, exitCode: 0, wantScore: 1.0, wantSum: "score=1.000"},
		{name: "ratio clamps value above 100 to 1", format: "ratio", stdout: "score: 120", exitCode: 0, wantScore: 1.0, wantSum: "score=1.000"},
	}
	for _, tc := range okCases {
		t.Run(tc.name, func(t *testing.T) {
			sc, sum, err := ParseBenchmarkScore(tc.format, tc.stdout, tc.exitCode)
			require.NoError(t, err)
			assert.InDelta(t, tc.wantScore, sc, 1e-6)
			assert.Equal(t, tc.wantSum, sum)
		})
	}

	errCases := []struct {
		name   string
		format string
		stdout string
	}{
		{name: "json ignores zero total and errors", format: "json", stdout: `{"passed": 0, "total": 0}`},
		{name: "ratio ignores passed greater than total", format: "ratio", stdout: "12/10"},
	}
	for _, tc := range errCases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := ParseBenchmarkScore(tc.format, tc.stdout, 0)
			require.Error(t, err)
		})
	}
}

func TestValidateGitSymlinkModes(t *testing.T) {
	t.Run("ValidateGitDiffRaw allows regular files and rejects mode 120000", func(t *testing.T) {
		okRaw := ":100644 100644 aaa bbb M\t.agents/AGENTS.md\n:100644 000000 aaa 000 D\t.agents/rules/old.md\nmalformed-line\n:no-tab-line\n"
		require.NoError(t, ValidateGitDiffRaw(okRaw))

		badNew := ":000000 120000 000 bbb A\t.agents/rules/link.md\n"
		err := ValidateGitDiffRaw(badNew)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "120000")

		badOld := ":120000 000000 aaa 000 D\t.agents/rules/old-link.md\n"
		err = ValidateGitDiffRaw(badOld)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "120000")
	})

	t.Run("ValidateGitIndexEntries allows regular entries and rejects mode 120000", func(t *testing.T) {
		okIndex := "100644 abcdef 0\t.agents/AGENTS.md\n100755 abcdef 0\tscript.sh\n\nno-tab\n"
		require.NoError(t, ValidateGitIndexEntries(okIndex))

		badIndex := "120000 abcdef 0\t.agents/rules/evil.md\n"
		err := ValidateGitIndexEntries(badIndex)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "120000")
	})
}
