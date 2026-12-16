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
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/retail-cortex/blitz/pkg/engine/harness"
	"github.com/retail-cortex/blitz/pkg/engine/memory"
	"github.com/retail-cortex/blitz/pkg/engine/runtime"
	"github.com/retail-cortex/blitz/pkg/engine/session"
	"github.com/retail-cortex/blitz/pkg/engine/tiers"
	"github.com/retail-cortex/blitz/pkg/textutil"
	"google.golang.org/adk/v2/model"
)

// Automatic cross-session knowledge distillation (.agents/specs/012 MEM-01..03):
// extracts durable workspace facts and user preferences asynchronously at
// session end and compaction, deduplicates them against existing remember notes
// and .agents/EXPERIENCE.md, and queues them as human-gated proposals in
// harnessState.Proposals without ever silently modifying .agents/EXPERIENCE.md.
const (
	// minCompactDistillMessages is the minimum transcript length worth
	// distilling on compaction (at least one completed exchange).
	minCompactDistillMessages = 2
	// maxDistillInput bounds the transcript sent to the distiller model.
	maxDistillInput = 32 << 10
	// maxDistillExisting bounds existing notes/experience/proposals included
	// in the distiller prompt so the model skips known facts up front.
	maxDistillExisting = 8 << 10
	// maxPendingProposals bounds queued proposals waiting for /reflect.
	maxPendingProposals = 20
	// distillTimeout bounds one background distillation call.
	distillTimeout = 90 * time.Second
)

const distillInstruction = `You extract durable, reusable knowledge from a conversation between a user and their coding agent, to propose as additions to .agents/EXPERIENCE.md.

Extract ONLY facts, architectural constraints, build/test commands, environment quirks, or user preferences that will remain useful in future sessions.
Do NOT extract transient task status, one-off bug details, secrets, keys, passwords, tokens, or anything already covered by the existing notes, experience entries, or pending proposals provided.
If nothing durable and new was discovered, return {"items": []}.

Reply with JSON only, no markdown fences or commentary:
{"items": [{"section": "this_project|how_to_work", "kind": "fact|preference|correction", "text": "one concise actionable sentence"}]}

Use "this_project" for repository-specific facts, commands, conventions, and user preferences; use "how_to_work" for general engineering habits that hold across projects. At most 5 items.`

// hasDistillTarget reports whether the workspace has a harness instructions or
// experience file (.agents/AGENTS.md or .agents/EXPERIENCE.md) that
// human-gated /reflect proposals apply to (Implements: MEM-02).
func (w *Workspace) hasDistillTarget() bool {
	if w.hasProjectInstructions() {
		return true
	}
	info, err := os.Stat(filepath.Join(w.Dir(), ".agents", "EXPERIENCE.md"))
	return err == nil && info.Mode().IsRegular()
}

// onCompacted hooks runtime compaction into the background knowledge distiller
// without blocking the interactive turn (Implements: MEM-01).
func (w *Workspace) onCompacted(sessionID, reason string) {
	w.distillLater(sessionID, "compact:"+reason)
}

// distillLater schedules asynchronous knowledge distillation for session id on
// the workspace background WorkGroup (w.bg), deduplicating concurrent requests
// for the same session and stopping cleanly when the workspace closes
// (Implements: MEM-01, MEM-03).
func (w *Workspace) distillLater(id, reason string) {
	if id == "" || w.bgCtx == nil || w.bgCtx.Err() != nil {
		return
	}
	if !w.settings().Memory.AutoOn() || !w.hasDistillTarget() {
		return
	}
	w.hookCtxMu.Lock()
	if w.distillQueued == nil {
		w.distillQueued = map[string]bool{}
	}
	if w.distillQueued[id] {
		w.hookCtxMu.Unlock()
		return
	}
	w.distillQueued[id] = true
	w.hookCtxMu.Unlock()

	w.bg.Go("distill-knowledge", func() {
		defer func() {
			w.hookCtxMu.Lock()
			delete(w.distillQueued, id)
			w.hookCtxMu.Unlock()
		}()
		if w.bgCtx.Err() != nil {
			return
		}
		ctx, cancel := context.WithTimeout(w.bgCtx, distillTimeout)
		defer cancel()
		if _, err := w.distillSession(ctx, id, reason); err != nil && w.bgCtx.Err() == nil {
			slog.Warn("distilling session knowledge", "workspace", w.Dir(), "session", id, "reason", reason, "error", err)
		}
	})
}

func (w *Workspace) distilledCount(id string) int {
	w.hookCtxMu.Lock()
	defer w.hookCtxMu.Unlock()
	return w.distillMsgs[id]
}

func (w *Workspace) setDistilledCount(id string, n int) {
	w.hookCtxMu.Lock()
	defer w.hookCtxMu.Unlock()
	if w.distillMsgs == nil {
		w.distillMsgs = map[string]int{}
	}
	if n > w.distillMsgs[id] {
		w.distillMsgs[id] = n
	}
}

// distillModel builds the model for knowledge distillation, routing to the
// lightweight tier when model tiering is enabled (Implements: MEM-01).
func (w *Workspace) distillModel(ctx context.Context, sessionID string) (model.LLM, error) {
	cfg := w.settings()
	var s tiers.Settings
	if w.storage != nil && sessionID != "" {
		if stored, err := w.storage.Tiers(sessionID); err == nil {
			s = stored
		}
	}
	ref := distillModelRef(cfg, s, w.listedModelIDs())
	return w.newModel(ctx, cfg, ref)
}

type distillInput struct {
	rec       *session.SessionRecord
	prompt    string
	notes     []string
	exp       []string
	proposals []string
}

