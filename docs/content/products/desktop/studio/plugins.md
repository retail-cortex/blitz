---
title: Plugins
weight: 45
---

**Workspace Settings › Plugins** manages the plugins active in this workspace: their trust state, enable/disable switches, dynamic configuration forms, and isolated knowledge graph indexing (`urn:blitz:plugins:<name>`).

## Open it

Click the workspace settings icon in the top bar and choose **Plugins**. All Workspace Settings entries appear once **Show advanced** is on, in the Settings title bar.

![Workspace Settings › Plugins: workspace plugins, trust status, and configuration controls](../../../../images/desktop/studio-plugins.png)

## What you can do

- **Inspect & toggle plugins**: see every plugin available to this workspace and whether it is enabled, trusted, or awaiting review.
- **Configure parameters**: plugins that declare a `config-parameters.json` schema render dynamic settings forms whose values are passed to plugin processes via `BLITZ_PLUGIN_CONFIG`.
- **Manage URN indexing**: inspect or clear a plugin's isolated knowledge graph index (the UI counterpart to `blitz plugin index status|clear <name>`).
- **Global plugins & marketplaces**: install, update, or remove plugins across all workspaces in [Settings › Plugins](../configure/plugins.md).

More: [Plugins](../../../guide/plugins.md).
