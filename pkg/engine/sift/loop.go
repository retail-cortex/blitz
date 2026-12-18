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
	"math/rand/v2"
	"slices"
	"sync"
	"time"

	"github.com/retail-cortex/blitz/pkg/api"
)

// CandidatePatch holds the output of an expansion step for one child node.
type CandidatePatch struct {
	Branch       string
	Worktree     string
	Summary      string
	ChangedFiles []string
	Files        map[string]string
	Usage        api.Usage
}

// EvalOutcome reports the result of an easy-gate or full evaluation run.
type EvalOutcome struct {
	Passed      bool
	Score       float64
	RawScores   []float64
	Summary     string
	FailureText string
	Usage       api.Usage
}

// Callbacks connects the pure SIFT search loop to concrete git worktree,
// expansion, easy-gate, full-eval, and judge implementations.
type Callbacks struct {
	// EvaluateEasy runs a fast subset/smoke gate on node (nil skips easy gate).
	EvaluateEasy func(ctx context.Context, node Node) (EvalOutcome, error)
	// EvaluateFull runs the full evaluation suite on node.
	EvaluateFull func(ctx context.Context, node Node) (EvalOutcome, error)
	// Expand generates a child candidate patch from parent (with failure context).
	Expand func(ctx context.Context, parent Node, parentFailures string) (CandidatePatch, error)
	// Judge compares candA vs candB using full-file representations (returns 1 for A, 2 for B).
	Judge func(ctx context.Context, model string, candA, candB map[string]string) (winner int, reason string, usage api.Usage, err error)
	// CleanupNode settles/removes a discarded or superseded candidate worktree.
	CleanupNode func(node Node)
	// OnProgress receives checkpoint snapshots during the run.
	OnProgress func(Checkpoint)
}

// RunConfig configures an Orchestrator run.
type RunConfig struct {
	RunID             string
	Workspace         string
	Target            string
	Mode              string
	Settings          Settings
	AllowPaths        []string
	CheckpointDir     string
	BTAlpha           float64
	BTBeta            float64
	BTEta             float64
	BTLambda          float64
	ExpandConcurrency int
	EvalConcurrency   int
	EstExpandUSD      float64
	EstJudgeUSD       float64
	EstEvalUSD        float64
	CodingPriced      bool
	ExpandPriced      bool
	JudgePriced       bool
	FrontierPriced    bool
	Seed              uint64
}

// RunResult is the terminal outcome of an Orchestrator run.
type RunResult struct {
	Checkpoint Checkpoint
}

type expandResult struct {
	parentIdx int
	patch     CandidatePatch
	err       error
}

type evalResult struct {
	nodeIdx int
	outcome EvalOutcome
	err     error
}

type evalQueueItem struct {
	nodeIdx  int
	priority float64
}

type evalMinHeap []evalQueueItem

func (h evalMinHeap) Len() int           { return len(h) }
func (h evalMinHeap) Less(i, j int) bool { return h[i].priority < h[j].priority }
func (h evalMinHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *evalMinHeap) Push(x any)        { *h = append(*h, x.(evalQueueItem)) }
func (h *evalMinHeap) Pop() any {
	old := *h
	n := len(old)
	item := old[n-1]
	*h = old[:n-1]
	return item
}

// Orchestrator implements SIFT Algorithm 1: disaggregated asynchronous
// expansion and full evaluation coupled via pairwise LLM judging and
// regularized Bradley-Terry ranking (Implements: SIFT-01, SIFT-02, SIFT-03).
type Orchestrator struct {
	cfg    RunConfig
	cb     Callbacks
	budget *BudgetGuard
	rng    *rand.Rand
}

// NewOrchestrator constructs a SIFT orchestrator.
func NewOrchestrator(cfg RunConfig, cb Callbacks) *Orchestrator {
	if cfg.BTAlpha <= 0 {
		cfg.BTAlpha = 1.0
	}
	if cfg.BTBeta <= 0 {
		cfg.BTBeta = 1.0
	}
	if cfg.BTEta <= 0 {
		cfg.BTEta = 1.0
	}
	if cfg.BTLambda <= 0 {
		cfg.BTLambda = 0.5
	}
	if cfg.ExpandConcurrency <= 0 {
		cfg.ExpandConcurrency = 2
	}
	if cfg.EvalConcurrency <= 0 {
		cfg.EvalConcurrency = 2
	}
	if cfg.Settings.MaxNodes <= 0 {
		cfg.Settings.MaxNodes = 12
	}
	if cfg.Settings.MaxComparisons < 0 {
		cfg.Settings.MaxComparisons = 0
	}
	seed := cfg.Seed
	if seed == 0 {
		seed = uint64(time.Now().UnixNano())
	}
	return &Orchestrator{
		cfg: cfg,
		cb:  cb,
		rng: rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15)),
	}
}

