/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import { describe, expect, it } from "vitest";
import { formatBytes } from "./bytes";

describe("formatBytes", () => {
  it.each([
    ["a few bytes are 1 KB", 100, "1 KB"],
    ["kilobytes, whole", 12_800, "13 KB"],
    ["megabytes, one decimal", 3 << 20, "3.0 MB"],
    ["a bigint", 5n << 20n, "5.0 MB"],
  ] as const)("%s", (_, n, want) => {
    expect(formatBytes(n)).toBe(want);
  });
});
