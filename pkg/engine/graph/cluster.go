// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package graph

import (
	"context"
	"errors"
	"math"
	"path"
	"sort"

	"github.com/retail-cortex/blitz/pkg/engine/indexer"
)

// errPaused is returned internally when cooperative clustering yields to a
// paused workspace turn (Implements: PIDX-06).
var errPaused = errors.New("graph indexing paused")

const louvainYieldInterval = 512

type nbrWeight struct {
	to int
	w  float64
}

// clusterSnapshot runs deterministic Louvain-style modularity clustering on g,
// splits oversized communities, assigns size-descending community IDs 0..K-1,
// and computes community labels and cohesion scores. It checks ctx, paused,
// and pacer cooperatively every 512 node visits (Implements: PIDX-06).
func clusterSnapshot(ctx context.Context, g *memGraph, paused func() bool, pacer *indexer.Pacer) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := checkClusterYield(ctx, paused, nil); err != nil {
		return err
	}
	g.communities = make(map[int]Community)
	g.commNodes = make(map[int][]string)
	if len(g.nodes) == 0 {
		return nil
	}

	// Sort node IDs for deterministic iteration and map to dense integers 0..N-1.
	nodeIDs := make([]string, 0, len(g.nodes))
	for id := range g.nodes {
		nodeIDs = append(nodeIDs, id)
	}
	sort.Strings(nodeIDs)

	n := len(nodeIDs)
	idToIdx := make(map[string]int, n)
	for i, id := range nodeIDs {
		idToIdx[id] = i
	}

	// Build undirected weighted adjacency for connected nodes; separate isolates.
	adj := make([][]nbrWeight, n)
	kNode := make([]float64, n)
	var totalWeight float64

	for _, e := range g.edges {
		if e.SourceID == e.TargetID {
			continue
		}
		u, okU := idToIdx[e.SourceID]
		v, okV := idToIdx[e.TargetID]
		if !okU || !okV {
			continue
		}
		w := e.Weight
		if w <= 0 {
			w = 1.0
		}
		adj[u] = append(adj[u], nbrWeight{to: v, w: w})
		adj[v] = append(adj[v], nbrWeight{to: u, w: w})
		kNode[u] += w
		kNode[v] += w
		totalWeight += w
	}

	var connected, isolates []int
	for i := 0; i < n; i++ {
		if len(adj[i]) == 0 {
			isolates = append(isolates, i)
		} else {
			connected = append(connected, i)
		}
	}

	comm := make([]int, n)
	for i, idx := range connected {
		comm[idx] = i
	}
	nextCID := len(connected)
	for _, idx := range isolates {
		comm[idx] = nextCID
		nextCID++
	}

	if totalWeight > 0 && len(connected) > 1 {
		if err := louvainPass(ctx, connected, adj, kNode, totalWeight, comm, 20, paused, pacer); err != nil {
			return err
		}
	}

	// Second-pass split of oversized communities.
	maxSize := max(10, int(0.25*float64(n)))
	groups := groupByCommIdx(connected, comm)
	for _, members := range groups {
		if err := checkClusterYield(ctx, paused, pacer); err != nil {
			return err
		}
		if len(members) <= maxSize {
			continue
		}
		memberSet := make(map[int]bool, len(members))
		for _, m := range members {
			memberSet[m] = true
			comm[m] = nextCID
			nextCID++
		}
		subAdj := make([][]nbrWeight, n)
		subK := make([]float64, n)
		var subTotal float64
		for _, u := range members {
			for _, nw := range adj[u] {
				if memberSet[nw.to] && u < nw.to {
					subAdj[u] = append(subAdj[u], nbrWeight{to: nw.to, w: nw.w})
					subAdj[nw.to] = append(subAdj[nw.to], nbrWeight{to: u, w: nw.w})
					subK[u] += nw.w
					subK[nw.to] += nw.w
					subTotal += nw.w
				}
			}
		}
		if subTotal > 0 {
			if err := louvainPass(ctx, members, subAdj, subK, subTotal, comm, 15, paused, pacer); err != nil {
				return err
			}
		}
	}

	// Group all nodes by community and sort communities by size descending.
	allIdx := make([]int, n)
	for i := 0; i < n; i++ {
		allIdx[i] = i
	}
	allGroups := groupByCommIdx(allIdx, comm)
	type commGroup struct {
		members []string
	}
	sortedGroups := make([]commGroup, 0, len(allGroups))
	for _, idxs := range allGroups {
		members := make([]string, len(idxs))
		for i, idx := range idxs {
			members[i] = nodeIDs[idx]
		}
		sort.Strings(members)
		sortedGroups = append(sortedGroups, commGroup{members: members})
	}
	sort.Slice(sortedGroups, func(i, j int) bool {
		if len(sortedGroups[i].members) != len(sortedGroups[j].members) {
			return len(sortedGroups[i].members) > len(sortedGroups[j].members)
		}
		return sortedGroups[i].members[0] < sortedGroups[j].members[0]
	})

	// Assign final community IDs 0..K-1 and compute labels & cohesion.
	for cid, grp := range sortedGroups {
		g.commNodes[cid] = grp.members
		memberSet := make(map[int]bool, len(grp.members))
		for _, id := range grp.members {
			memberSet[idToIdx[id]] = true
			nd := g.nodes[id]
			nd.Community = cid
			g.nodes[id] = nd
		}

		// Cohesion: actual internal undirected edges / possible edges.
		var actual float64
		for _, id := range grp.members {
			u := idToIdx[id]
			for _, nw := range adj[u] {
				if memberSet[nw.to] && u < nw.to {
					actual++
				}
			}
		}
		cohesion := 1.0
		if len(grp.members) > 1 {
			possible := float64(len(grp.members)*(len(grp.members)-1)) / 2.0
			cohesion = math.Round((actual/possible)*100) / 100
		}

		// Top nodes by degree.
		top := make([]string, len(grp.members))
		copy(top, grp.members)
		sort.Slice(top, func(i, j int) bool {
			di, dj := g.nodes[top[i]].Degree, g.nodes[top[j]].Degree
			if di != dj {
				return di > dj
			}
			return top[i] < top[j]
		})
		if len(top) > 5 {
			top = top[:5]
		}

		g.communities[cid] = Community{
			ID:       cid,
			Label:    communityLabel(g, grp.members, top),
			Cohesion: cohesion,
			Size:     len(grp.members),
			TopNodes: top,
		}
	}
	return nil
}

