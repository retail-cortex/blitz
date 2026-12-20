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
	"cmp"
	"container/heap"
	"context"
	"errors"
	"slices"
	"sync"
	"time"
)

const maxJudgeConcurrency = 4

type judgePair struct {
	aIdx int
	bIdx int
}

type judgeJob struct {
	aIdx   int
	bIdx   int
	tok    int64
	filesA map[string]string
	filesB map[string]string
}

type judgeOutcome struct {
	aIdx   int
	bIdx   int
	winner int
	err    error
}

func (s *siftRunState) chargeInitialUsage() (bool, error) {
	phase := cmp.Or(s.o.cfg.InitialUsagePhase, PhaseExpand)
	err := s.o.budget.RecordInitialUsage(phase, s.o.cfg.InitialUsage)
	if err == nil {
		return false, nil
	}
	return s.abortEarly(err)
}

func (s *siftRunState) evalBaseline() (bool, error) {
	if s.o.cb.EvaluateFull == nil {
		s.nodes[0].EvalDone = true
		return false, nil
	}
	tok, err := s.o.budget.Reserve(PhaseEval, s.o.cfg.EstEvalUSD, s.o.cfg.CodingPriced)
	if err != nil {
		return s.abortEarly(err)
	}
	// Emit evaluating phase before baseline evaluation (Implements: SIFTU-02).
	s.emitPhase(ProgressEvaluating, 1, s.nodes[0].Summary, false)
	out, evalErr := s.o.cb.EvaluateFull(s.runCtx, s.nodes[0])
	_ = s.o.budget.Record(tok, PhaseEval, out.Usage)
	if evalErr != nil {
		return s.abortEarly(evalErr)
	}
	s.nodes[0].Accuracy = out.Score
	s.nodes[0].RawAccuracies = out.RawScores
	s.nodes[0].EvalDone = true
	s.failureTraces[0] = out.FailureText
	return false, nil
}

func (s *siftRunState) abortEarly(err error) (bool, error) {
	s.cp.Nodes = slices.Clone(s.nodes)
	s.cp.Wins = cloneMatrix(s.wins)
	s.cp.Cost = s.o.budget.Snapshot()
	s.cp.StopReason = err.Error()
	s.cp.UpdatedAt = time.Now().UTC()
	switch {
	case errors.Is(err, ErrBudgetExceeded):
		s.cp.Status = StatusCompleted
		s.cp.Progress = s.makeProgress(ProgressBudgetReached, 0, s.latestNodeSummary())
		_ = SaveCheckpoint(s.o.cfg.CheckpointDir, s.cp)
		if s.o.cb.OnProgress != nil {
			s.o.cb.OnProgress(s.cp)
		}
		return true, nil
	case errors.Is(err, context.Canceled):
		// Persist a stopped checkpoint when cancelled during early setup/baseline (Implements: SIFTU-02, SIFTU-03).
		s.cp.Status = StatusStopped
		s.cp.Progress = s.makeProgress(ProgressStopped, 0, s.latestNodeSummary())
		_ = SaveCheckpoint(s.o.cfg.CheckpointDir, s.cp)
		if s.o.cb.OnProgress != nil {
			s.o.cb.OnProgress(s.cp)
		}
		return true, err
	default:
		s.cp.Status = StatusFailed
		s.cp.Progress = s.makeProgress(ProgressStopped, 0, s.latestNodeSummary())
		_ = SaveCheckpoint(s.o.cfg.CheckpointDir, s.cp)
		return true, err
	}
}

func (s *siftRunState) runSearchLoop() {
	for len(s.nodes) < s.maxNodes || s.evalInFlight > 0 || s.evalHeap.Len() > 0 {
		if s.runCtx.Err() != nil {
			break
		}
		s.fillWorkerSlots()
		if s.expandInFlight == 0 && s.evalInFlight == 0 {
			break
		}
		select {
		case <-s.runCtx.Done():
		case res := <-s.expandCh:
			s.handleExpandResult(res)
		case ev := <-s.evalCh:
			s.handleEvalResult(ev)
		}
	}
}

func (s *siftRunState) fillWorkerSlots() {
	for s.expandInFlight < s.o.cfg.ExpandConcurrency && len(s.nodes)+s.expandInFlight < s.maxNodes {
		if !s.spawnExpansion() {
			break
		}
	}
	for s.evalInFlight < s.o.cfg.EvalConcurrency && s.evalHeap.Len() > 0 {
		if !s.spawnEval() {
			break
		}
	}
}

