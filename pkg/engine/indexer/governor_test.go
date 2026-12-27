// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package indexer

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestPhaseString verifies all Phase enum string representations (Implements: PIDX-04).
func TestPhaseString(t *testing.T) {
	cases := []struct {
		phase Phase
		want  string
	}{
		{PhaseIdle, "idle"},
		{PhaseDiscovering, "discovering"},
		{PhaseIndexingSearch, "indexing_search"},
		{PhaseIndexingGraph, "indexing_graph"},
		{PhaseClustering, "clustering"},
		{PhaseEmbedding, "embedding"},
		{PhaseEnriching, "enriching"},
		{Phase(99), "unknown"},
	}
	for _, tc := range cases {
		t.Run(tc.want, func(t *testing.T) {
			assert.Equal(t, tc.want, tc.phase.String())
		})
	}
}

// TestGovernorConcurrencyAndDynamicLimit verifies slot bounds, dynamic SetLimit,
// idempotent release, and ctx cancellation (Implements: PIDX-04).
func TestGovernorConcurrencyAndDynamicLimit(t *testing.T) {
	ctx := context.Background()

	gov := NewGovernor(0)
	assert.Equal(t, DefaultConcurrency, gov.Limit())
	assert.Equal(t, 0, gov.Active())

	rel1, err := gov.Acquire(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, gov.Active())

	// Second acquire blocks while limit is 1; cancelled ctx returns promptly.
	cancelCtx, cancel := context.WithTimeout(ctx, 25*time.Millisecond)
	defer cancel()
	_, err = gov.Acquire(cancelCtx)
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Equal(t, 1, gov.Active())

	// Pre-cancelled ctx fails immediately.
	preCtx, preCancel := context.WithCancel(ctx)
	preCancel()
	_, err = gov.Acquire(preCtx)
	assert.ErrorIs(t, err, context.Canceled)

	// Queue two waiters, then raise limit to 3 so both wake immediately.
	var acquired [2]atomic.Bool
	var wg sync.WaitGroup
	releases := make(chan func(), 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			rel, aerr := gov.Acquire(ctx)
			require.NoError(t, aerr)
			acquired[idx].Store(true)
			releases <- rel
		}(i)
	}
	require.Eventually(t, func() bool {
		gov.mu.Lock()
		n := len(gov.waiters)
		gov.mu.Unlock()
		return n == 2
	}, time.Second, 2*time.Millisecond)

	gov.SetLimit(3)
	assert.Equal(t, 3, gov.Limit())
	wg.Wait()
	assert.True(t, acquired[0].Load())
	assert.True(t, acquired[1].Load())
	assert.Equal(t, 3, gov.Active())

	// Lowering limit below active drains gracefully without waking waiters prematurely.
	gov.SetLimit(1)
	assert.Equal(t, 1, gov.Limit())
	gov.SetLimit(0) // clamped to 1
	assert.Equal(t, 1, gov.Limit())

	// Double release is idempotent.
	rel1()
	rel1()
	assert.Equal(t, 2, gov.Active())
	(<-releases)()
	assert.Equal(t, 1, gov.Active())
	(<-releases)()
	assert.Equal(t, 0, gov.Active())
}

// TestGovernorConcurrentStress exercises Acquire/release/SetLimit under -race (Implements: PIDX-04).
func TestGovernorConcurrentStress(t *testing.T) {
	gov := NewGovernor(2)
	var cur, peak atomic.Int32
	var wg sync.WaitGroup

	for i := 0; i < 24; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			rel, err := gov.Acquire(ctx)
			if err != nil {
				return
			}
			defer rel()
			n := cur.Add(1)
			for {
				p := peak.Load()
				if n <= p || peak.CompareAndSwap(p, n) {
					break
				}
			}
			time.Sleep(time.Millisecond)
			cur.Add(-1)
		}(i)
	}
	wg.Wait()
	assert.LessOrEqual(t, peak.Load(), int32(2))
	assert.Equal(t, 0, gov.Active())
}

