/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import { describe, expect, it } from "vitest";
import { allSections, entryOf, menuIds, resourceTabs, sectionShown, settingsEntries, showsSignIn, shownEntries, shownTabs, studioResourceTabs, tabOf } from "./simpleMode";

// Implements: DESK-12, DSK-126, PLG-55, OAUTH-14
describe("simple mode", () => {
  it("keeps what a newcomer needs in Settings, and everything with advanced", () => {
    expect(shownEntries(false)).toEqual(["providers", "personality", "appearance", "resources", "plugins", "about"]);
    expect(shownEntries(true)).toEqual(["providers", "personality", "appearance", "resources", "plugins", "browser", "jobs", "permissions", "system", "about"]);
    expect(shownTabs("resources", false)).toEqual(["connectors"]);
    expect(shownTabs("resources", true)).toEqual(["agents", "skills", "evals", "connectors"]);
    expect(shownTabs("plugins", false)).toEqual(["plugins"]);
    expect(shownTabs("browser", false)).toEqual([]);
    expect(shownTabs("browser", true)).toEqual(["browser"]);
    expect(shownTabs("jobs", false)).toEqual([]);
    expect(shownTabs("permissions", false)).toEqual([]);
    expect(shownTabs("permissions", true)).toEqual(["permissions", "secrets"]);
    expect(shownTabs("system", false)).toEqual([]);
    expect(shownTabs("system", true)).toEqual(["service", "logs"]);
    expect(shownTabs("about", false)).toEqual(["about"]);
    expect(shownTabs("providers", false)).toEqual(["providers", "tiers", "oauth", "organization"]);
  });

  it.each([
    { asked: "logs" as const, advanced: false, want: "providers" },
    { asked: "logs" as const, advanced: true, want: "logs" },
    { asked: "about" as const, advanced: false, want: "about" },
    { asked: "skills" as const, advanced: false, want: "providers" },
    { asked: "plugins" as const, advanced: false, want: "plugins" },
    { asked: "plugins" as const, advanced: true, want: "plugins" },
    { asked: "browser" as const, advanced: false, want: "providers" },
    { asked: "browser" as const, advanced: true, want: "browser" },
    { asked: "secrets" as const, advanced: false, want: "providers" },
    { asked: "secrets" as const, advanced: true, want: "secrets" },
    { asked: "oauth" as const, advanced: false, want: "oauth" },
    { asked: "oauth" as const, advanced: true, want: "oauth" },
    { asked: "appearance" as const, advanced: false, want: "appearance" },
    { asked: "connectors" as const, advanced: false, want: "connectors" },
    { asked: "workers" as const, advanced: true, want: "workers" },
    { asked: "mcp" as const, advanced: true, want: "mcp" },
    { asked: "mcp" as const, advanced: false, want: "connectors" },
    { asked: "evals" as const, advanced: true, want: "evals" },
    { asked: "evals" as const, advanced: false, want: "providers" },
    { asked: "voice" as const, advanced: false, want: "voice" },
  ])("opens $asked as $want (advanced: $advanced)", ({ asked, advanced, want }) => {
    expect(sectionShown(asked, advanced)).toBe(want);
  });

  it("keeps Workspaces, Changes and Help in the bar (Studio opens via the workspace settings icon)", () => {
    expect(menuIds(false)).toEqual(["workspaces", "changes", "help"]);
    expect(menuIds(true)).toEqual(["workspaces", "changes", "help"]);
  });

  it.each([
    { advanced: false, method: "api_key", want: false },
    { advanced: false, method: "", want: false },
    { advanced: false, method: "adc", want: true },
    { advanced: false, method: "oauth", want: true },
    { advanced: true, method: "api_key", want: true },
  ])("shows sign-in for $method: $want (advanced: $advanced)", ({ advanced, method, want }) => {
    expect(showsSignIn(advanced, method)).toBe(want);
  });
  it("shows every section once, as a tab of one entry (MCP servers inside Connectors', evals as its own tab)", () => {
    const tabs = settingsEntries.flatMap((e) => [...e.tabs]);
    expect(new Set(tabs).size).toBe(tabs.length);
    expect([...tabs, "mcp"].sort()).toEqual([...allSections].sort());
    expect(tabOf("mcp")).toBe("connectors");
    expect(tabOf("evals")).toBe("evals");
    expect(entryOf("evals")).toBe("resources");
    expect(entryOf("workers")).toBe("jobs");
    expect(entryOf("mcp")).toBe("resources");
    expect(resourceTabs.map(entryOf)).toEqual(resourceTabs.map(() => "resources"));
    expect(entryOf("tiers")).toBe("providers");
    expect(entryOf("organization")).toBe("providers");
    expect(entryOf("voice")).toBe("personality");
    expect(entryOf("plugins")).toBe("plugins");
    expect(entryOf("browser")).toBe("browser");
    expect(entryOf("permissions")).toBe("permissions");
    expect(entryOf("secrets")).toBe("permissions");
    expect(entryOf("oauth")).toBe("providers");
    expect(entryOf("logs")).toBe("system");
    expect(entryOf("about")).toBe("about");
  });

  it("gives Studio's Resources its workspace tabs (agents, skills, evals, connectors): all of them with advanced, connectors without", () => {
    expect(studioResourceTabs(true)).toEqual(["agents", "skills", "evals", "connectors"]);
    expect(resourceTabs).toEqual(["agents", "skills", "evals", "connectors"]);
    expect(studioResourceTabs(false)).toEqual(["connectors"]);
  });
});
