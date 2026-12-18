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
	"math"
	"math/rand/v2"
	"slices"
)

const (
	defaultBTMaxIter = 100
	defaultBTTol     = 1e-6
)

// FitBradleyTerry computes regularized Bradley-Terry latent strengths via the
// Minorization-Maximization (MM) fixed-point update (arXiv:2609.19526v1 §B.4;
// Implements: SIFT-01).
//
// wins[i][j] is the number of pairwise judge preferences for node i over node j.
// Self-comparisons (i == j) are skipped, symmetric pseudo-count lambda > 0
// prevents degenerate scores on sparse comparison graphs, and strengths are
// normalized so sum_i gamma_i == n.
func FitBradleyTerry(wins [][]float64, lambda float64, maxIter int, tol float64) []float64 {
	n := len(wins)
	if n == 0 {
		return nil
	}
	if n == 1 {
		return []float64{1}
	}
	if lambda <= 0 {
		lambda = 1e-4
	}
	if maxIter <= 0 {
		maxIter = defaultBTMaxIter
	}
	if tol <= 0 {
		tol = defaultBTTol
	}

	gamma := make([]float64, n)
	next := make([]float64, n)
	for i := range gamma {
		gamma[i] = 1
	}

	for range maxIter {
		sumNext := 0.0
		for i := range n {
			num := 0.0
			den := 0.0
			for j := range n {
				if i == j {
					continue
				}
				wij := 0.0
				if i < len(wins) && j < len(wins[i]) {
					wij = max(0, wins[i][j])
				}
				wji := 0.0
				if j < len(wins) && i < len(wins[j]) {
					wji = max(0, wins[j][i])
				}
				num += wij + lambda
				den += (wij + wji + 2*lambda) / (gamma[i] + gamma[j])
			}
			if den <= 0 {
				next[i] = 1
			} else {
				next[i] = num / den
			}
			sumNext += next[i]
		}
		if sumNext <= 0 {
			for i := range next {
				next[i] = 1
			}
			sumNext = float64(n)
		}
		scale := float64(n) / sumNext
		maxDelta := 0.0
		for i := range n {
			next[i] *= scale
			if d := math.Abs(next[i] - gamma[i]); d > maxDelta {
				maxDelta = d
			}
			gamma[i] = next[i]
		}
		if maxDelta < tol {
			break
		}
	}
	return gamma
}

// Ranks returns 0-indexed descending ranks for scores (0 = highest score; ties
// receive identical rank using standard competition ranking).
func Ranks(scores []float64) []int {
	n := len(scores)
	if n == 0 {
		return nil
	}
	idx := make([]int, n)
	for i := range idx {
		idx[i] = i
	}
	slices.SortStableFunc(idx, func(a, b int) int {
		if c := cmp.Compare(scores[b], scores[a]); c != 0 {
			return c
		}
		return cmp.Compare(a, b)
	})
	ranks := make([]int, n)
	for pos, id := range idx {
		if pos > 0 && scores[id] == scores[idx[pos-1]] {
			ranks[id] = ranks[idx[pos-1]]
		} else {
			ranks[id] = pos
		}
	}
	return ranks
}

// Node summarizes an archive candidate inside the SIFT search tree.
type Node struct {
	ID            int       `json:"id"`
	ParentID      int       `json:"parent_id"`
	Branch        string    `json:"branch,omitempty"`
	Worktree      string    `json:"worktree,omitempty"`
	Summary       string    `json:"summary,omitempty"`
	ChangedFiles  []string  `json:"changed_files,omitempty"`
	BTScore       float64   `json:"bt_score"`
	Accuracy      float64   `json:"accuracy"`
	RawAccuracies []float64 `json:"raw_accuracies,omitempty"`
	EvalDone      bool      `json:"eval_done"`
	FailedGate    bool      `json:"failed_gate,omitempty"`
	Visits        int       `json:"visits"`
	BTRank        int       `json:"bt_rank"`
	AccRank       int       `json:"acc_rank"`
}

// SampleParent selects an active (non-failed) archive node index using SIFT's
// rank-based exponential sampling with visit-count exploration penalty:
// P(i) ∝ exp(-(alpha*r_b(i) + beta*r_a(i) + eta*log(1+v_i)))
// (arXiv:2609.19526v1 Eq. 1; Implements: SIFT-02).
func SampleParent(rng *rand.Rand, nodes []Node, alpha, beta, eta float64) int {
	if len(nodes) == 0 {
		return -1
	}
	var eligible []int
	for i, nd := range nodes {
		if !nd.FailedGate {
			eligible = append(eligible, i)
		}
	}
	if len(eligible) == 0 {
		return -1
	}
	if len(eligible) == 1 {
		return eligible[0]
	}

	logits := make([]float64, len(eligible))
	maxLogit := math.Inf(-1)
	for pos, idx := range eligible {
		nd := nodes[idx]
		l := -(alpha*float64(nd.BTRank) + beta*float64(nd.AccRank) + eta*math.Log1p(float64(nd.Visits)))
		logits[pos] = l
		if l > maxLogit {
			maxLogit = l
		}
	}

	weights := make([]float64, len(eligible))
	total := 0.0
	for pos, l := range logits {
		w := math.Exp(l - maxLogit)
		weights[pos] = w
		total += w
	}
	if total <= 0 || math.IsNaN(total) || math.IsInf(total, 0) {
		return eligible[0]
	}
	var r float64
	if rng != nil {
		r = rng.Float64() * total
	} else {
		r = rand.Float64() * total
	}
	acc := 0.0
	for pos, w := range weights {
		acc += w
		if r <= acc {
			return eligible[pos]
		}
	}
	return eligible[len(eligible)-1]
}

// SelectTargets selects up to k active archive node indices (excluding exclude)
// sorted by ascending combined rank (alpha*r_b + beta*r_a) (Implements: SIFT-02).
func SelectTargets(nodes []Node, exclude, k int, alpha, beta float64) []int {
	if k <= 0 {
		return nil
	}
	type scored struct {
		idx int
		key float64
	}
	var cands []scored
	for i, nd := range nodes {
		if i == exclude || nd.FailedGate {
			continue
		}
		cands = append(cands, scored{
			idx: i,
			key: alpha*float64(nd.BTRank) + beta*float64(nd.AccRank),
		})
	}
	slices.SortStableFunc(cands, func(a, b scored) int {
		if c := cmp.Compare(a.key, b.key); c != 0 {
			return c
		}
		return cmp.Compare(nodes[b.idx].ID, nodes[a.idx].ID)
	})
	if len(cands) > k {
		cands = cands[:k]
	}
	out := make([]int, len(cands))
	for i, c := range cands {
		out[i] = c.idx
	}
	return out
}
