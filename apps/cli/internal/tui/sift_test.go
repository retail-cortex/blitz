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

package tui

import (
	"context"
	"errors"
	"testing"

	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type siBackend struct {
	api.Backend
	session      bool
	sessionID    string
	s            api.SelfImproveSettings
	runs         []api.SelfImproveRun
	rec          *api.SelfImproveRecommendation
	progressRuns []api.SelfImproveRun
	diff         *api.SelfImproveDiff
	applyDiff    *api.SelfImproveDiff

	getErr       error
	setErr       error
	recommendErr error
	listErr      error
	startErr     error
	stopErr      error
	diffErr      error
	applyErr     error

	sets            int
	applied         int
	lastRecReq      api.SelfImproveRecommendRequest
	lastStartReq    api.SelfImproveStartRequest
	lastStopRunID   string
	lastDiffRunID   string
	lastDiffNodeID  int
	lastApplyRunID  string
	lastApplyNodeID int
}

func (b *siBackend) ActiveSession() (api.SessionInfo, bool) {
	id := b.sessionID
	if id == "" {
		id = "s1"
	}
	return api.SessionInfo{ID: id}, b.session
}

func (b *siBackend) SessionSelfImprove(context.Context, string) (api.SelfImproveSettings, error) {
	if b.getErr != nil {
		return api.SelfImproveSettings{}, b.getErr
	}
	return b.s, nil
}

func (b *siBackend) SetSessionSelfImprove(_ context.Context, _ string, s api.SelfImproveSettings) (api.SelfImproveSettings, error) {
	if b.setErr != nil {
		return api.SelfImproveSettings{}, b.setErr
	}
	b.sets++
	b.s = s
	return s, nil
}

func (b *siBackend) RecommendSelfImprove(_ context.Context, req api.SelfImproveRecommendRequest) (api.SelfImproveRecommendation, error) {
	b.lastRecReq = req
	if b.recommendErr != nil {
		return api.SelfImproveRecommendation{}, b.recommendErr
	}
	if b.rec != nil {
		return *b.rec, nil
	}
	return api.SelfImproveRecommendation{
		Target:            req.Target,
		Mode:              "harness",
		CodingModel:       "gpt-5-mini",
		ExpandModel:       "gpt-5",
		JudgeModel:        "gpt-5.4",
		EstExpandUSD:      0.40,
		EstJudgeUSD:       0.20,
		EstEvalUSD:        0.60,
		EstTotalUSD:       1.20,
		MaxCostUSD:        5.00,
		MaxNodes:          12,
		MaxComparisons:    6,
		ConsistencyTrials: 1,
		Command:           "/si run habits budget 5.00",
	}, nil
}

func (b *siBackend) ListSelfImproveRuns(context.Context, int) ([]api.SelfImproveRun, error) {
	if b.listErr != nil {
		return nil, b.listErr
	}
	if b.runs != nil {
		return b.runs, nil
	}
	return nil, nil
}

func (b *siBackend) StartSelfImprove(_ context.Context, req api.SelfImproveStartRequest, on func(api.SelfImproveRun)) (api.SelfImproveRun, error) {
	b.lastStartReq = req
	if b.startErr != nil {
		return api.SelfImproveRun{}, b.startErr
	}
	run := api.SelfImproveRun{
		RunID:       "si-run-1",
		Target:      req.Target,
		Mode:        "harness",
		Status:      "completed",
		BestNodeID:  1,
		JudgeBestID: 1,
		Nodes:       []api.SelfImproveNode{{ID: 0, Summary: "root", Accuracy: 0.4}, {ID: 1, ParentID: 0, Summary: "fix", Accuracy: 0.8, BTScore: 1.5}},
		Cost:        api.SelfImproveCost{TotalUSD: 0.25, MaxCostUSD: 5.0},
	}
	if on != nil {
		if len(b.progressRuns) > 0 {
			for _, pr := range b.progressRuns {
				on(pr)
			}
		} else {
			on(run)
		}
	}
	return run, nil
}

func (b *siBackend) StopSelfImprove(_ context.Context, runID string) (api.SelfImproveRun, error) {
	b.lastStopRunID = runID
	if b.stopErr != nil {
		return api.SelfImproveRun{}, b.stopErr
	}
	return api.SelfImproveRun{RunID: runID, Status: "stopped"}, nil
}

func (b *siBackend) GetSelfImproveDiff(_ context.Context, runID string, nodeID int) (api.SelfImproveDiff, error) {
	b.lastDiffRunID = runID
	b.lastDiffNodeID = nodeID
	if b.diffErr != nil {
		return api.SelfImproveDiff{}, b.diffErr
	}
	if b.diff != nil {
		return *b.diff, nil
	}
	if nodeID == 9 {
		return api.SelfImproveDiff{RunID: runID, NodeID: 9, Diff: "   "}, nil
	}
	return api.SelfImproveDiff{RunID: "si-run-1", NodeID: nodeID, Branch: "blitz/si-1", Summary: "fix", Diff: "+rule"}, nil
}

func (b *siBackend) ApplySelfImproveNode(_ context.Context, runID string, nodeID int) (api.SelfImproveDiff, error) {
	b.lastApplyRunID = runID
	b.lastApplyNodeID = nodeID
	if b.applyErr != nil {
		return api.SelfImproveDiff{}, b.applyErr
	}
	b.applied = nodeID
	if b.applyDiff != nil {
		return *b.applyDiff, nil
	}
	return api.SelfImproveDiff{RunID: "si-1", NodeID: nodeID, ChangedFiles: []string{".agents/AGENTS.md"}}, nil
}

func defaultSISettings() api.SelfImproveSettings {
	return api.SelfImproveSettings{
		Nudge:             true,
		UseSkillRubrics:   true,
		MaxCostUSD:        5.0,
		MaxNodes:          12,
		MaxComparisons:    6,
		ConsistencyTrials: 1,
		MaxWallTime:       "30m",
	}
}

func runSI(t *testing.T, b *siBackend, args ...string) string {
	t.Helper()
	return captureStdout(t, func() { cmdSI(context.Background(), args, &App{Workspace: b}) })
}

func assertOutput(t *testing.T, out string, contains, notContains []string) {
	t.Helper()
	for _, want := range contains {
		assert.Contains(t, out, want)
	}
	for _, unwanted := range notContains {
		assert.NotContains(t, out, unwanted)
	}
}

func TestParseSISettings(t *testing.T) {
	base := defaultSISettings()
	withModels := base
	withModels.Enabled = true
	withModels.CodingModel = "gpt-5-mini"
	withModels.ExpandModel = "gpt-5"
	withModels.JudgeModel = "gpt-5.4"
	withModels.FrontierJudgeModel = "o3"

	tests := []struct {
		name        string
		cur         api.SelfImproveSettings
		args        []string
		wantChanged bool
		check       func(t *testing.T, got api.SelfImproveSettings)
	}{
		{name: "empty args", cur: base},
		{name: "status keyword", cur: base, args: []string{"STATUS"}},
		{name: "no-op change reports changed=false", cur: base, args: []string{"off", "nodes", "12"}},
		{
			name:        "enable and configure all fields",
			cur:         base,
			args:        []string{"on", "budget", "3.50", "coding", "gpt-5-mini", "expand", "gpt-5", "judge", "gpt-5.4", "frontier-judge", "o3", "nudge", "off", "skills", "off", "nodes", "8", "targets", "4", "trials", "2", "timeout", "15m"},
			wantChanged: true,
			check: func(t *testing.T, got api.SelfImproveSettings) {
				assert.True(t, got.Enabled)
				assert.False(t, got.Nudge)
				assert.False(t, got.UseSkillRubrics)
				assert.InDelta(t, 3.50, got.MaxCostUSD, 1e-6)
				assert.Equal(t, "gpt-5-mini", got.CodingModel)
				assert.Equal(t, "gpt-5", got.ExpandModel)
				assert.Equal(t, "gpt-5.4", got.JudgeModel)
				assert.Equal(t, "o3", got.FrontierJudgeModel)
				assert.Equal(t, 8, got.MaxNodes)
				assert.Equal(t, 4, got.MaxComparisons)
				assert.Equal(t, 2, got.ConsistencyTrials)
				assert.Equal(t, "15m", got.MaxWallTime)
			},
		},
		{
			name:        "disable and clear models with auto/default/clear",
			cur:         withModels,
			args:        []string{"off", "coding", "auto", "expand", "DEFAULT", "judge", "clear", "frontier-judge", "Auto", "targets", "0", "nudge", "on", "skills", "on"},
			wantChanged: true,
			check: func(t *testing.T, got api.SelfImproveSettings) {
				assert.False(t, got.Enabled)
				assert.Empty(t, got.CodingModel)
				assert.Empty(t, got.ExpandModel)
				assert.Empty(t, got.JudgeModel)
				assert.Empty(t, got.FrontierJudgeModel)
				assert.Equal(t, 0, got.MaxComparisons)
				assert.True(t, got.Nudge)
				assert.True(t, got.UseSkillRubrics)
			},
		},
		{
			name:        "targets upper boundary 10",
			cur:         base,
			args:        []string{"targets", "10"},
			wantChanged: true,
			check:       func(t *testing.T, got api.SelfImproveSettings) { assert.Equal(t, 10, got.MaxComparisons) },
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, changed, valid := parseSISettings(tc.args, tc.cur)
			require.True(t, valid)
			assert.Equal(t, tc.wantChanged, changed)
			if tc.check != nil {
				tc.check(t, got)
			}
		})
	}
}