func checkClusterYield(ctx context.Context, paused func() bool, pacer *indexer.Pacer) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	if paused != nil && paused() {
		return errPaused
	}
	if pacer != nil {
		if err := pacer.Yield(ctx, nil); err != nil {
			return err
		}
	}
	return nil
}

func louvainPass(
	ctx context.Context,
	nodes []int,
	adj [][]nbrWeight,
	kNode []float64,
	totalWeight float64,
	comm []int,
	maxIter int,
	paused func() bool,
	pacer *indexer.Pacer,
) error {
	m2 := 2.0 * totalWeight
	commTot := make(map[int]float64, len(nodes))
	for _, u := range nodes {
		commTot[comm[u]] += kNode[u]
	}

	nbrCommW := make(map[int]float64, 32)
	cands := make([]int, 0, 32)
	visits := 0

	for iter := 0; iter < maxIter; iter++ {
		moved := false
		for _, u := range nodes {
			visits++
			if visits%louvainYieldInterval == 0 {
				if err := checkClusterYield(ctx, paused, pacer); err != nil {
					return err
				}
			}

			cu := comm[u]
			ku := kNode[u]
			commTot[cu] -= ku

			clear(nbrCommW)
			for _, nw := range adj[u] {
				nbrCommW[comm[nw.to]] += nw.w
			}

			bestC := cu
			bestGain := 0.0
			cands = cands[:0]
			for c := range nbrCommW {
				cands = append(cands, c)
			}
			sort.Ints(cands)

			for _, c := range cands {
				wIn := nbrCommW[c]
				gain := wIn - (ku*commTot[c])/m2
				if gain > bestGain+1e-9 {
					bestGain = gain
					bestC = c
				}
			}

			comm[u] = bestC
			commTot[bestC] += ku
			if bestC != cu {
				moved = true
			}
		}
		if !moved {
			break
		}
	}
	return nil
}

func groupByCommIdx(nodeIdxs []int, comm []int) map[int][]int {
	groups := make(map[int][]int)
	for _, idx := range nodeIdxs {
		c := comm[idx]
		groups[c] = append(groups[c], idx)
	}
	return groups
}

func communityLabel(g *memGraph, members, top []string) string {
	dirCounts := make(map[string]int)
	for _, id := range members {
		ref := g.nodes[id].Ref
		if ref == "" {
			continue
		}
		dir := path.Dir(ref)
		if dir != "." && dir != "" {
			dirCounts[dir]++
		}
	}
	bestDir := ""
	bestCnt := 0
	for dir, cnt := range dirCounts {
		if cnt > bestCnt || (cnt == bestCnt && dir < bestDir) {
			bestDir = dir
			bestCnt = cnt
		}
	}
	topLabel := ""
	if len(top) > 0 {
		topLabel = g.nodes[top[0]].Label
	}
	if bestDir != "" && topLabel != "" {
		return bestDir + " (" + topLabel + ")"
	}
	if topLabel != "" {
		return topLabel
	}
	return bestDir
}
