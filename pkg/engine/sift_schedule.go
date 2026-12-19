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
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/atomicfile"
	"github.com/retail-cortex/blitz/pkg/engine/harness"
	"github.com/retail-cortex/blitz/pkg/engine/memory"
	"github.com/retail-cortex/blitz/pkg/engine/sift"
	"github.com/retail-cortex/blitz/pkg/engine/workers"
)

// detectWorkspaceStack inspects root for language/build markers without deep walks.
func (w *Workspace) detectWorkspaceStack() []string {
	dir := w.Dir()
	checks := []struct {
		file  string
		label string
	}{
		{"go.mod", "go"},
		{"MODULE.bazel", "bazel"},
		{"BUILD.bazel", "bazel"},
		{"package.json", "typescript"},
		{"tsconfig.json", "typescript"},
		{"pyproject.toml", "python"},
		{"requirements.txt", "python"},
		{"Cargo.toml", "rust"},
	}
	var stack []string
	for _, c := range checks {
		if _, err := os.Stat(filepath.Join(dir, c.file)); err == nil && !slices.Contains(stack, c.label) {
			stack = append(stack, c.label)
		}
	}
	return stack
}

// buildHabitProfile deterministically gathers workspace stack, remember
// preferences, .agents/EXPERIENCE.md, and patterned HarnessEvidence including
// repeated /tiers verify code-review findings (Implements: SIFT-06, SIFT-08).
func (w *Workspace) buildHabitProfile() sift.HabitProfile {
	var prefs []string
	if notes, err := memory.Notes(memory.NotesDir(w.Dir())); err == nil {
		for _, n := range notes {
			if n.Kind == memory.NotePreference || n.Kind == memory.NoteCorrection {
				prefs = append(prefs, fmt.Sprintf("[%s] %s", n.Kind, n.Text))
			}
		}
	}
	var exp string
	if data, err := os.ReadFile(filepath.Join(w.Dir(), ".agents", "EXPERIENCE.md")); err == nil {
		exp = string(data)
	}
	return sift.BuildHabitProfile(sift.HabitInputs{
		Stack:       w.detectWorkspaceStack(),
		Preferences: prefs,
		Experience:  exp,
		Evidence:    w.HarnessEvidence(w.reflectSince()),
	})
}

type siftState struct {
	LastScheduled time.Time `json:"last_scheduled,omitzero"`
	Skipped       string    `json:"skipped,omitempty"`
	LastCost      float64   `json:"last_cost,omitempty"`
	Nudged        time.Time `json:"nudged,omitzero"`
	Snoozed       time.Time `json:"snoozed,omitzero"`
}

func (w *Workspace) siftStatePath() string {
	return filepath.Join(w.StorageDir(), "sift", w.storeID()+".json")
}

func (w *Workspace) siftState() siftState {
	var st siftState
	if data, err := os.ReadFile(w.siftStatePath()); err == nil {
		_ = json.Unmarshal(data, &st)
	}
	return st
}

func (w *Workspace) updateSiftState(change func(*siftState)) {
	harnessStateMu.Lock()
	defer harnessStateMu.Unlock()
	st := w.siftState()
	change(&st)
	data, _ := json.Marshal(st)
	_ = atomicfile.MkdirWrite(w.siftStatePath(), data, 0o700, 0o644)
}

// offerSelfImprove emits a throttled, zero-spend post-turn /si run nudge with
// recommended models and budget when /si is enabled with nudges on and
// repeated failures, corrections, or verifyDiff findings occur (Implements: SIFT-14).
func (w *Workspace) offerSelfImprove(sessionID string, on func(api.Event), now time.Time) {
	if !w.canOfferSelfImprove(sessionID, on, now) {
		return
	}
	ev := w.HarnessEvidence(w.reflectSince())
	threshold := max(1, w.siftConfig().Harness.ReflectThreshold)
	if ev.NoAudit || ev.Score() < threshold {
		return
	}
	rec, err := w.RecommendSelfImprove(context.Background(), api.SelfImproveRecommendRequest{
		SessionID: sessionID,
		Target:    "habits",
	})
	if err != nil {
		return
	}
	say := false
	w.updateSiftState(func(s *siftState) {
		if say = now.Sub(s.Nudged) >= reflectNudgeEvery && !now.Before(s.Snoozed); say {
			s.Nudged = now
		}
	})
	if say {
		on(api.Event{SelfImprove: &api.SelfImproveDue{
			Target:      rec.Target,
			Reason:      siftNudgeReason(ev),
			Patterns:    ev.Patterns(),
			CodingModel: rec.CodingModel,
			ExpandModel: rec.ExpandModel,
			JudgeModel:  rec.JudgeModel,
			EstCostUSD:  rec.EstTotalUSD,
			MaxCostUSD:  rec.MaxCostUSD,
			Command:     rec.Command,
		}})
	}
}

