/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

// Implements: ENV-01, ENV-02, ENV-03, ENV-04, ENV-05, ENV-06, ENV-07

import { create } from "@bufbuild/protobuf";
import { Code, ConnectError, type ServiceImpl } from "@connectrpc/connect";
import {
  EnvironmentService,
  EnvironmentToolSchema,
  InstallPhase,
  InstallToolEventSchema,
  ToolKind,
  ToolSource,
  ToolStatus,
  type EnvironmentTool,
} from "../gen/blitz/v1/environment_pb";
import { LanguageService, ServerState } from "../gen/blitz/v1/language_pb";
import { now, sleep } from "./fakeHelpers";

interface FakeToolRecord {
  id: string;
  displayName: string;
  kind: ToolKind;
  language: string;
  detectedInWorkspace: boolean;
  status: ToolStatus;
  source: ToolSource;
  resolvedPath: string;
  installedVersion: string;
  pinnedVersion: string;
  pinSource: string;
  sandboxInstallable: boolean;
  installCommand: string;
  missingPrerequisite: string;
  installedVersions: string[];
  latestVersion: string;
}

interface WorkspaceEnvState {
  preferSandbox: boolean;
  tools: Map<string, FakeToolRecord>;
}

const TOOLS_DIR = "~/.blitz/tools";
const BIN_DIR = "~/.blitz/bin";

function seedTools(): FakeToolRecord[] {
  return [
    {
      id: "gopls",
      displayName: "gopls (Go)",
      kind: ToolKind.LSP,
      language: "go",
      detectedInWorkspace: true,
      status: ToolStatus.READY,
      source: ToolSource.BLITZ_SANDBOX,
      resolvedPath: `${BIN_DIR}/gopls`,
      installedVersion: "0.18.1",
      pinnedVersion: "0.18.1",
      pinSource: ".blitz/settings.toml",
      sandboxInstallable: true,
      installCommand: "go install golang.org/x/tools/gopls@latest",
      missingPrerequisite: "",
      installedVersions: ["0.18.1"],
      latestVersion: "0.18.1",
    },
    {
      id: "typescript-language-server",
      displayName: "typescript-language-server (TypeScript)",
      kind: ToolKind.LSP,
      language: "typescript",
      detectedInWorkspace: true,
      status: ToolStatus.READY,
      source: ToolSource.BLITZ_SANDBOX,
      resolvedPath: `${BIN_DIR}/typescript-language-server`,
      installedVersion: "4.3.3",
      pinnedVersion: "",
      pinSource: "",
      sandboxInstallable: true,
      installCommand: "npm install -g typescript-language-server typescript",
      missingPrerequisite: "",
      installedVersions: ["4.3.3"],
      latestVersion: "4.3.3",
    },
    {
      id: "pyright",
      displayName: "Pyright (Python)",
      kind: ToolKind.LSP,
      language: "python",
      detectedInWorkspace: false,
      status: ToolStatus.MISSING,
      source: ToolSource.NONE,
      resolvedPath: "",
      installedVersion: "",
      pinnedVersion: "",
      pinSource: "",
      sandboxInstallable: true,
      installCommand: "uv tool install pyright",
      missingPrerequisite: "",
      installedVersions: [],
      latestVersion: "1.1.396",
    },
    {
      id: "starpls",
      displayName: "starpls (Starlark / Bazel)",
      kind: ToolKind.LSP,
      language: "starlark",
      detectedInWorkspace: false,
      status: ToolStatus.MISSING,
      source: ToolSource.NONE,
      resolvedPath: "",
      installedVersion: "",
      pinnedVersion: "",
      pinSource: "",
      sandboxInstallable: true,
      installCommand: "brew install starpls",
      missingPrerequisite: "",
      installedVersions: [],
      latestVersion: "0.1.22",
    },
    {
      id: "node",
      displayName: "Node.js",
      kind: ToolKind.RUNTIME,
      language: "javascript",
      detectedInWorkspace: true,
      status: ToolStatus.READY,
      source: ToolSource.BLITZ_SANDBOX,
      resolvedPath: `${TOOLS_DIR}/node/22.14.0/bin/node`,
      installedVersion: "22.14.0",
      pinnedVersion: "22.14.0",
      pinSource: ".nvmrc",
      sandboxInstallable: true,
      installCommand: "blitz env install node",
      missingPrerequisite: "",
      installedVersions: ["22.14.0", "20.18.0"],
      latestVersion: "22.14.0",
    },
    {
      id: "go",
      displayName: "Go",
      kind: ToolKind.RUNTIME,
      language: "go",
      detectedInWorkspace: true,
      status: ToolStatus.READY,
      source: ToolSource.SYSTEM_PATH,
      resolvedPath: "/usr/local/go/bin/go",
      installedVersion: "1.27.5",
      pinnedVersion: "1.27",
      pinSource: "go.mod",
      sandboxInstallable: false,
      installCommand: "brew install go",
      missingPrerequisite: "",
      installedVersions: ["1.27.5"],
      latestVersion: "1.27.5",
    },
    {
      id: "uv",
      displayName: "uv (Python)",
      kind: ToolKind.RUNTIME,
      language: "python",
      detectedInWorkspace: false,
      status: ToolStatus.READY,
      source: ToolSource.BLITZ_SANDBOX,
      resolvedPath: `${BIN_DIR}/uv`,
      installedVersion: "0.6.10",
      pinnedVersion: "",
      pinSource: "",
      sandboxInstallable: true,
      installCommand: "blitz env install uv",
      missingPrerequisite: "",
      installedVersions: ["0.6.10"],
      latestVersion: "0.6.10",
    },
  ];
}

