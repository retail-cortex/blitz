---
title: Blitz 1.10.1
weight: 1
---

Blitz 1.10.1 is a **security hardening and resilience release** that tightens **plugin trust enforcement, sandbox isolation, OAuth credential boundaries, and scoped index brokers**, while introducing **resilient skill and agent frontmatter loading** so third-party or unrecognized metadata keys never block Studio or runtime discovery.

### Get started

1. Update Blitz. It updates itself, or run `sudo apt upgrade` or `brew upgrade --cask blitz`, or download it from the [GitHub release](https://github.com/retail-cortex/blitz/releases/tag/v1.10.1).
2. Restart the Blitz service when prompted so the updated daemon, Connect RPC definitions, and hardened plugin, OAuth, and index brokers take effect.
3. If you load local plugins via `--plugin-dir` or have modified plugin files on disk, review and approve the updated trust digest when prompted.

### What's new & better

- **Plugin Trust & Sandbox Hardening (`PLG-45`, `PLG-50`, `PLG-52`, `SEC-01`, `SEC-02`).**
  - Enforced hash-pinned plugin trust (`ApplyWithTrust`) before activating plugin hooks, MCP servers, skills, agents, or commands across install, update, trust revocation, and `--plugin-dir` loads, rejecting symlinks on `--plugin-dir` paths.
  - Restricted plugin `mcp.toml` manifests to forbid `sandbox = false`, `auto_approve = true`, and `read_only_tools` privilege overrides.
  - Sandboxed plugin command hooks inside `OSSandbox` with scrubbed environments, removed raw `${BLITZ_PLUGIN_CONFIG}` shell interpolation in `HookConfig.Command`, and enforced live trust checks on hooks, MCP servers, OAuth token resolution, and index broker leases.
- **OAuth Credential Isolation & Redirect Protection (`OAUTH-09`–`OAUTH-13`, `PRJ-24`).**
  - Blocked `.blitz/settings.toml` project hooks from requesting `oauth` or `index` grants and gated all OAuth token and broker delivery strictly on trusted plugin ownership.
  - Hardened HTTP MCP transports (`oauthHeaderTransport`, `headerTransport`) and HTTP hooks (`ScriptHooks.post`) so OAuth bearer tokens and static credentials are never leaked across cross-origin or HTTPS-to-HTTP redirects.
- **Scoped Index Brokers, Quotas & Policy Enforcement (`PIDX-08`–`PIDX-14`, `PLG-48`, `EN-35`).**
  - Enforced strict URN prefix confinement on graph node IDs and edge endpoints (`qualifyNodeID`/`nodeURN` and `validateGraphEntityDoc`) and propagated `:partition` isolation across graph and search upsert, delete, and query paths.
  - Added immediate `RevokePlugin` lease revocation to both `PluginIndexBroker` and OAuth `TokenBroker` on trust revocation, disable, update, removal, and index clear, plus cross-workspace `--plugin-dir` trust synchronization.
  - Enforced enterprise `Org.PluginsOff` policy across all `ConfigService` plugin, marketplace, index, and config RPCs.
  - Rejected `version = "index"` plugin directory collisions, wired manifest `max_docs` quotas into `Manager.SetQuotas`, surfaced hook and MCP `index_scopes` in trust dialogs and installed cards, bounded search push `Title`/`Sections` sizes (`ErrDocTooLarge`) with linear chunking, and added zip-bomb actual-byte accounting, dial-time DNS IP pinning, and remote marketplace SSRF/path confinement.
- **Resilient Skill & Agent Frontmatter Loading & Studio UI (`SK-10a`, `SK-100`, `TIER-02`, `STU-15`).**
  - Replaced strict frontmatter rejection with lenient decoding for both skills and agents so unsupported or third-party frontmatter keys and optional value shapes are ignored cleanly—recorded in additive `ignored_frontmatter` protobuf fields and preserved in place on save—without preventing core skills or agents from loading or opening in Studio.
  - Preserved fail-closed security validation on recognized security and boundary fields (`permission_mode`, `agency_level`, `isolation`, `tier`, and `max_turns` for agents; `execution_hints` and `compiled_reference` failing safe to `Tier3MandatoryApproval` for skill scripts).
  - Added `AgentDefinition.tier` to protobuf definitions and the Desktop `AgentEditor`, and rendered non-blocking ignored-frontmatter notices across `en-US`, `es`, and `fr-CA`.
- **Dependency Security Updates (`TOOL-06`).**
  - Upgraded the Electron desktop runtime (`44.5.1` → `44.13.3`) across all five platform archives (`darwin-arm64`, `darwin-x64`, `linux-arm64`, `linux-x64`, `win32-x64`) and updated npm/UI packages (`dompurify >= 3.5.2`, `parse5 >= 8.1.1`, `es-toolkit >= 1.54.0`, `katex 0.18.11`, `vite 8.3.8`, `vitest 5.0.5`, `happy-dom 21.0.4`, `ws >= 8.23.4`, `source-map-js >= 1.3.0`, `semver >= 7.8.6`), clearing all 24 OSV.dev npm advisories.
  - Upgraded Go modules (`github.com/go-chi/chi/v5` `v5.3.0` → `v5.5.0`, `github.com/google/cel-go` `v0.26.1` → `v0.30.0`, `github.com/antlr4-go/antlr/v4` `v4.13.0` → `v4.13.1`) and refreshed `THIRD_PARTY_NOTICES`; `govulncheck` reports zero vulnerabilities across all six cross-platform release binaries.

### Good to know

- Skills and agents containing third-party or unrecognized frontmatter keys now load cleanly instead of failing discovery, while preserving unknown fields in place when edited in Studio.
- Security-sensitive fields (`permission_mode`, `agency_level`, `isolation`, `tier`, `max_turns`, and skill script execution hints) remain strictly validated and fail closed on invalid values.
- Protobuf additions (`ignored_frontmatter`, `AgentDefinition.tier`, and hook/MCP `index_scopes`) are strictly additive and backwards-compatible with existing clients.
