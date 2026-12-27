# 023 · URN-Namespaced Plugin Indexing & CPU-Safe Phased Engine

*Status: Implemented · Traced IDs: `PIDX-01`..`PIDX-15`*

## 1. Purpose

Extend Blitz's native search (`pkg/engine/search`) and knowledge graph (`pkg/engine/graph`) engines into URN-namespaced, phase-driven, CPU-safe indexing services usable by both workspaces (`urn:blitz:workspaces:<uuid>`) and trusted plugins (`urn:blitz:plugins:<plugin>[:<partition>]`).

## 2. Requirements

### URN Namespace & Provenance
- **PIDX-01**: `pkg/urn` defines `Plugins Kind = "plugins"` formatted as `urn:blitz:plugins:<plugin-name>[:<partition>][/<path>]`, with `<plugin-name>` and optional `<partition>` validated against `[a-z0-9][a-z0-9._-]{0,63}`. Existing enterprise kinds (`users`, `groups`, `workspaces`, `jobs`, `runs`, `content`, `artifacts`) remain strictly UUID-validated.
- **PIDX-02**: `pkg/urn` provides deterministic `LocalWorkspaceID(canonicalDir string) string` (RFC 4122 UUIDv5 over a fixed Blitz local-workspace namespace UUID) and `ForWorkspace(canonicalDir string) Name`.
- **PIDX-03**: `pkg/urn` provides `Namespace() string` and `HasPrefix(scope Name) bool` for deterministic prefix matching across workspace and plugin namespaces.

### Phased CPU-Safe Indexing
- **PIDX-04**: `pkg/engine/indexer` provides a shared `Governor` (limiting concurrent heavy indexing operations across workspaces and plugins, default `1`) and cooperative `Pacer` (duty-cycle work/cooldown slicing, yielding on `ctx.Done()` and `paused()`).
- **PIDX-05**: `pkg/engine/graph` schema v3 maps `nodes_fts` by integer `rowid` (eliminating O(N²) full FTS5 table scans on delete/update), indexes `edges(src_id)` and `edges(tgt_id)`, and hoists orphan stub cleanup to run once per sync batch rather than per document.
- **PIDX-06**: Graph clustering (Louvain) is deferred via `meta('clusters_dirty', '1')` during paused/partial syncs and runs cooperatively in its own phase (`PhaseClustering`) with cancellation, pause, and pacer yields. Brandes betweenness checks cancellation cooperatively between pivots.
- **PIDX-07**: `pkg/engine/search` scans in smaller paced batches checking `ctx.Err()`, `paused()`, and `pacer.Yield(ctx)`. Vector embedding checks `paused()` and bounds concurrency. Workspace discovery runs once per sync cycle and bulk-fetches concepts in one query instead of N+1.

### Plugin Indexes & Federated Routing
- **PIDX-08**: `pkg/engine/search` and `pkg/engine/graph` accept `WithNamespace(ns string)` and expose incremental push APIs (`UpsertDocs`/`DeleteDocs`/`PurgeNamespace` for search; `UpsertSubgraph`/`DeleteSubgraphDocs` for structured plugin graph entities/relations).
- **PIDX-09**: `pkg/engine/pluginindex.Manager` isolates each plugin's search/graph storage under `~/.blitz/plugins/<plugin>/index/` (mode `0o700`), enforces document/node/edge/size quotas, and closes/purges storage on plugin disable, remove, trust revocation, or org-policy disable.
- **PIDX-10**: `Workspace.Search` and `Workspace.QueryGraph` default strictly to the current workspace URN. Explicit plugin URN queries require the plugin to be loaded, enabled, globally trusted, declaring `[index]`, and allowed by org policy. Multi-namespace searches fuse results via Reciprocal Rank Fusion preserving canonical `Namespace` and `URN`.

### Plugin Capabilities, Broker & Sandbox
- **PIDX-11**: `pkg/plugins` supports `[index]` manifest declarations (`search`, `graph`, `embeddings`, `max_docs`, `reason`) in `plugin.toml` and `index = ["read", "write"]` permissions on commands, hooks, and MCP servers, rejecting undecoded keys and privilege escalation.
- **PIDX-12**: `pkg/engine/pluginindex.Broker` issues revocable 32-byte constant-time bearer leases bound strictly to `urn:blitz:plugins:<plugin>`, registers tokens with `pkg/redact.Remember`, enforces payload/rate limits, and serves both loopback HTTP (`BLITZ_INDEX_URL`) and per-lease Unix sockets (`BLITZ_INDEX_SOCKET`) for offline `network = false` sandboxes.
- **PIDX-13**: Sandbox runners (`ossandbox`, `bwrap`, `scriptbox`) allow explicitly specified per-lease Unix socket paths without exposing `~/.blitz/run`.

### API, Tools, UI & Verification
- **PIDX-14**: Protobufs (`workspace.proto`, `config.proto`), Connect RPC, `pkg/client`, agent tools (`search_workspace`, `graph_workspace`), CLI (`blitz search`, `blitz graph`, `blitz plugin index`), and Desktop UI expose additive namespace, phase/progress, and `[index]` trust fields with zero breaking changes.
- **PIDX-15**: End-to-end integration tests prove offline plugin indexing/querying, default workspace privacy isolation, trust revocation cleanup, race-safety (`--config=race`), and `>= 94.0%` line coverage across touched packages.
