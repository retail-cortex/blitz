/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import { describe, expect, it } from "vitest";
import { signInProvider } from "./signin";

describe("signInProvider", () => {
  it.each([
    ["adc", "gemini", "google"],
    ["adc", "anthropic", "google"],
    ["oauth", "anthropic", "anthropic"],
    ["oauth", "gemini", "google"],
    ["oauth", "openai", ""],
    ["", "vertex-anthropic", "google"],
    ["", "bedrock", "aws"],
    ["", "azure", "azure"],
    ["api_key", "openai", ""],
    ["api_key", "gemini", ""],
  ])("%s, %s", (method, provider, want) => {
    expect(signInProvider(method, provider)).toBe(want);
  });
});
