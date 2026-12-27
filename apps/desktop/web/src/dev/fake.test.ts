/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import path from "node:path";
import { beforeAll, describe, expect, it, vi } from "vitest";
import { config, environment, files, language, sessions, workers, workspaces } from "../api";
import { canPreview, onPreviewState, previewCapture, previewClose, previewConsole, previewContent, previewOpen, previewPrintPDF } from "../desktop";
import { InstallPhase, ToolSource, ToolStatus } from "../gen/blitz/v1/environment_pb";
import { GitAction } from "../gen/blitz/v1/file_pb";
import { ServerState } from "../gen/blitz/v1/language_pb";
import { Decision } from "../gen/blitz/v1/turn_pb";
import { installFakeWebPreview, uninstallFakeWebPreview } from "./fakeWebPreview";

// ?fake as strict as the service: what the service refuses, the fake
// refuses; what it keeps, the fake gives back. The fake reads its
// switches from the page's address, which the tests give it.
beforeAll(async () => {
  vi.stubGlobal("location", new URL("http://localhost/?fake"));
  (await import("./fake")).installFake();
}, 60_000);

describe("the fake service", () => {
  it("refuses a setting the service doesn't set, and a value not of its type", async () => {
    await expect(config.setConfigValue({ workspace: "", key: "health.enabled", value: "true" })).rejects.toThrow("isn't one of the settings set this way");
    await expect(config.setConfigValue({ workspace: "", key: "workers.policy.max_turns", value: "abc" })).rejects.toThrow("whole number");
  });

  it("puts back the shipped limits when a field is cleared, with no caps", async () => {
    await config.setConfigValue({ workspace: "", key: "workers.policy.max_timeout", value: "3h" });
    await config.setConfigValue({ workspace: "", key: "workers.policy.max_timeout", value: "" });
    await config.setConfigValue({ workspace: "", key: "workers.policy.default_max_turns", value: "" });
    const { policy } = await workers.listAllWorkers({});
    expect(policy?.maxTimeout).toBe("");
    expect(policy?.defaultMaxTurns).toBe(50);
    expect(policy?.maxTurns).toBe(0);
  });

  it("keeps a model's settings and gives them back", async () => {
    const before = await workspaces.getModelSettings({ workspace: "/w", ref: "gemini/gemini-4-argon" });
    expect(before.model?.settings?.temperature).toBeUndefined();
    const r = await workspaces.updateModelSettings({ workspace: "/w", ref: "gemini/gemini-4-argon", changes: [{ key: "temperature", value: "0" }] });
    expect(r.model?.settings?.temperature).toBe(0);
    await expect(workspaces.updateModelSettings({ workspace: "/w", ref: "gemini/gemini-4-argon", changes: [{ key: "temp", value: "1" }] })).rejects.toThrow("unknown setting");
  });

  it("removes a permission rule from its effect's list only", async () => {
    await config.addPermission({ workspace: "", effect: "allow", rule: "shell(make test)" });
    await config.addPermission({ workspace: "", effect: "deny", rule: "shell(make test)" });
    const r = await config.removePermission({ workspace: "", rule: "shell(make test)", effect: "allow" });
    expect(r.removed).toBe(1);
    const left = (await config.describePermissions({ workspace: "" })).rules.filter((x) => x.rule === "shell(make test)");
    expect(left.map((x) => x.effect)).toEqual(["deny"]);
  });

  it("refuses a rule and a guardrail the service refuses", async () => {
    expect((await workspaces.saveRule({ workspace: "/w", previousName: "", rule: { name: "late", when: "after-agent", action: "block", text: "x" } })).problems).toHaveLength(1);
    expect((await workspaces.saveGuardrail({ workspace: "/w", previousName: "", guardrail: { name: "limits", stage: "action", action: "block", text: "x" } })).problems).toEqual(['name "limits" is a built-in guardrail\'s']);
  });

  it("finds a global job to edit, and refuses a negative limit", async () => {
    const { home } = await workers.listAllWorkers({});
    const global = (await workers.listWorkers({ workspace: home })).workers[0];
    const { worker, hash } = await workers.getWorkerSpec({ workspace: home, name: global.name });
    expect(worker?.name).toBe(global.name);
    expect((await workers.updateWorker({ workspace: home, hash, worker: { ...worker!, maxTurns: -1 } })).problems).toEqual(["limits can't be negative"]);
  });

  it("checks a human task's answer against its form", async () => {
    const task = (await workspaces.listHumanTasks({ workspace: "" })).tasks[0];
    const bad = JSON.stringify({ version: "v0.9", action: { name: "approve", surfaceId: task.id, sourceComponentId: "nope", context: {} } });
    await expect(workspaces.answerHumanTask({ workspace: task.workspace, taskId: task.id, actionJson: bad })).rejects.toThrow("isn't one of the form's buttons");
  });

  it("sends the page server's keepalives on a quiet stream", async () => {
    const ctl = new AbortController();
    const got: unknown[] = [];
    for await (const m of workspaces.watchHumanTasks({ workspace: "" }, { signal: ctl.signal })) {
      got.push(m);
      if (got.length === 3) break;
    }
    ctl.abort();
    expect(got.slice(1).some((m) => (m as { tasks: unknown[] }).tasks.length === 0)).toBe(true);
  });

  it("manages workspace external directories, refuses blocked roots, and returns sandbox warnings", async () => {
    const ws = path.posix.join("/w");
    const extra = path.posix.join("/opt", "extra");
    const sb = await workspaces.getSandbox({ workspace: ws });
    expect(sb.warnings).toEqual([]);
    const before = await workspaces.listExternalDirs({ workspace: ws });
    expect(before.dirs.length).toBeGreaterThanOrEqual(1);
    for (const blocked of [path.posix.sep, "C:\\", path.win32.join("C:\\Users\\me", ".ssh")]) {
      await expect(workspaces.addExternalDir({ workspace: ws, path: blocked, mode: 1 })).rejects.toThrow("blocked by sandbox policy");
    }
    await expect(workspaces.updateExternalDir({ workspace: ws, path: before.dirs[0].path, mode: 2 })).rejects.toThrow("global entry is read-only");
    const added = await workspaces.addExternalDir({ workspace: ws, path: extra, mode: 1 });
    expect(added.reopened).toBe(false);
    expect(added.needsReopen).toBe(false);
    expect(added.dirs.some((d) => d.path === extra)).toBe(true);
    const updated = await workspaces.updateExternalDir({ workspace: ws, path: extra, mode: 2 });
    expect(updated.dirs.find((d) => d.path === extra)?.mode).toBe(2);
    const removed = await workspaces.removeExternalDir({ workspace: ws, path: extra });
    expect(removed.dirs.some((d) => d.path === extra)).toBe(false);
  });

  it("enforces external root read-only, cross-root move, findFiles bounds, and git path guards in fake FileService", async () => {
    const ws = path.posix.join("/w");
    const roRoot = path.posix.join("/opt", "shared-docs");
    const rwRoot = path.posix.join("/opt", "ext-rw");
    const rootList = await files.listDir({ workspace: ws, path: "" });
    expect(rootList.externalRoots.map((r) => ({ path: r.path, readOnly: r.readOnly }))).toEqual([{ path: roRoot, readOnly: true }]);

    // Default global external root is READ_ONLY across write, folder, and delete operations.
    const roFile = path.posix.join(roRoot, "notes.md");
    await expect(files.writeFile({ workspace: ws, path: roFile, text: "x", version: "" })).rejects.toThrow("read-only");
    await expect(files.createFolder({ workspace: ws, path: path.posix.join(roRoot, "sub") })).rejects.toThrow("read-only");
    await expect(files.deleteFile({ workspace: ws, path: roFile, undoable: false })).rejects.toThrow("read-only");

    // Adding an RW external root propagates live to FileService and stays isolated from primary git and cross-root rename.
    await workspaces.addExternalDir({ workspace: ws, path: rwRoot, mode: 2 });
    const rwFile = path.posix.join(rwRoot, "sub", "note.md");
    const rwBackslash = String.raw`\opt\ext-rw\sub\note.md`.replace(/^\\/, "/opt/ext-rw/sub/note.md");
    const written = await files.writeFile({ workspace: ws, path: rwFile, text: "hello", version: "" });
    expect(written.version).toBeTruthy();
    expect((await files.statFiles({ workspace: ws, paths: [rwFile, rwBackslash] })).versions[rwFile]).toBe(written.version);
    expect((await files.readFile({ workspace: ws, path: rwFile })).readOnly).toBe(false);
    await expect(files.renameFile({ workspace: ws, from: rwFile, to: "moved.md" })).rejects.toThrow("cannot move across workspace roots");
    await expect(files.gitFileAction({ workspace: ws, path: rwFile, action: GitAction.STAGE })).rejects.toThrow("primary workspace");
    await expect(files.getFileHistory({ workspace: ws, path: rwFile })).rejects.toThrow("primary workspace");
    expect((await files.findFiles({ workspace: ws, query: "note", folders: true })).paths).toContain(rwFile);

    await files.deleteFile({ workspace: ws, path: rwFile, undoable: false });
    await workspaces.removeExternalDir({ workspace: ws, path: rwRoot });
    expect((await files.findFiles({ workspace: ws, query: "note" })).paths).not.toContain(rwFile);
  });

  // Implements: DESK-12, DSK-126, DSK-127, DSK-128, PLG-55
  it("handles ConfigService and WorkspaceService plugin RPCs in the fake service", async () => {
    const listed = await config.listInstalledPlugins({});
    expect(listed.plugins.some((p) => p.name === "harness-kit")).toBe(true);
    expect(listed.marketplaces.some((m) => m.name === "official")).toBe(true);

    // Two-phase install preview and confirm.
    const preview = await config.installPlugin({ source: "demo-kit@official", confirm: false, expectedHash: "" });
    expect(preview.needsConfirm).toBe(true);
    expect(preview.review?.name).toBe("demo-kit");
    const installed = await config.installPlugin({ source: "demo-kit@official", confirm: true, expectedHash: preview.review!.hash });
    expect(installed.plugin?.name).toBe("demo-kit");

    // Trust flow and preferences gating.
    await expect(config.setPluginPreferences({ name: "demo-kit", allowAgentTools: true })).rejects.toThrow("trusted");
    const rev = await config.getPluginReview({ name: "demo-kit", workspace: "" });
    await config.trustPlugin({ name: "demo-kit", hash: rev.review!.hash, workspace: "" });
    const prefs = await config.setPluginPreferences({ name: "demo-kit", allowAgentTools: true, reviewWrites: false });
    expect(prefs.plugin?.allowAgentTools).toBe(true);
    expect(prefs.plugin?.reviewWrites).toBe(false);
    await config.revokePluginTrust({ name: "demo-kit", workspace: "" });
    await config.setPluginEnabled({ name: "demo-kit", enabled: false });
    await config.removePlugin({ name: "demo-kit" });

    // Workspace execution: untrusted plugin requests trust; trusted plugin stages diff then applies.
    const wsPlugins = await workspaces.listWorkspacePlugins({ workspace: "/w" });
    expect(wsPlugins.plugins.some((p) => p.name === "harness-kit")).toBe(true);
    const needTrust = await workspaces.runPluginCommand({ workspace: "/w", plugin: "go-scaffold", command: "service", args: ["billing"] });
    expect(needTrust.needsTrust).toBe(true);
    const staged = await workspaces.runPluginCommand({ workspace: "/w", plugin: "harness-kit", command: "init", args: [] });
    expect(staged.staged).toBe(true);
    expect(staged.applyToken).toBeTruthy();
    const applied = await workspaces.applyPluginChanges({ workspace: "/w", applyToken: staged.applyToken, confirm: true });
    expect(applied.applied).toBe(true);
    expect(applied.reloadedSummary).toBeTruthy();

    // Marketplace add & remove.
    const addedMarket = await config.addPluginMarketplace({ url: "https://team.example.com/marketplace.toml" });
    expect(addedMarket.marketplace?.name).toBe("team");
    await config.removePluginMarketplace({ name: "team" });
  });

  // Implements: OAUTH-12, OAUTH-13, OAUTH-14
  it("handles ConfigService OAuth provider CRUD and PKCE connect/disconnect flows", async () => {
    const listed = await config.listOAuthProviders({});
    expect(listed.secretStoreKind).toBe("keychain");
    expect(listed.providers.map((p) => p.id)).toEqual(expect.arrayContaining(["google", "github", "microsoft", "slack"]));
    expect(listed.providers.find((p) => p.id === "google")?.connected).toBe(true);

    // Invalid ID and missing URLs are rejected.
    await expect(
      config.saveOAuthProvider({ provider: { id: "Bad ID!", displayName: "Bad", authUrl: "https://a", tokenUrl: "https://b" } }),
    ).rejects.toThrow("lowercase");
    await expect(
      config.saveOAuthProvider({ provider: { id: "missing_urls", displayName: "Missing" } }),
    ).rejects.toThrow("authorization URL");

    // Save a custom OAuth provider and connect/disconnect it.
    const saved = await config.saveOAuthProvider({
      provider: {
        id: "acme_idp",
        displayName: "Acme IdP",
        authUrl: "https://idp.acme.example/oauth/authorize",
        tokenUrl: "https://idp.acme.example/oauth/token",
        clientId: "acme-client-123",
        clientSecret: "top-secret",
        scopes: ["openid", "profile"],
        pkce: true,
      },
    });
    expect(saved.provider?.isCustom).toBe(true);
    expect(saved.provider?.hasClientId).toBe(true);
    expect(saved.provider?.hasClientSecret).toBe(true);

    const events: { authUrl: string; done: boolean; connected?: boolean }[] = [];
    for await (const ev of config.oAuthConnect({ providerId: "acme_idp", scopes: ["email"] })) {
      if (!ev.authUrl && !ev.done) continue;
      events.push({ authUrl: ev.authUrl, done: ev.done, connected: ev.status?.connected });
    }
    expect(events[0]?.authUrl).toContain("https://idp.acme.example/oauth/authorize");
    expect(events.at(-1)?.done).toBe(true);
    expect(events.at(-1)?.connected).toBe(true);

    const disconnected = await config.oAuthDisconnect({ providerId: "acme_idp" });
    expect(disconnected.status?.connected).toBe(false);
    expect(disconnected.status?.account).toBe("");

    await config.removeOAuthProvider({ id: "acme_idp" });
    const afterRemove = await config.listOAuthProviders({});
    expect(afterRemove.providers.some((p) => p.id === "acme_idp")).toBe(false);
    await expect(config.removeOAuthProvider({ id: "unknown_idp" })).rejects.toThrow("not found");
  });

  // Implements: ENV-01, ENV-02, ENV-03, ENV-04, ENV-05, ENV-06, ENV-07
  it("handles EnvironmentService and LanguageService RPCs in the fake service", async () => {
    const ws = "/home/me/env-test";
    const initial = await environment.checkEnvironment({ workspaceDir: ws });
    expect(initial.preferSandbox).toBe(true);
    expect(initial.tools.some((t) => t.id === "gopls" && t.status === ToolStatus.READY)).toBe(true);
    expect(initial.tools.some((t) => t.id === "pyright" && t.status === ToolStatus.MISSING)).toBe(true);

    // Install a missing sandboxable tool and verify streamed phases.
    const phases: InstallPhase[] = [];
    for await (const ev of environment.installTool({ workspaceDir: ws, toolId: "pyright", version: "1.1.396" })) {
      if (ev.phase === InstallPhase.UNSPECIFIED) continue;
      phases.push(ev.phase);
    }
    expect(phases).toEqual([
      InstallPhase.DOWNLOADING,
      InstallPhase.VERIFYING,
      InstallPhase.INSTALLING,
      InstallPhase.RESTARTING_LSP,
      InstallPhase.DONE,
    ]);

    const afterInstall = await environment.checkEnvironment({ workspaceDir: ws });
    const pyright = afterInstall.tools.find((t) => t.id === "pyright");
    expect(pyright?.status).toBe(ToolStatus.READY);
    expect(pyright?.source).toBe(ToolSource.BLITZ_SANDBOX);
    expect(pyright?.installedVersion).toBe("1.1.396");

    // Pinning a different version marks the tool as VERSION_MISMATCH and toggles preferSandbox.
    await environment.setWorkspaceVersions({ workspaceDir: ws, preferSandbox: false, versions: { pyright: "1.1.400" } });
    const afterPin = await environment.checkEnvironment({ workspaceDir: ws });
    expect(afterPin.preferSandbox).toBe(false);
    expect(afterPin.tools.find((t) => t.id === "pyright")?.status).toBe(ToolStatus.VERSION_MISMATCH);

    // Uninstall resets tool to MISSING.
    await environment.uninstallTool({ workspaceDir: ws, toolId: "pyright", version: "" });
    const afterUninstall = await environment.checkEnvironment({ workspaceDir: ws });
    expect(afterUninstall.tools.find((t) => t.id === "pyright")?.status).toBe(ToolStatus.MISSING);

    // LanguageService reports seeded language servers cleanly.
    const lsp = await language.getLanguageStatus({ workspace: ws });
    expect(lsp.servers.some((s) => s.language === "go" && s.state === ServerState.READY)).toBe(true);
    await language.trustLanguageCode({ workspace: ws, trusted: false });
    expect((await language.getLanguageStatus({ workspace: ws })).repoCode).toBe("declined");
  });

  // Implements: SIFTU-10, SIFTU-11
  it("seeds completed Self-Improve runs with archive nodes and unified diffs", async () => {
    const listed = await workspaces.listSelfImproveRuns({ workspace: "/home/me/shop", limit: 10 });
    expect(listed.runs.length).toBeGreaterThanOrEqual(1);
    const first = listed.runs[0];
    expect(first.status).toBe("completed");
    expect(first.nodes.length).toBeGreaterThanOrEqual(2);

    const diff = await workspaces.getSelfImproveDiff({ workspace: "/home/me/shop", runId: first.runId, nodeId: first.bestNodeId });
    expect(diff.diff).toContain("diff --git");
    expect(diff.changedFiles.length).toBeGreaterThan(0);
  });

  it("supports deterministic ?fake&shot=hero turns with tasks and approval card", async () => {
    vi.stubGlobal("location", new URL("http://localhost/?fake&shot=hero"));
    try {
      const ws = "/home/me/hero-shop";
      const seenCases: string[] = [];
      const ctl = new AbortController();
      for await (const resp of sessions.runTurn({ workspace: ws, turn: { text: "Fix coupon rounding" } }, { signal: ctl.signal })) {
        const c = resp.event?.kind.case;
        if (!c) continue;
        seenCases.push(c);
        if (c === "approvalRequest") {
          const reqId = resp.event!.kind.value.requestId;
          await sessions.approve({ workspace: ws, requestId: reqId, decision: Decision.DENY });
        }
      }
      expect(seenCases).toContain("tasks");
      expect(seenCases).toContain("approvalRequest");
    } finally {
      vi.stubGlobal("location", new URL("http://localhost/?fake"));
    }
  });

  it("installs and cleans up the ?fake&webpreview Electron preview stand-in", async () => {
    vi.stubGlobal("window", {});
    try {
      expect(canPreview()).toBe(false);
      installFakeWebPreview();
      expect(canPreview()).toBe(true);

      const states: Array<{ id: string; url: string; title: string }> = [];
      const off = onPreviewState((s) => states.push({ id: s.id, url: s.url, title: s.title }));
      const url = await previewOpen("w-test", "localhost:3000");
      expect(url).toBe("http://localhost:3000/");
      await Promise.resolve();
      expect(states).toEqual([{ id: "w-test", url: "http://localhost:3000/", title: "Shop · Cart" }]);

      const content = await previewContent("w-test");
      expect(content.title).toBe("Shop · Cart");
      expect(content.html).toContain("Your cart");
      expect((await previewConsole("w-test")).length).toBeGreaterThan(0);
      expect((await previewCapture("w-test")).length).toBeGreaterThan(0);
      expect((await previewPrintPDF("w-test", "Letter")).length).toBeGreaterThan(0);

      await previewClose("w-test");
      off();
      uninstallFakeWebPreview();
      expect(canPreview()).toBe(false);
    } finally {
      uninstallFakeWebPreview();
      vi.unstubAllGlobals();
      vi.stubGlobal("location", new URL("http://localhost/?fake"));
    }
  });
});
