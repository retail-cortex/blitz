---
title: Install Python and TypeScript language servers on Windows
weight: 1
---

Blitz now recognizes the standard Windows `npm.cmd` launcher and `.cmd` shims
when you install Pyright, TypeScript, or the TypeScript language server, and
supports co-located sandboxed Node.js in `~/.blitz`. If installation previously
failed with "npm.exe not found", retry it in
**Workspace Settings → Settings → Environment & Toolchains**.

TypeScript is also configurable as its own version pin (auto-suggested from
`package.json`), so `typescript-language-server` resolves the matching
`tsserver.js` without hardcoding a major version.
