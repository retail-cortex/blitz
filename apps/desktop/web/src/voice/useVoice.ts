/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import { useCallback, useEffect, useLayoutEffect, useRef, useState } from "react";
import { voices } from "../api";
import { message, reason } from "../errors";
import { configChangedEvent } from "../events";
import type { ConverseResponse } from "../gen/blitz/v1/voice_pb";
import { t } from "../i18n";
import { openMic, micPermission, Player, type Mic } from "./audio";
import { currentConversation, extend, sameWaiting, setConversation, setEnder, nothingWaiting, type Conversation, type VoiceSetup, type Waiting } from "./voice";

/** Whether voice is on and set up, and the microphone's permission (VOX-03, VOX-50); again when the settings change. */
export function useVoiceSetup(dir: string): VoiceSetup & { refresh: () => void } {
  const [setup, setSetup] = useState<VoiceSetup>({ enabled: false, notSetUp: "", mic: "unknown" });
  const generation = useRef(0);
  const refresh = useCallback(() => {
    const request = ++generation.current;
    voices.describeVoice({ workspace: dir }).then(
      async (d) => {
        const permission = d.enabled ? await micPermission() : "unknown";
        if (request === generation.current) setSetup({ enabled: d.enabled, engine: d.engine, notSetUp: d.notSetUp, summaries: d.summaries, bufferMs: d.bufferMs, mic: permission === "prompt" ? "unknown" : permission });
      },
      () => { if (request === generation.current) setSetup((s) => ({ ...s, enabled: false })); },
    );
  }, [dir]);
  useEffect(() => {
    refresh();
    window.addEventListener(configChangedEvent, refresh);
    return () => {
      generation.current++;
      window.removeEventListener(configChangedEvent, refresh);
    };
  }, [refresh]);
  return { ...setup, refresh };
}

/** What a conversation asks the window to do: the work, as typed (VOX-11), and the spoken lines for the conversation (VOX-22). */
export type VoiceHandlers = {
  /** A message to send (or, while a turn runs, to steer with). */
  send: (text: string) => void;
  stop: () => void;
  answer: (text: string) => void;
  /** The approval showing, once or denied; ignored unless it's id. */
  approve: (id: string, decision: "once" | "deny") => void;
  spoken: (who: "person" | "voice", text: string) => void;
  error: (text: string) => void;
};

// How much of the microphone goes in one call: five 20 ms frames.
const framesPerSend = 5;

/**
 * Runs the window's voice conversation for a workspace's session (VOX-20 to
 * VOX-24): start and end, mute, hold to talk, and what's waiting, which
 * the service hears of as it changes.
 */
