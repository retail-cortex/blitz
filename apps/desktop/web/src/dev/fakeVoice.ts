/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import { Code, ConnectError } from "@connectrpc/connect";
import { ErrorInfoSchema } from "../gen/blitz/v1/turn_pb";
import { voiceLocales } from "../personality/tuning";
import { geminiVoices } from "../personality/voices";
import { realtimeModels, realtimeVoices, tuningCheck } from "./fakeChecks";

// The fake VoiceService (spec_063_voice), for ?fake and the page's tests:
// voice's settings as the service keeps them, and a scripted conversation.
// It hears "Run the tests", hands that to the window, and says so; an
// approval the window says is waiting is read out and allowed once after a
// spoken yes; the end, the sample and the refusals are the service's.

/** [voice] as the fake keeps it. */
export const fakeVoiceSettings = { enabled: false, model: "", voice: "", openaiModel: "", openaiVoice: "", listen: "tap", summaries: "voice", idle: 5, engine: "auto", textModel: "", language: "", hearModel: "", hearLocation: "" };

/** Applies one of Settings › Personality › Voice's settings, as config.SetValue does; true when key was voice's. */
export function setFakeVoice(workspace: string, key: string, value: string): boolean {
  if (!key.startsWith("voice.")) return false;
  if (workspace) throw new ConnectError(`${key} is the person's own setting: a workspace can't change it (spec_063_voice VOX-04)`, Code.InvalidArgument);
  const s = fakeVoiceSettings;
  if (key === "voice.enabled") s.enabled = value === "true";
  if (key === "voice.model") s.model = value;
  if (key === "voice.voice") s.voice = value;
  if (key === "voice.openai_voice") s.openaiVoice = value;
  if (key === "voice.openai_model") s.openaiModel = value;
  if (key === "voice.listen") s.listen = value || "tap";
  if (key === "voice.summaries") s.summaries = value || "voice";
  if (key === "voice.idle_minutes") s.idle = Number(value) || 5;
  if (key === "voice.engine") s.engine = value || "auto";
  if (key === "voice.text_model") s.textModel = value;
  if (key === "voice.language") s.language = value;
  if (key === "voice.hear_model") s.hearModel = value;
  if (key === "voice.hear_location") s.hearLocation = value;
  if (!s.enabled) for (const c of open.values()) c.end("off");
  return true;
}

function refused(reason: string, msg: string, code = Code.FailedPrecondition) {
  const err = new ConnectError(msg, code);
  err.details.push({ desc: ErrorInfoSchema, value: { reason } });
  return err;
}

type Msg = Record<string, unknown>;
type Conv = { id: string; dir: string; out: Msg[]; wake: Set<() => void>; push: (m: Msg) => void; end: (why: string) => void; ended: boolean; approval: string; heard: boolean };
const open = new Map<string, Conv>();
let next = 1;

const pcm = (ms: number) => new Uint8Array(Math.round((24000 * ms) / 1000) * 2); // silence, 24 kHz