func (s *siftRunState) spawnExpansion() bool {
	if s.runCtx.Err() != nil || s.o.cb.Expand == nil {
		return false
	}
	if len(s.nodes)+s.expandInFlight >= s.maxNodes || s.attempted >= s.maxNodes*2 {
		return false
	}
	parentIdx := SampleParent(s.o.rng, s.nodes, s.o.cfg.BTAlpha, s.o.cfg.BTBeta, s.o.cfg.BTEta)
	if parentIdx < 0 {
		return false
	}
	tok, err := s.o.budget.Reserve(PhaseExpand, s.o.cfg.EstExpandUSD, s.o.cfg.ExpandPriced)
	if err != nil {
		if errors.Is(err, ErrBudgetExceeded) {
			s.expandBudgetErr = err
		}
		return false
	}
	s.expandBudgetErr = nil
	s.nodes[parentIdx].Visits++
	parent := s.nodes[parentIdx]
	parentTrace := s.failureTraces[parent.ID]
	s.attempted++
	s.expandInFlight++
	// Emit expanding phase as a new candidate worker is dispatched (Implements: SIFTU-02).
	s.emitPhase(ProgressExpanding, s.expandInFlight+s.evalInFlight, parent.Summary, false)
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		patch, err := s.o.cb.Expand(s.runCtx, parent, parentTrace)
		_ = s.o.budget.Record(tok, PhaseExpand, patch.Usage)
		s.expandCh <- expandResult{parentIdx: parentIdx, patch: patch, err: err}
	}()
	return true
}

func (s *siftRunState) spawnEval() bool {
	if s.runCtx.Err() != nil || s.o.cb.EvaluateFull == nil || s.evalHeap.Len() == 0 {
		return false
	}
	item := heap.Pop(s.evalHeap).(evalQueueItem)
	tok, err := s.o.budget.Reserve(PhaseEval, s.o.cfg.EstEvalUSD, s.o.cfg.CodingPriced)
	if err != nil {
		if errors.Is(err, ErrBudgetExceeded) {
			s.evalBudgetErr = err
		}
		heap.Push(s.evalHeap, item)
		return false
	}
	s.evalBudgetErr = nil
	node := s.nodes[item.nodeIdx]
	s.evalInFlight++
	// Emit evaluating phase as a candidate full-evaluation worker is dispatched (Implements: SIFTU-02).
	s.emitPhase(ProgressEvaluating, s.expandInFlight+s.evalInFlight, node.Summary, false)
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		out, err := s.o.cb.EvaluateFull(s.runCtx, node)
		_ = s.o.budget.Record(tok, PhaseEval, out.Usage)
		s.evalCh <- evalResult{nodeIdx: item.nodeIdx, outcome: out, err: err}
	}()
	return true
}

func (s *siftRunState) handleExpandResult(res expandResult) {
	s.expandInFlight--
	if res.err != nil {
		s.lastExpandErr = res.err
		return
	}
	child := Node{
		ID:           len(s.nodes),
		ParentID:     s.nodes[res.parentIdx].ID,
		Branch:       res.patch.Branch,
		Worktree:     res.patch.Worktree,
		Summary:      res.patch.Summary,
		ChangedFiles: slices.Clone(res.patch.ChangedFiles),
		BTScore:      1,
		Accuracy:     s.nodes[res.parentIdx].Accuracy,
	}
	if !s.passEasyGate(&child) {
		return
	}
	s.admitAndJudgeChild(child, res.patch.Files)
}

func (s *siftRunState) passEasyGate(child *Node) bool {
	if s.o.cb.EvaluateEasy == nil {
		return true
	}
	tok, rerr := s.o.budget.Reserve(PhaseEval, s.o.cfg.EstEvalUSD*0.25, s.o.cfg.CodingPriced)
	if rerr != nil {
		if errors.Is(rerr, ErrBudgetExceeded) {
			s.stepBudgetErr = rerr
		}
		child.FailedGate = true
		if s.o.cb.CleanupNode != nil {
			s.o.cb.CleanupNode(*child)
		}
		return false
	}
	// Emit easy_gate phase before smoke-gating the candidate (Implements: SIFTU-02).
	s.emitPhase(ProgressEasyGate, s.expandInFlight+s.evalInFlight+1, child.Summary, false)
	gateOut, gateErr := s.o.cb.EvaluateEasy(s.runCtx, *child)
	_ = s.o.budget.Record(tok, PhaseEval, gateOut.Usage)
	if gateErr == nil && gateOut.Passed {
		return true
	}
	if gateErr != nil {
		s.lastGateMsg = "easy gate error: " + gateErr.Error()
	} else {
		s.lastGateMsg = "easy gate failed: " + cmp.Or(gateOut.Summary, gateOut.FailureText, "not passed")
	}
	child.FailedGate = true
	if s.o.cb.CleanupNode != nil {
		s.o.cb.CleanupNode(*child)
	}
	return false
}

