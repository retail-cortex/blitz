/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

// Proves TIER-02 & STU-15: AgentEditor displays ignoredFrontmatter as a non-blocking
// info banner and preserves agent.tier when editing and saving an agent file.

import { create } from "@bufbuild/protobuf";
import { createRouterTransport } from "@connectrpc/connect";
import { Window } from "happy-dom";
import { act } from "react";
import type { Root } from "react-dom/client";
import { afterAll, afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import {
  AgentDefinitionSchema,
  AgentFileSchema,
  AgentScope,
  SaveAgentFileResponseSchema,
  WorkspaceService,
  type AgentDefinition,
} from "./gen/blitz/v1/workspace_pb";

const win = new Window({ url: "http://localhost/" });
win.document.write("<!doctype html><html><head></head><body></body></html>");

let setTransport: typeof import("./api").setTransport;
let AgentEditor: typeof import("./AgentEditor").AgentEditor;
let SnackbarProvider: typeof import("@blitz/webui").SnackbarProvider;
let createRoot: typeof import("react-dom/client").createRoot;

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
    "HTMLSelectElement",
    "HTMLTextAreaElement",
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
  vi.stubGlobal("requestAnimationFrame", (f: () => void) => setTimeout(f, 0));
  vi.stubGlobal("cancelAnimationFrame", (id: number) => clearTimeout(id));
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  ({ setTransport } = await import("./api"));
  ({ AgentEditor } = await import("./AgentEditor"));
  ({ SnackbarProvider } = await import("@blitz/webui"));
  ({ createRoot } = await import("react-dom/client"));
}, 60_000);

afterAll(() => {
  vi.unstubAllGlobals();
  void win.happyDOM.close();
});

let root: Root | undefined;
let host: HTMLDivElement | undefined;

afterEach(async () => {
  await act(async () => {
    root?.unmount();
    await new Promise<void>((r) => setTimeout(r, 10));
  });
  host?.remove();
  root = host = undefined;
});

const fixtureText = (s: string) => s;

function setNativeInputValue(input: HTMLInputElement, value: string) {
  const proto = Object.getOwnPropertyDescriptor(win.HTMLInputElement.prototype, "value");
  proto?.set?.call(input, value);
  input.dispatchEvent(new Event("input", { bubbles: true }));
}

function createAgentEditorTransport(file: ReturnType<typeof create<typeof AgentFileSchema>>, savedAgents: AgentDefinition[]) {
  return createRouterTransport(({ service }) => {
    service(WorkspaceService, {
      listAgentFiles: () => ({ dir: "/ws/.agents/agents", files: [file] }),
      listTools: () => ({ tools: [] }),
      listAgents: () => ({ agents: [] }),
      getModelSettings: () => ({ all: {} }),
      getModel: () => ({ provider: "gemini", name: "gemini-3.8-flash" }),
      saveAgentFile: ({ agent }) => {
        savedAgents.push(agent!);
        return create(SaveAgentFileResponseSchema, {
          file: create(AgentFileSchema, {
            path: "/ws/.agents/agents/lenient.md",
            agent,
            ignoredFrontmatter: file.ignoredFrontmatter,
          }),
        });
      },
    });
  });
}

describe("AgentEditor (TIER-02, STU-15)", () => {
  it("shows non-blocking ignoredFrontmatter banner and preserves tier on save", async () => {
    const savedAgents: AgentDefinition[] = [];
    const file = create(AgentFileSchema, {
      path: "/ws/.agents/agents/lenient.md",
      problem: "",
      ignoredFrontmatter: ["color", "model", "permissionMode"],
      agent: create(AgentDefinitionSchema, {
        name: "lenient",
        displayName: "Lenient Agent",
        description: fixtureText("Original description"),
        tools: ["read_file"],
        tier: "frontier",
        prompt: "Review carefully.",
      }),
    });

    setTransport(createAgentEditorTransport(file, savedAgents));

    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    await act(async () => {
      root!.render(
        <SnackbarProvider>
          <AgentEditor workspace="/ws" scope={AgentScope.WORKSPACE} list />
        </SnackbarProvider>,
      );
      await new Promise<void>((r) => setTimeout(r, 30));
    });

    // Open the lenient agent from the list.
    const openBtn = Array.from(host.querySelectorAll<HTMLButtonElement>("button.row-open")).find((b) =>
      b.textContent?.includes("Lenient Agent"),
    )!;
    expect(openBtn).toBeDefined();
    await act(async () => {
      openBtn.click();
      await new Promise<void>((r) => setTimeout(r, 20));
    });

    // Non-blocking info banner lists ignored frontmatter keys.
    const note = host.querySelector<HTMLElement>('[role="note"]');
    expect(note?.textContent).toContain("color, model, permissionMode");

    // Edit description and save; verify tier="frontier" is preserved in SaveAgentFile.
    const descInput = Array.from(host.querySelectorAll<HTMLInputElement>("input")).find((i) => i.value === "Original description")!;
    expect(descInput).toBeDefined();
    await act(async () => {
      setNativeInputValue(descInput, "Updated description");
      await new Promise<void>((r) => setTimeout(r, 10));
    });

    const saveBtn = Array.from(host.querySelectorAll<HTMLButtonElement>("button")).find((b) => b.textContent?.trim() === "Save")!;
    expect(saveBtn.disabled).toBe(false);
    await act(async () => {
      saveBtn.click();
      await new Promise<void>((r) => setTimeout(r, 30));
    });

    expect(savedAgents).toHaveLength(1);
    expect(savedAgents[0].description).toBe("Updated description");
    expect(savedAgents[0].tier).toBe("frontier");
  });
});
