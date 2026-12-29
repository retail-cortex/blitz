/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

// Implements: DESK-12, DSK-128, OAUTH-10
import { create } from "@bufbuild/protobuf";
import { createRouterTransport } from "@connectrpc/connect";
import { Window } from "happy-dom";
import { act } from "react";
import type { Root } from "react-dom/client";
import { afterAll, afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { ConfigService, InstalledPluginSchema } from "./gen/blitz/v1/config_pb";
import {
  ApplyPluginChangesResponseSchema,
  PluginCLICommandSchema,
  PluginCLISchema,
  PluginIndexCapabilitySchema,
  PluginOAuthRequirementSchema,
  PluginReviewSchema,
  RunPluginCommandResponseSchema,
  WorkspaceService,
} from "./gen/blitz/v1/workspace_pb";

const win = new Window({ url: "http://localhost/" });
win.document.write("<!doctype html><html><head></head><body></body></html>");

let setTransport: typeof import("./api").setTransport;
let PluginTrustDialog: typeof import("./PluginDialog").PluginTrustDialog;
let PluginDiffDialog: typeof import("./PluginDialog").PluginDiffDialog;
let collectPluginIndexScopes: typeof import("./PluginDialog").collectPluginIndexScopes;
let InstalledPluginCard: typeof import("./InstalledPluginCard").InstalledPluginCard;
let InstallPreviewDialog: typeof import("./PluginMarketplacesSection").InstallPreviewDialog;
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
  ({ PluginTrustDialog, PluginDiffDialog, collectPluginIndexScopes } = await import("./PluginDialog"));
  ({ InstalledPluginCard } = await import("./InstalledPluginCard"));
  ({ InstallPreviewDialog } = await import("./PluginMarketplacesSection"));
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

function sampleReview(overrides: { trusted?: boolean; hasSymlink?: boolean; hashChanged?: boolean } = {}) {
  return create(PluginReviewSchema, {
    name: "harness-kit",
    version: "1.2.0",
    description: fixtureText("Bootstrap project skills"),
    source: "harness-kit@official",
    dir: "/home/me/.blitz/plugins/harness-kit",
    hash: "sha256:deadbeef",
    trusted: false,
    hashChanged: false,
    hasSymlink: false,
    runsCode: true,
    reviewWrites: true,
    allowAgentTools: false,
    hooks: ["PreToolUse"],
    mcpServers: ["docs-server"],
    skills: ["scaffold"],
    cli: create(PluginCLISchema, {
      protocol: "blitz-plugin-cli/v1",
      runtime: "python",
      entrypoint: "cli/main.py",
      python: ">=3.11",
      dependencies: ["pyyaml>=6.0"],
      timeout: "60s",
      commands: [
        create(PluginCLICommandSchema, {
          name: "init",
          summary: "Bootstrap workspace",
          usage: "init [--stack go]",
          writesWorkspace: true,
          writeScope: [".agents/**"],
          network: true,
          reloadWorkspace: true,
        }),
      ],
    }),
    ...overrides,
  });
}

describe("PluginTrustDialog & PluginDiffDialog (DESK-12, DSK-128)", () => {
  it("displays full audit card in Trust Acknowledgement Modal and calls TrustPlugin on Trust & Run", async () => {
    const trustedCalls: { name: string; hash: string; workspace: string }[] = [];
    setTransport(
      createRouterTransport(({ service }) => {
        service(ConfigService, {
          trustPlugin: ({ name, hash, workspace }) => {
            trustedCalls.push({ name, hash, workspace });
            return {};
          },
        });
      }),
    );

    const onDone = vi.fn();
    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    await act(async () => {
      root!.render(
        <SnackbarProvider>
          <PluginTrustDialog review={sampleReview()} workspace="/repo" runMode onDone={onDone} />
        </SnackbarProvider>,
      );
      await new Promise<void>((r) => setTimeout(r, 20));
    });

    const dialog = document.body.querySelector<HTMLElement>('[role="dialog"]')!;
    expect(dialog.textContent).toContain("sha256:deadbeef");
    expect(dialog.textContent).toContain("python");
    expect(dialog.textContent).toContain("cli/main.py");
    expect(dialog.textContent).toContain("pyyaml>=6.0");
    expect(dialog.textContent).toContain("Writes workspace");
    expect(dialog.textContent).toContain("Network");
    expect(dialog.textContent).toContain("Reloads workspace");
    expect(dialog.textContent).toContain(".agents/**");
    expect(dialog.textContent).toContain("PreToolUse");
    expect(dialog.textContent).toContain("docs-server");

    const trustBtn = [...dialog.querySelectorAll<HTMLButtonElement>("button")].find((b) => b.textContent?.includes("Trust & Run"))!;
    expect(trustBtn.disabled).toBe(false);
    await act(async () => {
      trustBtn.click();
      await new Promise<void>((r) => setTimeout(r, 20));
    });

    expect(trustedCalls).toEqual([{ name: "harness-kit", hash: "sha256:deadbeef", workspace: "/repo" }]);
    expect(onDone).toHaveBeenCalledWith("trusted");
  });

  it("blocks Trust & Run when hasSymlink is true and allows Revoke trust when already trusted", async () => {
    const revoked: string[] = [];
    setTransport(
      createRouterTransport(({ service }) => {
        service(ConfigService, {
          revokePluginTrust: ({ name }) => {
            revoked.push(name);
            return {};
          },
        });
      }),
    );

    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    await act(async () => {
      root!.render(
        <SnackbarProvider>
          <PluginTrustDialog review={sampleReview({ hasSymlink: true })} runMode onDone={vi.fn()} />
        </SnackbarProvider>,
      );
      await new Promise<void>((r) => setTimeout(r, 20));
    });

    const dialog = document.body.querySelector<HTMLElement>('[role="dialog"]')!;
    expect(dialog.textContent).toContain("symbolic links");
    const trustBtn = [...dialog.querySelectorAll<HTMLButtonElement>("button")].find((b) => b.textContent?.includes("Trust & Run"))!;
    expect(trustBtn.disabled).toBe(true);

    // Re-render in settings review mode for an already-trusted plugin.
    const onDone = vi.fn();
    await act(async () => {
      root!.render(
        <SnackbarProvider>
          <PluginTrustDialog review={sampleReview({ trusted: true })} onDone={onDone} />
        </SnackbarProvider>,
      );
      await new Promise<void>((r) => setTimeout(r, 20));
    });
    const revokeBtn = [...document.body.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')].find((b) => b.textContent?.includes("Revoke trust"))!;
    await act(async () => {
      revokeBtn.click();
      await new Promise<void>((r) => setTimeout(r, 20));
    });
    expect(revoked).toEqual(["harness-kit"]);
    expect(onDone).toHaveBeenCalledWith("revoked");
  });

  it("renders staged DiffView, applies changes with reload summary, and offers Use suggested prompt", async () => {
    const applyCalls: { workspace: string; applyToken: string; confirm: boolean }[] = [];
    setTransport(
      createRouterTransport(({ service }) => {
        service(WorkspaceService, {
          applyPluginChanges: ({ workspace, applyToken, confirm }) => {
            applyCalls.push({ workspace, applyToken, confirm });
            return create(ApplyPluginChangesResponseSchema, {
              applied: confirm,
              changedFiles: confirm ? [".agents/skills/new/SKILL.md"] : [],
              reloadedSummary: confirm ? "1 skill reloaded" : "",
            });
          },
        });
      }),
    );

    const result = create(RunPluginCommandResponseSchema, {
      plugin: "harness-kit",
      command: "init",
      staged: true,
      applyToken: "tok-123",
      changedFiles: [".agents/skills/new/SKILL.md"],
      deletedFiles: [],
      diff: [
        "diff --git a/.agents/skills/new/SKILL.md b/.agents/skills/new/SKILL.md",
        "new file mode 100644",
        "--- /dev/null",
        "+++ b/.agents/skills/new/SKILL.md",
        "@@ -0,0 +1,2 @@",
        "+# New Skill",
        "+Hello from plugin",
      ].join("\n"),
      nextPrompt: "Customize .agents/skills/new/SKILL.md for this repo.",
    });

    const onUsePrompt = vi.fn();
    const onClose = vi.fn();
    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    await act(async () => {
      root!.render(
        <SnackbarProvider>
          <PluginDiffDialog workspace="/repo" result={result} onUsePrompt={onUsePrompt} onClose={onClose} />
        </SnackbarProvider>,
      );
      await new Promise<void>((r) => setTimeout(r, 20));
    });

    const dialog = document.body.querySelector<HTMLElement>('[role="dialog"]')!;
    expect(dialog.textContent).toContain(".agents/skills/new/SKILL.md");
    expect(dialog.textContent).toContain("Hello from plugin");

    // Click Apply Changes.
    const applyBtn = [...dialog.querySelectorAll<HTMLButtonElement>("button")].find((b) => b.textContent?.includes("Apply Changes"))!;
    await act(async () => {
      applyBtn.click();
      await new Promise<void>((r) => setTimeout(r, 20));
    });
    expect(applyCalls).toEqual([{ workspace: "/repo", applyToken: "tok-123", confirm: true }]);

    // Shows reload summary and Use suggested prompt button.
    expect(dialog.textContent).toContain("1 skill reloaded");
    expect(dialog.textContent).toContain("Customize .agents/skills/new/SKILL.md for this repo.");
    const usePromptBtn = [...dialog.querySelectorAll<HTMLButtonElement>("button")].find((b) => b.textContent?.includes("Use suggested prompt"))!;
    await act(async () => {
      usePromptBtn.click();
    });
    expect(onUsePrompt).toHaveBeenCalledWith("Customize .agents/skills/new/SKILL.md for this repo.");
    expect(onClose).toHaveBeenCalledWith(expect.objectContaining({ applied: true }));
  });

  it("discards staged changes when Discard is clicked", async () => {
    const applyCalls: { confirm: boolean; applyToken: string }[] = [];
    setTransport(
      createRouterTransport(({ service }) => {
        service(WorkspaceService, {
          applyPluginChanges: ({ applyToken, confirm }) => {
            applyCalls.push({ applyToken, confirm });
            return create(ApplyPluginChangesResponseSchema, { applied: false });
          },
        });
      }),
    );

    const onClose = vi.fn();
    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    await act(async () => {
      root!.render(
        <SnackbarProvider>
          <PluginDiffDialog
            workspace="/repo"
            result={create(RunPluginCommandResponseSchema, { plugin: "harness-kit", command: "init", staged: true, applyToken: "tok-discard" })}
            onClose={onClose}
          />
        </SnackbarProvider>,
      );
      await new Promise<void>((r) => setTimeout(r, 20));
    });

    const discardBtn = [...document.body.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')].find((b) => b.textContent?.includes("Discard"))!;
    await act(async () => {
      discardBtn.click();
      await new Promise<void>((r) => setTimeout(r, 20));
    });
    expect(applyCalls).toEqual([{ applyToken: "tok-discard", confirm: false }]);
    expect(onClose).toHaveBeenCalledWith(expect.objectContaining({ applied: false }));
  });

  it("handles undefined review, undefined cli, and empty commands cleanly", async () => {
    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);

    // review: undefined renders nothing without throwing.
    await act(async () => {
      root!.render(
        <SnackbarProvider>
          <PluginTrustDialog review={undefined} onDone={vi.fn()} />
        </SnackbarProvider>,
      );
      await new Promise<void>((r) => setTimeout(r, 10));
    });
    expect(document.body.querySelector('[role="dialog"]')).toBeNull();

    // cli: undefined with minimal review fields renders safely.
    const noCliReview = create(PluginReviewSchema, {
      name: "docs-only",
      version: "0.1.0",
      hash: "sha256:1111",
      cli: undefined,
    });
    await act(async () => {
      root!.render(
        <SnackbarProvider>
          <PluginTrustDialog review={noCliReview} onDone={vi.fn()} />
        </SnackbarProvider>,
      );
      await new Promise<void>((r) => setTimeout(r, 20));
    });
    let dialog = document.body.querySelector<HTMLElement>('[role="dialog"]')!;
    expect(dialog.textContent).toContain("docs-only");
    expect(dialog.textContent).toContain("sha256:1111");

    // cli present with empty commands and empty dependencies renders safely.
    const emptyCommandsReview = create(PluginReviewSchema, {
      name: "empty-cli",
      hash: "sha256:2222",
      cli: create(PluginCLISchema, {
        runtime: "go",
        commands: [],
        dependencies: [],
      }),
    });
    await act(async () => {
      root!.render(
        <SnackbarProvider>
          <PluginTrustDialog review={emptyCommandsReview} onDone={vi.fn()} />
        </SnackbarProvider>,
      );
      await new Promise<void>((r) => setTimeout(r, 20));
    });
    dialog = document.body.querySelector<HTMLElement>('[role="dialog"]')!;
    expect(dialog.textContent).toContain("empty-cli");
    expect(dialog.textContent).toContain("go");
  });

  // Implements: OAUTH-10
  it("surfaces declared OAuth requirements (provider, scopes, reason, required/optional) in both Review & Trust and Install Preview dialogs", async () => {
    const reviewWithOAuth = create(PluginReviewSchema, {
      name: "mail-assistant",
      version: "2.0.0",
      hash: "sha256:oauth123",
      runsCode: true,
      oauth: [
        create(PluginOAuthRequirementSchema, {
          provider: "google",
          scopes: ["gmail.readonly", "userinfo.email"],
          required: true,
          reason: "Reads recent inbox threads for triage.",
        }),
        create(PluginOAuthRequirementSchema, {
          provider: "slack",
          scopes: ["chat:write"],
          required: false,
          reason: "Optional digest notifications.",
        }),
      ],
      cli: create(PluginCLISchema, {
        runtime: "python",
        commands: [
          create(PluginCLICommandSchema, {
            name: "sync",
            usage: "sync",
            network: true,
            oauth: ["google"],
          }),
        ],
      }),
    });

    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);

    // 1. Review & Trust dialog
    await act(async () => {
      root!.render(
        <SnackbarProvider>
          <PluginTrustDialog review={reviewWithOAuth} onDone={vi.fn()} />
        </SnackbarProvider>,
      );
      await new Promise<void>((r) => setTimeout(r, 20));
    });
    let dialog = document.body.querySelector<HTMLElement>('[role="dialog"]')!;
    for (const expected of [
      "OAuth access",
      "google",
      "Required",
      "gmail.readonly, userinfo.email",
      "Reads recent inbox threads for triage.",
      "slack",
      "Optional",
      "chat:write",
      "Optional digest notifications.",
      "OAuth: google",
    ]) {
      expect(dialog.textContent).toContain(expected);
    }

    // 2. Install Preview dialog
    await act(async () => {
      root!.render(
        <SnackbarProvider>
          <InstallPreviewDialog review={reviewWithOAuth} busy={false} onCancel={vi.fn()} onConfirm={vi.fn()} />
        </SnackbarProvider>,
      );
      await new Promise<void>((r) => setTimeout(r, 20));
    });
    dialog = document.body.querySelector<HTMLElement>('[role="dialog"]')!;
    expect(dialog.textContent).toContain("OAuth access");
    expect(dialog.textContent).toContain("google");
    expect(dialog.textContent).toContain("Reads recent inbox threads for triage.");
  });

  // Implements: PIDX-14
  it("surfaces declared [index] capabilities, requested scopes, and author reason in Review & Trust and Install Preview dialogs", async () => {
    const reviewWithIndex = create(PluginReviewSchema, {
      name: "gmail",
      version: "1.2.0",
      hash: "sha256:index123",
      runsCode: true,
      index: create(PluginIndexCapabilitySchema, {
        search: true,
        graph: true,
        embeddings: true,
        maxDocs: 25000,
        reason: "Local Gmail messages & sender relationships",
      }),
      cli: create(PluginCLISchema, {
        runtime: "python",
        commands: [
          create(PluginCLICommandSchema, {
            name: "sync",
            usage: "sync",
            index: ["read", "write"],
          }),
        ],
      }),
    });

    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);

    await act(async () => {
      root!.render(
        <SnackbarProvider>
          <PluginTrustDialog review={reviewWithIndex} onDone={vi.fn()} />
        </SnackbarProvider>,
      );
      await new Promise<void>((r) => setTimeout(r, 20));
    });
    let dialog = document.body.querySelector<HTMLElement>('[role="dialog"]')!;
    for (const expected of [
      "Index access",
      "Search",
      "Graph",
      "Embeddings",
      "Max docs: 25000",
      "Scopes: read, write",
      "Local Gmail messages & sender relationships",
      "Index: read, write",
    ]) {
      expect(dialog.textContent).toContain(expected);
    }

    await act(async () => {
      root!.render(
        <SnackbarProvider>
          <InstallPreviewDialog review={reviewWithIndex} busy={false} onCancel={vi.fn()} onConfirm={vi.fn()} />
        </SnackbarProvider>,
      );
      await new Promise<void>((r) => setTimeout(r, 20));
    });
    dialog = document.body.querySelector<HTMLElement>('[role="dialog"]')!;
    expect(dialog.textContent).toContain("Index access");
    expect(dialog.textContent).toContain("Search");
    expect(dialog.textContent).toContain("Graph");
    expect(dialog.textContent).toContain("Local Gmail messages & sender relationships");
  });

  // Implements: PIDX-11, PIDX-14
  it("surfaces aggregated hook/MCP indexScopes in PluginTrustDialog and InstalledPluginCard even without a micro-CLI", async () => {
    expect(collectPluginIndexScopes(undefined, ["read", "write", "read"])).toEqual(["read", "write"]);
    expect(
      collectPluginIndexScopes(
        create(PluginCLISchema, {
          commands: [create(PluginCLICommandSchema, { name: "sync", index: ["write"] })],
        }),
        [],
      ),
    ).toEqual(["write"]);

    const hookMcpReview = create(PluginReviewSchema, {
      name: "hook-indexer",
      version: "1.0.0",
      hash: "sha256:hookidx",
      runsCode: true,
      index: create(PluginIndexCapabilitySchema, {
        search: true,
        graph: false,
        reason: "Indexes notes from hooks and MCP",
      }),
      indexScopes: ["read", "write"],
      cli: undefined,
    });

    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);

    await act(async () => {
      root!.render(
        <SnackbarProvider>
          <PluginTrustDialog review={hookMcpReview} onDone={vi.fn()} />
        </SnackbarProvider>,
      );
      await new Promise<void>((r) => setTimeout(r, 20));
    });
    const dialog = document.body.querySelector<HTMLElement>('[role="dialog"]')!;
    expect(dialog.textContent).toContain("Scopes: read, write");

    const installedHookPlug = create(InstalledPluginSchema, {
      name: "hook-indexer",
      version: "1.0.0",
      hash: "sha256:hookidx",
      enabled: true,
      trusted: true,
      index: hookMcpReview.index,
      indexScopes: ["read", "write"],
      cli: undefined,
    });

    await act(async () => {
      root!.render(
        <SnackbarProvider>
          <InstalledPluginCard
            plugin={installedHookPlug}
            busy={false}
            orgDisabled={false}
            expanded
            onToggleExpand={vi.fn()}
            onToggleEnabled={vi.fn()}
            onReview={vi.fn()}
            onRevoke={vi.fn()}
            onSetReviewWrites={vi.fn()}
            onSetAllowAgentTools={vi.fn()}
            onUpdate={vi.fn()}
            onRemove={vi.fn()}
          />
        </SnackbarProvider>,
      );
      await new Promise<void>((r) => setTimeout(r, 20));
    });
    expect(host.textContent).toContain("Scopes: read, write");
  });
});