func TestParseSISettings_Invalid(t *testing.T) {
	base := defaultSISettings()
	invalid := []struct {
		name string
		args []string
	}{
		{"nudge missing", []string{"nudge"}},
		{"nudge invalid", []string{"nudge", "maybe"}},
		{"skills missing", []string{"skills"}},
		{"skills invalid", []string{"skills", "yes"}},
		{"budget missing", []string{"budget"}},
		{"budget non-numeric", []string{"budget", "abc"}},
		{"budget zero", []string{"budget", "0"}},
		{"budget negative", []string{"budget", "-1"}},
		{"coding missing", []string{"coding"}},
		{"expand missing", []string{"expand"}},
		{"judge missing", []string{"judge"}},
		{"frontier-judge missing", []string{"frontier-judge"}},
		{"nodes missing", []string{"nodes"}},
		{"nodes non-numeric", []string{"nodes", "abc"}},
		{"nodes zero", []string{"nodes", "0"}},
		{"nodes negative", []string{"nodes", "-3"}},
		{"targets missing", []string{"targets"}},
		{"targets non-numeric", []string{"targets", "abc"}},
		{"targets negative", []string{"targets", "-1"}},
		{"targets above max", []string{"targets", "11"}},
		{"trials missing", []string{"trials"}},
		{"trials non-numeric", []string{"trials", "abc"}},
		{"trials zero", []string{"trials", "0"}},
		{"trials negative", []string{"trials", "-2"}},
		{"timeout missing", []string{"timeout"}},
		{"timeout invalid duration", []string{"timeout", "notaduration"}},
		{"timeout zero duration", []string{"timeout", "0s"}},
		{"timeout negative duration", []string{"timeout", "-5m"}},
		{"unknown option", []string{"bogus"}},
	}

	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			got, changed, valid := parseSISettings(tc.args, base)
			assert.False(t, valid)
			assert.False(t, changed)
			assert.Equal(t, base, got)
		})
	}
}