// TestPacerBudgetMapping verifies NewPacerForBudget across valid and boundary inputs (Implements: PIDX-04).
func TestPacerBudgetMapping(t *testing.T) {
	cases := []struct {
		name         string
		budgetPct    int
		wantThrottle bool
		wantRatio    float64
	}{
		{"zero defaults to 40", 0, true, 0.40},
		{"negative defaults to 40", -10, true, 0.40},
		{"1 percent minimum", 1, true, 0.01},
		{"40 percent default", 40, true, 0.40},
		{"70 percent matches slice defaults", 70, true, 0.70},
		{"100 percent unthrottled", 100, false, 1.0},
		{"over 100 unthrottled", 150, false, 1.0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := NewPacerForBudget(tc.budgetPct)
			if !tc.wantThrottle {
				assert.Equal(t, time.Duration(0), p.Work())
				assert.Equal(t, time.Duration(0), p.Cooldown())
				return
			}
			require.Greater(t, p.Work(), time.Duration(0))
			require.Greater(t, p.Cooldown(), time.Duration(0))
			ratio := float64(p.Work()) / float64(p.Work()+p.Cooldown())
			assert.InDelta(t, tc.wantRatio, ratio, 0.02)
		})
	}

	dp := DefaultPacer()
	assert.Equal(t, DefaultSliceWork, dp.Work())
	assert.Equal(t, DefaultSliceCooldown, dp.Cooldown())
}

// TestPacerYieldDutyCyclePauseAndCancel verifies deterministic duty-cycle slicing,
// pause polling, and immediate cancellation (Implements: PIDX-04).
func TestPacerYieldDutyCyclePauseAndCancel(t *testing.T) {
	ctx := context.Background()

	// UnthrottledPacer never sleeps when not paused.
	up := UnthrottledPacer()
	var slept int
	up.sleep = func(_ context.Context, _ time.Duration) error {
		slept++
		return nil
	}
	require.NoError(t, up.Yield(ctx, nil))
	assert.Equal(t, 0, slept)

	// Nil pacer is safe to call.
	var nilPacer *Pacer
	require.NoError(t, nilPacer.Yield(ctx, nil))
	assert.Equal(t, time.Duration(0), nilPacer.Work())
	assert.Equal(t, time.Duration(0), nilPacer.Cooldown())
	nilPacer.Reset()

	// Deterministic clock test for duty-cycle slicing.
	now := time.Unix(1000, 0)
	var sleeps []time.Duration
	p := NewPacer(35*time.Millisecond, 15*time.Millisecond)
	p.now = func() time.Time { return now }
	p.sleep = func(c context.Context, d time.Duration) error {
		if err := c.Err(); err != nil {
			return err
		}
		sleeps = append(sleeps, d)
		now = now.Add(d)
		return nil
	}

	// First Yield initializes sliceStart -> no sleep.
	require.NoError(t, p.Yield(ctx, nil))
	assert.Empty(t, sleeps)

	// Advance 20ms (< 35ms) -> still no sleep.
	now = now.Add(20 * time.Millisecond)
	require.NoError(t, p.Yield(ctx, nil))
	assert.Empty(t, sleeps)

	// Advance 20ms more (40ms >= 35ms) -> sleeps cooldown (15ms).
	now = now.Add(20 * time.Millisecond)
	require.NoError(t, p.Yield(ctx, nil))
	assert.Equal(t, []time.Duration{15 * time.Millisecond}, sleeps)

	// Reset restarts sliceStart.
	p.Reset()
	require.NoError(t, p.Yield(ctx, nil))
	assert.Len(t, sleeps, 1)

	// Paused predicate polls until unpaused.
	polls := 0
	paused := func() bool {
		polls++
		return polls <= 2
	}
	require.NoError(t, p.Yield(ctx, paused))
	assert.Equal(t, 3, polls)
	assert.Len(t, sleeps, 3)

	// Cancelled ctx during pause returns immediately.
	cctx, cancel := context.WithCancel(ctx)
	realPacer := NewPacer(35*time.Millisecond, 15*time.Millisecond)
	realPacer.pausePoll = 5 * time.Millisecond
	go func() {
		time.Sleep(12 * time.Millisecond)
		cancel()
	}()
	err := realPacer.Yield(cctx, func() bool { return true })
	assert.ErrorIs(t, err, context.Canceled)

	// Pre-cancelled ctx returns immediately without sleeping.
	assert.ErrorIs(t, realPacer.Yield(cctx, nil), context.Canceled)

	// Zero-duration sleep is a no-op; sleep error during cooldown propagates.
	assert.NoError(t, sleepCtx(ctx, 0))
	now = now.Add(50 * time.Millisecond)
	cctx2, cancel2 := context.WithCancel(ctx)
	p.sleep = func(_ context.Context, _ time.Duration) error {
		cancel2()
		return context.Canceled
	}
	assert.ErrorIs(t, p.Yield(cctx2, nil), context.Canceled)
}
