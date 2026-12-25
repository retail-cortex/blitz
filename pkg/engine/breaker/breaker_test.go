// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package breaker

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type fakeClock struct{ t time.Time }

func (c *fakeClock) now() time.Time          { return c.t }
func (c *fakeClock) advance(d time.Duration) { c.t = c.t.Add(d) }

func TestOpensBacksOffAndRecovers(t *testing.T) {
	clk := &fakeClock{t: time.Unix(0, 0)}
	b := New(2)
	b.SetClock(clk.now)

	ok, _ := b.Allow()
	require.True(t, ok, "new breaker refused a call")
	_, opened, _ := b.Failure()
	require.False(t, opened, "opened after one failure")
	_, opened, cd := b.Failure()
	require.True(t, opened, "second failure: opened=%v cooldown=%v", opened, cd)
	require.Equal(t, InitialCooldown, cd, "second failure: opened=%v cooldown=%v", opened, cd)
	ok, retryIn := b.Allow()
	require.False(t, ok, "open breaker: ok=%v retryIn=%v", ok, retryIn)
	require.Equal(t, InitialCooldown, retryIn, "open breaker: ok=%v retryIn=%v", ok, retryIn)

	clk.advance(InitialCooldown)
	ok, _ = b.Allow()
	require.True(t, ok, "no trial after the cooldown")
	ok, _ = b.Allow()
	require.False(t, ok, "a second caller got through during the trial")
	_, opened, cd = b.Failure()
	require.True(t, opened, "failed trial: opened=%v cooldown=%v", opened, cd)
	require.Equal(t, 2*InitialCooldown, cd, "failed trial: opened=%v cooldown=%v", opened, cd)

	for range 10 { // back-off is capped
		clk.advance(MaxCooldown)
		b.Allow()
		b.Failure()
	}
	require.Equal(t, MaxCooldown, b.cooldown, "cooldown = %v, want cap %v", b.cooldown, MaxCooldown)

	clk.advance(MaxCooldown)
	b.Allow()
	require.True(t, b.Success(), "successful trial did not report recovery")
	ok, _ = b.Allow()
	require.True(t, ok, "breaker not closed after recovery")
	require.False(t, b.Success(), "breaker not closed after recovery")
}

func TestThresholdOfOneOpensOnFirstFailure(t *testing.T) {
	b := New(0) // clamped to 1
	_, opened, _ := b.Failure()
	require.True(t, opened, "threshold 1 did not open on the first failure")
}

// Reset closes an open breaker and forgets its streak and back-off.
func TestReset(t *testing.T) {
	b := New(1)
	b.Failure()
	ok, _ := b.Allow()
	require.False(t, ok)
	b.Reset()
	ok, _ = b.Allow()
	require.True(t, ok)
	require.Zero(t, b.Failures())
	_, opened, cooldown := b.Failure()
	require.True(t, opened)
	require.Equal(t, InitialCooldown, cooldown, "the back-off starts over")
}

func TestStateString(t *testing.T) {
	cases := []struct {
		name  string
		state State
		want  string
	}{
		{name: "closed", state: StateClosed, want: "closed"},
		{name: "open", state: StateOpen, want: "open"},
		{name: "half-open", state: StateHalfOpen, want: "half-open"},
		{name: "unknown", state: State(99), want: "unknown"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, tc.state.String())
		})
	}
}

type transition struct {
	from, to State
}

func newTestBreaker(t *testing.T, threshold int, hooks Hooks) (*Breaker, *fakeClock) {
	t.Helper()
	clk := &fakeClock{t: time.Unix(1000, 0)}
	b := NewWithHooks(threshold, hooks)
	b.SetClock(clk.now)
	return b, clk
}

type transitionCase struct {
	name      string
	threshold int
	run       func(b *Breaker, clk *fakeClock)
	wantState State
	wantTrans []transition
}

