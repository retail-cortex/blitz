/**
 * Copyright 2026 Retail Cortex
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

// Implements: DESK-08, DSK-113, DSK-114, DSK-115
import { createRouterTransport } from "@connectrpc/connect";
import { Window } from "happy-dom";
import { act, useEffect, useRef, useState } from "react";
import type { Root } from "react-dom/client";
import { afterAll, afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { setTransport } from "../api";
import type { Attachment } from "../attachments";
import { FileService } from "../gen/blitz/v1/file_pb";
import { WorkspaceService } from "../gen/blitz/v1/workspace_pb";
import { usePromptHistory } from "./usePromptHistory";
import { createQueuedPrompt } from "./usePromptQueue";
import { createStashedPrompt, type StashedPrompt } from "./usePromptStash";

const win = new Window({ url: "http://localhost/" });
win.document.write("<!doctype html><html><head></head><body></body></html>");

let Composer: typeof import("./Composer").Composer;
let SnackbarProvider: typeof import("@blitz/webui").SnackbarProvider;
let createRoot: typeof import("react-dom/client").createRoot;
let allCommands: typeof import("../commands").allCommands;
let t: typeof import("../i18n").t;
let tn: typeof import("../i18n").tn;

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
  setTransport(
    createRouterTransport(({ service }) => {
      service(FileService, {
        findFiles: () => ({ paths: ["src/app.ts", "src/index.ts"] }),
      });
      service(WorkspaceService, {
        listConnectors: () => ({ connections: [] }),
        listWorkspacePlugins: () => {
          const desc = "Bootstrap project skills";
          return {
            plugins: [
              {
                name: "harness-kit",
                version: "1.2.0",
                description: desc,
                trusted: true,
                cli: {
                  runtime: "python",
                  entrypoint: "cli/main.py",
                  commands: [
                    { name: "init", summary: "Bootstrap workspace", usage: "init [--stack go]" },
                    { name: "doctor", summary: "Check workspace", usage: "doctor" },
                  ],
                },
              },
            ],
            orgPluginsOff: false,
          };
        },
      });
    }),
  );
  ({ Composer } = await import("./Composer"));
  ({ SnackbarProvider } = await import("@blitz/webui"));
  ({ allCommands } = await import("../commands"));
  ({ t, tn } = await import("../i18n"));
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

function setInputValue(el: HTMLInputElement | HTMLTextAreaElement, val: string) {
  const proto = el instanceof HTMLTextAreaElement ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype;
  Object.getOwnPropertyDescriptor(proto, "value")!.set!.call(el, val);
  el.dispatchEvent(new Event("input", { bubbles: true }));
}

describe("Composer mid-turn queue, immediate steer, attachments, and stash (DESK-08, DSK-113, DSK-114, DSK-115)", () => {
  it("queues on Enter, steers immediately on Mod+Enter or Steer now, and keeps attach/data buttons enabled while running", () => {
    const onSubmit = vi.fn();
    const onSteer = vi.fn();

    function Harness() {
      const [draft, setDraft] = useState("follow up task");
      return (
        <SnackbarProvider>
          <Composer
            commands={[]}
            attachments={[]}
            onAddFiles={() => {}}
            onAddImagePath={() => {}}
            onRemoveAttachment={() => {}}
            onAddData={() => {}}
            imagesOn={true}
            accept=".png"
            draft={draft}
            setDraft={setDraft}
            running={true}
            dir="/repo"
            onSubmit={onSubmit}
            onSteer={onSteer}
            onStop={() => {}}
          />
        </SnackbarProvider>
      );
    }

    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    act(() => root!.render(<Harness />));

    // Attachment and data-context buttons stay enabled while running (DSK-113).
    const attachBtn = host.querySelector<HTMLButtonElement>(`button[aria-label="${t("desktop.attach")}"]`);
    const dataBtn = host.querySelector<HTMLButtonElement>(`button[aria-label="${t("desktop.composer.connect_data")}"]`);
    const queueBtn = host.querySelector<HTMLButtonElement>(`button[aria-label="${t("desktop.composer.queue")}"]`);
    const steerBtn = host.querySelector<HTMLButtonElement>(`button[aria-label="${t("desktop.composer.steer_now")}"]`);
    expect(attachBtn).not.toBeNull();
    expect(attachBtn!.disabled).toBe(false);
    expect(dataBtn).not.toBeNull();
    expect(dataBtn!.disabled).toBe(false);
    expect(queueBtn).not.toBeNull();
    expect(steerBtn).not.toBeNull();

    // Enter while running calls onSubmit (queue), NOT onSteer.
    const textarea = host.querySelector<HTMLTextAreaElement>("textarea")!;
    act(() => {
      textarea.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true, cancelable: true }));
    });
    expect(onSubmit).toHaveBeenCalledWith("follow up task");
    expect(onSteer).not.toHaveBeenCalled();

    // Mod+Enter while running calls onSteer immediately (DSK-114).
    act(() => setInputValue(textarea, "urgent course correction"));
    act(() => {
      textarea.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", metaKey: true, bubbles: true, cancelable: true }));
    });
    expect(onSteer).toHaveBeenCalledWith("urgent course correction");

    // Clicking Steer now button triggers onSteer immediately.
    act(() => setInputValue(textarea, "another steer"));
    act(() => steerBtn!.click());
    expect(onSteer).toHaveBeenCalledWith("another steer");
  });

  it("renders QueuedPromptsBar with in-place edit, reorder, delete, and promote-to-steer actions (DSK-113, DSK-114)", () => {
    const first = createQueuedPrompt({ text: "first queued" });
    const second = createQueuedPrompt({ text: "second queued", plan: true });
    const onEditQueued = vi.fn();
    const onMoveQueued = vi.fn();
    const onRemoveQueued = vi.fn();
    const onPromoteQueued = vi.fn();

    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    act(() =>
      root!.render(
        <SnackbarProvider>
          <Composer
            commands={[]}
            attachments={[]}
            onAddFiles={() => {}}
            onAddImagePath={() => {}}
            onRemoveAttachment={() => {}}
            onAddData={() => {}}
            imagesOn={true}
            accept=".png"
            draft=""
            setDraft={() => {}}
            running={true}
            dir="/repo"
            onSubmit={() => {}}
            onSteer={() => {}}
            onStop={() => {}}
            queued={[first, second]}
            onEditQueued={onEditQueued}
            onMoveQueued={onMoveQueued}
            onRemoveQueued={onRemoveQueued}
            onPromoteQueued={onPromoteQueued}
          />
        </SnackbarProvider>,
      ),
    );

    const region = host.querySelector<HTMLElement>(".queued-prompts");
    expect(region).not.toBeNull();
    expect(region!.getAttribute("aria-label")).toBe(tn("desktop.queue.heading", 2));

    const items = [...host.querySelectorAll<HTMLElement>(".queued-item")];
    expect(items).toHaveLength(2);

    // Move first item down and second item up.
    const moveDownBtns = [...host.querySelectorAll<HTMLButtonElement>(`button[aria-label="${t("desktop.queue.move_down")}"]`)];
    const moveUpBtns = [...host.querySelectorAll<HTMLButtonElement>(`button[aria-label="${t("desktop.queue.move_up")}"]`)];
    expect(moveUpBtns[0].disabled).toBe(true);
    expect(moveDownBtns[1].disabled).toBe(true);
    act(() => moveDownBtns[0].click());
    expect(onMoveQueued).toHaveBeenCalledWith(first.id, 1);
    act(() => moveUpBtns[1].click());
    expect(onMoveQueued).toHaveBeenCalledWith(second.id, -1);

    // Promote second item to immediate steer.
    const steerBtns = [...host.querySelectorAll<HTMLButtonElement>(`.queued-prompts button[aria-label="${t("desktop.queue.steer_now")}"]`)];
    act(() => steerBtns[1].click());
    expect(onPromoteQueued).toHaveBeenCalledWith(second);

    // Inline edit first item and save with Enter.
    const editBtns = [...host.querySelectorAll<HTMLButtonElement>(`button[aria-label="${t("desktop.queue.edit")}"]`)];
    act(() => editBtns[0].click());
    const editInput = host.querySelector<HTMLInputElement>(".queued-edit-input")!;
    expect(editInput.value).toBe("first queued");
    act(() => setInputValue(editInput, "updated first queued"));
    act(() => {
      editInput.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true, cancelable: true }));
    });
    expect(onEditQueued).toHaveBeenCalledWith(first.id, "updated first queued");

    // Delete first item.
    const delBtns = [...host.querySelectorAll<HTMLButtonElement>(`button[aria-label="${t("desktop.queue.remove")}"]`)];
    act(() => delBtns[0].click());
    expect(onRemoveQueued).toHaveBeenCalledWith(first.id);
  });

  it("handles Cmd/Ctrl+S to stash current draft and restores from the Stash popover menu (DSK-115)", () => {
    const onStash = vi.fn();
    const onRestoreStashed = vi.fn();
    const saved: StashedPrompt = createStashedPrompt("saved draft prompt", [{ key: "a1", name: "spec.pdf", url: "", id: "doc-1" } as Attachment], 1_700_000_000_000);

    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    act(() =>
      root!.render(
        <SnackbarProvider>
          <Composer
            commands={[]}
            attachments={[]}
            onAddFiles={() => {}}
            onAddImagePath={() => {}}
            onRemoveAttachment={() => {}}
            onAddData={() => {}}
            imagesOn={true}
            accept=".png"
            draft="in progress thought"
            setDraft={() => {}}
            running={false}
            dir="/repo"
            onSubmit={() => {}}
            onStop={() => {}}
            stashed={[saved]}
            onStash={onStash}
            onRestoreStashed={onRestoreStashed}
            onRemoveStashed={() => {}}
            onClearStashed={() => {}}
          />
        </SnackbarProvider>,
      ),
    );

    const textarea = host.querySelector<HTMLTextAreaElement>("textarea")!;
    const ev = new KeyboardEvent("keydown", { key: "s", ctrlKey: true, bubbles: true, cancelable: true });
    act(() => {
      textarea.dispatchEvent(ev);
    });
    expect(ev.defaultPrevented).toBe(true);
    expect(onStash).toHaveBeenCalledTimes(1);

    // Open Stash popover in .composer-bar and restore the stashed draft.
    const stashBtn = host.querySelector<HTMLButtonElement>(`button[aria-label="${tn("desktop.stash.button_count", 1)}"]`)!;
    expect(stashBtn).not.toBeNull();
    act(() => stashBtn.click());
    const restoreItem = [...document.body.querySelectorAll<HTMLButtonElement>('[role="menuitem"]')].find((b) =>
      b.textContent?.includes("saved draft prompt"),
    );
    expect(restoreItem).toBeDefined();
    act(() => restoreItem!.click());
    expect(onRestoreStashed).toHaveBeenCalledWith(saved.id);
  });

  // Implements: DESK-12, DSK-127
  it("autocompletes /plugin <name> and declared subcommands from ListWorkspacePlugins", async () => {
    const onSubmit = vi.fn();

    function Harness() {
      const [draft, setDraft] = useState("/plugin ");
      return (
        <SnackbarProvider>
          <Composer
            commands={[]}
            attachments={[]}
            onAddFiles={() => {}}
            onAddImagePath={() => {}}
            onRemoveAttachment={() => {}}
            onAddData={() => {}}
            imagesOn={true}
            accept=".png"
            draft={draft}
            setDraft={setDraft}
            running={false}
            dir="/repo"
            onSubmit={onSubmit}
            onStop={() => {}}
          />
        </SnackbarProvider>
      );
    }

    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    await act(async () => {
      root!.render(<Harness />);
      await new Promise<void>((r) => setTimeout(r, 30));
    });

    const listbox = host.querySelector<HTMLElement>('[role="listbox"]');
    expect(listbox).not.toBeNull();
    expect(listbox!.textContent).toContain("manage");
    expect(listbox!.textContent).toContain("harness-kit");

    // Pick harness-kit via mouseDown -> moves to subcommand autocomplete.
    const pluginOpt = [...listbox!.querySelectorAll<HTMLButtonElement>('[role="option"]')].find((b) => b.textContent?.includes("harness-kit"))!;
    await act(async () => {
      pluginOpt.dispatchEvent(new MouseEvent("mousedown", { bubbles: true, cancelable: true }));
      await new Promise<void>((r) => setTimeout(r, 20));
    });

    const textarea = host.querySelector<HTMLTextAreaElement>("textarea")!;
    expect(textarea.value).toBe("/plugin harness-kit ");
    const subListbox = host.querySelector<HTMLElement>('[role="listbox"]')!;
    expect(subListbox.textContent).toContain("init [--stack go]");
    expect(subListbox.textContent).toContain("doctor");
    expect(subListbox.textContent).toContain("--help");

    // Tab completes the first subcommand (`init`).
    await act(async () => {
      textarea.dispatchEvent(new KeyboardEvent("keydown", { key: "Tab", bubbles: true, cancelable: true }));
    });
    expect(textarea.value).toBe("/plugin harness-kit init ");
  });

  it("renders all matching slash commands categorized like /help and navigates smoothly across groups", () => {
    const deployDesc = "Deploy to an environment";
    const reviewDesc = "Review changes";
    const cmds = allCommands([
      { name: "deploy", args: "<env>", description: deployDesc, source: "project" },
      { name: "review", description: reviewDesc, source: "bundled" },
    ]);
    const onSubmit = vi.fn();

    function Harness({ initial }: { initial: string }) {
      const [draft, setDraft] = useState(initial);
      return (
        <SnackbarProvider>
          <Composer
            commands={cmds}
            attachments={[]}
            onAddFiles={() => {}}
            onAddImagePath={() => {}}
            onRemoveAttachment={() => {}}
            onAddData={() => {}}
            imagesOn={true}
            accept=".png"
            draft={draft}
            setDraft={setDraft}
            running={false}
            dir="/repo"
            onSubmit={onSubmit}
            onStop={() => {}}
          />
        </SnackbarProvider>
      );
    }

    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    act(() => root!.render(<Harness initial="/" />));

    const listbox = host.querySelector<HTMLElement>('[role="listbox"]')!;
    expect(listbox).not.toBeNull();
    const groups = [...listbox.querySelectorAll<HTMLElement>('[role="group"]')].map((g) => g.getAttribute("aria-label"));
    expect(groups).toContain(t("help.group.session"));
    expect(groups).toContain(t("help.group.agents"));
    expect(groups).toContain(t("help.group.settings"));
    expect(groups).toContain(t("help.source.bundled"));
    expect(groups).toContain(t("help.source.project"));

    // All commands are rendered (not truncated to 12).
    const options = [...listbox.querySelectorAll<HTMLButtonElement>('[role="option"]')];
    expect(options).toHaveLength(cmds.length);
    expect(options.length).toBeGreaterThan(12);
    expect(options[0].getAttribute("aria-selected")).toBe("true");

    // ArrowUp wraps to the last command in the last group; ArrowDown moves smoothly.
    const textarea = host.querySelector<HTMLTextAreaElement>("textarea")!;
    const scrollSpy = vi.fn();
    options[options.length - 1].scrollIntoView = scrollSpy;
    act(() => {
      textarea.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowUp", bubbles: true, cancelable: true }));
    });
    expect(options[options.length - 1].getAttribute("aria-selected")).toBe("true");
    expect(scrollSpy).toHaveBeenCalledWith({ block: "nearest" });

    act(() => {
      textarea.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowDown", bubbles: true, cancelable: true }));
    });
    expect(options[0].getAttribute("aria-selected")).toBe("true");

    // Typing /mode highlights /mode (exact match) rather than /model in an earlier group, so Enter submits /mode.
    act(() => setInputValue(textarea, "/mode"));
    const modeSelected = host.querySelector<HTMLButtonElement>('[role="option"][aria-selected="true"]')!;
    expect(modeSelected.querySelector("code")?.textContent).toBe("/mode");
    act(() => {
      textarea.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true, cancelable: true }));
    });
    expect(onSubmit).toHaveBeenCalledWith("/mode");
  });

  it("completes slash commands and arguments with Tab/Enter and keeps focus in composer when hints are active", () => {
    const cmds = allCommands([]);
    const onSubmit = vi.fn();

    function Harness({ initial }: { initial: string }) {
      const [draft, setDraft] = useState(initial);
      return (
        <SnackbarProvider>
          <Composer
            commands={cmds}
            attachments={[]}
            onAddFiles={() => {}}
            onAddImagePath={() => {}}
            onRemoveAttachment={() => {}}
            onAddData={() => {}}
            imagesOn={true}
            accept=".png"
            draft={draft}
            setDraft={setDraft}
            running={false}
            dir="/repo"
            onSubmit={onSubmit}
            onStop={() => {}}
          />
        </SnackbarProvider>
      );
    }

    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    act(() => root!.render(<Harness initial="/mode" />));

    const textarea = host.querySelector<HTMLTextAreaElement>("textarea")!;
    // Tab completes `/mode` -> `/mode ` and opens argument hint + options.
    const tabCmd = new KeyboardEvent("keydown", { key: "Tab", bubbles: true, cancelable: true });
    act(() => {
      textarea.dispatchEvent(tabCmd);
    });
    expect(tabCmd.defaultPrevented).toBe(true);
    expect(textarea.value).toBe("/mode ");

    const argMenu = host.querySelector<HTMLElement>(".command-arg-menu")!;
    expect(argMenu).not.toBeNull();
    expect(argMenu.getAttribute("role")).toBe("listbox");
    expect(argMenu.querySelector(".command-usage")?.textContent).toContain("/mode [auto|default|accept-edits|plan|dont-ask|bypass]");
    const modeOptions = [...argMenu.querySelectorAll<HTMLButtonElement>('[role="option"]')].map((b) => b.querySelector("code")?.textContent);
    expect(modeOptions).toEqual(["auto", "default", "accept-edits", "plan", "dont-ask", "bypass"]);

    // Navigate to "plan" (index 3) and complete with Tab, then submit with Enter.
    for (let i = 0; i < 3; i++) {
      act(() => {
        textarea.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowDown", bubbles: true, cancelable: true }));
      });
    }
    const tabArg = new KeyboardEvent("keydown", { key: "Tab", bubbles: true, cancelable: true });
    act(() => {
      textarea.dispatchEvent(tabArg);
    });
    expect(tabArg.defaultPrevented).toBe(true);
    expect(textarea.value).toBe("/mode plan");

    // Pressing Tab again when exact still prevents focus from leaving the composer.
    const tabExact = new KeyboardEvent("keydown", { key: "Tab", bubbles: true, cancelable: true });
    act(() => {
      textarea.dispatchEvent(tabExact);
    });
    expect(tabExact.defaultPrevented).toBe(true);

    // Enter submits once exact.
    act(() => {
      textarea.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true, cancelable: true }));
    });
    expect(onSubmit).toHaveBeenCalledWith("/mode plan");

    // Enter completes non-exact subcommand (`/skills u` -> `/skills update`).
    act(() => setInputValue(textarea, "/skills u"));
    act(() => {
      textarea.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true, cancelable: true }));
    });
    expect(textarea.value).toBe("/skills update");

    // Free-text command (`/plan `) shows usage hint bar (role="note") and Tab does not move focus away.
    act(() => setInputValue(textarea, "/plan "));
    const hintBar = host.querySelector<HTMLElement>('.command-arg-menu[role="note"]')!;
    expect(hintBar).not.toBeNull();
    expect(hintBar.textContent).toContain("/plan <goal>");
    const tabHint = new KeyboardEvent("keydown", { key: "Tab", bubbles: true, cancelable: true });
    act(() => {
      textarea.dispatchEvent(tabHint);
    });
    expect(tabHint.defaultPrevented).toBe(true);

    // Escape dismisses the hint bar.
    act(() => {
      textarea.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true, cancelable: true }));
    });
    expect(host.querySelector(".command-arg-menu")).toBeNull();
  });
});

describe("Composer prompt & command history navigation (Up/Down arrows)", () => {
  function HistoryHarness({
    initialEntries,
    initialDraft = "",
    sessionId = "sess-1",
    commands = allCommands([]),
    onSubmit = () => {},
  }: {
    initialEntries: string[];
    initialDraft?: string;
    sessionId?: string;
    commands?: ReturnType<typeof allCommands>;
    onSubmit?: (text: string) => void;
  }) {
    const [draft, setDraft] = useState(initialDraft);
    const history = usePromptHistory("/repo", sessionId);
    const seededRef = useRef(false);
    useEffect(() => {
      if (seededRef.current) return;
      seededRef.current = true;
      for (const e of initialEntries) history.record(e);
    }, [history, initialEntries]);
    return (
      <SnackbarProvider>
        <Composer
          commands={commands}
          attachments={[]}
          onAddFiles={() => {}}
          onAddImagePath={() => {}}
          onRemoveAttachment={() => {}}
          onAddData={() => {}}
          imagesOn={true}
          accept=".png"
          draft={draft}
          setDraft={setDraft}
          running={false}
          dir="/repo"
          onSubmit={(text) => {
            history.record(text);
            onSubmit(text);
          }}
          onStop={() => {}}
          onHistoryPrev={history.prev}
          onHistoryNext={history.next}
          onHistoryReset={history.reset}
          historyBrowsing={history.isBrowsing}
        />
      </SnackbarProvider>
    );
  }

  it("cycles Up/Down across prompts, /slash commands, and !shell commands, preserves unsent draft, and places caret at end", async () => {
    const onSubmit = vi.fn();
    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    act(() =>
      root!.render(
        <HistoryHarness
          sessionId="sess-cycle"
          initialEntries={["explain auth flow", "/help", "!git status"]}
          initialDraft="unsent thoughts"
          onSubmit={onSubmit}
        />,
      ),
    );

    // KeyHint exposes the history tooltip string.
    const hint = host.querySelector<HTMLElement>(".key-hint");
    expect(hint?.getAttribute("aria-label")).toContain(t("desktop.composer.history_hint"));

    const textarea = host.querySelector<HTMLTextAreaElement>("textarea")!;
    textarea.setSelectionRange(textarea.value.length, textarea.value.length);

    // Cycle backward through !shell -> /slash -> prompt.
    await act(async () => {
      textarea.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowUp", bubbles: true, cancelable: true }));
      await new Promise<void>((r) => setTimeout(r, 10));
    });
    expect(textarea.value).toBe("!git status");
    expect(textarea.selectionStart).toBe("!git status".length);
    expect(textarea.selectionEnd).toBe("!git status".length);

    await act(async () => {
      textarea.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowUp", bubbles: true, cancelable: true }));
      await new Promise<void>((r) => setTimeout(r, 10));
    });
    expect(textarea.value).toBe("/help");

    await act(async () => {
      textarea.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowUp", bubbles: true, cancelable: true }));
      await new Promise<void>((r) => setTimeout(r, 10));
    });
    expect(textarea.value).toBe("explain auth flow");

    // Step forward and restore unsent draft past the newest entry.
    await act(async () => {
      textarea.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowDown", bubbles: true, cancelable: true }));
      await new Promise<void>((r) => setTimeout(r, 10));
    });
    expect(textarea.value).toBe("/help");

    await act(async () => {
      textarea.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowDown", bubbles: true, cancelable: true }));
      await new Promise<void>((r) => setTimeout(r, 10));
    });
    expect(textarea.value).toBe("!git status");

    await act(async () => {
      textarea.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowDown", bubbles: true, cancelable: true }));
      await new Promise<void>((r) => setTimeout(r, 10));
    });
    expect(textarea.value).toBe("unsent thoughts");

    // Submitting a new prompt appends it so next ArrowUp recalls it.
    act(() => {
      textarea.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true, cancelable: true }));
    });
    expect(onSubmit).toHaveBeenCalledWith("unsent thoughts");
    expect(textarea.value).toBe("");

    await act(async () => {
      textarea.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowUp", bubbles: true, cancelable: true }));
      await new Promise<void>((r) => setTimeout(r, 10));
    });
    expect(textarea.value).toBe("unsent thoughts");
  });

  it("does not hijack Up/Down with autocomplete menus when cycling past /help or /si status, and resumes autocomplete on edit", async () => {
    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    act(() =>
      root!.render(
        <HistoryHarness sessionId="sess-no-hijack" initialEntries={["plain prompt", "/help", "/si status"]} />,
      ),
    );

    const textarea = host.querySelector<HTMLTextAreaElement>("textarea")!;

    // First Up -> /si status (no CommandArgMenu / SlashCommandMenu hijacking).
    await act(async () => {
      textarea.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowUp", bubbles: true, cancelable: true }));
      await new Promise<void>((r) => setTimeout(r, 10));
    });
    expect(textarea.value).toBe("/si status");
    expect(host.querySelector('[role="listbox"]')).toBeNull();
    expect(host.querySelector(".command-arg-menu")).toBeNull();

    // Second Up -> /help (still no SlashCommandMenu hijacking).
    await act(async () => {
      textarea.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowUp", bubbles: true, cancelable: true }));
      await new Promise<void>((r) => setTimeout(r, 10));
    });
    expect(textarea.value).toBe("/help");
    expect(host.querySelector('[role="listbox"]')).toBeNull();

    // Third Up -> plain prompt (proving consecutive ArrowUp kept cycling).
    await act(async () => {
      textarea.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowUp", bubbles: true, cancelable: true }));
      await new Promise<void>((r) => setTimeout(r, 10));
    });
    expect(textarea.value).toBe("plain prompt");

    // Step back down to /help, then manually edit to /hel -> autocomplete resumes immediately.
    await act(async () => {
      textarea.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowDown", bubbles: true, cancelable: true }));
      await new Promise<void>((r) => setTimeout(r, 10));
    });
    expect(textarea.value).toBe("/help");
    expect(host.querySelector('[role="listbox"]')).toBeNull();

    act(() => setInputValue(textarea, "/hel"));
    expect(host.querySelector('[role="listbox"]')).not.toBeNull();
  });

  it("preserves multiline editing within lines and triggers history only at first/last logical line boundaries", async () => {
    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    act(() =>
      root!.render(
        <HistoryHarness
          sessionId="sess-multiline"
          initialEntries={["oldest entry", "recalled line 1\nrecalled line 2"]}
          initialDraft={"draft line 1\ndraft line 2"}
        />,
      ),
    );

    const textarea = host.querySelector<HTMLTextAreaElement>("textarea")!;
    // Caret on line 2 of unsent draft -> ArrowUp must NOT trigger history.
    textarea.setSelectionRange(textarea.value.length, textarea.value.length);
    const upLine2 = new KeyboardEvent("keydown", { key: "ArrowUp", bubbles: true, cancelable: true });
    act(() => {
      textarea.dispatchEvent(upLine2);
    });
    expect(upLine2.defaultPrevented).toBe(false);
    expect(textarea.value).toBe("draft line 1\ndraft line 2");

    // Active selection on line 1 -> ArrowUp must NOT trigger history.
    textarea.setSelectionRange(0, 5);
    const upSelected = new KeyboardEvent("keydown", { key: "ArrowUp", bubbles: true, cancelable: true });
    act(() => {
      textarea.dispatchEvent(upSelected);
    });
    expect(upSelected.defaultPrevented).toBe(false);
    expect(textarea.value).toBe("draft line 1\ndraft line 2");

    // Caret on line 1 with no selection -> ArrowUp triggers history recall.
    textarea.setSelectionRange(3, 3);
    const upLine1 = new KeyboardEvent("keydown", { key: "ArrowUp", bubbles: true, cancelable: true });
    await act(async () => {
      textarea.dispatchEvent(upLine1);
      await new Promise<void>((r) => setTimeout(r, 10));
    });
    expect(upLine1.defaultPrevented).toBe(true);
    expect(textarea.value).toBe("recalled line 1\nrecalled line 2");

    // Click inside recalled multiline text (clears historyStepping) and place caret on line 1.
    act(() => {
      textarea.dispatchEvent(new MouseEvent("mousedown", { bubbles: true }));
    });
    textarea.setSelectionRange(2, 2);

    // ArrowDown from line 1 of recalled multiline entry must NOT trigger history (moves to line 2 first).
    const downLine1 = new KeyboardEvent("keydown", { key: "ArrowDown", bubbles: true, cancelable: true });
    act(() => {
      textarea.dispatchEvent(downLine1);
    });
    expect(downLine1.defaultPrevented).toBe(false);
    expect(textarea.value).toBe("recalled line 1\nrecalled line 2");

    // Caret on line 2 (last logical line) -> ArrowDown restores unsent multiline draft.
    textarea.setSelectionRange(textarea.value.length, textarea.value.length);
    const downLine2 = new KeyboardEvent("keydown", { key: "ArrowDown", bubbles: true, cancelable: true });
    await act(async () => {
      textarea.dispatchEvent(downLine2);
      await new Promise<void>((r) => setTimeout(r, 10));
    });
    expect(downLine2.defaultPrevented).toBe(true);
    expect(textarea.value).toBe("draft line 1\ndraft line 2");
  });

  it("lets active completion menus (SlashCommandMenu, CommandArgMenu, @mention) own Up/Down when open", async () => {
    const onHistoryPrev = vi.fn(() => "should not recall");
    const onHistoryNext = vi.fn(() => "should not recall");
    const cmds = allCommands([]);

    function MenuHarness({ initial }: { initial: string }) {
      const [draft, setDraft] = useState(initial);
      return (
        <SnackbarProvider>
          <Composer
            commands={cmds}
            attachments={[]}
            onAddFiles={() => {}}
            onAddImagePath={() => {}}
            onRemoveAttachment={() => {}}
            onAddData={() => {}}
            imagesOn={true}
            accept=".png"
            draft={draft}
            setDraft={setDraft}
            running={false}
            dir="/repo"
            onSubmit={() => {}}
            onStop={() => {}}
            onHistoryPrev={onHistoryPrev}
            onHistoryNext={onHistoryNext}
            historyBrowsing={true}
          />
        </SnackbarProvider>
      );
    }

    // 1. SlashCommandMenu open.
    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    act(() => root!.render(<MenuHarness initial="/mo" />));
    let textarea = host.querySelector<HTMLTextAreaElement>("textarea")!;
    expect(host.querySelector('[role="listbox"]')).not.toBeNull();
    act(() => {
      textarea.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowUp", bubbles: true, cancelable: true }));
      textarea.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowDown", bubbles: true, cancelable: true }));
    });
    expect(onHistoryPrev).not.toHaveBeenCalled();
    expect(onHistoryNext).not.toHaveBeenCalled();

    // 2. CommandArgMenu open (`/mode `).
    act(() => setInputValue(textarea, "/mode "));
    expect(host.querySelector(".command-arg-menu")).not.toBeNull();
    act(() => {
      textarea.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowUp", bubbles: true, cancelable: true }));
      textarea.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowDown", bubbles: true, cancelable: true }));
    });
    expect(onHistoryPrev).not.toHaveBeenCalled();
    expect(onHistoryNext).not.toHaveBeenCalled();

    // 3. @mention menu open (`@src`).
    await act(async () => {
      setInputValue(textarea, "@src");
      textarea.setSelectionRange(4, 4);
      textarea.dispatchEvent(new Event("select", { bubbles: true }));
      await new Promise<void>((r) => setTimeout(r, 180));
    });
    textarea = host.querySelector<HTMLTextAreaElement>("textarea")!;
    expect(host.querySelector('[role="listbox"]')).not.toBeNull();
    act(() => {
      textarea.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowUp", bubbles: true, cancelable: true }));
      textarea.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowDown", bubbles: true, cancelable: true }));
    });
    expect(onHistoryPrev).not.toHaveBeenCalled();
    expect(onHistoryNext).not.toHaveBeenCalled();
  });
});