func TestSIStatus(t *testing.T) {
	tests := []struct {
		name     string
		settings api.SelfImproveSettings
		contains []string
	}{
		{
			name:     "defaults with auto models and off state",
			settings: api.SelfImproveSettings{MaxCostUSD: 2.5, MaxNodes: 8, MaxComparisons: 4, ConsistencyTrials: 1},
			contains: []string{"SIFT (/si): off", "nudge off", "skills off", "budget $2.50", "nodes 8", "comparisons 4", "trials 1", "coding auto", "expand auto", "judge auto", "frontier auto"},
		},
		{
			name: "enabled with explicit models",
			settings: api.SelfImproveSettings{
				Enabled: true, Nudge: true, UseSkillRubrics: true,
				MaxCostUSD: 12.34, MaxNodes: 20, MaxComparisons: 10, ConsistencyTrials: 3,
				CodingModel: "gpt-5-mini", ExpandModel: "gpt-5", JudgeModel: "gpt-5.4", FrontierJudgeModel: "o3",
			},
			contains: []string{"SIFT (/si): on", "nudge on", "skills on", "budget $12.34", "nodes 20", "comparisons 10", "trials 3", "coding gpt-5-mini", "expand gpt-5", "judge gpt-5.4", "frontier o3"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assertOutput(t, siStatus(tc.settings), tc.contains, nil)
		})
	}
}

