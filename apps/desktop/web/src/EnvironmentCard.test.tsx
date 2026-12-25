/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

// Unit tests for EnvironmentCard (.agents/specs/021-environment-toolchain.md; Implements: ENV-05).

import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { createRouterTransport, type ServiceImpl } from "@connectrpc/connect";
import { SnackbarProvider } from "@blitz/webui";
import { Window } from "happy-dom";
import { act } from "react";
import type { Root } from "react-dom/client";
import { afterAll, afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { setTransport } from "./api";
import { resetEnvironmentStoreForTest } from "./environment/useEnvironment";
import { openSettingsEvent } from "./events";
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

const win = new Window({ url: "http://localhost/" });
win.document.write("<!doctype html><html><head></head><body></body></html>");

let createRoot: typeof import("react-dom/client").createRoot;
let EnvironmentCard: typeof import("./EnvironmentCard").EnvironmentCard;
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
    "Text",
    "DocumentFragment",
    "Event",
    "MouseEvent",
    "CustomEvent",
    "localStorage",
  ]) {
    const v = w[name];
    if (v !== undefined) {
      vi.stubGlobal(name, typeof v === "function" && /^[a-z]/.test(name) ? (v as (...a: unknown[]) => unknown).bind(win) : v);
    }
  }
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  ({ createRoot } = await import("react-dom/client"));
  ({ EnvironmentCard } = await import("./EnvironmentCard"));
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
  localStorage.clear();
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

function setEnvService(impl?: Partial<ServiceImpl<typeof EnvironmentService>>) {
  setTransport(
    createRouterTransport(({ service }) => {
      if (impl) service(EnvironmentService, impl);
    }),
  );
}

async function renderCard(dir: string) {
  host = document.body.appendChild(document.createElement("div"));
  root = createRoot(host);
  await act(async () => {
    root!.render(
      <SnackbarProvider>
        <EnvironmentCard dir={dir} />
      </SnackbarProvider>,
    );
    await new Promise((r) => setTimeout(r, 0));
  });
}

