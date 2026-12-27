---
title: Scratch pad
weight: 56
---

Persistent, typed scratch files let you jot down SQL snippets, test payloads, notes, or code fragments without cluttering your repository. Workspace scratches live in `~/.blitz/workspaces/<workspace-id>/scratches/`, and global scratches live in `~/.blitz/scratches/`.

## Creating and editing scratches

- **New Scratch File** (`Cmd/Ctrl+Shift+Alt+N`, menu, Explorer toolbar, or Command Palette): Opens a filterable language/extension picker and immediately creates the next available `scratch[_N].<ext>` in the active workspace (or globally if no workspace is open). If text is selected in the active editor, the scratch is pre-populated with that selection and defaults to the same language.
- **New Global Scratch File**: Available from the Command Palette or the **Global** subgroup's `+` button in the Explorer.
- **New Scratch Buffer**: Creates a plain-text rotating buffer (`buffer_1.txt` through `buffer_5.txt`) with no type picker. After 5 buffers it rotates back to `buffer_1.txt`, prompting before clearing if non-empty.
- **Auto-save & cleanup**: Scratches auto-save on a 500 ms debounce and persist across restarts. Empty, unmodified scratch files are automatically pruned when their tab is closed.

## Organizing and promoting

- Sort scratches in the Explorer's **Scratches** section by **Last Modified** or **Name**, and optionally group by file type/extension.
- **Rename** a scratch file or run **Change Language / Type** to update its extension and syntax highlighting on disk.
- Move or copy between **Workspace** and **Global** scopes, or **Promote to Workspace** to move or copy a scratch directly into your git repository.

## Using scratches in chat and sandbox boundaries

- Reference a scratch in a prompt with `@scratch:<filename>` or `@global-scratch:<filename>`, or click **Attach to Session** in the scratch editor's toolbar (soft warning above 5 MB).
- Neither workspace nor global scratches are included in automatic workspace search indexing, `ripgrep` searches, or `AGENTS.md` / `GEMINI.md` discovery.
- Global scratches are never mounted into the OS sandbox (Seatbelt/bubblewrap). Workspace scratches stay excluded from the sandbox by default and are mounted read-only only when explicitly attached to a session.

## CLI parity

`blitz scratch` manages scratch files from the terminal using the same `blitz.v1.ScratchService` API exposed by `blitzd` (including `--global` and `--edit` flags).