// prepareDistillInput loads session id's undistilled transcript and existing
// workspace knowledge for deduplication (Implements: MEM-02).
func (w *Workspace) prepareDistillInput(id, reason string) (distillInput, bool, error) {
	rec, err := w.storage.Get(id) // not Load: never switch the active session
	if err != nil {
		return distillInput{}, false, err
	}
	minMsgs := minSummaryMessages
	if strings.HasPrefix(reason, "compact:") {
		minMsgs = minCompactDistillMessages
	}
	if rec == nil || !personal(rec) || len(rec.Messages) < minMsgs {
		return distillInput{}, false, nil
	}
	from := w.distilledCount(id)
	if len(rec.Messages) <= from {
		return distillInput{}, false, nil
	}
	transcript := buildDistillTranscript(rec.Messages[from:])
	if transcript == "" {
		w.setDistilledCount(id, len(rec.Messages))
		return distillInput{}, false, nil
	}
	notes := w.existingNoteTexts()
	exp := w.existingExperienceEntries()
	proposals := w.harnessState().Proposals
	return distillInput{
		rec:       rec,
		prompt:    buildDistillPrompt(rec, reason, transcript, notes, exp, proposals),
		notes:     notes,
		exp:       exp,
		proposals: proposals,
	}, true, nil
}

// distillSession extracts durable facts and preferences from session id's
// undistilled messages, deduplicates them against existing remember notes,
// .agents/EXPERIENCE.md, and pending proposals, and queues any new proposals in
// harnessState.Proposals without modifying .agents/EXPERIENCE.md
// (Implements: MEM-01, MEM-02, MEM-03).
func (w *Workspace) distillSession(ctx context.Context, id, reason string) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	w.distillMu.Lock()
	defer w.distillMu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	in, ready, err := w.prepareDistillInput(id, reason)
	if err != nil || !ready {
		return nil, err
	}
	llm, err := w.distillModel(ctx, id)
	if err != nil {
		return nil, err
	}
	reply, served, usage, err := runtime.Ask(ctx, llm, distillInstruction, w.secretRedactor().String(in.prompt))
	if err != nil || ctx.Err() != nil {
		return nil, cmp.Or(err, ctx.Err())
	}

	items, err := harness.ParseDistilled(SecretRedactor(w.settings()).String(reply))
	if err != nil {
		return nil, err
	}
	w.setDistilledCount(id, len(in.rec.Messages))

	unique := harness.DeduplicateDistilled(items, in.notes, in.exp, in.proposals)
	proposals := formatDistilledProposals(unique, in.rec)
	added := w.mergeDistilledProposals(proposals)
	if usage != nil || added > 0 {
		slog.Info("session knowledge distilled",
			"workspace", w.Dir(),
			"session", id,
			"reason", reason,
			"model", served,
			"proposed", added,
		)
	}
	return proposals, nil
}

func formatDistilledProposals(items []harness.DistilledItem, rec *session.SessionRecord) []string {
	if len(items) == 0 {
		return nil
	}
	at := rec.UpdatedAt
	if at.IsZero() {
		at = time.Now()
	}
	proposals := make([]string, 0, len(items))
	for _, it := range items {
		proposals = append(proposals, harness.FormatDistilledProposal(it, rec.Title, at))
	}
	return proposals
}

func (w *Workspace) existingNoteTexts() []string {
	notes, err := memory.Notes(memory.NotesDir(w.Dir()))
	if err != nil {
		return nil
	}
	return memory.NoteTexts(notes)
}

func (w *Workspace) existingExperienceEntries() []string {
	data, err := os.ReadFile(filepath.Join(w.Dir(), ".agents", "EXPERIENCE.md"))
	if err != nil {
		return nil
	}
	return harness.ExperienceEntries(string(data))
}

func (w *Workspace) mergeDistilledProposals(additions []string) int {
	if len(additions) == 0 {
		return 0
	}
	added := 0
	w.updateHarnessState(func(st *harnessState) {
		merged, n := harness.MergeProposals(st.Proposals, additions, maxPendingProposals)
		if n > 0 {
			st.Proposals = merged
			st.Proposed = time.Now()
			added = n
		}
	})
	return added
}

func buildDistillTranscript(msgs []session.Message) string {
	var b strings.Builder
	for _, m := range msgs {
		text := strings.TrimSpace(m.Content)
		if m.Role == "tool" || text == "" {
			continue
		}
		who := "Agent"
		if m.Role == "user" {
			who = "User"
		}
		fmt.Fprintf(&b, "%s: %s\n\n", who, text)
	}
	out := strings.TrimSpace(b.String())
	if len(out) > maxDistillInput {
		out = "…\n" + textutil.Tail(out, maxDistillInput)
	}
	return out
}

func buildDistillPrompt(rec *session.SessionRecord, reason, transcript string, notes, experience, proposals []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Session %q (%s, trigger: %s).\n", cmp.Or(rec.Title, "untitled"), rec.UpdatedAt.Format(time.DateOnly), reason)
	var existing strings.Builder
	writeExistingSection(&existing, "Existing remember notes", notes)
	writeExistingSection(&existing, "Existing .agents/EXPERIENCE.md entries", experience)
	writeExistingSection(&existing, "Pending harness proposals", proposals)
	if existing.Len() > 0 {
		b.WriteString("\nAlready known (do not duplicate):\n")
		b.WriteString(textutil.Ellipsize(existing.String(), maxDistillExisting))
		b.WriteString("\n")
	}
	b.WriteString("\nConversation:\n")
	b.WriteString(transcript)
	return b.String()
}

func writeExistingSection(b *strings.Builder, heading string, items []string) {
	if len(items) == 0 {
		return
	}
	fmt.Fprintf(b, "### %s\n", heading)
	for _, it := range items {
		if t := strings.TrimSpace(it); t != "" {
			fmt.Fprintf(b, "- %s\n", t)
		}
	}
}