function toProto(r: FakeToolRecord): EnvironmentTool {
  return create(EnvironmentToolSchema, {
    id: r.id,
    displayName: r.displayName,
    kind: r.kind,
    language: r.language,
    detectedInWorkspace: r.detectedInWorkspace,
    status: r.status,
    source: r.source,
    resolvedPath: r.resolvedPath,
    installedVersion: r.installedVersion,
    pinnedVersion: r.pinnedVersion,
    pinSource: r.pinSource,
    sandboxInstallable: r.sandboxInstallable,
    installCommand: r.installCommand,
    missingPrerequisite: r.missingPrerequisite,
    installedVersions: [...r.installedVersions],
  });
}

function recomputeStatus(r: FakeToolRecord): void {
  if (!r.installedVersion) {
    r.status = ToolStatus.MISSING;
    r.source = ToolSource.NONE;
    r.resolvedPath = "";
    return;
  }
  if (r.pinnedVersion && !r.installedVersion.startsWith(r.pinnedVersion)) {
    r.status = ToolStatus.VERSION_MISMATCH;
    return;
  }
  r.status = ToolStatus.READY;
}

/** Returns the fake ConnectRPC handler implementation for EnvironmentService. */
export function fakeEnvironmentService(): ServiceImpl<typeof EnvironmentService> {
  const byWorkspace = new Map<string, WorkspaceEnvState>();

  const envFor = (workspaceDir: string): WorkspaceEnvState => {
    const key = workspaceDir || "/home/me/shop";
    let state = byWorkspace.get(key);
    if (!state) {
      state = {
        preferSandbox: true,
        tools: new Map(seedTools().map((t) => [t.id, t])),
      };
      byWorkspace.set(key, state);
    }
    return state;
  };

  return {
    checkEnvironment: ({ workspaceDir }) => {
      const env = envFor(workspaceDir);
      return {
        tools: [...env.tools.values()].map(toProto),
        preferSandbox: env.preferSandbox,
        toolsDir: TOOLS_DIR,
        binDir: BIN_DIR,
      };
    },

    installTool: async function* ({ workspaceDir, toolId, version }) {
      const env = envFor(workspaceDir);
      const tool = env.tools.get(toolId);
      if (!tool) {
        yield create(InstallToolEventSchema, {
          phase: InstallPhase.FAILED,
          message: `unknown tool "${toolId}"`,
          progressPercent: 0,
        });
        return;
      }
      const targetVersion = version.trim() || tool.pinnedVersion || tool.latestVersion;
      yield create(InstallToolEventSchema, {
        phase: InstallPhase.DOWNLOADING,
        message: `Downloading ${tool.id} ${targetVersion}`,
        progressPercent: 25,
      });
      await sleep(60);
      yield create(InstallToolEventSchema, {
        phase: InstallPhase.VERIFYING,
        message: `Verifying checksum for ${tool.id} ${targetVersion}`,
        progressPercent: 55,
      });
      await sleep(50);
      yield create(InstallToolEventSchema, {
        phase: InstallPhase.INSTALLING,
        message: `Installing ${tool.id} ${targetVersion} into ${TOOLS_DIR}`,
        progressPercent: 80,
      });
      await sleep(50);

      tool.installedVersion = targetVersion;
      tool.source = ToolSource.BLITZ_SANDBOX;
      tool.resolvedPath = tool.kind === ToolKind.RUNTIME ? `${TOOLS_DIR}/${tool.id}/${targetVersion}/bin/${tool.id}` : `${BIN_DIR}/${tool.id}`;
      if (!tool.installedVersions.includes(targetVersion)) {
        tool.installedVersions = [targetVersion, ...tool.installedVersions];
      }
      recomputeStatus(tool);

      if (tool.kind === ToolKind.LSP) {
        yield create(InstallToolEventSchema, {
          phase: InstallPhase.RESTARTING_LSP,
          message: `Restarting ${tool.language} language server`,
          progressPercent: 95,
        });
        await sleep(40);
      }
      yield create(InstallToolEventSchema, {
        phase: InstallPhase.DONE,
        message: `Installed ${tool.id} ${targetVersion}`,
        progressPercent: 100,
        tool: toProto(tool),
      });
    },

    uninstallTool: ({ workspaceDir, toolId, version }) => {
      const env = envFor(workspaceDir);
      const tool = env.tools.get(toolId);
      if (!tool) throw new ConnectError(`tool "${toolId}" not found`, Code.NotFound);
      const v = version.trim();
      if (v) {
        tool.installedVersions = tool.installedVersions.filter((x) => x !== v);
      } else {
        tool.installedVersions = [];
      }
      tool.installedVersion = tool.installedVersions[0] ?? "";
      recomputeStatus(tool);
      return {};
    },

    setWorkspaceVersions: ({ workspaceDir, preferSandbox, versions }) => {
      const env = envFor(workspaceDir);
      if (preferSandbox !== undefined) env.preferSandbox = preferSandbox;
      for (const [id, pinned] of Object.entries(versions)) {
        const tool = env.tools.get(id);
        if (!tool) continue;
        tool.pinnedVersion = pinned.trim();
        tool.pinSource = tool.pinnedVersion ? ".blitz/settings.toml" : "";
        recomputeStatus(tool);
      }
      return {};
    },
  };
}

