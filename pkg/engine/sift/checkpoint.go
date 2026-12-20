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
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/retail-cortex/blitz/pkg/atomicfile"
)

// RunStatus describes the lifecycle state of a SIFT run.
type RunStatus string

const (
	// StatusRunning indicates the SIFT loop is actively executing.
	StatusRunning RunStatus = "running"
	// StatusCompleted indicates the SIFT run finished (node target or budget/time cap).
	StatusCompleted RunStatus = "completed"
	// StatusStopped indicates the SIFT run was cancelled by the user or daemon.
	StatusStopped RunStatus = "stopped"
	// StatusFailed indicates the SIFT run terminated due to a fatal setup/eval error.
	StatusFailed RunStatus = "failed"
)

// Structured SIFT progress phases emitted during run execution
// (Implements: SIFTU-02).
const (
	ProgressSynthesizing  = "synthesizing"
	ProgressExpanding     = "expanding"
	ProgressEasyGate      = "easy_gate"
	ProgressJudging       = "judging"
	ProgressEvaluating    = "evaluating"
	ProgressCheckpointed  = "checkpointed"
	ProgressCompleted     = "completed"
	ProgressStopped       = "stopped"
	ProgressBudgetReached = "budget_reached"
)

// ProgressEvent captures structured phase progress for a SIFT run snapshot
// (Implements: SIFTU-02).
type ProgressEvent struct {
	Phase             string  `json:"phase,omitempty"`
	ActiveNodes       int     `json:"active_nodes,omitempty"`
	ElapsedSeconds    float64 `json:"elapsed_seconds,omitempty"`
	LatestNodeSummary string  `json:"latest_node_summary,omitempty"`
}

// Checkpoint stores full resumable/inspectable SIFT run state on disk
// (Implements: SIFT-03, SIFTU-02).
type Checkpoint struct {
	RunID       string         `json:"run_id"`
	Workspace   string         `json:"workspace"`
	Target      string         `json:"target"`
	Mode        string         `json:"mode"`
	Status      RunStatus      `json:"status"`
	StopReason  string         `json:"stop_reason,omitempty"`
	Settings    Settings       `json:"settings"`
	AllowPaths  []string       `json:"allow_paths,omitempty"`
	BestNodeID  int            `json:"best_node_id"`
	JudgeBestID int            `json:"judge_best_id"`
	Nodes       []Node         `json:"nodes"`
	Wins        [][]float64    `json:"wins"`
	Cost        CostSnapshot   `json:"cost"`
	Progress    *ProgressEvent `json:"progress,omitempty"`
	CreatedAt   time.Time      `json:"created_at"`
	UpdatedAt   time.Time      `json:"updated_at"`
}

// SaveCheckpoint writes cp atomically to dir/<runID>/checkpoint.json.
func SaveCheckpoint(dir string, cp Checkpoint) error {
	if dir == "" || cp.RunID == "" {
		return nil
	}
	cp.UpdatedAt = time.Now().UTC()
	if cp.CreatedAt.IsZero() {
		cp.CreatedAt = cp.UpdatedAt
	}
	path := filepath.Join(dir, cp.RunID, "checkpoint.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create sift checkpoint dir: %w", err)
	}
	data, err := json.MarshalIndent(cp, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.Write(path, data, 0o600)
}

// LoadCheckpoint reads dir/<runID>/checkpoint.json.
func LoadCheckpoint(dir, runID string) (Checkpoint, error) {
	path := filepath.Join(dir, runID, "checkpoint.json")
	data, err := os.ReadFile(path)
	if err != nil {
		return Checkpoint{}, err
	}
	var cp Checkpoint
	if err := json.Unmarshal(data, &cp); err != nil {
		return Checkpoint{}, err
	}
	return cp, nil
}

// ListCheckpoints returns saved checkpoints under dir, newest first.
func ListCheckpoints(dir string) ([]Checkpoint, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []Checkpoint
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if cp, err := LoadCheckpoint(dir, e.Name()); err == nil {
			out = append(out, cp)
		}
	}
	slices.SortFunc(out, func(a, b Checkpoint) int {
		if b.UpdatedAt.After(a.UpdatedAt) {
			return 1
		}
		if a.UpdatedAt.After(b.UpdatedAt) {
			return -1
		}
		return 0
	})
	return out, nil
}