func (s *siftRunState) admitAndJudgeChild(child Node, files map[string]string) {
	childIdx := len(s.nodes)
	s.nodes = append(s.nodes, child)
	s.nodeFiles[child.ID] = files
	s.wins = expandMatrix(s.wins, len(s.nodes))

	if s.o.cb.Judge != nil && s.o.cfg.Settings.MaxComparisons > 0 {
		s.compareWithIncumbents(childIdx)
	}
	s.recomputeRanks()

	if s.o.cb.EvaluateFull != nil {
		prio := s.o.cfg.BTAlpha*float64(s.nodes[childIdx].BTRank) + s.o.cfg.BTBeta*float64(s.nodes[childIdx].AccRank)
		heap.Push(s.evalHeap, evalQueueItem{nodeIdx: childIdx, priority: prio})
	} else {
		s.nodes[childIdx].EvalDone = true
	}
	s.emitProgress()
}

func (s *siftRunState) compareWithIncumbents(childIdx int) {
	targets := SelectTargets(s.nodes, childIdx, s.o.cfg.Settings.MaxComparisons, s.o.cfg.BTAlpha, s.o.cfg.BTBeta)
	if len(targets) > 0 {
		// Emit judging phase before pairwise comparisons (Implements: SIFTU-02).
		s.emitPhase(ProgressJudging, s.expandInFlight+s.evalInFlight+1, s.nodes[childIdx].Summary, false)
	}
	pairs := make([]judgePair, len(targets))
	for i, tIdx := range targets {
		pairs[i] = judgePair{aIdx: childIdx, bIdx: tIdx}
	}
	s.runJudgePairs(pairs, s.o.cfg.Settings.JudgeModel, s.o.cfg.JudgePriced)
	s.refitBradleyTerry()
}

func (s *siftRunState) runJudgePairs(pairs []judgePair, model string, priced bool) {
	if len(pairs) == 0 {
		return
	}
	jobs := make([]judgeJob, 0, len(pairs))
	for _, p := range pairs {
		if s.runCtx.Err() != nil {
			break
		}
		tok, rerr := s.o.budget.Reserve(PhaseJudge, s.o.cfg.EstJudgeUSD, priced)
		if rerr != nil {
			if errors.Is(rerr, ErrBudgetExceeded) {
				s.stepBudgetErr = rerr
			}
			break
		}
		jobs = append(jobs, judgeJob{
			aIdx:   p.aIdx,
			bIdx:   p.bIdx,
			tok:    tok,
			filesA: s.nodeFiles[s.nodes[p.aIdx].ID],
			filesB: s.nodeFiles[s.nodes[p.bIdx].ID],
		})
	}
	if len(jobs) == 0 {
		return
	}

	sem := make(chan struct{}, maxJudgeConcurrency)
	outcomes := make([]judgeOutcome, len(jobs))
	var wg sync.WaitGroup
	for idx, job := range jobs {
		wg.Add(1)
		go func(idx int, job judgeJob) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-s.runCtx.Done():
				s.o.budget.Release(job.tok)
				outcomes[idx] = judgeOutcome{aIdx: job.aIdx, bIdx: job.bIdx, err: s.runCtx.Err()}
				return
			}
			if s.runCtx.Err() != nil {
				s.o.budget.Release(job.tok)
				outcomes[idx] = judgeOutcome{aIdx: job.aIdx, bIdx: job.bIdx, err: s.runCtx.Err()}
				return
			}
			winner, _, usage, jerr := s.o.cb.Judge(s.runCtx, model, job.filesA, job.filesB)
			_ = s.o.budget.Record(job.tok, PhaseJudge, usage)
			outcomes[idx] = judgeOutcome{aIdx: job.aIdx, bIdx: job.bIdx, winner: winner, err: jerr}
		}(idx, job)
	}
	wg.Wait()

	for _, out := range outcomes {
		if out.err == nil {
			s.recordWin(out.aIdx, out.bIdx, out.winner)
		}
	}
}

