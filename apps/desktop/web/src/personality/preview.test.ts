/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import { beforeEach, expect, it, vi } from "vitest";
import { tryPersonality } from "./preview";

const rpc = vi.hoisted(() => ({ describe: vi.fn(), converse: vi.fn(), tryText: vi.fn() }));
vi.mock("../api", () => ({ voices: { describeVoice: rpc.describe, converse: rpc.converse }, workspaces: { tryPersonality: rpc.tryText } }));

beforeEach(() => {
  vi.resetAllMocks();
});

it.each(["", "Be brisk."])("uses an output-only Realtime preview for %j (PER-30)", async (text) => {
  rpc.describe.mockResolvedValue({ enabled: true, engine: "openai" });
  rpc.converse.mockImplementation(async function* () {
    yield { audio: new Uint8Array(), said: { text: "Check the import." }, ended: "summary" };
  });
  await expect(tryPersonality("/w", text)).resolves.toMatchObject({ answer: "Check the import." });
  expect(rpc.converse).toHaveBeenCalledWith({ workspace: "/w", previewPersonalityText: text }, expect.anything());
  expect(rpc.tryText).not.toHaveBeenCalled();
});

it.each([{ enabled: false, engine: "openai" }, { enabled: true, engine: "cloud" }])("uses the text preview with %j (PER-30)", async (voice) => {
  rpc.describe.mockResolvedValue(voice);
  rpc.tryText.mockResolvedValue({ answer: "Check the import." });
  await expect(tryPersonality("/w", "Be brisk.")).resolves.toMatchObject({ answer: "Check the import." });
  expect(rpc.tryText).toHaveBeenCalledWith({ workspace: "/w", text: "Be brisk." });
  expect(rpc.converse).not.toHaveBeenCalled();
});