/** The service's handlers, scripted. */
export function fakeVoice(personality: (workspace: string) => { voice: string; locale: string; speed: number; pitch: number }, hasKey = () => false) {
  const realtimeModel = () => fakeVoiceSettings.openaiModel || realtimeModels[0];
  const realtimeVoice = () => fakeVoiceSettings.openaiVoice || realtimeVoices[0];
  const needsKey = "OpenAI Realtime needs a separate OpenAI API key in Settings › Personality › Voice, not ChatGPT sign-in";
  const personalityVoice = (workspace: string) => personality(workspace).voice;
  // The cloud engine's text model: [voice] text_model, else the workspace's small model.
  const textModel = () => fakeVoiceSettings.textModel || "gemini/gemini-3.8-flash-lite";
  // The engine a voice tuned so is spoken with (config.VoiceConfig.EngineFor; the fake's Google Cloud is set up).
  const engineFor = (tn: { locale: string; speed: number; pitch: number }) =>
    fakeVoiceSettings.engine === "auto" ? (tn.locale || (tn.speed !== 0 && tn.speed !== 1) || tn.pitch !== 0 ? "cloud" : "live") : fakeVoiceSettings.engine;
  return {
    describeVoice: ({ workspace, listModels }: { workspace: string; listModels: boolean }) => ({
      engine: fakeVoiceSettings.engine,
      textModel: fakeVoiceSettings.textModel,
      language: fakeVoiceSettings.language,
      hearModel: fakeVoiceSettings.hearModel,
      hearLocation: fakeVoiceSettings.hearLocation,
      locales: [...voiceLocales],
      cloudNotSetUp: "",
      cloudProject: "demo-project",
      personalityLocale: personality(workspace).locale,
      personalitySpeed: personality(workspace).speed,
      personalityPitch: personality(workspace).pitch,
      enabled: fakeVoiceSettings.enabled,
      model: fakeVoiceSettings.model,
      voice: fakeVoiceSettings.voice,
      listen: fakeVoiceSettings.listen,
      summaries: fakeVoiceSettings.summaries,
      idleMinutes: fakeVoiceSettings.idle,
      notSetUp: "",
      engineInUse: engineFor(personality(workspace)),
      textModelInUse: textModel(),
      modelInUse: fakeVoiceSettings.engine === "cloud" ? textModel() : fakeVoiceSettings.model || (listModels ? "gemini/gemini-2.5-flash-native-audio-preview-09-2025" : ""),
      backend: "gemini",
      voices: [...geminiVoices],
      models: listModels ? ["gemini-2.5-flash-native-audio-preview-09-2025", "gemini-live-2.5-flash-preview"] : [],
      personalityVoice: personalityVoice(workspace),
      orgOff: false,
      ...(fakeVoiceSettings.engine === "openai" && {
        model: realtimeModel(), modelInUse: realtimeModel(), voice: realtimeVoice(), backend: "openai",
        models: realtimeModels, voices: realtimeVoices, notSetUp: hasKey() ? "" : needsKey,
        cloudProject: "", personalityVoice: "", personalityLocale: "", personalitySpeed: 0, personalityPitch: 0,
      }),
    }),
    async *converse(
      { workspace, sampleVoice, summaryOnly, sampleTuned, sampleLocale, sampleSpeed, samplePitch, previewPersonalityText }: { workspace: string; sessionId: string; summaryOnly: boolean; sampleVoice: string; sampleTuned?: boolean; sampleLocale?: string; sampleSpeed?: number; samplePitch?: number; previewPersonalityText?: string },
      ctx: { signal: AbortSignal },
    ) {
      const realtime = fakeVoiceSettings.engine === "openai";
      const preview = previewPersonalityText !== undefined;
      if (preview && !realtime) throw new ConnectError("Personality preview requires OpenAI Realtime", Code.InvalidArgument);
      if (realtime && sampleVoice && (sampleTuned || !realtimeVoices.includes(sampleVoice))) throw new ConnectError("Invalid Realtime voice", Code.InvalidArgument);
      if (!realtime && sampleVoice && !(geminiVoices as readonly string[]).includes(sampleVoice)) throw new ConnectError(`${JSON.stringify(sampleVoice)} isn't one of Gemini's voices`, Code.InvalidArgument);
      if (sampleVoice && sampleTuned) {
        const why = tuningCheck({ locale: sampleLocale ?? "", speed: sampleSpeed ?? 0, pitch: samplePitch ?? 0 });
        if (why) throw new ConnectError(why, Code.InvalidArgument);
      }
      if (!fakeVoiceSettings.enabled) throw refused("VOICE_OFF", "voice is off: turn it on in Settings › Personality › Voice");
      if (realtime && !hasKey()) throw refused("VOICE_OPENAI", needsKey);
      if ([...open.values()].some((c) => c.dir === workspace && !c.ended)) throw refused("VOICE_BUSY", "a voice conversation is already open in this workspace");
      const voice = sampleVoice || (realtime ? realtimeVoice() : fakeVoiceSettings.voice || personalityVoice(workspace) || "Kore");
      const c: Conv = {
        id: `voice-${next++}`,
        dir: workspace,
        out: [],
        wake: new Set(),
        ended: false,
        approval: "",
        heard: false,
        push: (m) => {
          c.out.push(m);
          for (const w of [...c.wake]) w();
        },
        end: (why) => {
          if (c.ended) return;
          c.ended = true;
          c.push({ ended: why });
        },
      };
      if (!sampleVoice && !summaryOnly && !preview) open.set(c.id, c);
      const cloud = engineFor(sampleVoice && sampleTuned ? { locale: sampleLocale ?? "", speed: sampleSpeed ?? 0, pitch: samplePitch ?? 0 } : personality(workspace)) === "cloud";
      yield { started: { id: c.id, model: realtime ? realtimeModel() : cloud ? textModel().replace(/^[^/]+\//, "") : "gemini-2.5-flash-native-audio-preview-09-2025", voice, listen: fakeVoiceSettings.listen, engine: realtime ? "openai" : cloud ? "cloud" : "live" } };
      if (sampleVoice || summaryOnly || preview) {
        c.push({ state: "speaking" });
        c.push({ said: { text: preview ? "I'd check whether the package is installed and whether the import path points to it." : "Hi, I'm Blitz. Tell me what you'd like done.", final: false } });
        c.push({ audio: pcm(400) });
        c.push({ said: { text: "", final: true } });
        c.end("summary");
      } else {
        c.push({ state: "listening" });
      }
      let sent = 0;
      try {
        while (!ctx.signal.aborted) {
          while (sent < c.out.length) {
            const m = c.out[sent++];
            yield m;
            if (m.ended) return;
          }
          await new Promise<void>((resolve) => {
            const done = () => (c.wake.delete(done), resolve());
            c.wake.add(done);
            ctx.signal.addEventListener("abort", done, { once: true });
          });
        }
      } finally {
        open.delete(c.id);
      }
    },
    sendVoice: ({ workspace, id, audio, end, waiting }: { workspace: string; id: string; audio: Uint8Array; speaking?: boolean; waiting?: { approvalId: string; approval: string; question: string; options: string[] }; end: boolean }) => {
      const c = open.get(id);
      if (!c || c.dir !== workspace || c.ended) throw refused("UNKNOWN_VOICE", "no such voice conversation: it has ended", Code.NotFound);
      if (end) c.end("closed");
      else if (waiting?.approvalId && waiting.approvalId !== c.approval) {
        c.approval = waiting.approvalId;
        c.push({ state: "speaking" });
        c.push({ said: { text: `I need permission to ${waiting.approval}, may I?`, final: false } });
        c.push({ said: { text: "", final: true } });
        c.push({ heard: { text: "Yes, go ahead.", final: false } });
        c.push({ heard: { text: "", final: true } });
        if (fakeVoiceSettings.engine !== "openai") c.push({ approve: { id: c.approval, decision: "once" } });
        c.push({ state: "listening" });
      } else if (audio?.length && !c.heard) {
        // The first audio is heard as a request, handed to the window and said.
        c.heard = true;
        c.push({ heard: { text: "Run the tests, please.", final: false } });
        c.push({ heard: { text: "", final: true } });
        c.push({ runTask: "Run the test suite and fix what fails." });
        c.push({ state: "speaking" });
        c.push({ said: { text: "On it: I've passed that to your agent.", final: false } });
        c.push({ audio: pcm(300) });
        c.push({ said: { text: "", final: true } });
        c.push({ state: "listening" });
      }
      return {};
    },
  };
}
