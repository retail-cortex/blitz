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
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func DefaultTestConfig() config.SelfImproveConfig {
	return config.SelfImproveConfig{MaxCostUSD: 5.0, MaxNodes: 12, MaxComparisons: 6, ConsistencyTrials: 1, MaxWallTime: "30m"}
}

func TestCheckpointSaveAndLoadEdgeCases(t *testing.T) {
	t.Run("SaveCheckpoint empty dir or runID is no-op", func(t *testing.T) {
		require.NoError(t, SaveCheckpoint("", Checkpoint{RunID: "r1"}))
		require.NoError(t, SaveCheckpoint(t.TempDir(), Checkpoint{RunID: ""}))
	})

	t.Run("SaveCheckpoint sets CreatedAt when zero", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, SaveCheckpoint(dir, Checkpoint{RunID: "r1", Status: StatusCompleted}))
		loaded, err := LoadCheckpoint(dir, "r1")
		require.NoError(t, err)
		assert.False(t, loaded.CreatedAt.IsZero())
		assert.False(t, loaded.UpdatedAt.IsZero())
	})

	t.Run("SaveCheckpoint errors on file-as-dir and unmarshalable NaN", func(t *testing.T) {
		blocker := filepath.Join(t.TempDir(), "not-a-dir")
		require.NoError(t, os.WriteFile(blocker, []byte("x"), 0o600))
		err := SaveCheckpoint(blocker, Checkpoint{RunID: "r1"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "create sift checkpoint dir")

		badCP := Checkpoint{RunID: "nan-run", Cost: CostSnapshot{TotalUSD: math.NaN()}}
		require.Error(t, SaveCheckpoint(t.TempDir(), badCP))
	})

	t.Run("LoadCheckpoint errors on missing and invalid JSON", func(t *testing.T) {
		dir := t.TempDir()
		_, err := LoadCheckpoint(dir, "does-not-exist")
		require.Error(t, err)

		badDir := filepath.Join(dir, "corrupt")
		require.NoError(t, os.MkdirAll(badDir, 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(badDir, "checkpoint.json"), []byte("{bad"), 0o600))
		_, err = LoadCheckpoint(dir, "corrupt")
		require.Error(t, err)
	})
}

func TestListCheckpointsEdgeCases(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "absent")
	list, err := ListCheckpoints(missing)
	require.NoError(t, err)
	assert.Nil(t, list)

	blocker := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(blocker, []byte("x"), 0o600))
	_, err = ListCheckpoints(blocker)
	require.Error(t, err)

	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("hi"), 0o600))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "broken"), 0o700))

	t1 := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	t3 := time.Date(2026, 1, 1, 11, 0, 0, 0, time.UTC)
	writeCP := func(id string, updated time.Time) {
		t.Helper()
		p := filepath.Join(dir, id)
		require.NoError(t, os.MkdirAll(p, 0o700))
		data, merr := json.Marshal(Checkpoint{RunID: id, UpdatedAt: updated})
		require.NoError(t, merr)
		require.NoError(t, os.WriteFile(filepath.Join(p, "checkpoint.json"), data, 0o600))
	}
	writeCP("run-a-old", t1)
	writeCP("run-b-new", t2)
	writeCP("run-c-mid1", t3)
	writeCP("run-d-mid2", t3)

	got, err := ListCheckpoints(dir)
	require.NoError(t, err)
	require.Len(t, got, 4)
	assert.Equal(t, "run-b-new", got[0].RunID)
	assert.Equal(t, "run-a-old", got[3].RunID)
}

func TestSettingsCloneResolveAndHelpers(t *testing.T) {
	empty := Settings{}
	emptyClone := empty.Clone()
	assert.Nil(t, emptyClone.Enabled)
	assert.Nil(t, emptyClone.Nudge)
	assert.Nil(t, emptyClone.UseSkillRubrics)
	assert.Nil(t, emptyClone.AllowUnpriced)
	assert.False(t, empty.IsEnabled())
	assert.True(t, empty.NudgeEnabled())
	assert.True(t, empty.UseSkillRubricsEnabled())
	assert.False(t, empty.AllowUnpricedModels())
	assert.Equal(t, 30*time.Minute, empty.WallDuration())

	en, nu, rub, unp := true, false, false, true
	orig := Settings{
		Enabled:           &en,
		Nudge:             &nu,
		UseSkillRubrics:   &rub,
		AllowUnpriced:     &unp,
		MaxCostUSD:        7.5,
		ConsistencyTrials: 3,
		MaxWallTime:       "invalid",
	}
	cp := orig.Clone()
	assert.True(t, cp.IsEnabled())
	assert.False(t, cp.NudgeEnabled())
	assert.False(t, cp.UseSkillRubricsEnabled())
	assert.True(t, cp.AllowUnpricedModels())
	assert.Equal(t, 30*time.Minute, cp.WallDuration())

	*orig.Enabled = false
	assert.True(t, cp.IsEnabled())

	resolved := orig.Resolve(DefaultTestConfig())
	assert.False(t, resolved.IsEnabled())
	assert.False(t, resolved.NudgeEnabled())
	assert.False(t, resolved.UseSkillRubricsEnabled())
	assert.True(t, resolved.AllowUnpricedModels())
	assert.InDelta(t, 7.5, resolved.MaxCostUSD, 1e-6)
	assert.Equal(t, 3, resolved.ConsistencyTrials)
	assert.Equal(t, "30m", resolved.MaxWallTime)

	presets := Presets(0)
	require.Len(t, presets, 3)
	assert.InDelta(t, config.DefaultSelfImproveMaxCostUSD, presets[1].MaxCostUSD, 1e-6)
	assert.InDelta(t, 1.50, presets[0].MaxCostUSD, 1e-6)
}

func TestBestNodeIDs(t *testing.T) {
	cases := []struct {
		name      string
		nodes     []Node
		wantAcc   int
		wantJudge int
	}{
		{name: "empty slice", nodes: nil, wantAcc: 0, wantJudge: 0},
		{name: "all failed gate", nodes: []Node{{ID: 0, FailedGate: true}, {ID: 1, FailedGate: true}}, wantAcc: 0, wantJudge: 0},
		{
			name: "evalDone beats unevaluated in both orders",
			nodes: []Node{
				{ID: 0, EvalDone: false, Accuracy: 0.99, BTScore: 1.0},
				{ID: 1, EvalDone: true, Accuracy: 0.50, BTScore: 2.0},
				{ID: 2, EvalDone: false, Accuracy: 0.99, BTScore: 0.5},
			},
			wantAcc:   1,
			wantJudge: 1,
		},
		{
			name: "accuracy ties break by BTScore then ID; BT ties break by Accuracy then ID",
			nodes: []Node{
				{ID: 2, EvalDone: true, Accuracy: 0.80, BTScore: 1.5},
				{ID: 1, EvalDone: true, Accuracy: 0.80, BTScore: 1.5},
				{ID: 3, EvalDone: true, Accuracy: 0.70, BTScore: 1.5},
			},
			wantAcc:   1,
			wantJudge: 1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			accID, judgeID := bestNodeIDs(tc.nodes)
			assert.Equal(t, tc.wantAcc, accID)
			assert.Equal(t, tc.wantJudge, judgeID)
		})
	}
}
