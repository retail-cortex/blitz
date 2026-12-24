// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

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

func TestDeleteCheckpoint(t *testing.T) {
	t.Run("valid delete removes only target run directory", func(t *testing.T) {
		storageDir := t.TempDir()
		storeID := "ws-abc123"
		runsDir := filepath.Join(storageDir, "sift", storeID, "runs")
		require.NoError(t, SaveCheckpoint(runsDir, Checkpoint{RunID: "si-del-1", Status: StatusCompleted}))
		require.NoError(t, SaveCheckpoint(runsDir, Checkpoint{RunID: "si-keep-2", Status: StatusCompleted}))
		require.NoError(t, os.WriteFile(filepath.Join(runsDir, "si-del-1", "extra.log"), []byte("log"), 0o600))

		require.NoError(t, DeleteCheckpoint(storageDir, storeID, "si-del-1"))

		assert.NoDirExists(t, filepath.Join(runsDir, "si-del-1"))
		assert.DirExists(t, filepath.Join(runsDir, "si-keep-2"))
		_, err := LoadCheckpoint(runsDir, "si-keep-2")
		require.NoError(t, err)
	})

	t.Run("missing run returns os.ErrNotExist", func(t *testing.T) {
		storageDir := t.TempDir()
		err := DeleteCheckpoint(storageDir, "ws-abc123", "si-does-not-exist")
		require.Error(t, err)
		assert.ErrorIs(t, err, os.ErrNotExist)
		assert.True(t, os.IsNotExist(err))
	})

	t.Run("rejects symlink and non-directory target", func(t *testing.T) {
		storageDir := t.TempDir()
		storeID := "ws-abc123"
		runsDir := filepath.Join(storageDir, "sift", storeID, "runs")
		require.NoError(t, os.MkdirAll(runsDir, 0o700))

		outside := t.TempDir()
		require.NoError(t, os.Symlink(outside, filepath.Join(runsDir, "si-link")))
		err := DeleteCheckpoint(storageDir, storeID, "si-link")
		require.Error(t, err)
		assert.ErrorIs(t, err, ErrInvalidRunID)
		assert.DirExists(t, outside)

		require.NoError(t, os.WriteFile(filepath.Join(runsDir, "si-file"), []byte("x"), 0o600))
		err = DeleteCheckpoint(storageDir, storeID, "si-file")
		require.Error(t, err)
		assert.ErrorIs(t, err, ErrInvalidRunID)
		assert.FileExists(t, filepath.Join(runsDir, "si-file"))
	})

	storageDir := t.TempDir()
	invalidCases := []struct {
		name       string
		storageDir string
		storeID    string
		runID      string
	}{
		{name: "empty storageDir", storageDir: "", storeID: "ws-1", runID: "si-1"},
		{name: "whitespace storageDir", storageDir: "   ", storeID: "ws-1", runID: "si-1"},
		{name: "empty storeID", storageDir: storageDir, storeID: "", runID: "si-1"},
		{name: "traversal storeID", storageDir: storageDir, storeID: "../escape", runID: "si-1"},
		{name: "empty runID", storageDir: storageDir, storeID: "ws-1", runID: ""},
		{name: "whitespace runID", storageDir: storageDir, storeID: "ws-1", runID: "   "},
		{name: "padded runID", storageDir: storageDir, storeID: "ws-1", runID: " si-1"},
		{name: "dot runID", storageDir: storageDir, storeID: "ws-1", runID: "."},
		{name: "dotdot runID", storageDir: storageDir, storeID: "ws-1", runID: ".."},
		{name: "forward slash traversal", storageDir: storageDir, storeID: "ws-1", runID: "../other"},
		{name: "nested forward slash", storageDir: storageDir, storeID: "ws-1", runID: "a/b"},
		{name: "backslash traversal", storageDir: storageDir, storeID: "ws-1", runID: `..\other`},
		{name: "nested backslash", storageDir: storageDir, storeID: "ws-1", runID: `a\b`},
		{name: "absolute path", storageDir: storageDir, storeID: "ws-1", runID: "/tmp/si-1"},
		{name: "nul byte", storageDir: storageDir, storeID: "ws-1", runID: "si-1\x00x"},
	}

	for _, tc := range invalidCases {
		t.Run("rejects "+tc.name, func(t *testing.T) {
			err := DeleteCheckpoint(tc.storageDir, tc.storeID, tc.runID)
			require.Error(t, err)
			assert.ErrorIs(t, err, ErrInvalidRunID)
		})
	}
}