// Budget returns the active BudgetGuard (available once Run starts).
func (o *Orchestrator) Budget() *BudgetGuard { return o.budget }

// Run executes the disaggregated SIFT tree search until max_nodes is reached,
// budget/wall-time expires, or ctx is cancelled. All background workers drain
// before Run returns (Implements: SIFT-03, SIFT-10).
func (o *Orchestrator) Run(ctx context.Context) (RunResult, error) {
	runCtx, cancelCause := context.WithCancelCause(ctx)
	defer cancelCause(nil)

	wall := o.cfg.Settings.WallDuration()
	o.budget = NewBudgetGuard(
		o.cfg.Settings.MaxCostUSD,
		o.cfg.Settings.AllowUnpricedModels(),
		wall,
		cancelCause,
	)
	var wallTimer *time.Timer
	if wall > 0 {
		wallTimer = time.AfterFunc(wall, func() { cancelCause(ErrWallTimeout) })
		defer wallTimer.Stop()
	}

	startedAt := time.Now().UTC()
	nodes := []Node{{ID: 0, ParentID: -1, Summary: "root (baseline)", BTScore: 1}}
	wins := [][]float64{{0}}
	nodeFiles := map[int]map[string]string{0: {}}
	failureTraces := map[int]string{}

	cp := Checkpoint{
		RunID:      o.cfg.RunID,
		Workspace:  o.cfg.Workspace,
		Target:     o.cfg.Target,
		Mode:       o.cfg.Mode,
		Status:     StatusRunning,
		Settings:   o.cfg.Settings,
		AllowPaths: slices.Clone(o.cfg.AllowPaths),
		Nodes:      nodes,
		Wins:       wins,
		Cost:       o.budget.Snapshot(),
		CreatedAt:  startedAt,
	}

	// Step 2: Evaluate baseline root A_0.
	if o.cb.EvaluateFull != nil {
		tok, err := o.budget.Reserve(PhaseEval, o.cfg.EstEvalUSD, o.cfg.CodingPriced)
		if err != nil {
			cp.Status = StatusFailed
			cp.StopReason = err.Error()
			cp.Cost = o.budget.Snapshot()
			_ = SaveCheckpoint(o.cfg.CheckpointDir, cp)
			return RunResult{Checkpoint: cp}, err
		}
		out, evalErr := o.cb.EvaluateFull(runCtx, nodes[0])
		_ = o.budget.Record(tok, PhaseEval, out.Usage)
		if evalErr != nil {
			cp.Status = StatusFailed
			cp.StopReason = evalErr.Error()
			cp.Cost = o.budget.Snapshot()
			_ = SaveCheckpoint(o.cfg.CheckpointDir, cp)
			return RunResult{Checkpoint: cp}, evalErr
		}
		nodes[0].Accuracy = out.Score
		nodes[0].RawAccuracies = out.RawScores
		nodes[0].EvalDone = true
		failureTraces[0] = out.FailureText
	} else {
		nodes[0].EvalDone = true
	}

	recomputeRanks := func() {
		activeIdx := make([]int, 0, len(nodes))
		btScores := make([]float64, 0, len(nodes))
		accScores := make([]float64, 0, len(nodes))
		for i := range nodes {
			if nodes[i].FailedGate {
				continue
			}
			activeIdx = append(activeIdx, i)
			btScores = append(btScores, nodes[i].BTScore)
			accScores = append(accScores, nodes[i].Accuracy)
		}
		btRanks := Ranks(btScores)
		accRanks := Ranks(accScores)
		for pos, idx := range activeIdx {
			nodes[idx].BTRank = btRanks[pos]
			nodes[idx].AccRank = accRanks[pos]
		}
	}
	recomputeRanks()

	emitProgress := func() {
		cp.Nodes = slices.Clone(nodes)
		cp.Wins = cloneMatrix(wins)
		cp.Cost = o.budget.Snapshot()
		cp.BestNodeID, cp.JudgeBestID = bestNodeIDs(nodes)
		_ = SaveCheckpoint(o.cfg.CheckpointDir, cp)
		if o.cb.OnProgress != nil {
			o.cb.OnProgress(cp)
		}
	}
	emitProgress()

	expandCh := make(chan expandResult, o.cfg.ExpandConcurrency*2+1)
	evalCh := make(chan evalResult, o.cfg.EvalConcurrency*2+1)
	var wg sync.WaitGroup
	defer wg.Wait()

	expandInFlight := 0
	evalInFlight := 0
	evalHeap := &evalMinHeap{}
	heap.Init(evalHeap)
	attempted := 1 // root counts as 1 node
	maxNodes := o.cfg.Settings.MaxNodes
	var lastExpandErr error
	var lastGateMsg string

	spawnExpansion := func() bool {
		if runCtx.Err() != nil || o.cb.Expand == nil {
			return false
		}
		if len(nodes)+expandInFlight >= maxNodes || attempted >= maxNodes*2 {
			return false
		}
		parentIdx := SampleParent(o.rng, nodes, o.cfg.BTAlpha, o.cfg.BTBeta, o.cfg.BTEta)
		if parentIdx < 0 {
			return false
		}
		tok, err := o.budget.Reserve(PhaseExpand, o.cfg.EstExpandUSD, o.cfg.ExpandPriced)
		if err != nil {
			return false
		}
		nodes[parentIdx].Visits++
		parent := nodes[parentIdx]
		parentTrace := failureTraces[parent.ID]
		attempted++
		expandInFlight++
		wg.Add(1)
		go func() {
			defer wg.Done()
			patch, err := o.cb.Expand(runCtx, parent, parentTrace)
			_ = o.budget.Record(tok, PhaseExpand, patch.Usage)
			expandCh <- expandResult{parentIdx: parentIdx, patch: patch, err: err}
		}()
		return true
	}

	spawnEval := func() bool {
		if runCtx.Err() != nil || o.cb.EvaluateFull == nil || evalHeap.Len() == 0 {
			return false
		}
		item := heap.Pop(evalHeap).(evalQueueItem)
		tok, err := o.budget.Reserve(PhaseEval, o.cfg.EstEvalUSD, o.cfg.CodingPriced)
		if err != nil {
			// Put item back if not budget-cancelled; if budget-cancelled loop exits.
			heap.Push(evalHeap, item)
			return false
		}
		node := nodes[item.nodeIdx]
		evalInFlight++
		wg.Add(1)
		go func() {
			defer wg.Done()
			out, err := o.cb.EvaluateFull(runCtx, node)
			_ = o.budget.Record(tok, PhaseEval, out.Usage)
			evalCh <- evalResult{nodeIdx: item.nodeIdx, outcome: out, err: err}
		}()
		return true
	}

	// Main disaggregated master loop (Algorithm 1).
	for len(nodes) < maxNodes || evalInFlight > 0 || evalHeap.Len() > 0 {
		if runCtx.Err() != nil {
			break
		}
		// Fill expansion slots while node budget remains.
		for expandInFlight < o.cfg.ExpandConcurrency && len(nodes)+expandInFlight < maxNodes {
			if !spawnExpansion() {
				break
			}
		}
		// Fill full-eval slots from the BT+accuracy priority queue.
		for evalInFlight < o.cfg.EvalConcurrency && evalHeap.Len() > 0 {
			if !spawnEval() {
				break
			}
		}
		if expandInFlight == 0 && evalInFlight == 0 {
			break
		}

		select {
		case <-runCtx.Done():
		case res := <-expandCh:
			expandInFlight--
			if res.err != nil {
				lastExpandErr = res.err
				continue
			}
			child := Node{
				ID:           len(nodes),
				ParentID:     nodes[res.parentIdx].ID,
				Branch:       res.patch.Branch,
				Worktree:     res.patch.Worktree,
				Summary:      res.patch.Summary,
				ChangedFiles: slices.Clone(res.patch.ChangedFiles),
				BTScore:      1,
				Accuracy:     nodes[res.parentIdx].Accuracy, // temporary parent accuracy (Algorithm 1 line 13)
			}

			// Easy gate before admitting to archive (Algorithm 1 lines 7-11).
			if o.cb.EvaluateEasy != nil {
				tok, rerr := o.budget.Reserve(PhaseEval, o.cfg.EstEvalUSD*0.25, o.cfg.CodingPriced)
				if rerr != nil {
					if o.cb.CleanupNode != nil {
						o.cb.CleanupNode(child)
					}
					continue
				}
				gateOut, gateErr := o.cb.EvaluateEasy(runCtx, child)
				_ = o.budget.Record(tok, PhaseEval, gateOut.Usage)
				if gateErr != nil || !gateOut.Passed {
					if gateErr != nil {
						lastGateMsg = "easy gate error: " + gateErr.Error()
					} else {
						lastGateMsg = "easy gate failed: " + cmp.Or(gateOut.Summary, gateOut.FailureText, "not passed")
					}
					child.FailedGate = true
					if o.cb.CleanupNode != nil {
						o.cb.CleanupNode(child)
					}
					continue
				}
			}

			// Admit child to archive & expand win matrix.
			childIdx := len(nodes)
			nodes = append(nodes, child)
			nodeFiles[child.ID] = res.patch.Files
			wins = expandMatrix(wins, len(nodes))

			// Compare against top-K incumbents via pairwise full-file judge.
			if o.cb.Judge != nil && o.cfg.Settings.MaxComparisons > 0 {
				targets := SelectTargets(nodes, childIdx, o.cfg.Settings.MaxComparisons, o.cfg.BTAlpha, o.cfg.BTBeta)
				for _, tIdx := range targets {
					if runCtx.Err() != nil {
						break
					}
					tok, rerr := o.budget.Reserve(PhaseJudge, o.cfg.EstJudgeUSD, o.cfg.JudgePriced)
					if rerr != nil {
						break
					}
					winner, _, usage, jerr := o.cb.Judge(runCtx, o.cfg.Settings.JudgeModel, nodeFiles[child.ID], nodeFiles[nodes[tIdx].ID])
					_ = o.budget.Record(tok, PhaseJudge, usage)
					if jerr != nil {
						continue
					}
					switch winner {
					case 1:
						wins[childIdx][tIdx]++
					case 2:
						wins[tIdx][childIdx]++
					}
				}
				// Refit regularized BT scores across archive (Algorithm 1 line 18).
				scores := FitBradleyTerry(wins, o.cfg.BTLambda, defaultBTMaxIter, defaultBTTol)
				for i := range nodes {
					nodes[i].BTScore = scores[i]
				}
			}
			recomputeRanks()

			// Enqueue child for full evaluation ordered by alpha*r_b + beta*r_a.
			if o.cb.EvaluateFull != nil {
				prio := o.cfg.BTAlpha*float64(nodes[childIdx].BTRank) + o.cfg.BTBeta*float64(nodes[childIdx].AccRank)
				heap.Push(evalHeap, evalQueueItem{nodeIdx: childIdx, priority: prio})
			} else {
				nodes[childIdx].EvalDone = true
			}
			emitProgress()

		case ev := <-evalCh:
			evalInFlight--
			if ev.err == nil {
				nodes[ev.nodeIdx].Accuracy = ev.outcome.Score
				nodes[ev.nodeIdx].RawAccuracies = ev.outcome.RawScores
				nodes[ev.nodeIdx].EvalDone = true
				failureTraces[nodes[ev.nodeIdx].ID] = ev.outcome.FailureText
				recomputeRanks()
				emitProgress()
			}
		}
	}

	// Drain any in-flight workers cleanly before optional frontier tie-breaking.
	wg.Wait()
	close(expandCh)
	close(evalCh)
	for res := range expandCh {
		if res.err == nil && o.cb.CleanupNode != nil && res.patch.Worktree != "" {
			o.cb.CleanupNode(Node{Branch: res.patch.Branch, Worktree: res.patch.Worktree})
		}
	}
	for ev := range evalCh {
		if ev.err == nil && ev.nodeIdx < len(nodes) {
			nodes[ev.nodeIdx].Accuracy = ev.outcome.Score
			nodes[ev.nodeIdx].RawAccuracies = ev.outcome.RawScores
			nodes[ev.nodeIdx].EvalDone = true
			failureTraces[nodes[ev.nodeIdx].ID] = ev.outcome.FailureText
		}
	}
	recomputeRanks()

	// Optional stronger frontier judge round-robin among top-5 BT candidates (§4.2).
	if o.cb.Judge != nil && o.cfg.Settings.FrontierJudgeModel != "" && runCtx.Err() == nil && len(nodes) >= 2 {
		top := SelectTargets(nodes, -1, 5, 1.0, 0.0)
		for i := 0; i < len(top); i++ {
			for j := i + 1; j < len(top); j++ {
				if runCtx.Err() != nil {
					break
				}
				tok, rerr := o.budget.Reserve(PhaseJudge, o.cfg.EstJudgeUSD, o.cfg.FrontierPriced)
				if rerr != nil {
					break
				}
				aIdx, bIdx := top[i], top[j]
				winner, _, usage, jerr := o.cb.Judge(runCtx, o.cfg.Settings.FrontierJudgeModel, nodeFiles[nodes[aIdx].ID], nodeFiles[nodes[bIdx].ID])
				_ = o.budget.Record(tok, PhaseJudge, usage)
				if jerr == nil {
					if winner == 1 {
						wins[aIdx][bIdx]++
					} else if winner == 2 {
						wins[bIdx][aIdx]++
					}
				}
			}
		}
		scores := FitBradleyTerry(wins, o.cfg.BTLambda, defaultBTMaxIter, defaultBTTol)
		for i := range nodes {
			nodes[i].BTScore = scores[i]
		}
		recomputeRanks()
	}

	cp.Nodes = nodes
	cp.Wins = wins
	cp.Cost = o.budget.Snapshot()
	cp.BestNodeID, cp.JudgeBestID = bestNodeIDs(nodes)

	cause := context.Cause(runCtx)
	switch {
	case errors.Is(cause, ErrBudgetExceeded):
		cp.Status = StatusCompleted
		cp.StopReason = cause.Error()
	case errors.Is(cause, ErrWallTimeout):
		cp.Status = StatusCompleted
		cp.StopReason = cause.Error()
	case errors.Is(cause, ErrUnpricedModel):
		cp.Status = StatusFailed
		cp.StopReason = cause.Error()
	case ctx.Err() != nil:
		cp.Status = StatusStopped
		cp.StopReason = ctx.Err().Error()
	default:
		cp.Status = StatusCompleted
		if len(nodes) == 1 {
			if lastExpandErr != nil {
				cp.StopReason = lastExpandErr.Error()
			} else if lastGateMsg != "" {
				cp.StopReason = lastGateMsg
			}
		}
	}
	_ = SaveCheckpoint(o.cfg.CheckpointDir, cp)
	if o.cb.OnProgress != nil {
		o.cb.OnProgress(cp)
	}

	// Clean up non-winning candidate worktrees while preserving baseline (0) and
	// top accuracy/BT candidates for inspection & /si apply.
	if o.cb.CleanupNode != nil {
		for _, nd := range nodes {
			if nd.ID == 0 || nd.ID == cp.BestNodeID || nd.ID == cp.JudgeBestID {
				continue
			}
			if nd.Worktree != "" {
				o.cb.CleanupNode(nd)
			}
		}
	}
	return RunResult{Checkpoint: cp}, nil
}