func TestParseSIRunArgs(t *testing.T) {
	tests := []struct {
		name  string
		args  []string
		check func(t *testing.T, req api.SelfImproveStartRequest)
	}{
		{
			name: "empty args",
			check: func(t *testing.T, req api.SelfImproveStartRequest) {
				assert.Equal(t, api.SelfImproveStartRequest{}, req)
			},
		},
		{
			name: "all options with eval inferring code mode",
			args: []string{"poly", "budget", "4.0", "nodes", "10", "targets", "5", "trials", "3", "coding", "m-code", "expand", "m-exp", "judge", "m-judge", "frontier-judge", "m-front", "allow", " pkg/*.go, , cmd/*.go ", "easy", "go vet ./...", "eval", "go test ./..."},
			check: func(t *testing.T, req api.SelfImproveStartRequest) {
				assert.Equal(t, "poly", req.Target)
				assert.Equal(t, "code", req.Mode)
				assert.InDelta(t, 4.0, req.Settings.MaxCostUSD, 1e-6)
				assert.Equal(t, 10, req.Settings.MaxNodes)
				assert.Equal(t, 5, req.Settings.MaxComparisons)
				assert.Equal(t, 3, req.Settings.ConsistencyTrials)
				assert.Equal(t, "m-code", req.Settings.CodingModel)
				assert.Equal(t, "m-exp", req.Settings.ExpandModel)
				assert.Equal(t, "m-judge", req.Settings.JudgeModel)
				assert.Equal(t, "m-front", req.Settings.FrontierJudgeModel)
				assert.Equal(t, []string{"pkg/*.go", "cmd/*.go"}, req.AllowPaths)
				assert.Equal(t, "go vet ./...", req.EasyCmd)
				assert.Equal(t, "go test ./...", req.EvalCmd)
			},
		},
		{
			name: "explicit mode preserved when eval follows",
			args: []string{"habits", "MODE", "HARNESS", "eval", "make check", "targets", "0"},
			check: func(t *testing.T, req api.SelfImproveStartRequest) {
				assert.Equal(t, "habits", req.Target)
				assert.Equal(t, "harness", req.Mode)
				assert.Equal(t, "make check", req.EvalCmd)
				assert.Equal(t, 0, req.Settings.MaxComparisons)
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req, ok := parseSIRunArgs(tc.args)
			require.True(t, ok)
			tc.check(t, req)
		})
	}
}

func TestParseSIRunArgs_Invalid(t *testing.T) {
	invalid := []struct {
		name string
		args []string
	}{
		{"budget missing", []string{"budget"}},
		{"budget non-numeric", []string{"budget", "bad"}},
		{"budget non-positive", []string{"budget", "0"}},
		{"nodes missing", []string{"nodes"}},
		{"nodes non-numeric", []string{"nodes", "bad"}},
		{"nodes non-positive", []string{"nodes", "0"}},
		{"targets missing", []string{"targets"}},
		{"targets non-numeric", []string{"targets", "bad"}},
		{"targets negative", []string{"targets", "-1"}},
		{"targets above max", []string{"targets", "11"}},
		{"trials missing", []string{"trials"}},
		{"trials non-numeric", []string{"trials", "bad"}},
		{"trials non-positive", []string{"trials", "0"}},
		{"coding missing", []string{"coding"}},
		{"expand missing", []string{"expand"}},
		{"judge missing", []string{"judge"}},
		{"frontier-judge missing", []string{"frontier-judge"}},
		{"allow missing", []string{"allow"}},
		{"easy missing", []string{"easy"}},
		{"eval missing", []string{"eval"}},
		{"mode missing", []string{"mode"}},
		{"duplicate positional target", []string{"first", "second"}},
	}

	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			_, ok := parseSIRunArgs(tc.args)
			assert.False(t, ok)
		})
	}
}

