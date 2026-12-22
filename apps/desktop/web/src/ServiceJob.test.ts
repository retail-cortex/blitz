/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */
import { describe, expect, it } from "vitest";
import { waitsForSync, whyNot } from "./ServiceJob";

// spec_053 EN-42: a job the service hasn't got says why.
describe("why the service hasn't got a job", () => {
  const r = (reason: string, detail = "", syncState = "") => whyNot({ reason, detail, syncState });
  it("names where the service looks", () => {
    expect(r("outside", ".agents/workers/digest/WORKER.md")).toContain(".agents/workers/digest/WORKER.md");
  });
  it("says what it's waiting on", () => {
    expect(r("not_pushed")).toContain("main");
    expect(r("saving")).toContain("Sync");
    expect(r("saving", "", "offline")).toContain("can't reach");
    expect(r("saving", "", "signed_out")).toContain("Sign in");
    expect(r("saving", "", "conflicts")).toContain("both versions");
    expect(r("saving", "", "saved")).toBe(r("saving"));
    expect(r("saving", "remote unpack failed", "refused")).toContain("remote unpack failed");
    expect(r("saving", ".env:1 (AWS access key AKIA••••)", "secrets")).toContain(".env:1");
  });
  it("says why the service doesn't run it", () => {
    expect(r("not_service", "", "")).toContain("doesn't run it");
    expect(r("not_service", "its WORKER.md doesn't read")).toContain("doesn't read");
  });
  it("says the service hasn't read it, with why when it can't", () => {
    expect(r("not_read")).not.toContain(":");
    expect(r("not_read", "the service is down")).toContain("the service is down");
    expect(r("")).toBe(r("not_read"));
  });
});

// N26 desktop-1#34: Studio asked every 5 s without end, in states waiting can't clear.
describe("looking again while sync saves a job", () => {
  it.each([
    { name: "saving", reason: "saving", syncState: "", polls: 0, want: true },
    { name: "pushing", reason: "saving", syncState: "pushing", polls: 59, want: true },
    { name: "long enough", reason: "saving", syncState: "", polls: 60, want: false },
    { name: "offline", reason: "saving", syncState: "offline", polls: 0, want: false },
    { name: "signed out", reason: "saving", syncState: "signed_out", polls: 0, want: false },
    { name: "conflicts", reason: "saving", syncState: "conflicts", polls: 0, want: false },
    { name: "refused", reason: "saving", syncState: "refused", polls: 0, want: false },
    { name: "not pushed", reason: "not_pushed", syncState: "", polls: 0, want: false },
  ])("$name", ({ reason, syncState, polls, want }) => expect(waitsForSync({ reason, syncState }, polls)).toBe(want));
  it("not with nothing missing", () => expect(waitsForSync(null, 0)).toBe(false));
});
