/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import { Window } from "happy-dom";
import { act } from "react";
import { afterAll, beforeAll, expect, it, vi } from "vitest";
import { t } from "../i18n";
import { fakeVoice, setFakeVoice } from "../dev/fakeVoice";

const rpc = vi.hoisted(() => ({ describeVoice: vi.fn(), converse: vi.fn(), setConfigValue: vi.fn(), setApiKey: vi.fn() }));
vi.mock("../api", () => ({ voices: rpc, config: rpc }));
vi.mock("../state", () => ({ useApp: () => ({ prefs: { active: "/w", workspaces: [{ dir: "/w", open: true }] } }) }));
vi.mock("../ModelInput", () => ({ useModelCatalog: () => [] }));
const win = new Window({ url: "http://localhost/" });
beforeAll(() => {
  for (const name of ["window", "document", "navigator", "HTMLElement", "HTMLInputElement", "Event", "CustomEvent", "Node", "Element"] as const) vi.stubGlobal(name, win[name]);
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
});
afterAll(async () => {
  vi.unstubAllGlobals();
  await win.happyDOM.close();
});

// VOX-80/81, DESK-04/05: write-only key setup, Play, engine switch and off.
it("offers a billed Realtime preview only after key setup, without switching chat auth", async () => {
  const { VoiceSettings } = await import("./VoiceSettings");
  const { SnackbarProvider } = await import("@blitz/webui");
  const { createRoot } = await import("react-dom/client");
  const host = document.createElement("div");
  document.body.append(host);
  const root = createRoot(host);
  const service = fakeVoice(() => ({ voice: "Kore", locale: "", speed: 1, pitch: 0 }), () => rpc.setApiKey.mock.calls.length > 0);
  rpc.describeVoice.mockImplementation(async (req) => service.describeVoice(req));
  rpc.setConfigValue.mockImplementation(async ({ workspace, key, value }) => setFakeVoice(workspace, key, value));
  rpc.setApiKey.mockResolvedValue({});
  rpc.converse.mockImplementation(async function* () { yield { audio: new Uint8Array(), ended: "summary" }; });
  setFakeVoice("", "voice.enabled", "true");
  setFakeVoice("", "voice.engine", "openai");
  const button = (text: string) => [...host.querySelectorAll("button")].find((b) => b.textContent?.trim() === text)!;
  const play = () => button(t("desktop.voice.settings.play"));
  try {
    await act(async () => root.render(<SnackbarProvider><VoiceSettings /></SnackbarProvider>));
    expect(host.textContent).toContain(t("desktop.voice.settings.engine.openai_detail"));
    expect(host.textContent).not.toContain("Kore");
    expect(play().disabled).toBe(true);
    const input = host.querySelector<HTMLInputElement>('input[type="password"]')!;
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")?.set?.call(input, "test-key");
      input.dispatchEvent(new Event("input", { bubbles: true }));
    });
    await act(async () => button(t("desktop.save")).click());
    expect(rpc.setApiKey).toHaveBeenCalledWith({ workspace: "", provider: "openai", key: "test-key" });
    expect(input.value).toBe("");
    expect(play().disabled).toBe(false);
    await act(async () => play().click());
    expect(rpc.converse).toHaveBeenCalledWith({ workspace: "/w", sampleVoice: "marin" }, expect.objectContaining({ signal: expect.anything() }));
    await act(async () => button(t("desktop.voice.settings.engine.live")).click());
    expect(host.querySelector('input[type="password"]')).toBeNull();
    expect(host.textContent).toContain("Kore");
    await act(async () => host.querySelector<HTMLElement>('[role="switch"]')!.click());
    expect(host.textContent).not.toContain("Kore");
  } finally {
    await act(async () => root.unmount());
    host.remove();
  }
});