func runTransitionCases(t *testing.T, cases []transitionCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got []transition
			b, clk := newTestBreaker(t, tc.threshold, Hooks{
				OnStateChange: func(from, to State) {
					got = append(got, transition{from, to})
				},
			})
			require.Equal(t, StateClosed, b.State())
			tc.run(b, clk)
			require.Equal(t, tc.wantState, b.State())
			require.Equal(t, tc.wantTrans, got)
		})
	}
}

func TestOnStateChangeLifecycle(t *testing.T) {
	runTransitionCases(t, []transitionCase{
		{
			name:      "closed to open on threshold failure",
			threshold: 2,
			run: func(b *Breaker, _ *fakeClock) {
				b.Failure()
				b.Failure()
			},
			wantState: StateOpen,
			wantTrans: []transition{{StateClosed, StateOpen}},
		},
		{
			name:      "open to half-open on trial after cooldown",
			threshold: 1,
			run: func(b *Breaker, clk *fakeClock) {
				b.Failure()
				clk.advance(InitialCooldown)
				b.Allow()
			},
			wantState: StateHalfOpen,
			wantTrans: []transition{{StateClosed, StateOpen}, {StateOpen, StateHalfOpen}},
		},
		{
			name:      "half-open to open on failed trial",
			threshold: 1,
			run: func(b *Breaker, clk *fakeClock) {
				b.Failure()
				clk.advance(InitialCooldown)
				b.Allow()
				b.Failure()
			},
			wantState: StateOpen,
			wantTrans: []transition{{StateClosed, StateOpen}, {StateOpen, StateHalfOpen}, {StateHalfOpen, StateOpen}},
		},
		{
			name:      "half-open to closed on successful trial",
			threshold: 1,
			run: func(b *Breaker, clk *fakeClock) {
				b.Failure()
				clk.advance(InitialCooldown)
				b.Allow()
				b.Success()
			},
			wantState: StateClosed,
			wantTrans: []transition{{StateClosed, StateOpen}, {StateOpen, StateHalfOpen}, {StateHalfOpen, StateClosed}},
		},
	})
}

func TestOnStateChangeAbandonResetAndNoop(t *testing.T) {
	runTransitionCases(t, []transitionCase{
		{
			name:      "half-open to open on abandon",
			threshold: 1,
			run: func(b *Breaker, clk *fakeClock) {
				b.Failure()
				clk.advance(InitialCooldown)
				b.Allow()
				b.Abandon()
			},
			wantState: StateOpen,
			wantTrans: []transition{{StateClosed, StateOpen}, {StateOpen, StateHalfOpen}, {StateHalfOpen, StateOpen}},
		},
		{
			name:      "open to closed on reset",
			threshold: 1,
			run: func(b *Breaker, _ *fakeClock) {
				b.Failure()
				b.Reset()
			},
			wantState: StateClosed,
			wantTrans: []transition{{StateClosed, StateOpen}, {StateOpen, StateClosed}},
		},
		{
			name:      "half-open to closed on reset",
			threshold: 1,
			run: func(b *Breaker, clk *fakeClock) {
				b.Failure()
				clk.advance(InitialCooldown)
				b.Allow()
				b.Reset()
			},
			wantState: StateClosed,
			wantTrans: []transition{{StateClosed, StateOpen}, {StateOpen, StateHalfOpen}, {StateHalfOpen, StateClosed}},
		},
		{
			name:      "no transitions when remaining closed",
			threshold: 3,
			run: func(b *Breaker, _ *fakeClock) {
				b.Allow()
				b.Success()
				b.Failure()
				b.Abandon()
				b.Reset()
			},
			wantState: StateClosed,
			wantTrans: nil,
		},
	})
}

