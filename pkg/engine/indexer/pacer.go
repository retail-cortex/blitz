// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package indexer

import (
	"context"
	"sync"
	"time"
)

const (
	// DefaultSliceWork is the default active wall-time per CPU work slice
	// before yielding (Implements: PIDX-04).
	DefaultSliceWork = 35 * time.Millisecond
	// DefaultSliceCooldown is the default cooldown duration after a work slice
	// (Implements: PIDX-04).
	DefaultSliceCooldown = 15 * time.Millisecond
	// DefaultCPUBudgetPct is the default indexing CPU duty cycle percentage
	// when budgetPct is unset or non-positive (Implements: PIDX-04).
	DefaultCPUBudgetPct = 40

	pacerCycle       = DefaultSliceWork + DefaultSliceCooldown
	minSliceWork     = 5 * time.Millisecond
	defaultPausePoll = 50 * time.Millisecond
)

// Pacer is a cooperative CPU duty-cycle controller for background indexing.
// It tracks active wall-time per work slice and sleeps for a cooldown interval
// once the slice expires, while immediately respecting ctx cancellation and
// pause predicates (Implements: PIDX-04).
type Pacer struct {
	mu         sync.Mutex
	work       time.Duration
	cooldown   time.Duration
	pausePoll  time.Duration
	sliceStart time.Time
	now        func() time.Time
	sleep      func(context.Context, time.Duration) error
}

// NewPacer returns a Pacer configured with the given active work slice and
// cooldown durations. Non-positive work or cooldown disables duty-cycle
// sleeping while still honoring ctx cancellation and paused predicates.
func NewPacer(work, cooldown time.Duration) *Pacer {
	if work <= 0 || cooldown <= 0 {
		work, cooldown = 0, 0
	}
	return &Pacer{
		work:      work,
		cooldown:  cooldown,
		pausePoll: defaultPausePoll,
		now:       time.Now,
		sleep:     sleepCtx,
	}
}

// DefaultPacer returns a Pacer using DefaultSliceWork and DefaultSliceCooldown.
func DefaultPacer() *Pacer {
	return NewPacer(DefaultSliceWork, DefaultSliceCooldown)
}

// UnthrottledPacer returns a Pacer that never sleeps for CPU cooldowns,
// intended for deterministic fast tests and 100% budget configurations.
func UnthrottledPacer() *Pacer {
	return NewPacer(0, 0)
}

// NewPacerForBudget maps a CPU budget percentage in [1..100] to work and
// cooldown durations. Values <= 0 default to DefaultCPUBudgetPct (40%);
// values >= 100 return an UnthrottledPacer (Implements: PIDX-04).
func NewPacerForBudget(budgetPct int) *Pacer {
	if budgetPct <= 0 {
		budgetPct = DefaultCPUBudgetPct
	}
	if budgetPct >= 100 {
		return UnthrottledPacer()
	}
	work := (pacerCycle * time.Duration(budgetPct)) / 100
	if work < minSliceWork {
		work = minSliceWork
	}
	cooldown := (work * time.Duration(100-budgetPct)) / time.Duration(budgetPct)
	return NewPacer(work, cooldown)
}

// Work returns the configured active work slice duration (0 when unthrottled).
func (p *Pacer) Work() time.Duration {
	if p == nil {
		return 0
	}
	return p.work
}

// Cooldown returns the configured cooldown sleep duration (0 when unthrottled).
func (p *Pacer) Cooldown() time.Duration {
	if p == nil {
		return 0
	}
	return p.cooldown
}

// Reset restarts the active work slice timer.
func (p *Pacer) Reset() {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.sliceStart = time.Time{}
	p.mu.Unlock()
}

// Yield checks ctx cancellation, waits politely while paused reports true, and
// sleeps for the configured cooldown when the active work slice has elapsed.
// A nil Pacer is safe to call and only checks ctx cancellation and pause state
// (Implements: PIDX-04).
func (p *Pacer) Yield(ctx context.Context, paused func() bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	if paused != nil && paused() {
		return p.waitWhilePaused(ctx, paused)
	}

	if p == nil || p.work <= 0 || p.cooldown <= 0 {
		return ctx.Err()
	}

	p.mu.Lock()
	now := p.now()
	if p.sliceStart.IsZero() {
		p.sliceStart = now
		p.mu.Unlock()
		return nil
	}
	if now.Sub(p.sliceStart) < p.work {
		p.mu.Unlock()
		return nil
	}
	cooldown := p.cooldown
	p.mu.Unlock()

	if err := p.sleep(ctx, cooldown); err != nil {
		return err
	}

	p.mu.Lock()
	p.sliceStart = p.now()
	p.mu.Unlock()
	return nil
}

func (p *Pacer) waitWhilePaused(ctx context.Context, paused func() bool) error {
	nowFn := time.Now
	sleepFn := sleepCtx
	poll := defaultPausePoll
	if p != nil {
		nowFn = p.now
		sleepFn = p.sleep
		poll = p.pausePoll
	}
	for {
		if err := sleepFn(ctx, poll); err != nil {
			return err
		}
		if !paused() {
			break
		}
	}
	if p != nil {
		p.mu.Lock()
		p.sliceStart = nowFn()
		p.mu.Unlock()
	}
	return ctx.Err()
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
