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
	InitialUsagePhase string
	InitialUsage      api.Usage
	Seed              uint64
	StartedAt         time.Time
}

// RunResult is the terminal outcome of an Orchestrator run.
type RunResult struct {
	Checkpoint Checkpoint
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
	if wall > 0 {
		wallTimer := time.AfterFunc(wall, func() { cancelCause(ErrWallTimeout) })
		defer wallTimer.Stop()
	}

	s := o.newRunState(ctx, runCtx)
	defer s.wg.Wait()

	if done, err := s.chargeInitialUsage(); done {
		return RunResult{Checkpoint: s.cp}, err
	}
	if done, err := s.evalBaseline(); done {
		return RunResult{Checkpoint: s.cp}, err
	}
	s.recomputeRanks()
	s.emitProgress()

	s.runSearchLoop()
	s.drainWorkers()
	s.runFrontierJudge()
	s.finalizeAndCleanup()
	return RunResult{Checkpoint: s.cp}, nil
}

func (o *Orchestrator) newRunState(ctx, runCtx context.Context) *siftRunState {
	startedAt := o.cfg.StartedAt
	if startedAt.IsZero() {
		startedAt = time.Now().UTC()
	}
	nodes := []Node{{ID: 0, ParentID: -1, Summary: "root (baseline)", BTScore: 1}}
	wins := [][]float64{{0}}
	evalHeap := &evalMinHeap{}
	heap.Init(evalHeap)
	return &siftRunState{
		o:             o,
		ctx:           ctx,
		runCtx:        runCtx,
		nodes:         nodes,
		wins:          wins,
		nodeFiles:     map[int]map[string]string{0: {}},
		failureTraces: map[int]string{},
		expandCh:      make(chan expandResult, o.cfg.ExpandConcurrency*2+1),
		evalCh:        make(chan evalResult, o.cfg.EvalConcurrency*2+1),
		evalHeap:      evalHeap,
		attempted:     1,
		maxNodes:      o.cfg.Settings.MaxNodes,
		cp: Checkpoint{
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
		},
	}
}

type siftRunState struct {
	o               *Orchestrator
	ctx             context.Context
	runCtx          context.Context
	nodes           []Node
	wins            [][]float64
	nodeFiles       map[int]map[string]string
	failureTraces   map[int]string
	cp              Checkpoint
	expandCh        chan expandResult
	evalCh          chan evalResult
	wg              sync.WaitGroup
	expandInFlight  int
	evalInFlight    int
	evalHeap        *evalMinHeap
	attempted       int
	maxNodes        int
	lastExpandErr   error
	lastGateMsg     string
	expandBudgetErr error
	evalBudgetErr   error
	stepBudgetErr   error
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
