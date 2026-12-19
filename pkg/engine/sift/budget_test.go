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
