/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { describe, expect, it } from "vitest";
import { orgJobDetail } from "./OrgJobsCard";

// spec_053 EN-45: one of the organization's jobs, as Settings › Jobs lists it.
describe("the organization's jobs", () => {
  const when = () => "Monday";
  it("says what it does, when it runs, and when next", () => {
    expect(orgJobDetail({ description: "The digest", schedule: "Mondays at 8:00", enabled: true, nextRun: timestampFromDate(new Date()) }, when)).toBe(
      "The digest · Mondays at 8:00 · next Monday",
    );
  });
  it("says when it runs only on request, or is off", () => {
    expect(orgJobDetail({ description: "", schedule: "", enabled: true }, when)).toBe("On request");
    expect(orgJobDetail({ description: "X", schedule: "Daily", enabled: false, nextRun: timestampFromDate(new Date()) }, when)).toBe("X · Daily · Off");
  });
});
