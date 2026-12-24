// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

// Package breaker is a small circuit breaker for dependencies that fail
// persistently (MCP servers, model APIs): after a run of failures calls
// are refused for a cooldown that grows with each failed trial.
package breaker

import (
	"sync"
	"time"
)

// State represents the lifecycle state of a Breaker.
type State int

const (
	// StateClosed allows calls through normally.
	StateClosed State = iota
	// StateOpen refuses calls until the cooldown expires.
	StateOpen
	// StateHalfOpen has a single trial call in flight after cooldown expiry.
	StateHalfOpen
)

// String returns the human-readable name of the breaker state.
func (s State) String() string {
	switch s {
	case StateClosed:
		return "closed"
	case StateOpen:
		return "open"
	case StateHalfOpen:
		return "half-open"
	default:
		return "unknown"
	}
}

// Hooks provides optional lifecycle callbacks for a Breaker. Any nil callback
// is ignored. Callbacks are always invoked after releasing the breaker's
// internal lock, so they may safely call State, Stats, or Failures.
type Hooks struct {
	// OnStateChange is called whenever the breaker transitions between states.
	OnStateChange func(from, to State)
	// OnReject is called whenever Allow refuses a call, with the remaining
	// cooldown until the next trial is eligible.
	OnReject func(retryIn time.Duration)
	// OnTrial is called whenever Allow admits a half-open trial call.
	OnTrial func()
}

// Stats is a point-in-time snapshot of cumulative Breaker counters.
// Counters are monotonically accumulated across the breaker's lifetime and
// are preserved by Reset.
type Stats struct {
	// Allowed counts calls admitted by Allow (including half-open trials).
	Allowed int64
	// Rejected counts calls refused by Allow while open or half-open.
	Rejected int64
	// Successes counts calls recorded via Success.
	Successes int64
	// Failures counts calls recorded via Failure.
	Failures int64
	// Trials counts half-open probe calls admitted by Allow.
	Trials int64
}

// Breaker opens after Threshold consecutive failures: calls are refused
// immediately for a cooldown that doubles on each failed trial (from
// InitialCooldown up to MaxCooldown). When the cooldown ends, one caller is
// let through as a trial; success closes the breaker, failure reopens it.
// It is safe for concurrent use.
type Breaker struct {
	threshold int
	hooks     Hooks

	mu        sync.Mutex
	failures  int
	open      bool
	trial     bool // a half-open trial call is in flight
	openUntil time.Time
	cooldown  time.Duration
	stats     Stats
	now       func() time.Time // for tests
}

// How long an open breaker refuses calls: InitialCooldown after the first
// trip, doubling on each failed trial up to MaxCooldown.
const (
	InitialCooldown = 15 * time.Second
	MaxCooldown     = 5 * time.Minute
)

// New returns a closed breaker that opens after threshold consecutive
// failures (minimum 1).
func New(threshold int) *Breaker {
	return NewWithHooks(threshold, Hooks{})
}

// NewWithHooks returns a closed breaker that opens after threshold consecutive
// failures (minimum 1) and invokes the non-nil callbacks in hooks on lifecycle
// events.
func NewWithHooks(threshold int, hooks Hooks) *Breaker {
	return &Breaker{
		threshold: max(threshold, 1),
		hooks:     hooks,
		now:       time.Now,
	}
}

func (b *Breaker) stateLocked() State {
	if !b.open {
		return StateClosed
	}
	if b.trial {
		return StateHalfOpen
	}
	return StateOpen
}

func (b *Breaker) notifyStateChange(from, to State) {
	if b.hooks.OnStateChange != nil {
		b.hooks.OnStateChange(from, to)
	}
}

// State returns the current lifecycle state of the breaker.
func (b *Breaker) State() State {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.stateLocked()
}

// Stats returns a snapshot of the breaker's cumulative counters.
func (b *Breaker) Stats() Stats {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.stats
}

// Allow reports whether a call may proceed; if not, retryIn says when the
// next trial is due.
func (b *Breaker) Allow() (ok bool, retryIn time.Duration) {
	b.mu.Lock()
	if !b.open {
		b.stats.Allowed++
		b.mu.Unlock()
		return true, 0
	}
	now := b.now()
	if now.Before(b.openUntil) || b.trial {
		retryIn = max(b.openUntil.Sub(now), 0)
		b.stats.Rejected++
		b.mu.Unlock()
		if b.hooks.OnReject != nil {
			b.hooks.OnReject(retryIn)
		}
		return false, retryIn
	}
	b.trial = true
	b.stats.Allowed++
	b.stats.Trials++
	b.mu.Unlock()
	b.notifyStateChange(StateOpen, StateHalfOpen)
	if b.hooks.OnTrial != nil {
		b.hooks.OnTrial()
	}
	return true, 0
}

// Success records a successful call; recovered is true when it closed an
// open breaker.
func (b *Breaker) Success() (recovered bool) {
	b.mu.Lock()
	prev := b.stateLocked()
	recovered = b.open
	b.stats.Successes++
	b.failures, b.open, b.trial, b.cooldown = 0, false, false, 0
	b.mu.Unlock()
	if prev != StateClosed {
		b.notifyStateChange(prev, StateClosed)
	}
	return recovered
}

// Failure records a failed call. streak is the number of consecutive
// failures; opened is true when this failure opened (or reopened) the
// breaker, with the cooldown that now applies.
func (b *Breaker) Failure() (streak int, opened bool, cooldown time.Duration) {
	b.mu.Lock()
	prev := b.stateLocked()
	b.failures++
	b.stats.Failures++
	switch {
	case b.open && b.trial: // failed trial: back off further
		b.cooldown = min(b.cooldown*2, MaxCooldown)
	case !b.open && b.failures >= b.threshold:
		b.cooldown = InitialCooldown
	default:
		streak = b.failures
		b.mu.Unlock()
		return streak, false, 0
	}
	b.open, b.trial = true, false
	b.openUntil = b.now().Add(b.cooldown)
	streak, cooldown = b.failures, b.cooldown
	b.mu.Unlock()
	if prev != StateOpen {
		b.notifyStateChange(prev, StateOpen)
	}
	return streak, true, cooldown
}

// Abandon releases a call Allow let through without recording an outcome
// (it was cancelled), so a half-open breaker can admit another trial.
func (b *Breaker) Abandon() {
	b.mu.Lock()
	prev := b.stateLocked()
	b.trial = false
	next := b.stateLocked()
	b.mu.Unlock()
	if prev != next {
		b.notifyStateChange(prev, next)
	}
}

// Reset closes the breaker and forgets its failure streak and back-off
// cooldown, as New left it. Cumulative Stats counters are preserved.
func (b *Breaker) Reset() {
	b.mu.Lock()
	prev := b.stateLocked()
	b.failures, b.open, b.trial = 0, false, false
	b.openUntil, b.cooldown = time.Time{}, 0
	b.mu.Unlock()
	if prev != StateClosed {
		b.notifyStateChange(prev, StateClosed)
	}
}

// SetClock replaces the time source (tests).
func (b *Breaker) SetClock(now func() time.Time) {
	b.mu.Lock()
	if now == nil {
		now = time.Now
	}
	b.now = now
	b.mu.Unlock()
}

// Failures returns the current run of consecutive failures.
func (b *Breaker) Failures() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.failures
}
