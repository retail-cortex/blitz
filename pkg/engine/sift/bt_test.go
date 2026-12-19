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
	"math"
	"math/rand/v2"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFitBradleyTerry(t *testing.T) {
	assert.Nil(t, FitBradleyTerry(nil, 0.5, 100, 1e-6))
	assert.Equal(t, []float64{1}, FitBradleyTerry([][]float64{{0}}, 0.5, 100, 1e-6))

	// Clear transitive ordering: 2 beats 1 and 0; 1 beats 0.
	wins := [][]float64{
		{0, 0, 0},
		{3, 0, 0},
		{3, 3, 0},
	}
	scores := FitBradleyTerry(wins, 0.5, 100, 1e-6)
	require.Len(t, scores, 3)
	sum := scores[0] + scores[1] + scores[2]
	assert.InDelta(t, 3.0, sum, 1e-5, "BT strengths normalize to n")
	assert.Greater(t, scores[2], scores[1])
	assert.Greater(t, scores[1], scores[0])

	// Sparse / disconnected graph remains well-posed with lambda > 0.
	sparse := [][]float64{
		{0, 0, 0, 0},
		{1, 0, 0, 0},
		{0, 0, 0, 0},
		{0, 0, 0, 0},
	}
	sp := FitBradleyTerry(sparse, 0.5, 100, 1e-6)
	for _, s := range sp {
		assert.False(t, math.IsNaN(s) || math.IsInf(s, 0))
		assert.Greater(t, s, 0.0)
	}
	assert.Greater(t, sp[1], sp[0])
}

func TestRanksAndSelectTargets(t *testing.T) {
	ranks := Ranks([]float64{1.5, 3.0, 3.0, 0.5})
	assert.Equal(t, []int{2, 0, 0, 3}, ranks)

	nodes := []Node{
		{ID: 0, BTRank: 2, AccRank: 2},
		{ID: 1, BTRank: 0, AccRank: 1},
		{ID: 2, BTRank: 1, AccRank: 0},
		{ID: 3, BTRank: 0, AccRank: 0, FailedGate: true},
	}
	targets := SelectTargets(nodes, 0, 2, 1.0, 1.0)
	assert.Len(t, targets, 2)
	assert.NotContains(t, targets, 0)
	assert.NotContains(t, targets, 3, "failed-gate nodes must be excluded")
}

func TestSampleParentExploration(t *testing.T) {
	rng := rand.New(rand.NewPCG(42, 99))
	nodes := []Node{
		{ID: 0, BTRank: 0, AccRank: 0, Visits: 100},
		{ID: 1, BTRank: 1, AccRank: 1, Visits: 0},
		{ID: 2, BTRank: 0, AccRank: 0, FailedGate: true},
	}
	counts := map[int]int{}
	for range 200 {
		idx := SampleParent(rng, nodes, 1.0, 1.0, 1.0)
		counts[idx]++
	}
	assert.Zero(t, counts[2], "failed-gate nodes must never be sampled")
	assert.Greater(t, counts[1], 0, "visit-count penalty must prevent starvation")
}

func TestBTEdgeCases(t *testing.T) {
	t.Run("FitBradleyTerry default lambda maxIter tol", func(t *testing.T) {
		wins := [][]float64{
			{0, 0},
			{2, 0},
		}
		scores := FitBradleyTerry(wins, 0, 0, 0)
		require.Len(t, scores, 2)
		assert.InDelta(t, 2.0, scores[0]+scores[1], 1e-4)
		assert.Greater(t, scores[1], scores[0])
	})

	t.Run("Ranks empty returns nil", func(t *testing.T) {
		assert.Nil(t, Ranks(nil))
		assert.Nil(t, Ranks([]float64{}))
	})

	t.Run("SampleParent edge cases", func(t *testing.T) {
		rng := rand.New(rand.NewPCG(1, 2))
		cases := []struct {
			name  string
			rng   *rand.Rand
			nodes []Node
			alpha float64
			want  int
		}{
			{
				name:  "empty nodes",
				rng:   rng,
				nodes: nil,
				alpha: 1,
				want:  -1,
			},
			{
				name: "all nodes failed gate",
				rng:  rng,
				nodes: []Node{
					{ID: 0, FailedGate: true},
					{ID: 1, FailedGate: true},
				},
				alpha: 1,
				want:  -1,
			},
			{
				name: "single eligible node",
				rng:  rng,
				nodes: []Node{
					{ID: 0, FailedGate: true},
					{ID: 1, FailedGate: false},
				},
				alpha: 1,
				want:  1,
			},
			{
				name: "NaN total weight falls back to first eligible",
				rng:  rng,
				nodes: []Node{
					{ID: 0, BTRank: 1, AccRank: 0},
					{ID: 1, BTRank: 0, AccRank: 1},
				},
				alpha: math.NaN(),
				want:  0,
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				got := SampleParent(tc.rng, tc.nodes, tc.alpha, 1.0, 1.0)
				assert.Equal(t, tc.want, got)
			})
		}

		// Nil rng uses global random source cleanly.
		nodes := []Node{
			{ID: 0, BTRank: 0, AccRank: 0},
			{ID: 1, BTRank: 1, AccRank: 1},
		}
		got := SampleParent(nil, nodes, 1.0, 1.0, 1.0)
		assert.Contains(t, []int{0, 1}, got)
	})

	t.Run("SelectTargets edge cases", func(t *testing.T) {
		nodes := []Node{
			{ID: 0, BTRank: 0, AccRank: 0},
			{ID: 1, BTRank: 0, AccRank: 0},
			{ID: 2, BTRank: 1, AccRank: 0},
		}
		assert.Nil(t, SelectTargets(nodes, -1, 0, 1, 1))
		assert.Nil(t, SelectTargets(nodes, -1, -2, 1, 1))
		// Tie on key breaks by descending ID.
		got := SelectTargets(nodes, -1, 5, 1, 1)
		assert.Equal(t, []int{1, 0, 2}, got)
	})
}