func expandMatrix(m [][]float64, n int) [][]float64 {
	out := make([][]float64, n)
	for i := range n {
		out[i] = make([]float64, n)
		if i < len(m) {
			copy(out[i], m[i])
		}
	}
	return out
}

func cloneMatrix(m [][]float64) [][]float64 {
	out := make([][]float64, len(m))
	for i := range m {
		out[i] = slices.Clone(m[i])
	}
	return out
}

func bestNodeIDs(nodes []Node) (accBestID, judgeBestID int) {
	if len(nodes) == 0 {
		return 0, 0
	}
	evaluated := make([]Node, 0, len(nodes))
	for _, nd := range nodes {
		if !nd.FailedGate {
			evaluated = append(evaluated, nd)
		}
	}
	if len(evaluated) == 0 {
		return 0, 0
	}
	accSorted := slices.Clone(evaluated)
	slices.SortStableFunc(accSorted, func(a, b Node) int {
		if a.EvalDone != b.EvalDone {
			if a.EvalDone {
				return -1
			}
			return 1
		}
		if c := cmp.Compare(b.Accuracy, a.Accuracy); c != 0 {
			return c
		}
		if c := cmp.Compare(b.BTScore, a.BTScore); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
	btSorted := slices.Clone(evaluated)
	slices.SortStableFunc(btSorted, func(a, b Node) int {
		if c := cmp.Compare(b.BTScore, a.BTScore); c != 0 {
			return c
		}
		if c := cmp.Compare(b.Accuracy, a.Accuracy); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
	return accSorted[0].ID, btSorted[0].ID
}