func (s *siftRunState) recordWin(aIdx, bIdx, winner int) {
	switch winner {
	case 1:
		s.wins[aIdx][bIdx]++
	case 2:
		s.wins[bIdx][aIdx]++
	}
}

func (s *siftRunState) refitBradleyTerry() {
	scores := FitBradleyTerry(s.wins, s.o.cfg.BTLambda, defaultBTMaxIter, defaultBTTol)
	for i := range s.nodes {
		s.nodes[i].BTScore = scores[i]
	}
}

func (s *siftRunState) handleEvalResult(ev evalResult) {
	s.evalInFlight--
	if ev.err != nil {
		return
	}
	s.nodes[ev.nodeIdx].Accuracy = ev.outcome.Score
	s.nodes[ev.nodeIdx].RawAccuracies = ev.outcome.RawScores
	s.nodes[ev.nodeIdx].EvalDone = true
	s.failureTraces[s.nodes[ev.nodeIdx].ID] = ev.outcome.FailureText
	s.recomputeRanks()
	s.emitPhase(ProgressCheckpointed, s.expandInFlight+s.evalInFlight, s.nodes[ev.nodeIdx].Summary, true)
}

func (s *siftRunState) drainWorkers() {
	s.wg.Wait()
	close(s.expandCh)
	close(s.evalCh)
	for res := range s.expandCh {
		if res.err == nil && s.o.cb.CleanupNode != nil && res.patch.Worktree != "" {
			s.o.cb.CleanupNode(Node{Branch: res.patch.Branch, Worktree: res.patch.Worktree})
		}
	}
	for ev := range s.evalCh {
		if ev.err == nil && ev.nodeIdx < len(s.nodes) {
			s.nodes[ev.nodeIdx].Accuracy = ev.outcome.Score
			s.nodes[ev.nodeIdx].RawAccuracies = ev.outcome.RawScores
			s.nodes[ev.nodeIdx].EvalDone = true
			s.failureTraces[s.nodes[ev.nodeIdx].ID] = ev.outcome.FailureText
		}
	}
	s.recomputeRanks()
}

func (s *siftRunState) runFrontierJudge() {
	if s.o.cb.Judge == nil || s.o.cfg.Settings.FrontierJudgeModel == "" || s.runCtx.Err() != nil || len(s.nodes) < 2 || s.budgetStopErr() != nil {
		return
	}
	top := SelectTargets(s.nodes, -1, 5, 1.0, 0.0)
	if len(top) >= 2 {
		s.emitPhase(ProgressJudging, 0, s.latestNodeSummary(), false)
	}
	pairs := make([]judgePair, 0, len(top)*(len(top)-1)/2)
	for i := 0; i < len(top); i++ {
		for j := i + 1; j < len(top); j++ {
			pairs = append(pairs, judgePair{aIdx: top[i], bIdx: top[j]})
		}
	}
	s.runJudgePairs(pairs, s.o.cfg.Settings.FrontierJudgeModel, s.o.cfg.FrontierPriced)
	s.refitBradleyTerry()
	s.recomputeRanks()
}

func (s *siftRunState) budgetStopErr() error {
	if s.evalHeap.Len() > 0 && s.evalBudgetErr != nil {
		return s.evalBudgetErr
	}
	if len(s.nodes) < s.maxNodes && s.expandBudgetErr != nil {
		return s.expandBudgetErr
	}
	return s.stepBudgetErr
}

func (s *siftRunState) finalizeAndCleanup() {
	s.cp.Nodes = slices.Clone(s.nodes)
	s.cp.Wins = cloneMatrix(s.wins)
	s.cp.Cost = s.o.budget.Snapshot()
	s.cp.BestNodeID, s.cp.JudgeBestID = bestNodeIDs(s.nodes)
	s.cp.Status, s.cp.StopReason = s.terminalStatus()
	s.cp.UpdatedAt = time.Now().UTC()
	// Record terminal structured progress phase on final checkpoint (Implements: SIFTU-02, SIFTU-03).
	s.cp.Progress = s.makeProgress(s.terminalPhase(), 0, s.latestNodeSummary())

	_ = SaveCheckpoint(s.o.cfg.CheckpointDir, s.cp)
	if s.o.cb.OnProgress != nil {
		s.o.cb.OnProgress(s.cp)
	}
	s.cleanupNonWinningWorktrees()
}