// TestTokenizeSIArgsAndQuotedRunArgs verifies shell-style quote-aware
// tokenization for /si run so quoted multi-word eval "..." and easy "..."
// commands parse cleanly without usage errors (Implements: SIFTA-05).
func TestTokenizeSIArgsAndQuotedRunArgs(t *testing.T) {
	tests := []struct {
		name  string
		line  string
		check func(t *testing.T, req api.SelfImproveStartRequest)
	}{
		{
			name: "double-quoted multi-word eval and easy commands",
			line: `script:.agents/scripts/check.py eval "pytest -q --maxfail=1" easy "python3 -m py_compile check.py" budget 3.00`,
			check: func(t *testing.T, req api.SelfImproveStartRequest) {
				assert.Equal(t, "script:.agents/scripts/check.py", req.Target)
				assert.Equal(t, "code", req.Mode)
				assert.Equal(t, "pytest -q --maxfail=1", req.EvalCmd)
				assert.Equal(t, "python3 -m py_compile check.py", req.EasyCmd)
				assert.InDelta(t, 3.00, req.Settings.MaxCostUSD, 1e-6)
			},
		},
		{
			name: "single-quoted and escaped double-quoted values",
			line: `code allow pkg/*.go easy_cmd 'go vet ./...' eval_cmd "go test -run \"TestFoo bar\" ./..."`,
			check: func(t *testing.T, req api.SelfImproveStartRequest) {
				assert.Equal(t, "code", req.Target)
				assert.Equal(t, []string{"pkg/*.go"}, req.AllowPaths)
				assert.Equal(t, "go vet ./...", req.EasyCmd)
				assert.Equal(t, `go test -run "TestFoo bar" ./...`, req.EvalCmd)
			},
		},
		{
			name: "backslash-escaped spaces and include-scripts flag",
			line: `skill:go-style include-scripts easy go\ vet\ ./...`,
			check: func(t *testing.T, req api.SelfImproveStartRequest) {
				assert.Equal(t, "skill:go-style", req.Target)
				assert.True(t, req.IncludeSkillScripts)
				assert.Equal(t, "go vet ./...", req.EasyCmd)
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req, ok := parseSIRunLine(tc.line)
			require.True(t, ok)
			tc.check(t, req)
		})
	}

	// Whitespace-split raw quoted tokens also rejoin cleanly.
	req, ok := parseSIRunArgs([]string{"code", "eval", `"pytest`, `-q`, `-k`, `smoke"`, "easy", `'python3`, `check.py'`})
	require.True(t, ok)
	assert.Equal(t, "pytest -q -k smoke", req.EvalCmd)
	assert.Equal(t, "python3 check.py", req.EasyCmd)

	// Invalid quoting returns ok=false.
	for _, bad := range []string{`code eval "unclosed`, `code easy 'unclosed`, `code eval trailing\`} {
		_, ok := parseSIRunLine(bad)
		assert.False(t, ok, "expected parse failure for %q", bad)
	}
	_, ok = parseSIRunArgs([]string{"code", "eval", `"unclosed`})
	assert.False(t, ok)

	// End-to-end HandleCommand parses quoted /si run arguments cleanly (SIFTA-05).
	b := &siBackend{session: true}
	out := captureStdout(t, func() {
		handled, err := HandleCommand(context.Background(), `/si run script:.agents/scripts/check.py eval "pytest -q --maxfail=1" easy 'python3 -m py_compile check.py'`, &App{Workspace: b})
		require.NoError(t, err)
		assert.True(t, handled)
	})
	assert.NotContains(t, out, "Usage: /si")
	assert.Equal(t, "script:.agents/scripts/check.py", b.lastStartReq.Target)
	assert.Equal(t, "pytest -q --maxfail=1", b.lastStartReq.EvalCmd)
	assert.Equal(t, "python3 -m py_compile check.py", b.lastStartReq.EasyCmd)

	badOut := captureStdout(t, func() {
		handled, err := HandleCommand(context.Background(), `/si run code eval "unclosed`, &App{Workspace: b})
		require.NoError(t, err)
		assert.True(t, handled)
	})
	assert.Contains(t, badOut, "Usage: /si")
}

func TestCmdSI_Settings(t *testing.T) {
	tests := []struct {
		name     string
		setup    func() *siBackend
		args     []string
		contains []string
		wantSets int
	}{
		{"no active session", func() *siBackend { return &siBackend{session: false} }, []string{"status"}, []string{"No conversation yet"}, 0},
		{"get session settings RPC error", func() *siBackend { return &siBackend{session: true, getErr: errors.New("daemon unavailable")} }, []string{"status"}, []string{"SIFT error: daemon unavailable"}, 0},
		{"invalid settings args prints usage", func() *siBackend { return &siBackend{session: true, s: defaultSISettings()} }, []string{"budget", "-5"}, []string{"Usage: /si"}, 0},
		{"status with no changes does not call SetSessionSelfImprove", func() *siBackend { return &siBackend{session: true, s: defaultSISettings()} }, nil, []string{"SIFT (/si): off", "budget $5.00"}, 0},
		{"update settings succeeds", func() *siBackend { return &siBackend{session: true, s: defaultSISettings()} }, []string{"on", "budget", "4.5", "skills", "off", "frontier-judge", "gpt-5.4", "nodes", "6", "timeout", "10m"}, []string{"SIFT (/si): on", "budget $4.50", "skills off", "frontier gpt-5.4", "nodes 6"}, 1},
		{"set session settings RPC error", func() *siBackend {
			return &siBackend{session: true, s: defaultSISettings(), setErr: errors.New("write denied")}
		}, []string{"on"}, []string{"SIFT error: write denied"}, 0},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			b := tc.setup()
			assertOutput(t, runSI(t, b, tc.args...), tc.contains, nil)
			assert.Equal(t, tc.wantSets, b.sets)
		})
	}
}

