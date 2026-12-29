---
title: Blitz 1.10.0
weight: 2
---

Blitz 1.10.0 extends search and knowledge graph services from workspace code into a **federated, URN-namespaced indexing architecture** (`urn:blitz:plugins:<plugin>`, [Spec 023](https://github.com/retail-cortex/blitz/blob/main/.agents/specs/023-urn-plugin-indexing.md), `PIDX-01`–`PIDX-15`). It introduces a **CPU-safe phased indexing governor** that eliminates large-workspace indexing lockups, upgrades the knowledge graph to **schema v3** with integer `rowid`-keyed FTS5, and provides sandboxed plugins with a **scoped index broker** supporting both loopback HTTP and offline Unix domain sockets.

### Get started

1. Update Blitz. It updates itself, or run `sudo apt upgrade` or `brew upgrade --cask blitz`, or download it from the [GitHub release](https://github.com/retail-cortex/blitz/releases/tag/v1.10.0).
2. Restart the Blitz service when prompted so the updated daemon, Connect RPC definitions, and schema v3 graph indexer take effect.
3. Existing workspaces automatically rebuild `graph.db` to schema v3 in the background using the paced indexing governor; use `blitz search --namespace`/`--urn`, `blitz graph --namespace`/`--urn`, or `blitz plugin index status|clear <name>` to inspect and filter namespaces.

### What's new & better

- **URN Top-Level Namespacing (`pkg/urn`, Spec 023 `PIDX-01`–`PIDX-03`, Spec 055 `RN-14`).**
  - Added `Plugins Kind = "plugins"` supporting `urn:blitz:plugins:<plugin-name>[:<partition>][/<path>]`, validated against `[a-z0-9][a-z0-9._-]{0,63}`.
  - Local workspaces derive a deterministic RFC 4122 UUIDv5 from their canonical workspace path (`urn:blitz:workspaces:<uuid>`).
  - All search hits and graph entities now carry unambiguous canonical URN provenance (`Namespace()` and `HasPrefix()`), enabling agents to query and reason across code files and external plugin data without ambiguity.
- **CPU-Safe Phased Indexing Governor (`pkg/engine/indexer`, `PIDX-04`–`PIDX-07`).**
  - Added a duty-cycled indexing pacer tracking wall-time work slices (`DefaultSliceWork = 35ms`, `DefaultSliceCooldown = 15ms`), cooperatively yielding to incoming turn requests (`paused()`) and context cancellations so indexing never starves interactive editing or agent turns.
  - Added bounded background concurrency (`search.max_index_concurrency = 1`, `search.index_cpu_budget_pct = 40%`) across workspaces and plugins.
  - Upgraded graph storage to schema v3 with integer `rowid`-keyed `nodes_fts` (eliminating O(N²) linear FTS5 table scans on delete/update), `edges_src`/`edges_tgt` traversal indexes, and single-pass hoisted orphan stub cleanup.
  - Deferred Louvain community clustering during partial/paused syncs into its own phase (`PhaseClustering`) with 512-node cooperative visit yields, and made Brandes betweenness yield cooperatively between pivots.
  - Unified file scanning and concept extraction into a single discovery pass with bulk SQL concept queries, eliminating double directory walks and N+1 SQLite concept lookups.
- **Federated URN Query Router & Privacy Isolation (`pkg/engine`, `pkg/api`, `PIDX-08`–`PIDX-10`).**
  - Isolated each plugin's index and graph store outside any workspace under `~/.blitz/plugins/<name>/index/` (mode `0o700`) with per-plugin document and node quotas.
  - Scoped workspace search and graph queries strictly to the workspace URN (`urn:blitz:workspaces:<uuid>`) by default; plugin data (such as synced Gmail messages) is never returned unless explicitly requested by URN.
  - Fused multi-namespace queries via Reciprocal Rank Fusion (RRF) while preserving each hit's canonical `Namespace` and `URN`.
  - Added incremental push APIs: `UpsertDocs`, `DeleteDocs`, and `PurgeNamespace` for search, and `UpsertSubgraph` and `DeleteSubgraphDocs` for structured plugin entities and relations (`sent_to`, `cc`, `replied_to`, `in_thread`, and others).
- **Plugin `[index]` Capability & Scoped Index Broker (`pkg/plugins`, `pkg/engine/pluginindex`, `PIDX-11`–`PIDX-13`).**
  - Added `[index]` capability declarations in `plugin.toml` (`search`, `graph`, `embeddings`, `max_docs`, `reason`) and command/hook permissions (`index = ["read", "write"]`), with strict undecoded TOML validation and privilege escalation guards.
  - Implemented the scoped `PluginIndexBroker` minting revocable 32-byte constant-time bearer tokens registered with `pkg/redact.Remember`, enforcing a 4 MiB body limit, rate limiting, and server-side URN prefix confinement.
  - Added dual transport: `BLITZ_INDEX_URL` (loopback HTTP) for `network = true` micro-CLIs and MCP servers, and per-lease Unix domain sockets (`BLITZ_INDEX_SOCKET`) for offline `network = false` sandboxes under macOS Seatbelt and Linux Bubblewrap (`bwrap`).
- **CLI, Connect RPC & Desktop UI Parity (`PIDX-14`, `PIDX-15`).**
  - Added `--namespace` / `--urn` filtering to `blitz search` and `blitz graph` (and TUI `/search` / `/graph`), live phase and progress visibility (`Phase`, `ProgressDone`, `ProgressTotal`), and `blitz plugin index status|clear <name>`.
  - Extended `workspace.proto` and `config.proto` additively with `namespaces`, URN provenance fields, and `GetPluginIndexStatus` / `ClearPluginIndex` RPCs.
  - Surfaced `[index]` capability badges and author justifications in plugin review/trust dialogs and installed cards, integrated non-blocking indexing phase and progress bars into `SearchDialog` and `SearchSettings`, and added full translations across `en-US`, `es`, and `fr-CA`.

### Good to know

- Opening existing workspaces cleanly rebuilds `graph.db` to schema v3 automatically in the background using the paced duty cycle; no manual migration command is required.
- Plugin index data never appears in default workspace searches unless explicitly scoped with `--namespace` / `--urn` (or the corresponding `namespaces` RPC field).
- All unit and integration suites pass under `--config=race` on macOS and Linux (Colima), meeting the required `>= 94.0%` test coverage floor across all modified packages.
