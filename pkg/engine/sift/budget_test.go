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
	"sync"
	"testing"
	"time"

	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBudgetGuardHardCapAndUnpriced(t *testing.T) {
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)

	// Unpriced models are rejected when allowUnpriced == false.
	g := NewBudgetGuard(5.00, false, time.Minute, cancel)
	_, err := g.Reserve(PhaseExpand, 0.50, false)
	require.ErrorIs(t, err, ErrUnpricedModel)

	// Reservations + actual spend enforce the $5.00 cap.
	tok1, err := g.Reserve(PhaseExpand, 2.00, true)
	require.NoError(t, err)
	tok2, err := g.Reserve(PhaseJudge, 2.00, true)
	require.NoError(t, err)

	// Would exceed 5.00 with 4.00 reserved.
	_, err = g.Reserve(PhaseEval, 1.50, true)
	require.ErrorIs(t, err, ErrBudgetExceeded)

	require.NoError(t, g.Record(tok1, PhaseExpand, api.Usage{Calls: 1, CostUSD: 2.50, Priced: true}))
	err = g.Record(tok2, PhaseJudge, api.Usage{Calls: 2, CostUSD: 2.60, Priced: true})
	require.ErrorIs(t, err, ErrBudgetExceeded)
	assert.ErrorIs(t, context.Cause(ctx), ErrBudgetExceeded)

	snap := g.Snapshot()
	assert.InDelta(t, 5.10, snap.TotalUSD, 1e-6)
	assert.InDelta(t, 2.50, snap.ExpandUSD, 1e-6)
	assert.InDelta(t, 2.60, snap.JudgeUSD, 1e-6)
	assert.Zero(t, snap.ReservedUSD)
}

func TestBudgetGuardConcurrentReservations(t *testing.T) {
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)

	g := NewBudgetGuard(5.00, false, time.Minute, cancel)
	var wg sync.WaitGroup
	var mu sync.Mutex
	granted := 0
	for range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			tok, err := g.Reserve(PhaseJudge, 1.00, true)
			if err != nil {
				return
			}
			mu.Lock()
			granted++
			mu.Unlock()
			_ = g.Record(tok, PhaseJudge, api.Usage{Calls: 1, CostUSD: 1.00, Priced: true})
		}()
	}
	wg.Wait()
	assert.LessOrEqual(t, granted, 5)
	assert.LessOrEqual(t, g.Snapshot().TotalUSD, 5.00+1e-9)
	_ = ctx
}

func TestBudgetGuardWallTimeoutReleaseRemainingAndUnpricedRecord(t *testing.T) {
	t.Run("wall timeout trips Reserve and cancels context", func(t *testing.T) {
		ctx, cancel := context.WithCancelCause(context.Background())
		defer cancel(nil)

		g := NewBudgetGuard(5.00, false, time.Second, cancel)
		g.deadline = time.Now().UTC().Add(-time.Second)

		_, err := g.Reserve(PhaseExpand, 0.10, true)
		require.ErrorIs(t, err, ErrWallTimeout)
		assert.ErrorIs(t, context.Cause(ctx), ErrWallTimeout)
	})

	t.Run("negative estUSD clamped and Release frees reservation", func(t *testing.T) {
		g := NewBudgetGuard(5.00, false, time.Minute, nil)
		assert.InDelta(t, 5.00, g.RemainingUSD(), 1e-6)

		tokNeg, err := g.Reserve(PhaseExpand, -1.0, true)
		require.NoError(t, err)
		assert.InDelta(t, 5.00, g.RemainingUSD(), 1e-6)

		tok, err := g.Reserve(PhaseEval, 2.00, true)
		require.NoError(t, err)
		assert.InDelta(t, 3.00, g.RemainingUSD(), 1e-6)

		// Release(0) is a no-op; releasing active tokens restores RemainingUSD.
		g.Release(0)
		g.Release(tokNeg)
		g.Release(tok)
		assert.InDelta(t, 5.00, g.RemainingUSD(), 1e-6)
		assert.Zero(t, g.Snapshot().ReservedUSD)
	})

	t.Run("Record tracks PhaseEval SearchCostUSD and unpriced error", func(t *testing.T) {
		ctx, cancel := context.WithCancelCause(context.Background())
		defer cancel(nil)

		g := NewBudgetGuard(5.00, false, time.Minute, cancel)
		tok1, err := g.Reserve(PhaseEval, 0.50, true)
		require.NoError(t, err)
		require.NoError(t, g.Record(tok1, PhaseEval, api.Usage{Calls: 2, CostUSD: 1.00, SearchCostUSD: 0.25, Priced: true}))
		assert.InDelta(t, 3.75, g.RemainingUSD(), 1e-6)

		snap := g.Snapshot()
		assert.InDelta(t, 1.25, snap.EvalUSD, 1e-6)
		assert.Equal(t, 2, snap.EvalCalls)

		tok2, err := g.Reserve(PhaseExpand, 0.10, true)
		require.NoError(t, err)
		err = g.Record(tok2, PhaseExpand, api.Usage{Calls: 1, Unpriced: 1})
		require.ErrorIs(t, err, ErrUnpricedModel)
		assert.ErrorIs(t, context.Cause(ctx), ErrUnpricedModel)
	})

	t.Run("RemainingUSD with non-positive cap and overspend", func(t *testing.T) {
		gZero := NewBudgetGuard(0, true, 0, nil)
		assert.Zero(t, gZero.RemainingUSD())

		gOver := NewBudgetGuard(1.00, true, 0, nil)
		tok, err := gOver.Reserve(PhaseExpand, 0.50, false)
		require.NoError(t, err)
		err = gOver.Record(tok, PhaseExpand, api.Usage{Calls: 1, CostUSD: 2.00})
		require.ErrorIs(t, err, ErrBudgetExceeded)
		assert.Zero(t, gOver.RemainingUSD())
	})
}

func TestBudgetGuardRecordInitialUsage(t *testing.T) {
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)

	g := NewBudgetGuard(1.00, false, time.Minute, cancel)
	// Zero usage is a no-op.
	require.NoError(t, g.RecordInitialUsage(PhaseExpand, api.Usage{}))
	assert.Zero(t, g.Snapshot().TotalUSD)
	assert.Zero(t, g.Snapshot().ExpandCalls)

	// Priced initial spend is charged to the specified phase.
	require.NoError(t, g.RecordInitialUsage(PhaseExpand, api.Usage{Calls: 1, CostUSD: 0.35, Priced: true}))
	snap := g.Snapshot()
	assert.InDelta(t, 0.35, snap.ExpandUSD, 1e-6)
	assert.InDelta(t, 0.35, snap.TotalUSD, 1e-6)
	assert.Equal(t, 1, snap.ExpandCalls)

	// Unpriced initial usage trips ErrUnpricedModel.
	err := g.RecordInitialUsage(PhaseExpand, api.Usage{Calls: 1, Unpriced: 1})
	require.ErrorIs(t, err, ErrUnpricedModel)
	assert.ErrorIs(t, context.Cause(ctx), ErrUnpricedModel)

	// Exceeding cap trips ErrBudgetExceeded.
	ctx2, cancel2 := context.WithCancelCause(context.Background())
	defer cancel2(nil)
	g2 := NewBudgetGuard(0.50, false, time.Minute, cancel2)
	err = g2.RecordInitialUsage(PhaseExpand, api.Usage{Calls: 1, CostUSD: 0.60, Priced: true})
	require.ErrorIs(t, err, ErrBudgetExceeded)
	assert.ErrorIs(t, context.Cause(ctx2), ErrBudgetExceeded)
}