/** bufferMs is [voice] buffer_ms, how much of a reply is held before it plays (VOX-08). */
export function useVoice(dir: string, sessionId: string, mic: string, handlers: VoiceHandlers, waiting: Waiting, bufferMs?: number) {
  const h = useRef(handlers);
  h.current = handlers;
  const card = useRef({ id: waiting.approvalId, detail: waiting.approval, generation: 1 });
  useLayoutEffect(() => {
    if (card.current.id !== waiting.approvalId || card.current.detail !== waiting.approval) {
      card.current = { id: waiting.approvalId, detail: waiting.approval, generation: card.current.generation + 1 };
    }
  }, [waiting.approvalId, waiting.approval]);
  const live = useRef<{ abort: AbortController; mic: Mic | null; player: Player; id: string; sent: Waiting; heard: string; said: string; queue: Uint8Array[]; chain: Promise<unknown>; pending: number; holding: boolean } | null>(null);

  // What goes to the service goes in order, one call after another: the
  // last of the audio before "stopped speaking" (VOX-30).
  const send = (l: NonNullable<typeof live.current>, msg: { audio?: Uint8Array; speaking?: boolean; waiting?: Waiting & { cardGeneration: number }; cardGeneration?: number; end?: boolean }) => {
    const id = l.id;
    if (msg.audio && l.pending >= 20) return;
    l.pending++;
    l.chain = l.chain.then(async () => {
      if (!l.abort.signal.aborted || msg.end) await voices.sendVoice({ workspace: dir, id, ...msg }).catch(() => {});
      l.pending--;
    });
  };

  const end = useCallback((why?: string) => {
    const l = live.current;
    live.current = null;
    if (!l) return;
    if (l.id) send(l, { end: true });
    l.abort.abort();
    l.mic?.close();
    // The voice ended it (its goodbye, a summary said): let what it said
    // play out. Stopped by the person, or failed: at once.
    if (why === "goodbye" || why === "summary") void l.player.closeAfterPlaying();
    else l.player.close();
    setConversation(null);
    setEnder(null);
    if (why === "idle") h.current.error(t("desktop.voice.ended_idle"));
    if (why === "personality_changed") h.current.error(t("desktop.voice.ended_personality_changed"));
  }, [dir]);

  const flushAudio = (l: NonNullable<typeof live.current>) => {
    if (!l.id || l.queue.length === 0) return;
    const parts = l.queue.splice(0);
    const all = new Uint8Array(parts.reduce((n, p) => n + p.length, 0));
    let at = 0;
    for (const p of parts) {
      all.set(p, at);
      at += p.length;
    }
    send(l, { audio: all });
  };

  const onMessage = (l: NonNullable<typeof live.current>, m: ConverseResponse) => {
    const c = currentConversation();
    if (m.started) {
      l.id = m.started.id;
      setConversation((x) => x && { ...x, id: l.id, phase: "open", model: m.started!.model, voice: m.started!.voice, listen: m.started!.listen === "hold" ? "hold" : "tap" });
      l.sent = nothingWaiting;
      return;
    }
    if (m.audio.length) l.player.play(m.audio, m.playbackId);
    if (m.playbackSealed) l.player.seal(m.playbackId, (playbackId, playedMs) =>
      voices.sendVoice({ workspace: dir, id: l.id, playbackId, playedMs, playbackComplete: true }, { signal: l.abort.signal }),
    );
    if (m.heard) {
      if (m.heard.text) l.heard = extend(l.heard, m.heard.text);
      if (m.heard.final && l.heard.trim()) {
        h.current.spoken("person", l.heard.trim());
        l.heard = "";
      }
      setConversation((x) => x && { ...x, heard: l.heard });
    }
    if (m.said) {
      if (m.said.text) l.said = extend(l.said, m.said.text);
      if (m.said.final && l.said.trim()) {
        h.current.spoken("voice", l.said.trim());
        l.said = "";
      }
      setConversation((x) => x && { ...x, said: l.said });
    }
    if (m.state === "listening" || m.state === "speaking") setConversation((x) => x && { ...x, state: m.state as "listening" | "speaking" });
    if (m.interrupted) {
      const played = l.player.flush();
      // The interrupt names the last item. Report it last, even if no
      // audio arrived, without waiting behind microphone sends (VOX-84).
      if (m.playbackId) {
        const last = played.get(m.playbackId) ?? 0;
        played.delete(m.playbackId);
        played.set(m.playbackId, last);
        void (async () => {
          for (const [playbackId, playedMs] of played) {
            await voices.sendVoice({ workspace: dir, id: l.id, playbackId, playedMs }, { signal: l.abort.signal });
          }
        })().catch(() => {});
      }
    }
    if (m.runTask) h.current.send(m.runTask);
    if (m.steer) h.current.send(m.steer);
    if (m.stop) h.current.stop();
    if (m.answer) h.current.answer(m.answer);
    if (m.approve && (m.approve.decision === "once" || m.approve.decision === "deny") &&
      (!m.approve.cardGeneration || (m.approve.cardGeneration === card.current.generation && m.approve.id === card.current.id))) {
      h.current.approve(m.approve.id, m.approve.decision);
    }
    if (m.error) {
      h.current.error(m.error);
      if (c) setConversation({ ...c, error: m.error });
    }
    if (m.ended) end(m.ended);
  };

  const start = useCallback(async () => {
    if (live.current || currentConversation()) return;
    const abort = new AbortController();
    const l = { abort, mic: null as Mic | null, player: new Player(bufferMs), id: "", sent: nothingWaiting, heard: "", said: "", queue: [] as Uint8Array[], chain: Promise.resolve() as Promise<unknown>, pending: 0, holding: false };
    live.current = l;
    const conv: Conversation = { dir, sessionId, id: "", phase: "connecting", state: "listening", muted: false, holding: false, listen: "tap", model: "", voice: "", heard: "", said: "", error: "" };
    setConversation(conv);
    setEnder(() => end());
    try {
      l.mic = await openMic(mic, (pcm) => {
        const c = currentConversation();
        if (!l.id || live.current !== l || !c || c.muted || (c.listen === "hold" && !l.holding)) return;
        l.queue.push(pcm);
        if (l.queue.length >= framesPerSend) flushAudio(l);
      });
      if (live.current !== l) return l.mic.close();
    } catch (e) {
      if (live.current !== l) return;
      end();
      h.current.error(e instanceof DOMException && (e.name === "NotAllowedError" || e.name === "SecurityError") ? t("desktop.voice.mic_denied") : t("desktop.voice.mic_failed", { error: message(e) }));
      return;
    }
    try {
      for await (const m of voices.converse({ workspace: dir, sessionId }, { signal: abort.signal })) {
        if (live.current !== l) break;
        onMessage(l, m);
      }
    } catch (e) {
      if (!abort.signal.aborted) h.current.error(voiceErrorText(e));
    }
    if (live.current === l) end();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [dir, sessionId, mic, end, bufferMs]);

  // What waits on the person, each time it changes (VOX-13).
  useEffect(() => {
    const l = live.current;
    if (!l?.id || sameWaiting(l.sent, waiting)) return;
    l.sent = waiting;
    send(l, { waiting: { ...waiting, cardGeneration: card.current.generation } });
  });

  // The conversation ends with the workspace's view (VOX-14).
  useEffect(() => () => end(), [end]);

  const mute = (muted: boolean) => setConversation((c) => c && { ...c, muted });
  // Hold to talk (VOX-07): "started speaking" once a hold begins, and
  // "stopped" only after one began, with the audio before it.
  const hold = (holding: boolean) => {
    const l = live.current;
    if (!l?.id || l.holding === holding) return;
    l.holding = holding;
    setConversation((c) => c && { ...c, holding });
    if (holding) l.mic?.beginHold();
    else flushAudio(l);
    send(l, { speaking: holding, cardGeneration: holding ? card.current.generation : 0 });
  };
  return { start, end: () => end(), mute, hold };
}

/** A failed conversation in a sentence (VOX-24, VOX-31). */
export function voiceErrorText(e: unknown): string {
  switch (reason(e)) {
    case "VOICE_OFF":
      return t("desktop.voice.error.off");
    case "VOICE_OPENAI":
      return message(e);
    case "VOICE_NOT_SET_UP":
      return t("desktop.voice.error.not_set_up");
    case "VOICE_MODEL":
      return t("desktop.voice.error.model");
    case "VOICE_BUSY":
      return t("desktop.voice.error.busy");
  }
  return t("desktop.voice.error.other", { error: message(e) });
}

/**
 * Says a finished turn's summary aloud with no conversation open
 * (summaries = "always", VOX-17): one short live call, played, then done.
 */
export async function speakSummary(dir: string, sessionId: string) {
  const player = new Player();
  try {
    for await (const m of voices.converse({ workspace: dir, sessionId, summaryOnly: true })) {
      if (m.audio.length) player.play(m.audio);
      if (m.ended === "off") player.close();
      if (m.ended) break;
    }
  } catch {
    // a summary not said is no error of the turn's
  } finally {
    setTimeout(() => player.close(), 20000);
  }
}
