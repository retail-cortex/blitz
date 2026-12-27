// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

// Package indexer provides shared concurrency governance, CPU duty-cycle
// pacing, and phased progress reporting for workspace and plugin indexing
// (Implements: PIDX-04).
package indexer

// Phase identifies the current stage of a background indexing cycle
// (Implements: PIDX-04).
type Phase uint8

const (
	// PhaseIdle indicates no indexing work is running.
	PhaseIdle Phase = iota
	// PhaseDiscovering indicates workspace file enumeration and stat collection.
	PhaseDiscovering
	// PhaseIndexingSearch indicates FTS5 search index updates.
	PhaseIndexingSearch
	// PhaseIndexingGraph indicates knowledge graph extraction and SQLite sync.
	PhaseIndexingGraph
	// PhaseClustering indicates Louvain community detection and persistence.
	PhaseClustering
	// PhaseEmbedding indicates vector embedding generation and storage.
	PhaseEmbedding
	// PhaseEnriching indicates LLM summary/tag/concept enrichment.
	PhaseEnriching
)

// String returns the stable lowercase name of the indexing phase.
func (p Phase) String() string {
	switch p {
	case PhaseIdle:
		return "idle"
	case PhaseDiscovering:
		return "discovering"
	case PhaseIndexingSearch:
		return "indexing_search"
	case PhaseIndexingGraph:
		return "indexing_graph"
	case PhaseClustering:
		return "clustering"
	case PhaseEmbedding:
		return "embedding"
	case PhaseEnriching:
		return "enriching"
	default:
		return "unknown"
	}
}

// Progress reports the active indexing phase and work counters
// (Implements: PIDX-04).
type Progress struct {
	Phase     Phase
	Processed int
	Total     int
	Paused    bool
	Throttled bool
}
