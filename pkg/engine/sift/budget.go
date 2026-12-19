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
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/retail-cortex/blitz/pkg/api"
)

// Phases of SIFT resource consumption (arXiv:2609.19526v1 §3.1).
const (
	PhaseExpand = "expand"
	PhaseJudge  = "judge"
	PhaseEval   = "eval"
)

// Budget errors returned as cancellation causes or pre-flight failures.
var (
	ErrBudgetExceeded = errors.New("sift: USD budget cap reached")
	ErrWallTimeout    = errors.New("sift: wall-clock limit reached")
	ErrUnpricedModel  = errors.New("sift: unpriced model blocked under budget cap")
)

// CostSnapshot captures current spend and limits across all SIFT phases.
type CostSnapshot struct {
	MaxCostUSD    float64   `json:"max_cost_usd"`
	TotalUSD      float64   `json:"total_usd"`
	ReservedUSD   float64   `json:"reserved_usd"`
	ExpandUSD     float64   `json:"expand_usd"`
	JudgeUSD      float64   `json:"judge_usd"`
	EvalUSD       float64   `json:"eval_usd"`
	ExpandCalls   int       `json:"expand_calls"`
	JudgeCalls    int       `json:"judge_calls"`
	EvalCalls     int       `json:"eval_calls"`
	UnpricedCalls int       `json:"unpriced_calls"`
	StartedAt     time.Time `json:"started_at"`
	Deadline      time.Time `json:"deadline,omitzero"`
}

// BudgetGuard enforces hard USD spend and wall-clock limits across concurrent
// SIFT workers via pre-call conservative reservations and post-call usage
// reconciliation (Implements: SIFT-10).
type BudgetGuard struct {
	mu            sync.Mutex
	maxCostUSD    float64
	allowUnpriced bool
	startedAt     time.Time
	deadline      time.Time
	cancel        context.CancelCauseFunc

	expandUSD     float64
	judgeUSD      float64
	evalUSD       float64
	reserved      map[int64]float64
	nextToken     int64
	expandCalls   int
	judgeCalls    int
	evalCalls     int
	unpricedCalls int
}

// NewBudgetGuard creates a guard enforcing maxCostUSD and maxWallTime, calling
// cancel(ErrBudgetExceeded) or cancel(ErrWallTimeout) when tripped.
func NewBudgetGuard(maxCostUSD float64, allowUnpriced bool, maxWallTime time.Duration, cancel context.CancelCauseFunc) *BudgetGuard {
	now := time.Now().UTC()
	var deadline time.Time
	if maxWallTime > 0 {
		deadline = now.Add(maxWallTime)
	}
	return &BudgetGuard{
		maxCostUSD:    maxCostUSD,
		allowUnpriced: allowUnpriced,
		startedAt:     now,
		deadline:      deadline,
		cancel:        cancel,
		reserved:      make(map[int64]float64),
	}
}

// Reserve attempts to reserve estUSD for an upcoming call in phase. Returns
// an error if the budget or deadline would be exceeded or if priced == false
// when AllowUnpriced is false. The returned token must be passed to Release or
// Record when the call finishes.
func (g *BudgetGuard) Reserve(phase string, estUSD float64, priced bool) (int64, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if !priced && !g.allowUnpriced {
		return 0, fmt.Errorf("%w (phase=%s); set allow_unpriced=true or configure [pricing] to run", ErrUnpricedModel, phase)
	}
	if !g.deadline.IsZero() && !time.Now().UTC().Before(g.deadline) {
		if g.cancel != nil {
			g.cancel(ErrWallTimeout)
		}
		return 0, ErrWallTimeout
	}
	if estUSD < 0 {
		estUSD = 0
	}
	committed := g.totalUSDLocked() + g.reservedUSDLocked()
	if g.maxCostUSD > 0 && committed+estUSD > g.maxCostUSD+1e-9 {
		if committed >= g.maxCostUSD && g.cancel != nil {
			g.cancel(ErrBudgetExceeded)
		}
		return 0, fmt.Errorf("%w ($%.4f + est $%.4f > cap $%.2f)", ErrBudgetExceeded, committed, estUSD, g.maxCostUSD)
	}
	g.nextToken++
	tok := g.nextToken
	g.reserved[tok] = estUSD
	return tok, nil
}

// RecordInitialUsage charges pre-loop API spend (such as habit case synthesis)
// to phase without a prior reservation token (Implements: SIFT-10).
func (g *BudgetGuard) RecordInitialUsage(phase string, usage api.Usage) error {
	if usage.Calls == 0 && usage.CostUSD == 0 && usage.SearchCostUSD == 0 && usage.Unpriced == 0 {
		return nil
	}
	return g.Record(0, phase, usage)
}

// Release frees a reservation without recording spend (e.g., cancelled before
// issuing an API request).
func (g *BudgetGuard) Release(token int64) {
	if token == 0 {
		return
	}
	g.mu.Lock()
	delete(g.reserved, token)
	g.mu.Unlock()
}

// Record releases token and reconciles actual usage into phase totals,
// cancelling the run context if total spend has reached MaxCostUSD.
func (g *BudgetGuard) Record(token int64, phase string, usage api.Usage) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	delete(g.reserved, token)
	cost := max(0, usage.CostUSD) + max(0, usage.SearchCostUSD)
	calls := max(1, usage.Calls)
	switch phase {
	case PhaseExpand:
		g.expandUSD += cost
		g.expandCalls += calls
	case PhaseJudge:
		g.judgeUSD += cost
		g.judgeCalls += calls
	case PhaseEval:
		g.evalUSD += cost
		g.evalCalls += calls
	}
	g.unpricedCalls += usage.Unpriced
	if usage.Unpriced > 0 && !g.allowUnpriced {
		if g.cancel != nil {
			g.cancel(ErrUnpricedModel)
		}
		return ErrUnpricedModel
	}
	if g.maxCostUSD > 0 && g.totalUSDLocked() >= g.maxCostUSD {
		if g.cancel != nil {
			g.cancel(ErrBudgetExceeded)
		}
		return fmt.Errorf("%w ($%.4f >= cap $%.2f)", ErrBudgetExceeded, g.totalUSDLocked(), g.maxCostUSD)
	}
	return nil
}

// RemainingUSD returns the unreserved budget still available.
func (g *BudgetGuard) RemainingUSD() float64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.maxCostUSD <= 0 {
		return 0
	}
	rem := g.maxCostUSD - g.totalUSDLocked() - g.reservedUSDLocked()
	if rem < 0 {
		return 0
	}
	return rem
}

// Snapshot returns a thread-safe copy of current spend counters.
func (g *BudgetGuard) Snapshot() CostSnapshot {
	g.mu.Lock()
	defer g.mu.Unlock()
	return CostSnapshot{
		MaxCostUSD:    g.maxCostUSD,
		TotalUSD:      g.totalUSDLocked(),
		ReservedUSD:   g.reservedUSDLocked(),
		ExpandUSD:     g.expandUSD,
		JudgeUSD:      g.judgeUSD,
		EvalUSD:       g.evalUSD,
		ExpandCalls:   g.expandCalls,
		JudgeCalls:    g.judgeCalls,
		EvalCalls:     g.evalCalls,
		UnpricedCalls: g.unpricedCalls,
		StartedAt:     g.startedAt,
		Deadline:      g.deadline,
	}
}

func (g *BudgetGuard) totalUSDLocked() float64 {
	return g.expandUSD + g.judgeUSD + g.evalUSD
}

func (g *BudgetGuard) reservedUSDLocked() float64 {
	sum := 0.0
	for _, v := range g.reserved {
		sum += v
	}
	return sum
}
