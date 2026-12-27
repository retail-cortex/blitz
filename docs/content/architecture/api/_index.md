---
title: API reference
weight: 25
sidebar:
  open: false
---

The service's API, one page per proto file in `proto/blitz/v1`: each message, enum and service as a table and a Mermaid class diagram. The pages are generated from the protos by [proto-gen-md-diagrams](https://github.com/GoogleCloudPlatform/proto-gen-md-diagrams) when the site is built (`//docs:api`), so they can't drift from the API. [The service API](../service-api.md) explains the design.

| Proto | Service | |
|---|---|---|
| [`session.proto`](session.md) | `SessionService` | Sessions, running turns, steering, approvals and answers |
| [`turn.proto`](turn.md) | | A turn and the events it streams |
| [`workspace.proto`](workspace.md) | `WorkspaceService` | Agents, models, settings, context, changes, extensions, images, search |
| [`file.proto`](file.md) | `FileService` | The workspace's files, for the desktop app |
| [`language.proto`](language.md) | `LanguageService` | Language servers for the editor: completion, hover, definitions, problems |
| [`terminal.proto`](terminal.md) | `TerminalService` | The window's terminals: the person's shell in a PTY, its output streamed (spec_062) |
| [`config.proto`](config.md) | `ConfigService` | The settings files and API keys |
| [`worker.proto`](worker.md) | `WorkerService` | Jobs and their runs |
| [`environment.proto`](environment.md) | `EnvironmentService` | Runtime environment detection, toolchains, and workspace environment |
| [`scratch.proto`](scratch.md) | `ScratchService` | Ephemeral scratch pads and promotion to workspace files |
| [`voice.proto`](voice.md) | `VoiceService` | Speech-to-text and text-to-speech voice capabilities |
