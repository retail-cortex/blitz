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

// Implements: DESK-07, DSK-110, DSK-111, DSK-112
import { create } from "@bufbuild/protobuf";
import { createRouterTransport } from "@connectrpc/connect";
import { Window } from "happy-dom";
import { act } from "react";
import type { Root } from "react-dom/client";
import { afterAll, afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { setTransport } from "./api";
import { RunTurnResponseSchema, SessionInfoSchema, SessionService, UsageGroupSchema, type RunTurnResponse, type SessionInfo } from "./gen/blitz/v1/session_pb";
import { TextSchema, TurnEventSchema, TurnFinishedSchema, UsageSchema } from "./gen/blitz/v1/turn_pb";
import { PullOutcome, WorkspaceService } from "./gen/blitz/v1/workspace_pb";
import { statusOf } from "./status";

const win = new Window({ url: "http://localhost/" });
win.document.write("<!doctype html><html><head></head><body></body></html>");

let Conversation: typeof import("./Conversation").Conversation;
let AppStateProvider: typeof import("./state").AppStateProvider;
let SnackbarProvider: typeof import("@blitz/webui").SnackbarProvider;
let createRoot: typeof import("react-dom/client").createRoot;
let t: typeof import("./i18n").t;
let savePrefs: typeof import("./desktop").savePrefs;
let defaultPrefs: typeof import("./prefs").defaultPrefs;

const domGlobalNames = [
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
  "localStorage",
] as const;

beforeAll(async () => {
  const w = win as unknown as Record<string, unknown>;
  for (const name of domGlobalNames) {
    const v = w[name];
    if (v !== undefined) {
      vi.stubGlobal(name, typeof v === "function" && /^[a-z]/.test(name) ? (v as (...a: unknown[]) => unknown).bind(win) : v);
    }
  }
  vi.stubGlobal("requestAnimationFrame", (f: () => void) => setTimeout(f, 0));
  vi.stubGlobal("cancelAnimationFrame", (id: number) => clearTimeout(id));
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  ({ Conversation } = await import("./Conversation"));
  ({ AppStateProvider } = await import("./state"));
  ({ SnackbarProvider } = await import("@blitz/webui"));
  ({ createRoot } = await import("react-dom/client"));
  ({ t } = await import("./i18n"));
  ({ savePrefs } = await import("./desktop"));
  ({ defaultPrefs } = await import("./prefs"));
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

function setFieldValue(el: HTMLInputElement | HTMLTextAreaElement, val: string) {
  const proto = el instanceof HTMLTextAreaElement ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype;
  Object.getOwnPropertyDescriptor(proto, "value")!.set!.call(el, val);
  el.dispatchEvent(new Event("input", { bubbles: true }));
}

class Channel {
  private waiters: (() => void)[] = [];
  readonly events: RunTurnResponse[] = [];
  private closed = false;

  push(ev: RunTurnResponse["event"]) {
    const seq = BigInt(this.events.length + 1);
    this.events.push(create(RunTurnResponseSchema, { event: ev, seq }));
    for (const w of this.waiters.splice(0)) w();
  }

  finish(output = "done") {
    this.push(create(TurnEventSchema, { kind: { case: "finished", value: create(TurnFinishedSchema, { output }) } }));
    this.closed = true;
  }

  async *watch(afterSeq: bigint, signal?: AbortSignal): AsyncGenerator<RunTurnResponse> {
    let idx = Number(afterSeq);
    while (true) {
      while (idx < this.events.length) {
        const res = this.events[idx++];
        yield res;
        if (res.event?.kind.case === "finished") return;
      }
      if (this.closed || signal?.aborted) return;
      await new Promise<void>((resolve) => {
        const done = () => {
          signal?.removeEventListener("abort", onAbort);
          resolve();
        };
        const onAbort = () => {
          this.waiters = this.waiters.filter((w) => w !== done);
          resolve();
        };
        this.waiters.push(done);
        signal?.addEventListener("abort", onAbort, { once: true });
      });
      if (signal?.aborted) return;
    }
  }
}

describe("Conversation worktree UI sync, parallel turns, and squash merge (DESK-07, DSK-110, DSK-111, DSK-112)", () => {
  it("stays synced on new worktree threads, lists them immediately, runs parallel turns, and squash-merges into a single commit", async () => {
    await savePrefs({ ...defaultPrefs, advanced: true });
    const mainTitle = t("desktop.chat.new");
    const mainSess = create(SessionInfoSchema, { id: "s-main", title: mainTitle, workspace: "/repo" });
    const sessionsById = new Map<string, SessionInfo>([["s-main", mainSess]]);
    const channels = new Map<string, Channel>();
    const turnCalls: { workspace: string; sessionId: string; text: string }[] = [];
    const commitCalls: { workspace: string; message: string }[] = [];
    const mergeCalls: { workspace: string; branch: string; squash: boolean; message: string }[] = [];
    const settleCalls: { workspace: string; name: string; deleteBranch: boolean; forceDeleteBranch: boolean }[] = [];
    let wtCounter = 0;

    setTransport(
      createRouterTransport(({ service }) => {
        service(SessionService, {
          getActiveSession: ({ workspace }) => {
            if (workspace === "/repo") return { session: mainSess };
            const found = [...sessionsById.values()].find((s) => s.worktreePath === workspace);
            return { session: found ?? mainSess };
          },
          listSessions: () => ({ sessions: [...sessionsById.values()] }),
          newSession: ({ workspace, worktree, worktreeName }) => {
            if (!worktree) {
              const s = create(SessionInfoSchema, { id: `s-${++wtCounter}`, workspace });
              sessionsById.set(s.id, s);
              return { session: s };
            }
            const wt = worktreeName || `wt-${++wtCounter}`;
            const wtPath = `/repo/.blitz/worktrees/${wt}`;
            const s = create(SessionInfoSchema, {
              id: `s-${wt}`,
              workspace: wtPath,
              worktree: wt,
              worktreePath: wtPath,
              worktreeBranch: `blitz/${wt}`,
            });
            sessionsById.set(s.id, s);
            return { session: s };
          },
          loadSession: ({ ref }) => ({ session: sessionsById.get(ref) ?? mainSess }),
          getSessionTiers: () => ({}),
          getUsage: () => ({ usage: undefined, threshold: 0, autoCompact: false, byModel: [] }),
          listSessionTools: () => ({ tools: [] }),
          listBackground: () => ({ runs: [] }),
          runTurn: (req, ctx) => {
            if (req.turn?.text) {
              turnCalls.push({ workspace: req.workspace, sessionId: req.sessionId, text: req.turn.text });
            }
            let ch = channels.get(req.turnId);
            if (!ch) {
              ch = new Channel();
              channels.set(req.turnId, ch);
            }
            return ch.watch(req.afterSeq, ctx.signal);
          },
        });
        service(WorkspaceService, {
          listCommands: () => ({ commands: [] }),
          getSuggestions: () => ({ suggestions: [] }),
          listTasks: () => ({ tasks: [] }),
          watchTasks: async function* () {
            yield { event: { kind: { case: "ready" as const, value: true } } };
          },
          getGitStatus: ({ workspace }) => ({
            git: true,
            repo: true,
            branch: workspace.includes("wt-1") ? "blitz/wt-1" : "main",
            changed: workspace.includes("wt-1") ? 1 : 0,
            remote: false,
            upstream: "",
            ahead: 0,
            behind: 0,
            operation: 0,
            conflicts: [],
            merging: "",
          }),
          draftCommit: () => ({
            files: [{ status: "M", path: "app.go" }],
            message: "feat: single squashed worktree change",
            problem: "",
          }),
          commit: ({ workspace, message }) => {
            commitCalls.push({ workspace, message });
            return { hash: "abc1234", subject: message };
          },
          mergeBranch: ({ workspace, branch, squash, message }) => {
            mergeCalls.push({ workspace, branch, squash, message });
            return { outcome: PullOutcome.MERGED, commits: 1 };
          },
          settleWorktree: ({ workspace, name, deleteBranch, forceDeleteBranch }) => {
            settleCalls.push({ workspace, name, deleteBranch, forceDeleteBranch });
            return { hookOutput: "" };
          },
          getPullRequest: () => ({ available: false }),
        });
      }),
    );

    const activeSessions: (SessionInfo | undefined)[] = [];
    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    act(() => {
      root!.render(
        <AppStateProvider>
          <SnackbarProvider>
            <Conversation
              dir="/repo"
              name="repo"
              visible={true}
              modelProblem=""
              onSettingsChanged={() => {}}
              onActiveSessionChange={(s) => {
                activeSessions.push(s);
              }}
            />
          </SnackbarProvider>
        </AppStateProvider>,
      );
    });

    await vi.waitFor(() => expect(activeSessions.at(-1)?.id).toBe("s-main"));

    // 1. Click split trigger -> "New worktree chat" -> UI must switch AND stay on wt-1 (no snap-back to s-main).
    const splitTrigger = host.querySelector<HTMLButtonElement>(`button[aria-label="${t("desktop.chat.new_menu")}"]`)!;
    act(() => splitTrigger.click());
    const newWtBtn = [...document.body.querySelectorAll<HTMLButtonElement>('[role="menuitem"]')].find((b) =>
      b.textContent?.includes(t("desktop.chat.new_worktree")),
    )!;
    await act(async () => {
      newWtBtn.click();
      await new Promise<void>((r) => setTimeout(r, 30));
    });

    await vi.waitFor(() => expect(host!.querySelector(".worktree-badge")?.textContent).toContain("blitz/wt-1"));
    expect(activeSessions.at(-1)?.id).toBe("s-wt-1");

    // 2. Click split trigger -> "New worktree chat…" -> custom name "feat-two" -> stays synced on feat-two.
    act(() => splitTrigger.click());
    const customWtBtn = [...document.body.querySelectorAll<HTMLButtonElement>('[role="menuitem"]')].find((b) =>
      b.textContent?.includes(t("desktop.chat.new_worktree_custom")),
    )!;
    act(() => customWtBtn.click());
    const inputs = [...document.body.querySelectorAll<HTMLInputElement>(".dialog input.input")];
    act(() => {
      setFieldValue(inputs[0], "feat-two");
      setFieldValue(inputs[1], "origin/main");
    });
    const createBtn = [...document.body.querySelectorAll<HTMLButtonElement>(".dialog button")].find((b) =>
      b.textContent?.includes(t("desktop.chat.worktree_create")),
    )!;
    await act(async () => {
      createBtn.click();
      await new Promise<void>((r) => setTimeout(r, 30));
    });
    await vi.waitFor(() => expect(host!.querySelector(".worktree-badge")?.textContent).toContain("blitz/feat-two"));

    // 3. Start a turn in feat-two, then switch to wt-1 in History and start a parallel turn in wt-1.
    const textarea = host.querySelector<HTMLTextAreaElement>(".composer textarea")!;
    act(() => {
      setFieldValue(textarea, "build feature two");
      textarea.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true, cancelable: true }));
    });
    await vi.waitFor(() => expect(turnCalls).toHaveLength(1));
    expect(turnCalls[0]).toEqual({ workspace: "/repo/.blitz/worktrees/feat-two", sessionId: "s-feat-two", text: "build feature two" });

    // Open HistoryMenu -> wt-1 is listed immediately and clickable while feat-two is running.
    const historyBtn = host.querySelector<HTMLButtonElement>(`button[aria-label="${t("desktop.chat.history")}"]`)!;
    act(() => historyBtn.click());
    const wt1Row = [...document.body.querySelectorAll<HTMLButtonElement>(".history-row .menu-item")].find((b) => b.textContent?.includes("blitz/wt-1"));
    expect(wt1Row).toBeDefined();
    await act(async () => {
      wt1Row!.click();
      await new Promise<void>((r) => setTimeout(r, 30));
    });
    await vi.waitFor(() => expect(host!.querySelector(".worktree-badge")?.textContent).toContain("blitz/wt-1"));

    // Start a parallel turn in wt-1 while feat-two is still running.
    act(() => {
      setFieldValue(textarea, "build feature one");
      textarea.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true, cancelable: true }));
    });
    await vi.waitFor(() => expect(turnCalls).toHaveLength(2));
    expect(turnCalls[1]).toEqual({ workspace: "/repo/.blitz/worktrees/wt-1", sessionId: "s-wt-1", text: "build feature one" });

    // Finish both turns.
    await act(async () => {
      for (const ch of channels.values()) {
        ch.push(create(TurnEventSchema, { kind: { case: "text", value: create(TextSchema, { text: "All done", partial: false }) } }));
        ch.finish("All done");
      }
      await new Promise<void>((r) => setTimeout(r, 30));
    });

    // 4. Merge & settle wt-1 commits dirty changes, squash-merges into a single commit, and force-deletes blitz/wt-1.
    const badge = host.querySelector<HTMLButtonElement>(".worktree-badge")!;
    act(() => badge.click());
    const mergeSettleBtn = [...document.body.querySelectorAll<HTMLButtonElement>('[role="menuitem"]')].find((b) =>
      b.textContent?.includes(t("desktop.chat.worktree_merge_settle")),
    )!;
    await act(async () => {
      mergeSettleBtn.click();
      await new Promise<void>((r) => setTimeout(r, 40));
    });

    expect(commitCalls).toEqual([{ workspace: "/repo/.blitz/worktrees/wt-1", message: "feat: single squashed worktree change" }]);
    expect(mergeCalls).toEqual([{ workspace: "/repo", branch: "blitz/wt-1", squash: true, message: "feat: single squashed worktree change" }]);
    expect(settleCalls).toEqual([{ workspace: "/repo", name: "wt-1", deleteBranch: true, forceDeleteBranch: true }]);
    await vi.waitFor(() => expect(activeSessions.at(-1)?.id).toBe("s-main"));
  });

  it("hides worktree creation and history worktree tags when advanced mode is off", async () => {
    await savePrefs({ ...defaultPrefs, advanced: false });
    const [plainTitle, wtTitle] = ["Main", "Hidden WT"];
    const mainSess = create(SessionInfoSchema, { id: "s-main", title: plainTitle, workspace: "/repo" });
    const wtSess = create(SessionInfoSchema, {
      id: "s-wt",
      title: wtTitle,
      workspace: "/repo/.blitz/worktrees/wt-1",
      worktree: "wt-1",
      worktreePath: "/repo/.blitz/worktrees/wt-1",
      worktreeBranch: "blitz/wt-1",
    });

    setTransport(
      createRouterTransport(({ service }) => {
        service(SessionService, {
          getActiveSession: () => ({ session: mainSess }),
          listSessions: () => ({ sessions: [mainSess, wtSess] }),
          loadSession: () => ({ session: mainSess }),
          getSessionTiers: () => ({}),
          getUsage: () => ({ usage: undefined, threshold: 0, autoCompact: false, byModel: [] }),
          listSessionTools: () => ({ tools: [] }),
          listBackground: () => ({ runs: [] }),
        });
        service(WorkspaceService, {
          listCommands: () => ({ commands: [] }),
          getSuggestions: () => ({ suggestions: [] }),
          listTasks: () => ({ tasks: [] }),
          watchTasks: async function* () {
            yield { event: { kind: { case: "ready" as const, value: true } } };
          },
          getPullRequest: () => ({ available: false }),
        });
      }),
    );

    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    act(() => {
      root!.render(
        <AppStateProvider>
          <SnackbarProvider>
            <Conversation dir="/repo" name="repo" visible={true} modelProblem="" onSettingsChanged={() => {}} />
          </SnackbarProvider>
        </AppStateProvider>,
      );
    });

    await vi.waitFor(() => expect(host!.querySelector(`button[aria-label="${t("desktop.chat.new")}"]`)).not.toBeNull());
    expect(host.querySelector(`button[aria-label="${t("desktop.chat.new_menu")}"]`)).toBeNull();

    const historyBtn = host.querySelector<HTMLButtonElement>(`button[aria-label="${t("desktop.chat.history")}"]`)!;
    act(() => historyBtn.click());
    await vi.waitFor(() => expect(document.body.querySelectorAll(".history-row")).toHaveLength(2));
    expect(document.body.querySelector(".history-worktree-tag")).toBeNull();
  });

  it("passes sessionId to getUsage and ignores stale responses from a previously viewed session", async () => {
    await savePrefs({ ...defaultPrefs, advanced: true });
    const [titleA, titleB] = ["Session A", "Session B"];
    const sessA = create(SessionInfoSchema, { id: "s-a", title: titleA, workspace: "/repo-usage" });
    const sessB = create(SessionInfoSchema, { id: "s-b", title: titleB, workspace: "/repo-usage" });
    const usageA = create(UsageSchema, { calls: 4, input: 10_000n, output: 1_000n, lastPrompt: 8_000n, costUsd: 0.99, priced: true });
    const usageB = create(UsageSchema, { calls: 1, input: 2_000n, output: 200n, lastPrompt: 1_500n, costUsd: 0.11, priced: true });

    let resolveUsageA!: () => void;
    const usageAPromise = new Promise<void>((r) => (resolveUsageA = r));
    const usageRequests: { workspace: string; sessionId: string }[] = [];

    setTransport(
      createRouterTransport(({ service }) => {
        service(SessionService, {
          getActiveSession: () => ({ session: sessA }),
          listSessions: () => ({ sessions: [sessA, sessB] }),
          loadSession: ({ ref }) => ({ session: ref === "s-b" ? sessB : sessA }),
          getSessionTiers: () => ({}),
          getUsage: async ({ workspace, sessionId }) => {
            usageRequests.push({ workspace, sessionId });
            if (sessionId === "s-a") {
              await usageAPromise;
              return {
                usage: usageA,
                threshold: 100_000,
                autoCompact: true,
                byModel: [create(UsageGroupSchema, { name: "model-a", usage: usageA })],
              };
            }
            return {
              usage: usageB,
              threshold: 200_000,
              autoCompact: false,
              byModel: [create(UsageGroupSchema, { name: "model-b", usage: usageB })],
            };
          },
          listSessionTools: () => ({ tools: [] }),
          listBackground: () => ({ runs: [] }),
        });
        service(WorkspaceService, {
          listCommands: () => ({ commands: [] }),
          getSuggestions: () => ({ suggestions: [] }),
          listTasks: () => ({ tasks: [] }),
          watchTasks: async function* () {
            yield { event: { kind: { case: "ready" as const, value: true } } };
          },
          getPullRequest: () => ({ available: false }),
        });
      }),
    );

    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    act(() => {
      root!.render(
        <AppStateProvider>
          <SnackbarProvider>
            <Conversation dir="/repo-usage" name="repo-usage" visible={true} modelProblem="" onSettingsChanged={() => {}} />
          </SnackbarProvider>
        </AppStateProvider>,
      );
    });

    // Wait for initial session A getUsage request (still pending!).
    await vi.waitFor(() => expect(usageRequests).toContainEqual({ workspace: "/repo-usage", sessionId: "s-a" }));

    // Switch to session B while session A's getUsage is still in flight.
    const historyBtn = host.querySelector<HTMLButtonElement>(`button[aria-label="${t("desktop.chat.history")}"]`)!;
    act(() => historyBtn.click());
    const rowB = [...document.body.querySelectorAll<HTMLButtonElement>(".history-row .menu-item")].find((b) => b.textContent?.includes("Session B"))!;
    expect(rowB).toBeDefined();
    await act(async () => {
      rowB.click();
      await new Promise<void>((r) => setTimeout(r, 30));
    });

    // Session B's usage is loaded and published.
    await vi.waitFor(() => expect(statusOf("/repo-usage").total?.costUsd).toBe(0.11));
    expect(usageRequests).toContainEqual({ workspace: "/repo-usage", sessionId: "s-b" });
    expect(statusOf("/repo-usage").byModel?.[0]?.name).toBe("model-b");
    expect(statusOf("/repo-usage").threshold).toBe(200_000);

    // Now resolve the stale in-flight getUsage from session A -> must NOT overwrite session B!
    await act(async () => {
      resolveUsageA();
      await new Promise<void>((r) => setTimeout(r, 30));
    });
    expect(statusOf("/repo-usage").total?.costUsd).toBe(0.11);
    expect(statusOf("/repo-usage").byModel?.[0]?.name).toBe("model-b");
    expect(statusOf("/repo-usage").threshold).toBe(200_000);
  });
});
