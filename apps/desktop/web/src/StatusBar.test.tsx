/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import { create } from "@bufbuild/protobuf";
import { Window } from "happy-dom";
import { act } from "react";
import type { Root } from "react-dom/client";
import { afterAll, afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { SnackbarProvider } from "@blitz/webui";
import { AgentInfoSchema, GetSettingsResponseSchema } from "./gen/blitz/v1/workspace_pb";
import { ServerState } from "./gen/blitz/v1/language_pb";
import { openSettingsEvent } from "./events";

const listAgentsMock = vi.fn();
const listPersonalitiesMock = vi.fn();

vi.mock("./api", () => ({
  config: {
    getOrgSync: vi.fn(async () => ({ state: "" })),
    listPersonalities: (...args: unknown[]) => listPersonalitiesMock(...args),
    setConfigValue: vi.fn(async () => ({})),
    answerServiceRun: vi.fn(async () => ({})),
    saveOrgSync: vi.fn(async () => ({})),
  },
  workspaces: {
    listAgents: (...args: unknown[]) => listAgentsMock(...args),
    setAgent: vi.fn(async () => ({})),
    getGitStatus: vi.fn(async () => ({ repo: false })),
    listSelfImproveRuns: vi.fn(async () => ({ runs: [] })),
    watchSelfImproveRun: vi.fn(async function* () {}),
  },
  sessions: {},
  workers: {},
  files: {},
  serviceLost: vi.fn(),
}));

vi.mock("./state", () => ({
  useApp: () => ({
    prefs: {
      active: "/ws",
      workspaces: [{ dir: "/ws", name: "shop", open: true, color: 0 }],
      notifications: "off",
    },
    activity: {},
    theme: "dark",
    update: vi.fn(),
  }),
  useAdvanced: () => false,
}));

vi.mock("./serviceVersion", () => ({
  serviceInfo: vi.fn(async () => ({})),
  formatRemoteStatus: () => undefined,
  shownVersion: (v: string) => v,
}));

vi.mock("./serviceRuns", () => ({
  useServiceApprovals: () => ({ runs: [], reload: vi.fn() }),
  useServiceRuns: () => ({ runs: [] }),
}));

vi.mock("./backgroundRuns", () => ({
  useRuns: () => [],
  inboxCounts: () => ({ active: 0, waiting: 0 }),
}));

vi.mock("./FlowRunAlerts", () => ({
  FlowRunsItem: () => null,
}));

vi.mock("./humanTasks", () => ({
  useTasks: () => ({ tasks: [] }),
  showTasks: vi.fn(),
}));

vi.mock("./processes", () => ({
  useProcesses: () => ({ list: [], receivedAt: 0 }),
  byWorkspace: () => [],
  countLabel: () => "",
  flaggedOf: () => [],
  isFlagged: () => false,
  processDetail: () => "",
  stopProcess: vi.fn(),
}));

vi.mock("./terminal/drawer", () => ({
  useTermDrawer: () => ({ list: [], open: false }),
  termChoices: () => [],
  showTerminals: vi.fn(),
  closeTerminal: vi.fn(),
}));

vi.mock("./workerFailures", () => ({
  useWorkerFailures: () => ({}),
}));

vi.mock("./siftRuns", () => ({
  useSiftRuns: () => ({ activeRuns: [] }),
}));

vi.mock("./voice/voice", () => ({
  useConversation: () => undefined,
  endConversation: vi.fn(),
}));

vi.mock("./ModelMenu", () => ({
  ModelMenu: () => null,
}));

const win = new Window({ url: "http://localhost/" });
win.document.write("<!doctype html><html><head></head><body></body></html>");

let createRoot: typeof import("react-dom/client").createRoot;
let StatusBar: typeof import("./StatusBar").StatusBar;
let publishStatus: typeof import("./status").publishStatus;
let forgetStatus: typeof import("./status").forgetStatus;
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
    "MutationObserver",
    "ResizeObserver",
    "Event",
    "MouseEvent",
    "KeyboardEvent",
    "FocusEvent",
    "CustomEvent",
    "getComputedStyle",
  ]) {
    const v = w[name];
    vi.stubGlobal(name, typeof v === "function" && /^[a-z]/.test(name) ? (v as (...a: unknown[]) => unknown).bind(win) : v);
  }
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  ({ createRoot } = await import("react-dom/client"));
  ({ StatusBar } = await import("./StatusBar"));
  ({ publishStatus, forgetStatus } = await import("./status"));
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
  forgetStatus("/ws");
  vi.clearAllMocks();
});