func sampleSIRecommendation() *api.SelfImproveRecommendation {
	return &api.SelfImproveRecommendation{
		Target: "habits", Mode: "harness",
		CodingModel: "gpt-5-mini", ExpandModel: "gpt-5", JudgeModel: "gpt-5.4",
		EstExpandUSD: 0.40, EstJudgeUSD: 0.20, EstEvalUSD: 0.60, EstTotalUSD: 1.20,
		MaxCostUSD: 5.00, MaxNodes: 12, MaxComparisons: 6, ConsistencyTrials: 1,
		Presets: []api.SelfImprovePreset{
			{Name: "quick", MaxNodes: 6, MaxComparisons: 3, ConsistencyTrials: 1, EstCostUSD: 0.55, MaxCostUSD: 2.00},
			{Name: "deep", MaxNodes: 20, MaxComparisons: 8, ConsistencyTrials: 2, EstCostUSD: 3.10, MaxCostUSD: 10.00},
		},
		Warnings: []string{"unpriced judge model"},
		Command:  "/si run habits budget 5.00",
	}
}

func TestCmdSI_Recommend(t *testing.T) {
	tests := []struct {
		name        string
		setup       func() *siBackend
		args        []string
		contains    []string
		wantSession string
	}{
		{"invalid args prints usage", func() *siBackend { return &siBackend{session: true} }, []string{"recommend", "budget", "-1"}, []string{"Usage: /si"}, ""},
		{"recommend RPC error", func() *siBackend { return &siBackend{session: true, recommendErr: errors.New("pricing missing")} }, []string{"recommend", "habits"}, []string{"SIFT error: pricing missing"}, "s1"},
		{
			name: "recommend with presets and warnings and active session",
			setup: func() *siBackend {
				return &siBackend{session: true, sessionID: "sess-42", rec: sampleSIRecommendation()}
			},
			args:        []string{"recommend", "habits"},
			contains:    []string{"SIFT Recommendation", "gpt-5.4", "$1.20", "preset quick: nodes 6, comparisons 3, trials 1, est $0.55 (cap $2.00)", "preset deep: nodes 20, comparisons 8, trials 2, est $3.10 (cap $10.00)", "Warning: unpriced judge model", "Run: /si run habits budget 5.00"},
			wantSession: "sess-42",
		},
		{"recommend without active session", func() *siBackend { return &siBackend{session: false} }, []string{"recommend", "habits"}, []string{"$1.20", "gpt-5.4"}, ""},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			b := tc.setup()
			assertOutput(t, runSI(t, b, tc.args...), tc.contains, nil)
			assert.Equal(t, tc.wantSession, b.lastRecReq.SessionID)
		})
	}
}

