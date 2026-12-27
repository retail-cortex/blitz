---
title: Blitz 1.5.4
weight: 11
---

Blitz 1.5.4 brings a **Claude-style interactive multi-line CLI composer with bracketed paste**, **a public read-only GCS Bazel remote cache**, and **internal package modularity and test coverage improvements**.

### What's new & better

- **Interactive multi-line CLI composer & bracketed paste (`TUI-11`, `TUI-12`, `TUI-14`).**
  - Replaced `ergochat/readline` with a native raw-mode multi-line composer in `apps/cli/internal/tui/`: `Shift+Enter`, `Option+Enter`, `Ctrl+J`, and trailing `\` insert newlines while `Enter` submits, and `Up`/`Down` navigate wrapped and multi-line rows before recalling history.
  - Enabled terminal bracketed paste mode (`\x1b[?2004h`/`l`): multi-line or large source-code pastes collapse cleanly into atomic `[Pasted text #N +M lines]` chips in the composer box and expand automatically on submit or `Ctrl+G` (`$EDITOR`).
  - Preserved inline `/command` and `@path` completion menus, fuzzy Tab, dimmed ghost-text hints (`→`), `Ctrl+R` incremental history search, `Shift+Tab` mode cycling, `Esc Esc` clear/`/rewind`, custom `[commands]` bindings, and `ui.editor = "vim"` modal editing.
- **Public read-only Bazel remote cache.**
  - Configured `.bazelrc` to read from `https://storage.googleapis.com/blitz-bazel-cache` (`--remote_upload_local_results=false`), while `main` CI populates the cache via Workload Identity Federation so local and PR builds get prebuilt cache hits without credentials.
- **Package modularity & coverage hardening.**
  - Split monolithic files across `pkg/client/`, `pkg/config/`, `pkg/a2ui/`, `pkg/acp/bridge/`, `pkg/catalog/`, `pkg/agentpkg/`, and `pkg/api/` into smaller, focused modules.
  - Closed coverage gaps across `pkg/engine/search/`, `pkg/skillreg/`, `pkg/atomicfile/`, `pkg/fileview/`, `pkg/pdftext/`, `pkg/sandboxsetup/`, `pkg/secretscan/`, `pkg/shellpath/`, `pkg/socket/`, and `pkg/engine/jsonl/`.

### Fixes & hardening

- **Dynamic Desktop cost & usage updates (`DSK-39a`, `DSK-78`, `SRV-08`).**
  - Fixed `Conversation` / `useTurnStream` to pass `sessionId` to `SessionService.GetUsage`, guard against stale responses from prior threads, persist live `st.total` across parallel/worktree thread switches, and refresh on `flowStep` events.
  - Updated `SessionService.GetUsage(SessionId)` and `Workspace.ContextOf` to use read-only session existence checks (`Storage.Has`) and return full compaction/context metadata alongside live usage.
  - Added debounced, flicker-free live refreshes in `UsageDrawer` via `usageUpdated` events when turns progress or complete.
- **CLI Markdown stream flush panic fix.**
  - Reset `markdownStream.scan` alongside `pending` in `Flush()` (plus bounds guarding in `blockScan.next`) so mid-turn flushes on tool calls or notices cannot panic with an out-of-range slice on the next streamed chunk.
- **Desktop terminal viewport clipping fix (`TRM-20`).**
  - Wrapped xterm's mount node in an unpadded `.terminal-canvas` inside `.terminal-host` so `@xterm/addon-fit` measures the inner padded area rather than `.terminal-host`'s border-box height, preventing the bottom prompt row from clipping behind the drawer tab bar.