func TestOnRejectAndOnTrialHooks(t *testing.T) {
	var rejects []time.Duration
	var trials int
	b, clk := newTestBreaker(t, 1, Hooks{
		OnReject: func(retryIn time.Duration) {
			rejects = append(rejects, retryIn)
		},
		OnTrial: func() {
			trials++
		},
	})

	b.Failure()
	ok, retryIn := b.Allow()
	require.False(t, ok)
	require.Equal(t, InitialCooldown, retryIn)

	clk.advance(5 * time.Second)
	ok, retryIn = b.Allow()
	require.False(t, ok)
	require.Equal(t, InitialCooldown-5*time.Second, retryIn)

	clk.advance(InitialCooldown)
	ok, _ = b.Allow()
	require.True(t, ok)
	require.Equal(t, 1, trials)

	// Second caller while half-open trial is active is rejected with zero retryIn.
	ok, retryIn = b.Allow()
	require.False(t, ok)
	require.Zero(t, retryIn)

	// Abandoning and re-trying invokes OnTrial a second time.
	b.Abandon()
	ok, _ = b.Allow()
	require.True(t, ok)
	require.Equal(t, 2, trials)

	require.Equal(t, []time.Duration{
		InitialCooldown,
		InitialCooldown - 5*time.Second,
		0,
	}, rejects)
}

func TestStatsAndResetPreservesStats(t *testing.T) {
	b, clk := newTestBreaker(t, 2, Hooks{})

	b.Allow()
	b.Success()
	b.Allow()
	b.Failure()
	b.Allow()
	b.Failure() // opens
	b.Allow()   // rejected while open

	clk.advance(InitialCooldown)
	b.Allow()   // trial 1 (allowed + trial)
	b.Allow()   // rejected during trial
	b.Failure() // failed trial -> reopens

	clk.advance(2 * InitialCooldown)
	b.Allow()   // trial 2 (allowed + trial)
	b.Success() // closes

	want := Stats{
		Allowed:   5,
		Rejected:  2,
		Successes: 2,
		Failures:  3,
		Trials:    2,
	}
	require.Equal(t, want, b.Stats())

	// Open again and Reset: state resets to closed & failure streak resets to 0,
	// while cumulative Stats are preserved.
	b.Failure()
	b.Failure()
	require.Equal(t, StateOpen, b.State())
	b.Reset()
	require.Equal(t, StateClosed, b.State())
	require.Zero(t, b.Failures())
	want.Failures += 2
	require.Equal(t, want, b.Stats())

	// SetClock(nil) safely falls back to time.Now.
	b.SetClock(nil)
	ok, _ := b.Allow()
	require.True(t, ok)
}

func TestConcurrentHooksAndStatsRaceSafety(t *testing.T) {
	var b *Breaker
	var stateChanges, rejects, trials atomic.Int64

	hooks := Hooks{
		OnStateChange: func(_, _ State) {
			stateChanges.Add(1)
			// Calling back into Breaker methods from hooks must not deadlock.
			_ = b.State()
			_ = b.Stats()
			_ = b.Failures()
		},
		OnReject: func(_ time.Duration) {
			rejects.Add(1)
			_ = b.State()
			_ = b.Stats()
		},
		OnTrial: func() {
			trials.Add(1)
			_ = b.State()
			_ = b.Stats()
		},
	}

	var mu sync.Mutex
	now := time.Unix(2000, 0)
	b = NewWithHooks(2, hooks)
	b.SetClock(func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	})

	const workers = 8
	const iters = 100
	var wg sync.WaitGroup
	wg.Add(workers)
	for id := range workers {
		go func(workerID int) {
			defer wg.Done()
			for i := range iters {
				if (workerID+i)%5 == 0 {
					mu.Lock()
					now = now.Add(InitialCooldown)
					mu.Unlock()
				}
				ok, _ := b.Allow()
				if !ok {
					continue
				}
				switch (workerID + i) % 4 {
				case 0, 1:
					b.Failure()
				case 2:
					b.Success()
				case 3:
					b.Abandon()
				}
				if i%25 == 0 {
					b.Reset()
				}
			}
		}(id)
	}
	wg.Wait()

	stats := b.Stats()
	require.Positive(t, stats.Allowed+stats.Rejected)
	require.Equal(t, stats.Rejected, rejects.Load())
	require.Equal(t, stats.Trials, trials.Load())
	require.Positive(t, stateChanges.Load())
}
