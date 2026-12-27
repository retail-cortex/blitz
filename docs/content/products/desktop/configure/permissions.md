---
title: Permissions & Secrets
weight: 80
---

- **Permissions** holds the rules for every workspace: **allow** runs matching actions without asking, **ask** always asks, **deny** never runs them; deny wins over ask, and ask over allow. **Try it on** checks a command or path against them. **Allow common read-only commands** lets `ls`, `cat`, `grep`, `git status` (and Windows/PowerShell read-only commands) run without asking. [Safety](../../../guide/safety.md) has the rules' syntax.
- **Secrets** holds tokens and passwords every workspace can use as `{secrets:global:name}`, kept in the keychain and put in only as Blitz calls the model.

![Settings › Permissions: a deny rule, an allow rule and Try it on](../../../../images/desktop/settings-permissions.png)
