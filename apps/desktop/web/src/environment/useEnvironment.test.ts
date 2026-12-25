/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

// Unit tests for useEnvironment, shared event bus, and language re-open flow
// (.agents/specs/021-environment-toolchain.md; Implements: ENV-05, ENV-06, ENV-07).

import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { Code, ConnectError, createRouterTransport, type ServiceImpl } from "@connectrpc/connect";
import { Window } from "happy-dom";
import { act, createElement } from "react";
import type { Root } from "react-dom/client";
import { afterAll, afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { setTransport } from "../api";
import { endLanguageSession, languageSession } from "../files/language";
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
import type { EnvironmentModel } from "./useEnvironment";

const goplsInstallCmd = "go install golang.org/x/tools/gopls@latest";

const win = new Window({ url: "http://localhost/" });
win.document.write("<!doctype html><html><head></head><body></body></html>");

let createRoot: typeof import("react-dom/client").createRoot;
let useEnvironment: typeof import("./useEnvironment").useEnvironment;
let onEnvironmentChanged: typeof import("./useEnvironment").onEnvironmentChanged;
let notifyEnvironmentChanged: typeof import("./useEnvironment").notifyEnvironmentChanged;
let copyCommand: typeof import("./useEnvironment").copyCommand;
let resetEnvironmentStoreForTest: typeof import("./useEnvironment").resetEnvironmentStoreForTest;

beforeAll(async () => {
  const w = win as unknown as Record<string, unknown>;
  for (const name of ["window", "document", "Node", "Element", "HTMLElement", "Text", "DocumentFragment"]) {
    vi.stubGlobal(name, w[name]);
  }
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  ({ createRoot } = await import("react-dom/client"));
  ({ useEnvironment, onEnvironmentChanged, notifyEnvironmentChanged, copyCommand, resetEnvironmentStoreForTest } = await import("./useEnvironment"));
}, 60_000);

afterAll(() => {
  vi.unstubAllGlobals();
  void win.happyDOM.close();
});

const roots: Array<{ root: Root; host: HTMLDivElement }> = [];

function mountEnv(dir?: string) {
  const ref: { current?: EnvironmentModel } = {};
  const Host = () => {
    ref.current = useEnvironment(dir);
    return null;
  };
  const host = document.body.appendChild(document.createElement("div"));
  const root = createRoot(host);
  roots.push({ root, host });
  act(() => root.render(createElement(Host)));
  return { ref };
}

async function flushMicrotasks() {
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, 0));
  });
}

function makeCheckResponse(tools: EnvironmentTool[], preferSandbox = true, toolsDir = "/home/dev/.blitz/tools", binDir = "/home/dev/.blitz/bin") {
  return { tools, preferSandbox, toolsDir, binDir };
}

function makeTool(overrides: MessageInitShape<typeof EnvironmentToolSchema> = {}): EnvironmentTool {
  return create(EnvironmentToolSchema, {
    id: "gopls",
    displayName: "gopls",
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
    installCommand: goplsInstallCmd,
    missingPrerequisite: "",
    installedVersions: [],
    ...overrides,
  });
}

function setFakeServices(
  envImpl?: Partial<ServiceImpl<typeof EnvironmentService>>,
  langImpl?: Partial<ServiceImpl<typeof LanguageService>>,
) {
  setTransport(
    createRouterTransport(({ service }) => {
      if (envImpl) service(EnvironmentService, envImpl);
      if (langImpl) service(LanguageService, langImpl);
    }),
  );
}

function makeGoAndPyLangService(openedDocs: string[], isGoInstalled: () => boolean): Partial<ServiceImpl<typeof LanguageService>> {
  return {
    openDocument: (r) => {
      openedDocs.push(r.path);
      if (!r.path.endsWith(".go")) {
        return { document: "doc-py", language: "python", state: ServerState.READY };
      }
      return isGoInstalled()
        ? { document: "doc-go-ready", language: "go", state: ServerState.READY }
        : { document: "", language: "go", state: ServerState.MISSING };
    },
    closeDocument: () => ({}),
    keepDocuments: () => ({ documents: ["doc-go-ready", "doc-py"] }),
    async *watchDiagnostics() {},
  };
}

