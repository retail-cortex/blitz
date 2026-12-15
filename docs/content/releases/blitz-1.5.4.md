---
title: Blitz 1.5.4
weight: 1
---

Blitz 1.5.4 focuses on **internal package modularity and test coverage** across `pkg/` and **faster contributor builds with a public read-only Bazel remote cache**.

### What's new & better

- **Public read-only Bazel remote cache.**
  - Configured `.bazelrc` to read from `https://storage.googleapis.com/blitz-bazel-cache` (`--remote_upload_local_results=false`), while `main` CI populates the cache via Workload Identity Federation so local and PR builds get prebuilt cache hits without credentials.
- **Package modularity & coverage hardening.**
  - Split monolithic files across `pkg/client/`, `pkg/config/`, `pkg/a2ui/`, `pkg/acp/bridge/`, `pkg/catalog/`, `pkg/agentpkg/`, and `pkg/api/` into smaller, focused modules.
  - Closed coverage gaps across `pkg/engine/search/`, `pkg/skillreg/`, `pkg/atomicfile/`, `pkg/fileview/`, `pkg/pdftext/`, `pkg/sandboxsetup/`, `pkg/secretscan/`, `pkg/shellpath/`, `pkg/socket/`, and `pkg/engine/jsonl/`.