func (s *siftRunState) terminalPhase() string {
	switch s.cp.Status {
	case StatusStopped:
		return ProgressStopped
	case StatusCompleted:
		cause := context.Cause(s.runCtx)
		if errors.Is(cause, ErrBudgetExceeded) || errors.Is(cause, ErrWallTimeout) || s.budgetStopErr() != nil {
			return ProgressBudgetReached
		}
		return ProgressCompleted
	default:
		return ProgressStopped
	}
}

func (s *siftRunState) terminalStatus() (RunStatus, string) {
	cause := context.Cause(s.runCtx)
	switch {
	case errors.Is(cause, ErrBudgetExceeded), errors.Is(cause, ErrWallTimeout):
		return StatusCompleted, cause.Error()
	case errors.Is(cause, ErrUnpricedModel):
		return StatusFailed, cause.Error()
	case s.ctx.Err() != nil:
		return StatusStopped, s.ctx.Err().Error()
	case s.budgetStopErr() != nil:
		return StatusCompleted, s.budgetStopErr().Error()
	}
	if len(s.nodes) == 1 {
		if s.lastExpandErr != nil {
			return StatusCompleted, s.lastExpandErr.Error()
		}
		if s.lastGateMsg != "" {
			return StatusCompleted, s.lastGateMsg
		}
	}
	return StatusCompleted, ""
}

func (s *siftRunState) cleanupNonWinningWorktrees() {
	if s.o.cb.CleanupNode == nil {
		return
	}
	for _, nd := range s.nodes {
		if nd.ID == 0 || nd.ID == s.cp.BestNodeID || nd.ID == s.cp.JudgeBestID || nd.Worktree == "" {
			continue
		}
		s.o.cb.CleanupNode(nd)
	}
}

func (s *siftRunState) recomputeRanks() {
	activeIdx := make([]int, 0, len(s.nodes))
	btScores := make([]float64, 0, len(s.nodes))
	accScores := make([]float64, 0, len(s.nodes))
	for i := range s.nodes {
		if s.nodes[i].FailedGate {
			continue
		}
		activeIdx = append(activeIdx, i)
		btScores = append(btScores, s.nodes[i].BTScore)
		accScores = append(accScores, s.nodes[i].Accuracy)
	}
	btRanks := Ranks(btScores)
	accRanks := Ranks(accScores)
	for pos, idx := range activeIdx {
		s.nodes[idx].BTRank = btRanks[pos]
		s.nodes[idx].AccRank = accRanks[pos]
	}
}

func (s *siftRunState) emitProgress() {
	s.emitPhase(ProgressCheckpointed, s.expandInFlight+s.evalInFlight, "", true)
}

func (s *siftRunState) emitPhase(phase string, activeNodes int, summary string, save bool) {
	s.cp.Nodes = slices.Clone(s.nodes)
	s.cp.Wins = cloneMatrix(s.wins)
	s.cp.Cost = s.o.budget.Snapshot()
	s.cp.BestNodeID, s.cp.JudgeBestID = bestNodeIDs(s.nodes)
	s.cp.UpdatedAt = time.Now().UTC()
	if summary == "" {
		summary = s.latestNodeSummary()
	}
	s.cp.Progress = s.makeProgress(phase, activeNodes, summary)
	if save {
		_ = SaveCheckpoint(s.o.cfg.CheckpointDir, s.cp)
	}
	if s.o.cb.OnProgress != nil {
		s.o.cb.OnProgress(s.cp)
	}
}

func (s *siftRunState) makeProgress(phase string, activeNodes int, summary string) *ProgressEvent {
	return &ProgressEvent{
		Phase:             phase,
		ActiveNodes:       activeNodes,
		ElapsedSeconds:    max(0, time.Since(s.cp.CreatedAt).Seconds()),
		LatestNodeSummary: summary,
	}
}

func (s *siftRunState) latestNodeSummary() string {
	if len(s.nodes) == 0 {
		return ""
	}
	return s.nodes[len(s.nodes)-1].Summary
}