function makeRuntimeLangService(openedDocs: string[]): Partial<ServiceImpl<typeof LanguageService>> {
  return {
    openDocument: (r) => {
      openedDocs.push(r.path);
      return { document: `doc:${r.path}`, language: r.path.endsWith(".ts") ? "typescript" : "python", state: ServerState.READY };
    },
    closeDocument: () => ({}),
    keepDocuments: () => ({ documents: ["doc:index.ts", "doc:app.py"] }),
    async *watchDiagnostics() {},
  };
}

afterEach(() => {
  while (roots.length > 0) {
    const entry = roots.pop()!;
    act(() => entry.root.unmount());
    entry.host.remove();
  }
  endLanguageSession("/ws/app");
  endLanguageSession("/ws/other");
  resetEnvironmentStoreForTest();
  vi.restoreAllMocks();
});

describe("useEnvironment (ENV-05, ENV-06, ENV-07)", () => {
  it("stays idle without RPC calls when dir is omitted or empty", () => {
    const checkSpy = vi.fn(() => ({ tools: [], preferSandbox: true, toolsDir: "", binDir: "" }));
    setFakeServices({ checkEnvironment: checkSpy });

    const a = mountEnv(undefined);
    const b = mountEnv("");
    expect(checkSpy).not.toHaveBeenCalled();
    expect(a.ref.current).toMatchObject({ tools: [], loading: false, error: "", unsupported: false, installing: {} });
    expect(b.ref.current).toMatchObject({ tools: [], loading: false, error: "", unsupported: false, installing: {} });
  });

  it("loads environment once across multiple mounted consumers and keeps them in sync", async () => {
    let checkCalls = 0;
    const gopls = makeTool();
    setFakeServices({
      checkEnvironment: (req) => {
        checkCalls++;
        expect(req.workspaceDir).toBe("/ws/app");
        return makeCheckResponse([gopls]);
      },
    });

    const chatCard = mountEnv("/ws/app");
    const statusBar = mountEnv("/ws/app");
    await flushMicrotasks();

    expect(checkCalls).toBe(1);
    expect(chatCard.ref.current).toMatchObject({
      preferSandbox: true,
      toolsDir: "/home/dev/.blitz/tools",
      binDir: "/home/dev/.blitz/bin",
      loading: false,
      error: "",
      unsupported: false,
    });
    expect(chatCard.ref.current?.tools).toHaveLength(1);
    expect(statusBar.ref.current?.tools).toEqual(chatCard.ref.current?.tools);
  });

  it("degrades gracefully with unsupported=true when daemon returns Code.Unimplemented", async () => {
    setFakeServices();

    const mounted = mountEnv("/ws/app");
    await flushMicrotasks();

    expect(mounted.ref.current).toMatchObject({ tools: [], loading: false, error: "", unsupported: true });
  });

  it("surfaces non-Unimplemented RPC errors without marking unsupported", async () => {
    setFakeServices({
      checkEnvironment: () => {
        throw new ConnectError("workspace unreadable", Code.Internal);
      },
    });

    const mounted = mountEnv("/ws/app");
    await flushMicrotasks();

    expect(mounted.ref.current).toMatchObject({ error: "workspace unreadable", unsupported: false, loading: false });
  });

  it("streams installTool progress, reopens matching language documents on DONE, refreshes, and notifies listeners", async () => {
    let installed = false;
    let checkCalls = 0;
    const openedDocs: string[] = [];

    let releaseSecondEvent!: () => void;
    const secondGate = new Promise<void>((resolve) => {
      releaseSecondEvent = resolve;
    });

    const readyGopls = makeTool({
      status: ToolStatus.READY,
      source: ToolSource.BLITZ_SANDBOX,
      resolvedPath: "/home/dev/.blitz/bin/gopls",
      installedVersion: "0.18.1",
      installedVersions: ["0.18.1"],
    });

    setFakeServices(
      {
        checkEnvironment: () => {
          checkCalls++;
          return makeCheckResponse([installed ? readyGopls : makeTool()]);
        },
        async *installTool(req) {
          expect(req).toMatchObject({ workspaceDir: "/ws/app", toolId: "gopls", version: "0.18.1" });
          yield create(InstallToolEventSchema, { phase: InstallPhase.UNSPECIFIED, message: "", progressPercent: 0 });
          yield create(InstallToolEventSchema, { phase: InstallPhase.DOWNLOADING, message: "Downloading gopls", progressPercent: 40 });
          await secondGate;
          yield create(InstallToolEventSchema, { phase: InstallPhase.RESTARTING_LSP, message: "Restarting gopls", progressPercent: 90 });
          installed = true;
          yield create(InstallToolEventSchema, { phase: InstallPhase.DONE, message: "Installed gopls", progressPercent: 100, tool: readyGopls });
        },
      },
      makeGoAndPyLangService(openedDocs, () => installed),
    );

    const langSession = languageSession("/ws/app");
    await langSession.open("main.go", "package main\n");
    await langSession.open("helper.py", "x = 1\n");
    expect(langSession.status("main.go")?.state).toBe(ServerState.MISSING);

    const busListener = vi.fn();
    const offBus = onEnvironmentChanged(busListener);

    const mounted = mountEnv("/ws/app");
    await flushMicrotasks();
    expect(checkCalls).toBe(1);

    let installPromise!: Promise<EnvironmentTool | undefined>;
    act(() => {
      installPromise = mounted.ref.current!.installTool("gopls", "0.18.1");
    });
    await flushMicrotasks();

    expect(mounted.ref.current?.installing.gopls).toEqual({
      phase: InstallPhase.DOWNLOADING,
      message: "Downloading gopls",
      percent: 40,
    });

    releaseSecondEvent();
    const result = await act(async () => installPromise);

    expect(result?.id).toBe("gopls");
    expect(mounted.ref.current?.installing.gopls).toBeUndefined();
    expect(mounted.ref.current?.tools[0].status).toBe(ToolStatus.READY);
    expect(checkCalls).toBe(2);
    expect(busListener).toHaveBeenCalledTimes(1);
    expect(busListener).toHaveBeenCalledWith("/ws/app");
    expect(openedDocs).toEqual(["main.go", "helper.py", "main.go"]);
    expect(langSession.status("main.go")?.state).toBe(ServerState.READY);

    offBus();
  });

  it("reopens all workspace documents when a runtime tool (node) finishes installing", async () => {
    const openedDocs: string[] = [];
    const nodeReady = makeTool({
      id: "node",
      displayName: "Node.js",
      kind: ToolKind.RUNTIME,
      language: "node",
      status: ToolStatus.READY,
      source: ToolSource.BLITZ_SANDBOX,
    });

    setFakeServices(
      {
        checkEnvironment: () => ({ tools: [nodeReady], preferSandbox: true, toolsDir: "", binDir: "" }),
        async *installTool() {
          yield create(InstallToolEventSchema, { phase: InstallPhase.DONE, message: "Installed node", progressPercent: 100, tool: nodeReady });
        },
      },
      makeRuntimeLangService(openedDocs),
    );

    const langSession = languageSession("/ws/app");
    await langSession.open("index.ts", "export const x = 1;\n");
    await langSession.open("app.py", "x = 1\n");

    const mounted = mountEnv("/ws/app");
    await flushMicrotasks();

    await act(async () => {
      await mounted.ref.current!.installTool("node");
    });
    expect(openedDocs).toEqual(["index.ts", "app.py", "index.ts", "app.py"]);
  });

  it("clears installing state and records error when installTool fails", async () => {
    setFakeServices({
      checkEnvironment: () => ({ tools: [makeTool()], preferSandbox: true, toolsDir: "", binDir: "" }),
      async *installTool() {
        yield create(InstallToolEventSchema, { phase: InstallPhase.FAILED, message: "checksum mismatch", progressPercent: 0 });
        throw new ConnectError("checksum mismatch", Code.Internal);
      },
    });

    const mounted = mountEnv("/ws/app");
    await flushMicrotasks();

    let caught: unknown;
    await act(async () => {
      try {
        await mounted.ref.current!.installTool("gopls");
      } catch (e) {
        caught = e;
      }
    });
    expect(caught).toBeInstanceOf(Error);
    expect((caught as Error).message).toContain("checksum mismatch");
    expect(mounted.ref.current?.error).toBe("checksum mismatch");
    expect(mounted.ref.current?.installing.gopls).toBeUndefined();
  });

  it("supports uninstallTool and setWorkspaceVersions, refreshing state and notifying listeners", async () => {
    const state = { preferSandbox: true, pinned: "", removed: false };
    const busEvents: Array<string | undefined> = [];
    const off = onEnvironmentChanged((d) => busEvents.push(d));

    setFakeServices({
      checkEnvironment: () => ({
        tools: [makeTool({ status: state.removed ? ToolStatus.MISSING : ToolStatus.READY, pinnedVersion: state.pinned })],
        preferSandbox: state.preferSandbox,
        toolsDir: "/t",
        binDir: "/b",
      }),
      uninstallTool: (req) => {
        expect(req).toMatchObject({ workspaceDir: "/ws/app", toolId: "gopls", version: "0.18.1" });
        state.removed = true;
        return {};
      },
      setWorkspaceVersions: (req) => {
        expect(req.workspaceDir).toBe("/ws/app");
        state.preferSandbox = req.preferSandbox ?? state.preferSandbox;
        state.pinned = req.versions.gopls ?? state.pinned;
        return {};
      },
    });

    const mounted = mountEnv("/ws/app");
    await flushMicrotasks();
    expect(mounted.ref.current?.tools[0]?.status).toBe(ToolStatus.READY);

    await act(async () => {
      await mounted.ref.current!.setWorkspaceVersions(false, { gopls: "0.17.0" });
    });
    expect(mounted.ref.current?.preferSandbox).toBe(false);
    expect(mounted.ref.current?.tools[0]?.pinnedVersion).toBe("0.17.0");

    await act(async () => {
      await mounted.ref.current!.uninstallTool("gopls", "0.18.1");
    });
    expect(mounted.ref.current?.tools[0]?.status).toBe(ToolStatus.MISSING);
    expect(busEvents).toEqual(["/ws/app", "/ws/app"]);

    off();
  });

  it("refreshes matching active workspaces on external notifyEnvironmentChanged", async () => {
    const calls: string[] = [];
    setFakeServices({
      checkEnvironment: (req) => {
        calls.push(req.workspaceDir);
        return { tools: [], preferSandbox: true, toolsDir: "", binDir: "" };
      },
    });

    const a = mountEnv("/ws/app");
    const b = mountEnv("/ws/other");
    await flushMicrotasks();
    expect(calls).toEqual(["/ws/app", "/ws/other"]);
    expect(a.ref.current?.loading).toBe(false);
    expect(b.ref.current?.loading).toBe(false);

    const seen: Array<string | undefined> = [];
    const off = onEnvironmentChanged((d) => seen.push(d));

    act(() => notifyEnvironmentChanged("/ws/app"));
    await flushMicrotasks();
    expect(calls).toEqual(["/ws/app", "/ws/other", "/ws/app"]);

    act(() => notifyEnvironmentChanged());
    await flushMicrotasks();
    expect(calls).toEqual(["/ws/app", "/ws/other", "/ws/app", "/ws/app", "/ws/other"]);
    expect(seen).toEqual(["/ws/app", undefined]);

    off();
  });

  it.each([
    { name: "copies non-empty command to clipboard", cmd: goplsInstallCmd, hasClipboard: true, want: true },
    { name: "returns false for empty command", cmd: "", hasClipboard: true, want: false },
    { name: "returns false when clipboard is unavailable", cmd: "npm i -g pyright", hasClipboard: false, want: false },
  ])("copyCommand: $name", async ({ cmd, hasClipboard, want }) => {
    const writeText = vi.fn(async () => {});
    vi.stubGlobal("navigator", hasClipboard ? { clipboard: { writeText } } : {});

    expect(await copyCommand(cmd)).toBe(want);
    expect(writeText).toHaveBeenCalledTimes(want ? 1 : 0);
  });
});
