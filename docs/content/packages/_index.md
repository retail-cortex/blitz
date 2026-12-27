---
title: Shared packages
weight: 45
---

The packages under `pkg/` (57 in total) are shared by the apps. Each is a Go package in the one module, `github.com/retail-cortex/blitz`, and every package and exported name is documented in the code (`go doc`, or your editor). These pages say what each is for and who uses it. [Architecture](../architecture/_index.md#the-dependency-rules) has the rules for who may depend on what.

## Core & documented packages

| Package | Layer | |
|---|---|---|
| [`api`](api.md) | Contract | `Backend`, and the values, events and errors front ends see |
| [`client`](client.md) | Contract | `Backend` over the service's socket |
| [`socket`](socket.md) | Contract | Where the service listens, and how to reach it |
| [`service`](service.md) | Service | The Blitz service itself, so another program can run it |
| [`engine`](engine.md) | Engine | Blitz without a user interface, and its 37 subpackages |
| [`acp`](acp.md) | Shared | Agent Client Protocol (ACP) client for external agent hosts |
| [`catalog`](catalog.md) | Shared | An organization's catalog, checked as Blitz reads it |
| [`config`](config.md) | Shared | Settings: loading, layering and editing `.env.toml` |
| [`docx`](docx.md) | Shared | Pure-Go Markdown-to-Word (`.docx`) writer |
| [`enterprise`](enterprise.md) | Shared | Organization service discovery, sign-in, and client helpers |
| [`guardrails`](guardrails.md) | Shared | Blitz's guardrails on a model's request and reply, for a gateway |
| [`i18n`](i18n.md) | Shared | Message catalogs and locales |
| [`images`](images.md) | Shared | Preparing pictures for vision models |
| [`legal`](legal.md) | Shared | The license texts every program shows |
| [`loginitem`](loginitem.md) | Shared | Starting the service at login |
| [`oauth`](oauth.md) | Shared | OAuth 2.0 PKCE loopback auth, token refresh, and broker |
| [`observability`](observability.md) | Shared | The diagnostic log and OpenTelemetry |
| [`plugins`](plugins.md) | Shared | Installing and loading Blitz plugins (`plugin.toml`) |
| [`pptx`](pptx.md) | Shared | Pure-Go PowerPoint (`.pptx`) and HTML slide deck writer |
| [`redact`](redact.md) | Shared | Masking secrets before they're written |
| [`remote`](remote.md) | Shared | Scoped remote-control transports (Slack Socket Mode, mTLS, org-relay) |
| [`sandboxsetup`](sandboxsetup.md) | Shared | Whether Linux's sandbox runs, and an AppArmor profile that lets it |
| [`scratch`](scratch.md) | Shared | Persistent workspace and global scratch pads |
| [`secrets`](secrets.md) | Shared | API keys in the OS keychain |
| [`terminal`](terminal.md) | Shared | Cross-platform PTY terminal sessions |
| [`textutil`](textutil.md) | Shared | Small string helpers |
| [`toolchain`](toolchain.md) | Shared | Workspace language detection and isolated `~/.blitz` toolchains |
| [`urn`](urn.md) | Shared | Canonical Blitz resource names (`urn:blitz:...`) |
| [`webui`](webui.md) | Shared | Embedded web UI assets and serving helpers |
| [`worktree`](worktree.md) | Shared | Git worktree isolation for parallel work |
| [`xlsx`](xlsx.md) | Shared | Excel (`.xlsx`) workbook reading, editing, and writing |

## Utility & supporting packages

| Package | |
|---|---|
| `a2ui` | A2UI v0.9 form messages for workflow human tasks (`spec_043_workflows`) |
| `activity` | Daily active-install ping tracking in `~/.blitz/activity.json` (`spec_054_active_installs`) |
| `agentpkg` | Versioned agentic asset package format (`spec_065_packages`) |
| `atomicfile` | Crash-safe atomic file replacement |
| `fileview` | Opening files/folders in system viewers without executing them |
| `gitcred` | Git credential helper for organization services (`spec_053_enterprise`) |
| `jobspec` | `WORKER.md` schedule and target parser |
| `markdown` | Shared GFM + math Markdown parser used by exporters |
| `mcpauth` | OAuth 2.0 PKCE sign-in for HTTP MCP servers (`spec_027_parity`) |
| `modelfacts` | Learned model capability/refusal cache (`spec_056_conversation_adapters`) |
| `netutil` | Race-free CA loading, transport cloning, and bounded HTTP clients |
| `orgsync` | Background organization workspace sync (`spec_053_enterprise`) |
| `ostrash` | Platform OS trash/recycle bin helpers |
| `packages` | Workspace asset package installation and lockfile verification (`spec_065_packages`) |
| `pagehost` | Host RPC bridge for the desktop page (`blitz-tray --serve`) |
| `pageserver` | Proxy and loopback HTTPS server putting the desktop page in front of `blitzd` |
| `pdftext` | Defensive PDF detection, page counting, and text extraction |
| `runmerge` | Merging job run branches back into a workspace's main branch |
| `secretscan` | Secret detection for pre-commit hooks (`spec_051_secret_hooks`) |
| `selfupdate` | Release discovery, verification, and installation for `blitz update` |
| `shellpath` | Resolving executables on an interactive login shell's `PATH` |
| `signedin` | Local browser sign-in completion callback page |
| `signin` | Vendor CLI sign-in helpers (`gcloud`, `ant`, `aws`, `az`) |
| `skillreg` | Installing SHA-256-pinned skills from registries (`spec_013_skills`) |
| `userdocs` | Reading and searching embedded user documentation (`spec_067_cli_parity`) |
| `wininstall` | Windows installer helpers |

The API protos, `proto/blitz/v1`, are shared too: see [the service API](../architecture/service-api.md).
