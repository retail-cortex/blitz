# 020: Scratch Pad & Typed Scratch Files

**Requirement Prefix:** `SCR`

Persistent, typed scratch files scoped to the active workspace by default (`~/.blitz/workspaces/<workspace-id>/scratches/`), with an optional global tier (`~/.blitz/scratches/`), exposed via `blitz.v1.ScratchService` in `blitzd` and integrated across `apps/desktop/web`, `apps/cli`, and `pkg/engine`.

## Requirements

- **SCR-01**: Users can invoke "New Scratch File" via menu, Explorer toolbar, Command Palette, or shortcut (`Cmd/Ctrl+Shift+Alt+N`). A filterable type picker lists supported languages/extensions. Defaults to the active workspace; falls back to Global if no workspace is open.
- **SCR-02**: Users can explicitly invoke "New Global Scratch File" from the Command Palette or the Global subgroup's `+` button in the Explorer.
- **SCR-03**: Selecting a type immediately creates and opens the next available `scratch[_N].<ext>` in the target scope without prompting for a filename.
- **SCR-04**: If text is selected in an active editor when "New Scratch File" is invoked, the new scratch file is pre-populated with the selection and defaults to the source file's language/extension.
- **SCR-05**: Users may create an unlimited number of scratch files across any combination of types in either scope. All scratch files auto-save on debounce (500ms) and persist across app restarts.
- **SCR-06**: Users can rename a scratch file or invoke "Change Language / Type", updating the file extension on disk and refreshing editor syntax highlighting.
- **SCR-07**: Users can move or copy a scratch file between Workspace and Global scopes, or Promote to Workspace (move/copy into the actual Git repository via drag-and-drop or a workspace path picker).
- **SCR-08**: Users can delete individual scratch files from the Explorer or Command Palette. Empty, unmodified scratch files are automatically pruned on tab close if never edited.
- **SCR-09**: The Explorer's "Scratches" section supports sorting by Last Modified or Name, and optional grouping by file type/extension.
- **SCR-10**: A "New Scratch Buffer" command creates a plain-text `buffer_1.txt`..`buffer_5.txt` in the active scope without a type picker; after 5 buffers, it rotates back to `buffer_1.txt` (prompting before clearing if non-empty).
- **SCR-11**: Neither workspace nor global scratches are included in automatic workspace indexing, `ripgrep` searches, or `AGENTS.md` / `GEMINI.md` discovery.
- **SCR-12**: Users can reference a scratch file in a chat prompt using `@scratch:<filename>` or `@global-scratch:<filename>`, or by clicking "Attach to Session" in the scratch editor's toolbar (with a configurable 5 MB soft warning).
- **SCR-13**: Global scratches are never mounted into the OS sandbox (Seatbelt/bubblewrap). Workspace scratches are excluded from the sandbox by default, and can optionally be mounted read-only when explicitly attached to an agent session.