func sampleSIProgressRuns() []api.SelfImproveRun {
	return []api.SelfImproveRun{
		{RunID: "si-run-1", Status: "running", BestNodeID: 99, Nodes: []api.SelfImproveNode{{ID: 0, Accuracy: 0.5}}, Cost: api.SelfImproveCost{TotalUSD: 0.10, MaxCostUSD: 5.0}},
		{RunID: "si-run-1", Status: "running", BestNodeID: 1, Nodes: []api.SelfImproveNode{{ID: 0, Accuracy: 0.4}, {ID: 1, Accuracy: 0.8}}, Cost: api.SelfImproveCost{TotalUSD: 0.25, MaxCostUSD: 5.0}},
	}
}

func TestCmdSI_Run(t *testing.T) {
	tests := []struct {
		name        string
		setup       func() *siBackend
		args        []string
		contains    []string
		wantSession string
	}{
		{"invalid args prints usage", func() *siBackend { return &siBackend{session: true} }, []string{"run", "nodes", "0"}, []string{"Usage: /si"}, ""},
		{"recommend RPC error stops before start", func() *siBackend { return &siBackend{session: true, recommendErr: errors.New("no model configured")} }, []string{"run", "habits"}, []string{"SIFT error: no model configured"}, "s1"},
		{"start RPC error", func() *siBackend { return &siBackend{session: true, startErr: errors.New("budget exceeded")} }, []string{"run", "habits"}, []string{"Starting SIFT", "SIFT error: budget exceeded"}, "s1"},
		{
			name: "run with progress updates and active session",
			setup: func() *siBackend {
				return &siBackend{session: true, sessionID: "sess-run", progressRuns: sampleSIProgressRuns()}
			},
			args:        []string{"run", "habits", "trials", "2", "targets", "4"},
			contains:    []string{"Starting SIFT", "SIFT si-run-1: running", "0.0%", "80.0%", "SIFT si-run-1 completed: best accuracy node #1, judge #1 node #1"},
			wantSession: "sess-run",
		},
		{"run without active session", func() *siBackend { return &siBackend{session: false} }, []string{"run", "habits"}, []string{"Starting SIFT", "si-run-1"}, ""},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			b := tc.setup()
			assertOutput(t, runSI(t, b, tc.args...), tc.contains, nil)
			assert.Equal(t, tc.wantSession, b.lastRecReq.SessionID)
		})
	}
}

func TestCmdSI_Stop(t *testing.T) {
	tests := []struct {
		name      string
		setup     func() *siBackend
		args      []string
		contains  []string
		wantRunID string
	}{
		{"stop with run ID", func() *siBackend { return &siBackend{} }, []string{"stop", "si-run-1"}, []string{"Stopped SIFT run si-run-1 (stopped)"}, "si-run-1"},
		{"stop without run ID", func() *siBackend { return &siBackend{} }, []string{"stop"}, []string{"Stopped SIFT run  (stopped)"}, ""},
		{"stop RPC error", func() *siBackend { return &siBackend{stopErr: errors.New("not running")} }, []string{"stop", "si-run-9"}, []string{"SIFT error: not running"}, "si-run-9"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			b := tc.setup()
			assertOutput(t, runSI(t, b, tc.args...), tc.contains, nil)
			assert.Equal(t, tc.wantRunID, b.lastStopRunID)
		})
	}
}

func TestCmdSI_Results(t *testing.T) {
	sampleRuns := []api.SelfImproveRun{
		{
			RunID: "si-run-1", Target: "habits", Mode: "harness", Status: "completed", BestNodeID: 1,
			Cost:  api.SelfImproveCost{TotalUSD: 0.25, MaxCostUSD: 5.0},
			Nodes: []api.SelfImproveNode{{ID: 0, Summary: "root", Accuracy: 0.4}, {ID: 1, ParentID: 0, Summary: "fix", Accuracy: 0.8, BTScore: 1.5, Visits: 3}},
		},
		{
			RunID: "si-run-2", Target: "poly", Mode: "code", Status: "stopped", BestNodeID: 0,
			Cost:  api.SelfImproveCost{TotalUSD: 1.00, MaxCostUSD: 4.0},
			Nodes: []api.SelfImproveNode{{ID: 0, Summary: "baseline", Accuracy: 0.6}},
		},
	}

	tests := []struct {
		name        string
		setup       func() *siBackend
		args        []string
		contains    []string
		notContains []string
	}{
		{"list RPC error", func() *siBackend { return &siBackend{listErr: errors.New("db closed")} }, []string{"results"}, []string{"SIFT error: db closed"}, nil},
		{"no runs recorded", func() *siBackend { return &siBackend{} }, []string{"results"}, []string{"No SIFT runs"}, nil},
		{"all runs rendered without filter", func() *siBackend { return &siBackend{runs: sampleRuns} }, []string{"results"}, []string{"si-run-1", "node #1", "si-run-2", "baseline"}, nil},
		{"filtered to matching run ID", func() *siBackend { return &siBackend{runs: sampleRuns} }, []string{"results", "si-run-1"}, []string{"si-run-1", "node #1", "visits 3"}, []string{"si-run-2"}},
		{"non-matching run ID prints no runs", func() *siBackend { return &siBackend{runs: sampleRuns} }, []string{"results", "si-run-missing"}, []string{"No SIFT runs"}, []string{"si-run-1", "si-run-2"}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assertOutput(t, runSI(t, tc.setup(), tc.args...), tc.contains, tc.notContains)
		})
	}
}