describe("EnvironmentCard (ENV-05)", () => {
  it.each([
    {
      name: "unsupported daemon",
      impl: undefined,
    },
    {
      name: "all detected tools ready",
      impl: {
        checkEnvironment: () => ({
          tools: [makeTool({ status: ToolStatus.READY, source: ToolSource.SYSTEM_PATH })],
          preferSandbox: true,
          toolsDir: "",
          binDir: "",
        }),
      },
    },
    {
      name: "only undetected tools missing",
      impl: {
        checkEnvironment: () => ({
          tools: [makeTool({ detectedInWorkspace: false, status: ToolStatus.MISSING })],
          preferSandbox: true,
          toolsDir: "",
          binDir: "",
        }),
      },
    },
  ])("hides card when $name", async ({ impl }) => {
    setEnvService(impl);
    await renderCard("/ws/app");
    expect(host!.querySelector(".env-card")).toBeNull();
  });

  it("renders only workspace-detected missing/mismatched tools with live install progress, copy, and prerequisite hints", async () => {
    let installed = false;
    let releaseInstall!: () => void;
    const installGate = new Promise<void>((resolve) => {
      releaseInstall = resolve;
    });
    const writeText = vi.fn(async () => {});
    vi.stubGlobal("navigator", { clipboard: { writeText } });

    const goplsMissing = makeTool();
    const goplsReady = makeTool({ status: ToolStatus.READY, source: ToolSource.BLITZ_SANDBOX, installedVersion: "0.18.1" });
    const pyrightMismatch = makeTool({
      id: "pyright",
      displayName: "Pyright (Python)",
      language: "python",
      status: ToolStatus.VERSION_MISMATCH,
      installedVersion: "1.1.380",
      pinnedVersion: "1.1.390",
      pinSource: ".tool-versions",
      missingPrerequisite: "node",
      installCommand: "npm install -g pyright",
    });
    const undetectedRust = makeTool({
      id: "rust-analyzer",
      displayName: "rust-analyzer (Rust)",
      language: "rust",
      detectedInWorkspace: false,
      status: ToolStatus.MISSING,
    });

    setEnvService({
      checkEnvironment: () => ({
        tools: [installed ? goplsReady : goplsMissing, pyrightMismatch, undetectedRust],
        preferSandbox: true,
        toolsDir: "/home/dev/.blitz/tools",
        binDir: "/home/dev/.blitz/bin",
      }),
      async *installTool() {
        yield create(InstallToolEventSchema, { phase: InstallPhase.DOWNLOADING, message: "Downloading", progressPercent: 45 });
        await installGate;
        installed = true;
        yield create(InstallToolEventSchema, { phase: InstallPhase.DONE, message: "Installed", progressPercent: 100, tool: goplsReady });
      },
    });

    await renderCard("/ws/app");

    const rows = [...host!.querySelectorAll(".env-card-row")];
    expect(rows).toHaveLength(2);
    expect(host!.textContent).toContain("gopls (Go)");
    expect(host!.textContent).toContain("Pyright (Python)");
    expect(host!.textContent).not.toContain("rust-analyzer (Rust)");
    expect(host!.textContent).toContain(t("desktop.env.missing_prerequisite", { tool: "node" }));

    // Pyright has a missing prerequisite so it has Copy but no Install to ~/.blitz button.
    const pyButtons = [...rows[1].querySelectorAll("button")].map((b) => b.textContent?.trim());
    expect(pyButtons).toEqual([t("desktop.env.copy_command")]);

    // Copy command copies to clipboard.
    await act(async () => {
      rows[1].querySelector<HTMLButtonElement>("button")!.click();
      await new Promise((r) => setTimeout(r, 0));
    });
    expect(writeText).toHaveBeenCalledWith("npm install -g pyright");

    // Clicking Install to ~/.blitz on gopls displays live progress, then removes gopls from missing list.
    const installBtn = [...rows[0].querySelectorAll<HTMLButtonElement>("button")].find((b) =>
      b.textContent?.includes(t("desktop.env.install_sandbox")),
    )!;
    await act(async () => {
      installBtn.click();
      await new Promise((r) => setTimeout(r, 0));
    });
    expect(rows[0].textContent).toContain("45%");

    await act(async () => {
      releaseInstall();
      await new Promise((r) => setTimeout(r, 0));
    });
    const remainingRows = [...host!.querySelectorAll(".env-card-row")];
    expect(remainingRows).toHaveLength(1);
    expect(remainingRows[0].textContent).toContain("Pyright (Python)");
  });

  it("dismisses per workspace and dispatches openSettings for language-servers", async () => {
    setEnvService({
      checkEnvironment: () => ({
        tools: [makeTool()],
        preferSandbox: true,
        toolsDir: "",
        binDir: "",
      }),
    });

    const opened: Array<{ section: string; scope?: string }> = [];
    const listener = (e: Event) => opened.push((e as CustomEvent<{ section: string; scope?: string }>).detail);
    window.addEventListener(openSettingsEvent, listener);
    try {
      await renderCard("/ws/one");
      expect(host!.querySelector(".env-card")).not.toBeNull();

      const configureBtn = [...host!.querySelectorAll<HTMLButtonElement>(".env-card-foot button")].find((b) =>
        b.textContent?.includes(t("desktop.env.card.configure")),
      )!;
      act(() => configureBtn.click());
      expect(opened).toEqual([{ section: "language-servers", scope: "/ws/one" }]);

      const dismissBtn = host!.querySelector<HTMLButtonElement>(`button[aria-label="${t("desktop.env.dismiss")}"]`)!;
      act(() => dismissBtn.click());
      expect(host!.querySelector(".env-card")).toBeNull();

      // A different workspace is still visible.
      await act(async () => {
        root!.render(
          <SnackbarProvider>
            <EnvironmentCard dir="/ws/two" />
          </SnackbarProvider>,
        );
        await new Promise((r) => setTimeout(r, 0));
      });
      expect(host!.querySelector(".env-card")).not.toBeNull();
    } finally {
      window.removeEventListener(openSettingsEvent, listener);
    }
  });
});
