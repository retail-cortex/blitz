// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package indexer

import (
	"context"
	"sync"
)

// DefaultConcurrency is the default number of concurrent heavy indexing slots
// permitted across workspaces and plugins (Implements: PIDX-04).
const DefaultConcurrency = 1

// Governor bounds the number of concurrent heavy indexing operations process-wide.
// It supports dynamic limit reconfiguration and context-aware FIFO waiting
// (Implements: PIDX-04).
type Governor struct {
	mu      sync.Mutex
	limit   int
	active  int
	waiters []chan struct{}
}

// NewGovernor creates a Governor with the specified slot limit. Values < 1
// default to DefaultConcurrency (1).
func NewGovernor(limit int) *Governor {
	if limit < 1 {
		limit = DefaultConcurrency
	}
	return &Governor{limit: limit}
}

// Limit returns the current maximum number of concurrent slots.
func (g *Governor) Limit() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.limit
}

// Active returns the number of slots currently held.
func (g *Governor) Active() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.active
}

// SetLimit dynamically updates the maximum number of concurrent slots. Values
// < 1 are clamped to DefaultConcurrency (1). Increasing the limit immediately
// wakes queued waiters up to the new capacity (Implements: PIDX-04).
func (g *Governor) SetLimit(n int) {
	if n < 1 {
		n = DefaultConcurrency
	}
	g.mu.Lock()
	g.limit = n
	for g.active < g.limit && len(g.waiters) > 0 {
		ch := g.waiters[0]
		g.waiters[0] = nil
		g.waiters = g.waiters[1:]
		g.active++
		close(ch)
	}
	g.mu.Unlock()
}

// Acquire blocks until an indexing slot is available or ctx is cancelled.
// On success it returns an idempotent release function that must be called
// when indexing work finishes (Implements: PIDX-04).
func (g *Governor) Acquire(ctx context.Context) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	g.mu.Lock()
	if g.active < g.limit && len(g.waiters) == 0 {
		g.active++
		g.mu.Unlock()
		return g.makeRelease(), nil
	}
	ch := make(chan struct{})
	g.waiters = append(g.waiters, ch)
	g.mu.Unlock()

	select {
	case <-ch:
		return g.makeRelease(), nil
	case <-ctx.Done():
		g.mu.Lock()
		removed := false
		for i, w := range g.waiters {
			if w == ch {
				copy(g.waiters[i:], g.waiters[i+1:])
				g.waiters[len(g.waiters)-1] = nil
				g.waiters = g.waiters[:len(g.waiters)-1]
				removed = true
				break
			}
		}
		if !removed {
			// A concurrent release or SetLimit already handed us a slot; return it.
			g.releaseLocked()
		}
		g.mu.Unlock()
		return nil, ctx.Err()
	}
}

func (g *Governor) makeRelease() func() {
	var once sync.Once
	return func() {
		once.Do(func() {
			g.mu.Lock()
			g.releaseLocked()
			g.mu.Unlock()
		})
	}
}

func (g *Governor) releaseLocked() {
	if g.active-1 < g.limit && len(g.waiters) > 0 {
		ch := g.waiters[0]
		g.waiters[0] = nil
		g.waiters = g.waiters[1:]
		close(ch)
		return
	}
	if g.active > 0 {
		g.active--
	}
}
