/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import { describe, expect, it } from "vitest";
import { catalogFrom, checkModelRef, deprecationNoticeText, deprecationSeverity, emptyCatalog, modelOptions, parseModelRef } from "./models";

describe("parseModelRef", () => {
  it.each([
    { ref: "anthropic/claude-sonnet-5", def: "gemini", provider: "anthropic", name: "claude-sonnet-5", prefixed: true },
    { ref: "Gemini/gemini-3.8-flash", def: "openai", provider: "gemini", name: "gemini-3.8-flash", prefixed: true },
    { ref: "Gemini-3.8-flash", def: "gemini", provider: "gemini", name: "gemini-3.8-flash", prefixed: false },
    { ref: "  gemini-3.5-flash-lite ", def: "Gemini", provider: "gemini", name: "gemini-3.5-flash-lite", prefixed: false },
    { ref: "anthropic/Claude-Sonnet-5", def: "gemini", provider: "anthropic", name: "claude-sonnet-5", prefixed: true },
    { ref: "meta-llama/llama-4", def: "openai", provider: "openai", name: "meta-llama/llama-4", prefixed: false },
    { ref: "openai/Qwen/Qwen3-Coder", def: "gemini", provider: "openai", name: "Qwen/Qwen3-Coder", prefixed: true },
    { ref: "ollama/MyModel:Latest", def: "gemini", provider: "ollama", name: "MyModel:Latest", prefixed: true },
    { ref: "anthropic/", def: "gemini", provider: "gemini", name: "anthropic/", prefixed: false },
  ])("reads $ref on $def", ({ ref, def, provider, name, prefixed }) => {
    expect(parseModelRef(ref, def)).toEqual({ provider, name, prefixed });
  });
});

describe("checkModelRef", () => {
  const catalog = catalogFrom({
    defaultProvider: "gemini",
    providers: [
      { provider: "gemini", ids: ["gemini-3.8-flash", "gemini-3.8-pro"], error: "", note: "" },
      { provider: "anthropic", ids: [], error: "no key", note: "" },
      { provider: "bedrock", ids: ["anthropic.claude-x"], error: "", note: "the configured model" },
    ] as never,
  });
  it.each([
    { name: "empty: the default", ref: "  ", value: "", error: undefined, warning: undefined },
    { name: "capitals lowered", ref: "Gemini-3.8-flash", value: "gemini-3.8-flash", error: undefined, warning: undefined },
    { name: "a prefix kept, lowered", ref: "GEMINI/Gemini-3.8-Pro", value: "gemini/gemini-3.8-pro", error: undefined, warning: undefined },
    { name: "spaces", ref: "gemini 3", value: "gemini 3", error: "desktop.model.spaces", warning: undefined },
    { name: "a provider and no name", ref: "anthropic/", value: "anthropic/", error: "desktop.model.no_name", warning: undefined },
    { name: "not listed", ref: "gemini-nope", value: "gemini-nope", error: undefined, warning: "desktop.model.unlisted" },
    { name: "a provider that couldn't list", ref: "anthropic/claude-nope", value: "anthropic/claude-nope", error: undefined, warning: undefined },
    { name: "a partial list", ref: "bedrock/other", value: "bedrock/other", error: undefined, warning: undefined },
  ])("$name", ({ ref, value, error, warning }) => {
    const c = checkModelRef(ref, catalog);
    expect(c.value).toBe(value);
    expect(c.error).toBe(error);
    expect(c.warning?.key).toBe(warning);
  });
  it("names the provider and model it doesn't know", () => {
    expect(checkModelRef("gemini-nope", catalog).warning?.params).toEqual({ provider: "gemini", model: "gemini-nope" });
  });
  it("reads a bare name as the given provider's", () => {
    expect(checkModelRef("Claude-X", catalog, "anthropic").value).toBe("claude-x");
    expect(checkModelRef("Claude-X", emptyCatalog).value).toBe("Claude-X");
  });
  it("offers extras first, then every listed model, once", () => {
    expect(modelOptions(catalog, ["gemini/gemini-3.8-pro", "", "mine"])).toEqual(["gemini/gemini-3.8-pro", "mine", "gemini/gemini-3.8-flash", "bedrock/anthropic.claude-x"]);
  });
  it("offers a provider's field only that provider's models, by bare name", () => {
    expect(modelOptions(catalog, ["mine"], "bedrock")).toEqual(["mine", "anthropic.claude-x"]);
    expect(modelOptions(catalog, [], "ollama")).toEqual([]);
  });
});

describe("deprecation metadata", () => {
  const now = new Date("2026-12-23T12:00:00Z");

  it("classifies severity by >30 days vs <=30 days or retired", () => {
    expect(deprecationSeverity("", now)).toBe("");
    expect(deprecationSeverity("2027-05-07", now)).toBe("warn");
    expect(deprecationSeverity("2027-01-14", now)).toBe("danger");
    expect(deprecationSeverity("2026-12-01", now)).toBe("danger");
    expect(deprecationNoticeText("2027-05-07", "gemini-helium", now)).toBe("deprecated 2027-05-07 → gemini-helium");
    expect(deprecationNoticeText("2026-12-01", "gemini-3.1-pro-preview", now)).toBe("retired 2026-12-01 → gemini-3.1-pro-preview");
  });

  it("surfaces deprecation warnings and tones in checkModelRef", () => {
    const catalog = catalogFrom({
      defaultProvider: "openai",
      providers: [
        {
          provider: "openai",
          ids: ["gpt-4o", "gpt-5.4"],
          models: [
            { id: "gpt-4o", deprecationDate: "2027-01-14", replacementModel: "gpt-6-luna" },
            { id: "gpt-5.4", deprecationDate: "", replacementModel: "" },
          ],
          error: "",
          note: "",
        },
        {
          provider: "gemini",
          ids: ["gemini-3.1-flash-lite"],
          models: [{ id: "gemini-3.1-flash-lite", deprecationDate: "2027-05-07", replacementModel: "gemini-helium" }],
          error: "",
          note: "",
        },
      ] as never,
    });
    expect(checkModelRef("gpt-5.4", catalog, "openai", now).warning).toBeUndefined();
    expect(checkModelRef("gpt-4o", catalog, "openai", now).warning).toEqual({
      key: "desktop.model.deprecated_replace",
      params: { date: "2027-01-14", replacement: "gpt-6-luna" },
      tone: "danger",
    });
    expect(checkModelRef("gemini/gemini-3.1-flash-lite", catalog, "openai", now).warning).toEqual({
      key: "desktop.model.deprecated_replace",
      params: { date: "2027-05-07", replacement: "gemini-helium" },
      tone: "warn",
    });
  });
});
