/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

// Unit tests for LanguageServers and ToolchainList
// (.agents/specs/021-environment-toolchain.md; Implements: ENV-07).

import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { createRouterTransport, type ServiceImpl } from "@connectrpc/connect";
import { SnackbarProvider } from "@blitz/webui";
import { Window } from "happy-dom";
import { act } from "react";
import type { Root } from "react-dom/client";
import { afterAll, afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { setTransport } from "./api";
import { SUPPORTED_TOOL_SPECS } from "./environment/format";
import { resetEnvironmentStoreForTest } from "./environment/useEnvironment";
import {
  EnvironmentService,
  EnvironmentToolSchema,
  InstallPhase,
  InstallToolEventSchema,
  ToolKind,
  ToolSource,
  ToolStatus,
  type EnvironmentTool,
} from "./gen/blitz/v1/environment_pb";
import { LanguageService, ServerState } from "./gen/blitz/v1/language_pb";

const win = new Window({ url: "http://localhost/" });
win.document.write("<!doctype html><html><head></head><body></body></html>");

let createRoot: typeof import("react-dom/client").createRoot;
let LanguageServers: typeof import("./LanguageServers").LanguageServers;
let t: typeof import("./i18n").t;

beforeAll(async () => {
  const w = win as unknown as Record<string, unknown>;
  for (const name of [
    "window",
    "document",
    "navigator",
    "Node",
    "Element",
    "HTMLElement",
    "HTMLButtonElement",
    "HTMLInputElement",
    "Text",
    "DocumentFragment",
    "Event",
    "MouseEvent",
    "KeyboardEvent",
    "CustomEvent",
  ]) {
    const v = w[name];
    if (v !== undefined) {
      vi.stubGlobal(name, typeof v === "function" && /^[a-z]/.test(name) ? (v as (...a: unknown[]) => unknown).bind(win) : v);
    }
  }
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  ({ createRoot } = await import("react-dom/client"));
  ({ LanguageServers } = await import("./LanguageServers"));
  ({ t } = await import("./i18n"));
}, 60_000);

afterAll(() => {
  vi.unstubAllGlobals();
  void win.happyDOM.close();
});

let root: Root | undefined;
let host: HTMLDivElement | undefined;

afterEach(() => {
  act(() => root?.unmount());
  host?.remove();
  root = host = undefined;
  resetEnvironmentStoreForTest();
  vi.restoreAllMocks();
});

function makeTool(overrides: MessageInitShape<typeof EnvironmentToolSchema> = {}): EnvironmentTool {
  return create(EnvironmentToolSchema, {
    id: "gopls",
    displayName: "gopls (Go)",
    kind: ToolKind.LSP,
    language: "go",
    detectedInWorkspace: true,
    status: ToolStatus.MISSING,
    source: ToolSource.NONE,
    resolvedPath: "",
    installedVersion: "",
    pinnedVersion: "",
    pinSource: "",
    sandboxInstallable: true,
    installCommand: "go install golang.org/x/tools/gopls@latest",
    missingPrerequisite: "",
    installedVersions: [],
    ...overrides,
  });
}

function setServices(
  langImpl: Partial<ServiceImpl<typeof LanguageService>>,
  envImpl?: Partial<ServiceImpl<typeof EnvironmentService>>,
) {
  setTransport(
    createRouterTransport(({ service }) => {
      service(LanguageService, langImpl);
      if (envImpl) service(EnvironmentService, envImpl);
    }),
  );
}

async function renderSettings(dir = "/ws/app") {
  host = document.body.appendChild(document.createElement("div"));
  root = createRoot(host);
  await act(async () => {
    root!.render(
      <SnackbarProvider>
        <LanguageServers dir={dir} />
      </SnackbarProvider>,
    );
    await new Promise((r) => setTimeout(r, 0));
  });
}

describe("LanguageServers (ENV-07)", () => {
  it("renders per-server install/copy/uninstall/recheck actions, source labels, and live install progress", async () => {
    let goplsInstalled = false;
    let pyrightRemoved = false;
    let checkCalls = 0;
    let statusCalls = 0;
    let releaseInstall!: () => void;
    const installGate = new Promise<void>((resolve) => {
      releaseInstall = resolve;
    });
    const writeText = vi.fn(async () => {});
    vi.stubGlobal("navigator", { clipboard: { writeText } });

    const goplsReady = makeTool({
      status: ToolStatus.READY,
      source: ToolSource.BLITZ_SANDBOX,
      installedVersion: "0.18.1",
    });

    setServices(
      {
        getLanguageStatus: () => {
          statusCalls++;
          return {
            servers: [
              {
                language: "go",
                command: ["gopls"],
                state: goplsInstalled ? ServerState.READY : ServerState.MISSING,
                install: "go install golang.org/x/tools/gopls@latest",
                error: "",
              },
              {
                language: "python",
                command: ["pyright-langserver", "--stdio"],
                state: pyrightRemoved ? ServerState.MISSING : ServerState.READY,
                install: "npm install -g pyright",
                error: "",
              },
              {
                language: "rust",
                command: ["rust-analyzer"],
                state: ServerState.READY,
                install: "rustup component add rust-analyzer",
                error: "",
              },
            ],
            untrusted: false,
            repoCode: "",
            repoCodeFiles: [],
          };
        },
        restartLanguageServer: () => ({}),
      },
      {
        checkEnvironment: () => {
          checkCalls++;
          return {
            tools: [
              goplsInstalled ? goplsReady : makeTool(),
              makeTool({
                id: "pyright",
                displayName: "Pyright (Python)",
                language: "python",
                status: pyrightRemoved ? ToolStatus.MISSING : ToolStatus.READY,
                source: pyrightRemoved ? ToolSource.NONE : ToolSource.BLITZ_SANDBOX,
                installedVersion: pyrightRemoved ? "" : "1.1.390",
                installCommand: "npm install -g pyright",
              }),
              makeTool({
                id: "rust-analyzer",
                displayName: "rust-analyzer (Rust)",
                language: "rust",
                status: ToolStatus.READY,
                source: ToolSource.SYSTEM_PATH,
                installedVersion: "0.3.2100",
                installCommand: "rustup component add rust-analyzer",
              }),
            ],
            preferSandbox: true,
            toolsDir: "/home/dev/.blitz/tools",
            binDir: "/home/dev/.blitz/bin",
          };
        },
        async *installTool() {
          yield create(InstallToolEventSchema, { phase: InstallPhase.DOWNLOADING, message: "Downloading", progressPercent: 60 });
          await installGate;
          goplsInstalled = true;
          yield create(InstallToolEventSchema, { phase: InstallPhase.DONE, message: "Installed", progressPercent: 100, tool: goplsReady });
        },
        uninstallTool: (req) => {
          expect(req.toolId).toBe("pyright");
          pyrightRemoved = true;
          return {};
        },
      },
    );

    await renderSettings();

    const rows = [...host!.querySelectorAll<HTMLLIElement>(".lsp-row")];
    expect(rows).toHaveLength(3);

    // Python comes from ~/.blitz sandbox and has Uninstall; Rust comes from System PATH and has no Uninstall.
    expect(rows[1].textContent).toContain(t("desktop.env.source.blitz_sandbox"));
    expect(rows[1].textContent).toContain(t("desktop.env.uninstall"));
    expect(rows[2].textContent).toContain(t("desktop.env.source.system_path"));
    expect(rows[2].textContent).not.toContain(t("desktop.env.uninstall"));

    // Copy command copies gopls install command.
    const copyGoBtn = rows[0].querySelector<HTMLButtonElement>(`button[aria-label="${t("desktop.env.copy_command")} (go)"]`)!;
    await act(async () => {
      copyGoBtn.click();
      await new Promise((r) => setTimeout(r, 0));
    });
    expect(writeText).toHaveBeenCalledWith("go install golang.org/x/tools/gopls@latest");

    // Re-check triggers both getLanguageStatus and checkEnvironment.
    const beforeCheck = checkCalls;
    const beforeStatus = statusCalls;
    const recheckBtn = rows[0].querySelector<HTMLButtonElement>(`button[aria-label="${t("desktop.env.recheck")} (go)"]`)!;
    await act(async () => {
      recheckBtn.click();
      await new Promise((r) => setTimeout(r, 0));
    });
    expect(checkCalls).toBeGreaterThan(beforeCheck);
    expect(statusCalls).toBeGreaterThan(beforeStatus);

    // Install gopls streams live progress then transitions to ~/.blitz sandbox Ready.
    const installGoBtn = [...rows[0].querySelectorAll<HTMLButtonElement>("button")].find((b) =>
      b.textContent?.includes(t("desktop.env.install_sandbox")),
    )!;
    await act(async () => {
      installGoBtn.click();
      await new Promise((r) => setTimeout(r, 0));
    });
    expect(rows[0].textContent).toContain("60%");

    await act(async () => {
      releaseInstall();
      await new Promise((r) => setTimeout(r, 0));
    });
    expect(host!.querySelectorAll(".lsp-row")[0].textContent).toContain(t("desktop.env.source.blitz_sandbox"));

    // Uninstall removes pyright from ~/.blitz.
    const pyRow = host!.querySelectorAll<HTMLLIElement>(".lsp-row")[1];
    const uninstallBtn = [...pyRow.querySelectorAll<HTMLButtonElement>("button")].find((b) =>
      b.textContent?.includes(t("desktop.env.uninstall")),
    )!;
    await act(async () => {
      uninstallBtn.click();
      await new Promise((r) => setTimeout(r, 0));
    });
    expect(pyrightRemoved).toBe(true);
    expect(host!.querySelectorAll(".lsp-row")[1].textContent).not.toContain(t("desktop.env.uninstall"));
  });

  it("toggles prefer_sandbox and manages all 8 workspace toolchains with version pin overrides", async () => {
    let preferSandbox = true;
    const versionUpdates: Array<{ preferSandbox?: boolean; versions: Record<string, string> }> = [];
    let nodePinned = "20.11.0";

    setServices(
      {
        getLanguageStatus: () => ({ servers: [], untrusted: false, repoCode: "", repoCodeFiles: [] }),
      },
      {
        checkEnvironment: () => ({
          tools: [
            makeTool({
              id: "node",
              displayName: "Node.js",
              kind: ToolKind.RUNTIME,
              language: "node",
              detectedInWorkspace: true,
              status: ToolStatus.READY,
              source: ToolSource.BLITZ_SANDBOX,
              installedVersion: "20.11.0",
              pinnedVersion: nodePinned,
              pinSource: nodePinned ? ".nvmrc" : "",
            }),
          ],
          preferSandbox,
          toolsDir: "/home/dev/.blitz/tools",
          binDir: "/home/dev/.blitz/bin",
        }),
        setWorkspaceVersions: (req) => {
          versionUpdates.push({ preferSandbox: req.preferSandbox, versions: { ...req.versions } });
          if (req.preferSandbox !== undefined) preferSandbox = req.preferSandbox;
          if ("node" in req.versions) nodePinned = req.versions.node;
          return {};
        },
      },
    );

    await renderSettings();

    // All 8 supported toolchains are listed in Workspace Toolchains & Versions.
    const toolchainRows = [...host!.querySelectorAll<HTMLLIElement>(".env-toolchain-row")];
    expect(toolchainRows).toHaveLength(SUPPORTED_TOOL_SPECS.length);
    expect(toolchainRows.map((r) => r.dataset.toolId)).toEqual(SUPPORTED_TOOL_SPECS.map((s) => s.id));

    // Node.js row displays detected badge, active version, and .nvmrc pin source.
    const nodeRow = host!.querySelector<HTMLLIElement>('.env-toolchain-row[data-tool-id="node"]')!;
    expect(nodeRow.querySelector(".env-detected-badge")).not.toBeNull();
    expect(nodeRow.textContent).toContain("20.11.0");
    expect(nodeRow.textContent).toContain(".nvmrc");

    // Prefer isolated ~/.blitz sandbox toggle invokes setWorkspaceVersions(false, undefined).
    const sandboxToggle = host!.querySelector<HTMLInputElement>(
      `input[role="switch"][aria-label="${t("desktop.env.settings.prefer_sandbox")}"]`,
    )!;
    expect(sandboxToggle.checked).toBe(true);
    await act(async () => {
      sandboxToggle.click();
      await new Promise((r) => setTimeout(r, 0));
    });
    expect(versionUpdates[0]).toEqual({ preferSandbox: false, versions: {} });
    expect(sandboxToggle.checked).toBe(false);

    // Inline version override saves new version pin for node.
    const input = nodeRow.querySelector<HTMLInputElement>("input.env-version-input")!;
    act(() => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(input, "22.12.0");
      input.dispatchEvent(new Event("input", { bubbles: true }));
    });
    const saveBtn = [...nodeRow.querySelectorAll<HTMLButtonElement>("button")].find((b) =>
      b.textContent?.includes(t("desktop.files.save")),
    )!;
    await act(async () => {
      saveBtn.click();
      await new Promise((r) => setTimeout(r, 0));
    });
    expect(versionUpdates[1]).toEqual({ preferSandbox: undefined, versions: { node: "22.12.0" } });
    expect(nodeRow.textContent).toContain("22.12.0");
  });

  it("degrades gracefully when EnvironmentService is unsupported", async () => {
    setServices({
      getLanguageStatus: () => ({ servers: [], untrusted: false, repoCode: "", repoCodeFiles: [] }),
    });

    await renderSettings();
    expect(host!.textContent).toContain(t("desktop.env.settings.unsupported"));
    expect(host!.querySelector('input[role="switch"]')).toBeNull();
  });
});