/** Returns a lightweight fake ConnectRPC implementation for LanguageService so LanguageServers renders cleanly in ?fake. */
export function fakeLanguageService(): ServiceImpl<typeof LanguageService> {
  let repoCodeState = "trusted";
  const started = now();
  const impl: Partial<ServiceImpl<typeof LanguageService>> = {
    openDocument: ({ path }) => ({
      document: `doc:${path}`,
      language: path.endsWith(".go") ? "go" : path.endsWith(".ts") || path.endsWith(".tsx") ? "typescript" : "",
      state: path.endsWith(".go") || path.endsWith(".ts") || path.endsWith(".tsx") ? ServerState.READY : ServerState.NONE,
      detail: "",
      install: "",
    }),
    changeDocument: () => ({}),
    closeDocument: () => ({}),
    keepDocuments: () => ({ documents: [] }),
    complete: () => ({ items: [], incomplete: false }),
    hover: () => ({ text: "" }),
    definition: () => ({ locations: [] }),
    references: () => ({ locations: [] }),
    semanticTokens: () => ({ tokens: [] }),
    watchDiagnostics: async function* (_req, ctx) {
      while (!ctx.signal.aborted) {
        await sleep(30_000);
      }
    },
    getLanguageStatus: () => ({
      servers: [
        { language: "go", command: ["gopls", "serve"], extensions: [".go"], state: ServerState.READY, since: started, error: "", install: "" },
        { language: "typescript", command: ["typescript-language-server", "--stdio"], extensions: [".ts", ".tsx", ".js"], state: ServerState.READY, since: started, error: "", install: "" },
        { language: "python", command: ["pyright-langserver", "--stdio"], extensions: [".py"], state: ServerState.MISSING, error: "", install: "uv tool install pyright" },
      ],
      untrusted: false,
      repoCode: repoCodeState,
      repoCodeFiles: [],
    }),
    restartLanguageServer: () => ({}),
    trustLanguageCode: ({ trusted }) => {
      repoCodeState = trusted ? "trusted" : "declined";
      return {};
    },
  };
  return impl as ServiceImpl<typeof LanguageService>;
}
