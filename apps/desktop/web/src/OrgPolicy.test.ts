/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";
import { PolicySettingSchema } from "./gen/blitz/v1/config_pb";
import { policyDecided, policyLabel, policyValue } from "./OrgPolicy";

// The person's effective policy as Settings › Providers › Organization
// shows it (spec_053 EN-39): each setting, its value, who decided it.
describe("organization policy", () => {
  it("names settings, a provider's and a rule's included", () => {
    expect(policyLabel("connectors.own")).toBe("Connections of your own");
    expect(policyLabel("skills.sql-review")).toBe("Skill: sql-review");
    expect(policyLabel("rules.style")).toBe("Rule: style");
    expect(policyLabel("library.personal.skills")).toBe("Your own skills sync with your organization");
    expect(policyLabel("library.contribute.groups")).toBe("Groups a shared one is offered to");
    expect(policyLabel("jobs.digest.run")).toBe("Job digest: you run it");
    expect(policyLabel("connectors.shared.wh.use")).toBe("Connector wh: you use it");
    expect(policyValue("skills.x", '"available"')).toBe("Available: yours to switch on");
    expect(policyLabel("models.own.ollama.allowed")).toBe("Ollama on your computer");
    expect(policyLabel("models.own.ollama.models")).toBe("Ollama on your computer: models allowed");
    expect(policyLabel("rules.tested")).toContain("tested");
  });

  it("reads values as people do: on, off, a list, every one when empty", () => {
    expect(policyValue("connectors.own", "true")).toBe("On");
    expect(policyValue("models.own.ollama.models", '["llama3*","qwen*"]')).toBe("llama3*, qwen*");
    expect(policyValue("models.own.ollama.models", "[]")).toBe("Every one");
    expect(policyValue("tools.off", "[]")).toBe("None");
    expect(policyValue("sharing.max_link_days", "30")).toBe("30");
    expect(policyValue("refresh", "not json")).toBe("not json");
  });

  it("says who decided, and when it's locked", () => {
    const s = (level: string, by: string[] = [], locked = false) => policyDecided(create(PolicySettingSchema, { path: "connectors.own", level, by, locked }));
    expect(s("group", ["Data", "Ops"])).toBe("Your group: Data, Ops");
    expect(s("person", ["ana@acme.com"])).toBe("Set for you by an admin");
    expect(s("default")).toBe("The default");
    expect(s("global", [], true)).toBe("Your organization · locked");
    expect(s("")).toBe("Your organization");
  });
});
