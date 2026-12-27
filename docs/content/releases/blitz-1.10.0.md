---
title: "1.10.0 · URN-Namespaced Plugin Indexing, CPU-Safe Phased Engine, and Scoped Index Brokers"
date: 2026-12-27
description: "URN-namespaced search and knowledge graph indexing for plugins, CPU-safe duty-cycled indexing governor, schema v3 graph FTS5 optimizations, scoped plugin index brokers with offline Unix sockets, and Desktop trust UI."
weight: 1100
---

Blitz 1.10.0 extends search and knowledge graph services from workspace code into a **federated, URN-namespaced indexing architecture** (`urn:blitz:plugins:<plugin>`). It introduces a **CPU-safe phased indexing governor** that eliminates large-workspace indexing lockups, upgrades the knowledge graph to **schema v3** with integer `rowid`-keyed FTS5, and provides sandboxed plugins with a **scoped index broker** supporting both loopback HTTP and offline Unix domain sockets.

<!--more-->

## Highlights

### 1. URN Top-Level Namespacing (`pkg/urn`, Spec 023 `PIDX-01`..`PIDX-03`, Spec 055 `RN-14`)
- **Plugin URN Kind**: Added `Plugins Kind = "plugins"` supporting `urn:blitz:plugins:<plugin-name>[:<partition>][/<path>]`, validated against `[a-z0-9][a-z0-9._-]{0,63}`.
- **Deterministic Workspace Identity**: Local workspaces derive an RFC 4122 UUIDv5 based on their canonical workspace path (`urn:blitz:workspaces:<uuid>`).
- **Domain Provenance & Scope Matching**: All search hits and graph entities now carry unambiguous canonical URN provenance (`Namespace()` and `HasPrefix()`), enabling agents to query and reason across code files and external plugin data without ambiguity.

### 2. CPU-Safe Phased Indexing Governor (`pkg/engine/indexer`, `PIDX-04`..`PIDX-07`)
- **Duty-Cycled Indexing Pacer**: Tracks wall-time work slices (`DefaultSliceWork = 35ms`, `DefaultSliceCooldown = 15ms`), cooperatively yielding to incoming turn requests (`paused()`) and context cancellations so indexing never starves interactive editing or agent turns.
- **Configurable Daemon Governor**: Bounded background concurrency (`search.max_index_concurrency = 1`, `search.index_cpu_budget_pct = 40%`) across workspaces and plugins.
- **Schema v3 Graph Optimization**: Upgraded graph storage to schema v3 with integer `rowid`-keyed `nodes_fts` (eliminating O(N²) linear FTS5 table scans on delete/update), `edges_src`/`edges_tgt` traversal indexes, and single-pass hoisted orphan stub cleanup.
- **Deferred Clustering**: Louvain community clustering is marked dirty and deferred during partial/paused syncs, running in its own phase (`PhaseClustering`) with 512-node cooperative visit yields. Brandes betweenness yields cooperatively between pivots.
- **Single-Pass Discovery & Bulk Concepts**: File scanning and concept extraction run in a single discovery pass with bulk SQL concept queries, eliminating double directory walks and N+1 SQLite concept lookups.

### 3. Federated URN Query Router & Privacy Isolation (`pkg/engine`, `pkg/api`, `PIDX-08`..`PIDX-10`)
- **Isolated Plugin Storage**: Each plugin's index and graph store is isolated strictly outside any workspace under `~/.blitz/plugins/<name>/index/` (mode `0o700`) with per-plugin document and node quotas.
- **Strict Workspace Privacy**: Workspace search and graph queries default strictly to the workspace URN (`urn:blitz:workspaces:<uuid>`). Plugin data (such as synced Gmail emails) is never returned unless explicitly scoped by URN.
- **Federated Multi-Namespace Search**: Queries targeting multiple namespaces fuse results via Reciprocal Rank Fusion (RRF) while preserving each hit's canonical `Namespace` and `URN`.
- **Incremental Push APIs**: Added `UpsertDocs`/`DeleteDocs`/`PurgeNamespace` for search and `UpsertSubgraph`/`DeleteSubgraphDocs` for structured plugin entities and relations (`sent_to`, `cc`, `replied_to`, `in_thread`, etc.).

### 4. Plugin `[index]` Capability & Scoped Index Broker (`pkg/plugins`, `pkg/engine/pluginindex`, `PIDX-11`..`PIDX-13`)
- **Manifest Declarations**: Plugins declare `[index]` capabilities in `plugin.toml` (`search`, `graph`, `embeddings`, `max_docs`, `reason`) and command/hook permissions (`index = ["read", "write"]`), with strict undecoded TOML validation and privilege escalation guards.
- **Scoped `PluginIndexBroker`**: Mints revocable 32-byte constant-time bearer tokens registered with `pkg/redact.Remember`, enforcing a 4 MiB body limit, rate limiting, and server-side URN prefix confinement.
- **Dual Transport (Loopback HTTP & Offline Unix Sockets)**: Provides `BLITZ_INDEX_URL` for `network = true` micro-CLIs and MCP servers, and per-lease Unix domain sockets (`BLITZ_INDEX_SOCKET`) for offline `network = false` sandboxes under macOS Seatbelt and Linux Bubblewrap (`bwrap`).

### 5. CLI, Connect RPC & Desktop UI Parity (`PIDX-14`, `PIDX-15`)
- **CLI & TUI**: Added `--namespace` / `--urn` filtering to `blitz search` and `blitz graph` (and TUI `/search` / `/graph`), live phase and progress visibility (`Phase`, `ProgressDone`, `ProgressTotal`), and `blitz plugin index status|clear <name>`.
- **Connect RPC & Client**: Extended `workspace.proto` and `config.proto` additively with `namespaces`, URN provenance fields, and `GetPluginIndexStatus` / `ClearPluginIndex` RPCs.
- **Desktop UI**: Surfaced `[index]` capability badges and author justifications in plugin review/trust dialogs and installed cards; integrated non-blocking indexing phase and progress bars into `SearchDialog` and `SearchSettings`.
- **Locales**: Added full internationalization keys across `en-US`, `es`, and `fr-CA`.

---

## Upgrade & Verification Notes
- **Graph Schema Rebuild**: Opening existing workspaces cleanly rebuilds `graph.db` to schema v3 automatically in the background using the new paced duty cycle.
- **Hermetic Verification**: All unit and integration suites pass under `--config=race` on macOS and Linux (Colima), satisfying the required `>= 94.0%` test coverage floor across all modified packages.
