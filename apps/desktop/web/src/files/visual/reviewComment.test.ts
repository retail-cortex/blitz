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

// Proves REV-01: selection-to-line-range and requirement ID extraction for
// VisualEditor inline review comments.

import { describe, expect, it } from "vitest";
import { extractRequirementId, lineRangeForSnippet } from "./reviewComment";

describe("reviewComment helpers (REV-01)", () => {
  it.each([
    ["- `REV-01`: VisualEditor must support inline comments.", "REV-01"],
    ["See DSK-120 for diff comments.", "DSK-120"],
    ["Uses UTF-8 and ISO-8601 and RFC-9110 only.", ""],
    ["No IDs here.", ""],
  ])("extractRequirementId(%j) => %j", (input, expected) => {
    expect(extractRequirementId(input)).toBe(expected);
  });

  it("maps snippets to 1-based start and end line numbers", () => {
    const doc = ["# 010. Review", "", "## Requirements", "- `REV-01`: First req.", "- `REV-02`: Second req."].join("\n");
    expect(lineRangeForSnippet(doc, "- `REV-02`: Second req.")).toEqual({ startLine: 5, endLine: 5 });
    expect(lineRangeForSnippet(doc, "- `REV-01`: First req.\n- `REV-02`: Second req.")).toEqual({ startLine: 4, endLine: 5 });
    expect(lineRangeForSnippet(doc, "")).toEqual({ startLine: 1, endLine: 1 });
  });
});