func TestCmdSI_Diff(t *testing.T) {
	tests := []struct {
		name       string
		setup      func() *siBackend
		args       []string
		contains   []string
		wantRunID  string
		wantNodeID int
	}{
		{"default args", func() *siBackend { return &siBackend{} }, []string{"diff"}, []string{"Diff for run si-run-1", "+rule"}, "", -1},
		{"numeric node ID", func() *siBackend { return &siBackend{} }, []string{"diff", "1"}, []string{"node #1", "+rule"}, "", 1},
		{"run ID and hash-prefixed node ID with extra token ignored", func() *siBackend { return &siBackend{} }, []string{"diff", "si-run-7", "ignored", "#2"}, []string{"node #2", "+rule"}, "si-run-7", 2},
		{"empty diff message", func() *siBackend { return &siBackend{} }, []string{"diff", "9"}, []string{"Node #9 has no file diff"}, "", 9},
		{"diff RPC error", func() *siBackend { return &siBackend{diffErr: errors.New("branch gone")} }, []string{"diff", "si-run-1", "3"}, []string{"SIFT error: branch gone"}, "si-run-1", 3},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			b := tc.setup()
			assertOutput(t, runSI(t, b, tc.args...), tc.contains, nil)
			assert.Equal(t, tc.wantRunID, b.lastDiffRunID)
			assert.Equal(t, tc.wantNodeID, b.lastDiffNodeID)
		})
	}
}

func TestCmdSI_Apply(t *testing.T) {
	tests := []struct {
		name        string
		setup       func() *siBackend
		args        []string
		contains    []string
		wantRunID   string
		wantNodeID  int
		wantApplied int
	}{
		{"missing node ID prints usage", func() *siBackend { return &siBackend{} }, []string{"apply"}, []string{"Specify a candidate node ID"}, "", 0, 0},
		{"run ID only without node ID prints usage", func() *siBackend { return &siBackend{} }, []string{"apply", "si-run-1"}, []string{"Specify a candidate node ID"}, "", 0, 0},
		{"negative node ID prints usage", func() *siBackend { return &siBackend{} }, []string{"apply", "-1"}, []string{"Specify a candidate node ID"}, "", 0, 0},
		{"apply node ID only", func() *siBackend { return &siBackend{} }, []string{"apply", "3"}, []string{"Applied node #3 (.agents/AGENTS.md)"}, "", 3, 3},
		{"apply run ID and hash-prefixed node ID with extra arg ignored", func() *siBackend { return &siBackend{} }, []string{"apply", "si-run-2", "extra", "#4"}, []string{"Applied node #4 (.agents/AGENTS.md)"}, "si-run-2", 4, 4},
		{"apply RPC error", func() *siBackend { return &siBackend{applyErr: errors.New("dirty worktree")} }, []string{"apply", "si-run-2", "5"}, []string{"SIFT error: dirty worktree"}, "si-run-2", 5, 0},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			b := tc.setup()
			assertOutput(t, runSI(t, b, tc.args...), tc.contains, nil)
			require.Equal(t, tc.wantApplied, b.applied)
			assert.Equal(t, tc.wantRunID, b.lastApplyRunID)
			assert.Equal(t, tc.wantNodeID, b.lastApplyNodeID)
		})
	}
}
