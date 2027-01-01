/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

// A fake Blitz service for working on the page without one (?fake in a
// development build). It keeps a little state in memory and scripts turns
// so every state of the conversation can be seen: streamed Markdown,
// thinking, tool calls, a task list, an approval and a plan review.
import { createRouterTransport } from "@connectrpc/connect";
import { setTransport } from "../api";
import { ConfigService, KeySource } from "../gen/blitz/v1/config_pb";
import { EnvironmentService } from "../gen/blitz/v1/environment_pb";
import { FileService } from "../gen/blitz/v1/file_pb";
import { LanguageService } from "../gen/blitz/v1/language_pb";
import { ScratchScope, ScratchService } from "../gen/blitz/v1/scratch_pb";
import { SessionService } from "../gen/blitz/v1/session_pb";
import { TerminalService } from "../gen/blitz/v1/terminal_pb";
import { VoiceService } from "../gen/blitz/v1/voice_pb";
import { WorkerService } from "../gen/blitz/v1/worker_pb";
import { WorkspaceService } from "../gen/blitz/v1/workspace_pb";
import { fakePersonalities, fakePersonalityIn, scopeConfig } from "./fakeConfigData";
import { fakeConfigService } from "./fakeConfigService";
import { fakeEnvironmentService, fakeLanguageService } from "./fakeEnvironment";
import { fakeFileService } from "./fakeFileService";
import { fakeParam, keepalivesFor } from "./fakeHelpers";
import { fakeScratchService } from "./fakeScratchService";
import { fakeSessionService } from "./fakeSessionService";
import { fakeTerminals } from "./fakeTerminal";
import { fakeVoice } from "./fakeVoice";
import { installFakeWebPreview } from "./fakeWebPreview";
import { fakeWorkerService } from "./fakeWorkerService";
import { fakeFiles } from "./fakeWorkspaceFiles";
import { fakeExternalRootsFor, fakeWorkspaceService, type FakeExternalDirEntry } from "./fakeWorkspaceService";

/** Replaces the service with the in-page fake (development: ?fake). */
export function installFake() {
  if (fakeParam("webpreview")) installFakeWebPreview();
  setTransport(
    createRouterTransport((router) => {
      // Every server stream with the page server's keepalives in it.
      const service = keepalivesFor(router);
      const externalDirs = new Map<string, FakeExternalDirEntry[]>();
      service(SessionService, fakeSessionService());
      service(WorkspaceService, fakeWorkspaceService({ externalDirs }));
      service(ConfigService, fakeConfigService());
      service(EnvironmentService, fakeEnvironmentService());
      service(LanguageService, fakeLanguageService());
      service(TerminalService, fakeTerminals());
      service(
        VoiceService,
        fakeVoice((workspace) => {
          const p = fakePersonalities().find((x) => x.name === fakePersonalityIn(workspace));
          return { voice: p?.voice ?? "", locale: p?.locale ?? "", speed: p?.speed ?? 0, pitch: p?.pitch ?? 0 };
        }, () => [KeySource.KEYCHAIN, KeySource.ENVIRONMENT].includes(scopeConfig("").keys.openai)),
      );
      service(FileService, fakeFileService({ getExternalRoots: (ws) => fakeExternalRootsFor(externalDirs, ws) }));
      service(
        ScratchService,
        fakeScratchService({
          initial: [
            { scope: ScratchScope.WORKSPACE, workspaceId: "/home/me/shop", name: "scratch.sql", content: "SELECT id, total FROM orders ORDER BY created_at DESC LIMIT 20;\n" },
            { scope: ScratchScope.GLOBAL, name: "scratch.md", content: "# Global Notes\n\nQuick reminders across workspaces.\n" },
          ],
          onPromote: (_ws, rel, content) => {
            fakeFiles.set(rel, new TextDecoder().decode(content));
          },
        }),
      );
      service(WorkerService, fakeWorkerService());
    }),
  );
}