func (w *Workspace) canOfferSelfImprove(sessionID string, on func(api.Event), now time.Time) bool {
	if on == nil || sessionID == "" {
		return false
	}
	si, err := w.SessionSelfImprove(context.Background(), sessionID)
	if err != nil || !si.Enabled || !si.Nudge {
		return false
	}
	st := w.siftState()
	if now.Before(st.Snoozed) || now.Sub(st.Nudged) < reflectNudgeEvery {
		return false
	}
	w.evidenceMu.Lock()
	recent := now.Sub(w.siftChecked) < reflectRecheck
	if !recent {
		w.siftChecked = now
	}
	w.evidenceMu.Unlock()
	return !recent
}

func siftNudgeReason(ev harness.Evidence) string {
	for _, it := range ev.Items {
		if it.Patterned() && it.Kind == harness.Review {
			return fmt.Sprintf("%d recurring patterns including %dx verify_diff review findings", ev.Patterns(), it.Count)
		}
	}
	return fmt.Sprintf("%d recurring patterns (score %d)", ev.Patterns(), ev.Score())
}

// SnoozeSelfImprove holds off post-turn /si nudges for a week (Implements: SIFT-14).
func (w *Workspace) SnoozeSelfImprove(now time.Time) {
	w.updateSiftState(func(st *siftState) { st.Snoozed = now.Add(reflectSnooze) })
}

// SelfImproveDue reports whether user-configured [self_improve] schedule is due.
func (w *Workspace) SelfImproveDue(now time.Time) bool {
	cfg := w.siftBase()
	if !cfg.Enabled {
		return false
	}
	s := strings.TrimSpace(cfg.Schedule)
	if s == "" || strings.EqualFold(s, "off") {
		return false
	}
	sched, err := workers.ParseSchedule(s, "")
	if err != nil {
		why := "self_improve.schedule can't be read: " + err.Error()
		if w.siftState().Skipped != why {
			w.updateSiftState(func(st *siftState) { st.Skipped = why })
		}
		return false
	}
	st := w.siftState()
	if st.LastScheduled.IsZero() {
		w.updateSiftState(func(s *siftState) { s.LastScheduled = now })
		return false
	}
	return !sched.Next(st.LastScheduled).After(now)
}

// ScheduledSelfImprove executes a budget-capped SIFT run if enabled and new
// patterned failures exist since the previous scheduled run (Implements: SIFT-03, SIFT-09).
func (w *Workspace) ScheduledSelfImprove(ctx context.Context) error {
	start := time.Now()
	ev := w.HarnessEvidence(w.reflectSince())
	last := w.siftState().LastScheduled
	skip := ""
	switch {
	case !w.siftBase().Enabled:
		skip = "self_improve is disabled"
	case ev.NoAudit:
		skip = "the audit log is off"
	case !slices.ContainsFunc(ev.Items, func(it harness.Item) bool { return it.Patterned() && it.Last.After(last) }):
		skip = "nothing new to improve since the last scheduled SIFT run"
	}
	if skip != "" {
		w.updateSiftState(func(st *siftState) { st.LastScheduled, st.Skipped = start, skip })
		return nil
	}
	res, err := w.StartSelfImprove(ctx, api.SelfImproveStartRequest{Target: "habits", Mode: sift.ModeHarness}, nil)
	w.updateSiftState(func(st *siftState) {
		st.LastScheduled, st.LastCost, st.Skipped = start, res.Cost.TotalUSD, ""
		if err != nil {
			st.Skipped = "it stopped: " + err.Error()
		}
	})
	return err
}
