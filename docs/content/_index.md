---
title: Blitz
cascade:
  type: docs
---

Blitz is a zero-gimmick, high-performance Go coding agent (kind: software) comprising a fast terminal CLI (`blitz`), a persistent background daemon (`blitzd`), an Electron desktop IDE, and IDE extensions for VS Code and JetBrains.

> **Zero gimmick**: Blitz runs locally on your machine with strict sandboxing, least-privilege tool use, declarative table-driven tests, and transparent cost tracking.

## Explore the Documentation

- [**Getting Started**](getting-started/) — Install Blitz, launch the daemon, connect your models, and start your first session.
- [**Products**](products/) — Explore the CLI, Electron desktop app, background service, VS Code extension, and JetBrains plugin.
- [**User Guide**](guide/) — Deep dives on model tiering, OAuth, ACP adapters, plugins, rules, guardrails, and tools.
- [**Architecture**](architecture/) — Understand Blitz's monorepo architecture, Connect RPC contracts, and execution engine.

## Key Capabilities

- [**Model Tiering**](guide/model-tiering.md) — Route routine work to fast, low-cost models and escalate hard turns to frontier models.
- [**OAuth 2.0 PKCE**](guide/oauth.md) — Secure OAuth authentication for Google, GitHub, and custom providers with keychain integration.
- [**Self-Improvement**](guide/self-improvement.md) — Automated skill, agent, and prompt optimization (SIFT) with judge evaluation.
- [**Plugins & Marketplaces**](guide/plugins.md) — Extend Blitz with URN-namespaced tools, semantic search, and knowledge graph indices.
- [**Safety & Sandboxing**](guide/safety.md) — Bubblewrap, gVisor, permission gates, and redacting logs to protect your host.
- [**Office Deliverables**](guide/presentations-and-documents.md) — Pure-Go PowerPoint (.pptx), Word (.docx), Excel (.xlsx), and interactive HTML slides.
