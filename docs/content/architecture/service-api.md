---
title: The service API
weight: 20
---

Specs: [service](../about/specs/spec_021_service.md), [client](../about/specs/spec_022_client.md).

## The protos

The API is defined in `proto/blitz/v1` (package `blitz.v1`) and served with [Connect](https://connectrpc.com), so one handler speaks gRPC, gRPC-Web, and JSON over HTTP.

| Proto | Service | RPCs |
|---|---|---|
| `session.proto`, `turn.proto` | `SessionService` | 40 |
| `workspace.proto` | `WorkspaceService` | 170 |
| `config.proto` | `ConfigService` | 90 |
| `file.proto` | `FileService` | 24 |
| `worker.proto` | `WorkerService` | 19 |
| `language.proto` | `LanguageService` | 13 |
| `scratch.proto` | `ScratchService` | 9 |
| `terminal.proto` | `TerminalService` | 6 |
| `environment.proto` | `EnvironmentService` | 4 |
| `voice.proto` | `VoiceService` | 3 |

Total: **378 RPCs** across 10 services (the [API reference](api/_index.md) is generated from the protos and always current).

The [API reference](api/_index.md) has every message, enum and RPC, with class diagrams, generated from the protos.

The generated code is never committed. Bazel generates one Go package (`blitzv1`: the messages, and Connect's clients and handlers) and a TypeScript client for the desktop page. buf lints the protos (`STANDARD`, with a comment on every service, RPC, message and enum) and CI checks each push for breaking changes against the previous commit (a pull request, against its base); a deliberate break is declared with a `Breaking-API: <why>` line in the commit message.

## Handlers translate, nothing more

`pkg/service/server` maps each RPC to a `Workspace` operation and back. It holds no logic of its own. Errors cross as Connect errors carrying an `ErrorInfo{reason, metadata}` detail (`WORKSPACE_BUSY`, `PROMPT_BLOCKED`, `COST_LIMIT`, …), which `pkg/client` maps back to the same typed errors `pkg/api` defines, so `errors.Is` works on either side of the socket.

## Workspaces by path

Every request names its workspace by absolute path. The server resolves symlinks, keys workspaces by canonical path, and opens one on first use. Opening is asynchronous and shared: concurrent callers for one workspace wait on the same open, and other workspaces aren't held up.

## Streaming a turn

`RunTurn` is a server stream of `TurnEvent`s, one of:

| Event | |
|---|---|
| `accepted` | The prompt was recorded; the client may now `Steer` |
| `text`, `tool_call`, `tool_result` | What the agent does, as it happens |
| `approval_request`, `question` | The agent is waiting on the client |
| `tasks` | The agent's task list changed |
| `finished` | Always last: the output, usage, leftover steer messages, or the error |

Cancelling the call stops the turn, unless the request gave it a `turn_id`. Such a turn runs in the service and its events are numbered (`seq`): when the stream drops (on Linux, Chromium ends every connection when a network interface comes or goes, a container's too), the client sends the same request again with `after_seq`, the last number it received, and carries on from there. `StopTurn` stops the turn, and a turn left with no stream for a minute is stopped, so a client that died doesn't leave one running. The desktop page and the terminal's client run their turns this way.

## Approvals across processes

In process, the engine asks an approver function and waits. In the service, a broker turns each request into an `approval_request` (with the diff and what "always" would remember) on the running turn's stream, and the agent waits until the client calls `Approve(request_id, decision)`. The client that started the turn answers it. An approval with no client attached, such as from a job, is refused rather than left waiting.

## Why a Unix socket

The service runs shell commands for you, so it must be reachable only by you. It listens on `~/.blitz/run/blitz.sock` in an owner-only directory, created and restricted before the socket exists, and never on a network port. The desktop app's page, which can't open a socket, reaches it through a proxy in the app's own process, not a listener.

## Additive protobuf fields & plugin index broker

As part of URN-namespaced plugin indexing (`spec 023`), the Connect RPC API introduces additive protobuf fields with zero breaking changes:

### Search & Graph Protobuf Extensions

- `SearchWorkspaceRequest.namespaces` (`repeated string`, tag 8): optional list of canonical URN namespaces (`urn:blitz:workspaces:<uuid>`, `urn:blitz:plugins:<name>`) to search or federate across via Reciprocal Rank Fusion. Defaults strictly to current workspace URN when omitted.
- `SearchHit.namespace` (string, tag 10) & `SearchHit.urn` (string, tag 11): originating namespace and canonical resource URN of each search hit.
- `SearchStatus.phase` (string, tag 14), `SearchStatus.progress_done` (int32, tag 15), and `SearchStatus.progress_total` (int32, tag 16): active background indexing phase (`idle`, `scanning`, `embedding`, `clustering`, etc.) and progress counters.
- `QueryGraphRequest.namespace` (string, tag 10): optional URN namespace targeting a specific plugin subgraph or workspace knowledge graph.
- `GraphNode.namespace` (string, tag 11) & `GraphNode.urn` (string, tag 12): provenance namespace and canonical resource URN.
- `PluginIndexCapability` message: describes declared `[index]` capabilities (`search`, `graph`, `embeddings`, `max_docs`, `reason`). Appears on `PluginReview.index`, `WorkspacePlugin.index`, and `InstalledPlugin.index`.

### Plugin Index Management RPCs

In `ConfigService` (`proto/blitz/v1/config.proto`):
- `GetPluginIndexStatus(GetPluginIndexStatusRequest) returns (GetPluginIndexStatusResponse)`: returns `PluginIndexStatus` including `plugin`, `namespace`, `dir`, `open`, `docs`, `nodes`, `edges`, `communities`, and `quotas`.
- `ClearPluginIndex(ClearPluginIndexRequest) returns (ClearPluginIndexResponse)`: cleanly purges the plugin's isolated search and graph index database under `~/.blitz/plugins/<name>/index/`.

### PluginIndexBroker Lifecycle

When a plugin command, hook, or MCP server with `index = ["read", "write"]` executes:
1. `Workspace` creates a scoped lease from `PluginIndexBroker` (`pkg/engine/pluginindex.Broker`), generating a 32-byte constant-time bearer token bound strictly to `urn:blitz:plugins:<plugin-name>`.
2. The broker injects `BLITZ_INDEX_URL` (loopback HTTP), `BLITZ_INDEX_SOCKET` (isolated per-lease Unix socket for offline/network-denied sandboxes), `BLITZ_INDEX_BROKER_TOKEN`, and `BLITZ_INDEX_NAMESPACE`.
3. The broker validates bearer tokens, enforces request body size limits (`4 MiB`), applies per-lease rate limiting (`60 rps`, `120 burst`), routes upsert/delete/query calls to the plugin's isolated index manager, and closes/cleans up ephemeral leases upon command termination.