describe("StatusBar active agent display name", () => {
  it("loads agents on mount and renders the active agent's displayName instead of raw ID", async () => {
    listAgentsMock.mockResolvedValue({
      agents: [
        create(AgentInfoSchema, { name: "conductor", displayName: "Conductor", active: true }),
        create(AgentInfoSchema, { name: "architect", displayName: "Architect", active: false }),
      ],
    });
    listPersonalitiesMock.mockResolvedValue({ personalities: [] });

    publishStatus("/ws", {
      settings: create(GetSettingsResponseSchema, {
        agent: "conductor",
        model: "gemini-4-argon",
        provider: "gemini",
        permissionMode: "auto",
      }),
    });

    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    await act(async () => {
      root!.render(
        <SnackbarProvider>
          <StatusBar serviceUp={true} version="1.8.0" onWorkspaceSettings={() => {}} />
        </SnackbarProvider>,
      );
    });

    const agentBtn = host.querySelector<HTMLButtonElement>("button.sb-agent");
    expect(agentBtn).not.toBeNull();
    await vi.waitFor(() => expect(agentBtn!.textContent).toBe("Conductor"));
    expect(agentBtn!.title).toBe(t("desktop.status.agent_title", { agent: "Conductor" }));
    expect(listAgentsMock).toHaveBeenCalledWith({ workspace: "/ws" });
  });

  // Implements: ENV-06
  it.each([
    { name: "MISSING", state: ServerState.MISSING, text: "gopls not found", expectedClass: "sb-warn" },
    { name: "FAILED", state: ServerState.FAILED, text: "gopls crashed", expectedClass: "sb-error" },
  ])("renders sb-server as an accessible button opening language-servers when state is $name", async ({ state, text, expectedClass }) => {
    listAgentsMock.mockResolvedValue({ agents: [] });
    listPersonalitiesMock.mockResolvedValue({ personalities: [] });
    publishStatus("/ws", {
      cursor: {
        line: 10,
        column: 4,
        selected: 0,
        language: "Go",
        server: text,
        serverState: state,
      },
    });

    const opened: Array<{ section: string; scope?: string }> = [];
    const listener = (e: Event) => opened.push((e as CustomEvent<{ section: string; scope?: string }>).detail);
    window.addEventListener(openSettingsEvent, listener);

    try {
      host = document.body.appendChild(document.createElement("div"));
      root = createRoot(host);
      await act(async () => {
        root!.render(
          <SnackbarProvider>
            <StatusBar serviceUp={true} version="1.8.0" onWorkspaceSettings={() => {}} />
          </SnackbarProvider>,
        );
      });

      const serverBtn = host.querySelector<HTMLButtonElement>("button.sb-server");
      expect(serverBtn).not.toBeNull();
      expect(serverBtn!.classList.contains(expectedClass)).toBe(true);
      expect(serverBtn!.textContent).toBe(text);

      act(() => serverBtn!.click());
      expect(opened).toEqual([{ section: "language-servers", scope: "/ws" }]);
    } finally {
      window.removeEventListener(openSettingsEvent, listener);
    }
  });

  // Implements: ENV-06
  it("keeps sb-server non-interactive when server state is UNTRUSTED", async () => {
    listAgentsMock.mockResolvedValue({ agents: [] });
    listPersonalitiesMock.mockResolvedValue({ personalities: [] });
    publishStatus("/ws", {
      cursor: {
        line: 1,
        column: 1,
        selected: 0,
        language: "Go",
        server: "untrusted workspace",
        serverState: ServerState.UNTRUSTED,
      },
    });

    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    await act(async () => {
      root!.render(
        <SnackbarProvider>
          <StatusBar serviceUp={true} version="1.8.0" onWorkspaceSettings={() => {}} />
        </SnackbarProvider>,
      );
    });

    expect(host.querySelector("button.sb-server")).toBeNull();
    expect(host.querySelector("span.sb-server")?.textContent).toBe("untrusted workspace");
  });
});
