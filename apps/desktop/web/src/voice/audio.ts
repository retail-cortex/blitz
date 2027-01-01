/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import { fromPCM16, level, toPCM16k } from "./voice";

// The microphone and the speaker (spec_063_voice VOX-30): the microphone's
// audio in 20 ms frames of 16 kHz PCM, the voice's 24 kHz PCM played in
// order, dropped when the person speaks over it.

// The worklet hands the main thread the microphone's samples as they
// come, in blocks of 128.
const worklet = `
class Tap extends AudioWorkletProcessor {
  process(inputs) {
    const ch = inputs[0] && inputs[0][0];
    if (ch) this.port.postMessage({ samples: ch.slice(0), capture: this.capture });
    return true;
  }
  constructor() {
    super();
    this.capture = 0;
    this.port.onmessage = (e) => { this.capture = e.data; };
  }
}
registerProcessor("blitz-mic-tap", Tap);
`;

/** The microphone, open: frames go to onFrame, its level to onLevel. */
export type Mic = { close: () => void; deviceId: string; beginHold: () => void };

/** Whether the system has a microphone and the page may use it ("prompt": it will ask). */
export async function micPermission(): Promise<"granted" | "denied" | "prompt" | "none"> {
  try {
    const devices = await navigator.mediaDevices?.enumerateDevices();
    if (devices && !devices.some((d) => d.kind === "audioinput")) return "none";
    const p = await navigator.permissions?.query({ name: "microphone" as PermissionName });
    return (p?.state as "granted" | "denied" | "prompt") ?? "prompt";
  } catch {
    return "prompt";
  }
}

/** The system's microphones, for Settings › Personality › Voice (their names show once the page may use one). */
export async function microphones(): Promise<{ id: string; label: string }[]> {
  try {
    const devices = await navigator.mediaDevices.enumerateDevices();
    return devices.filter((d) => d.kind === "audioinput").map((d, i) => ({ id: d.deviceId, label: d.label || `Microphone ${i + 1}` }));
  } catch {
    return [];
  }
}

/**
 * Opens the microphone (deviceId "" for the system's): audio only, echo
 * cancellation and noise suppression on (VOX-30). Each 20 ms of audio goes
 * to onFrame as 16 kHz PCM, with its level.
 */
export async function openMic(deviceId: string, onFrame: (pcm: Uint8Array, level: number) => void): Promise<Mic> {
  const stream = await navigator.mediaDevices.getUserMedia({
    audio: { deviceId: deviceId ? { exact: deviceId } : undefined, echoCancellation: true, noiseSuppression: true, autoGainControl: true, channelCount: 1 },
    video: false,
  });
  const ctx = new AudioContext();
  const url = URL.createObjectURL(new Blob([worklet], { type: "text/javascript" }));
  try {
    await ctx.audioWorklet.addModule(url);
  } finally {
    URL.revokeObjectURL(url);
  }
  const source = ctx.createMediaStreamSource(stream);
  const tap = new AudioWorkletNode(ctx, "blitz-mic-tap");
  const frame = Math.round(ctx.sampleRate / 50); // 20 ms
  let buf = new Float32Array(0);
  let capture = 0;
  tap.port.onmessage = (e: MessageEvent<{ samples: Float32Array; capture: number }>) => {
    if (e.data.capture !== capture) return;
    const next = new Float32Array(buf.length + e.data.samples.length);
    next.set(buf);
    next.set(e.data.samples, buf.length);
    buf = next;
    while (buf.length >= frame) {
      const chunk = buf.slice(0, frame);
      buf = buf.slice(frame);
      onFrame(toPCM16k(chunk, ctx.sampleRate), level(chunk));
    }
  };
  source.connect(tap);
  const track = stream.getAudioTracks()[0];
  return {
    deviceId: track?.getSettings().deviceId ?? deviceId,
    // VOX-83: queued worklet messages and partial frames from before this
    // hold cannot be included in the committed utterance.
    beginHold: () => {
      buf = new Float32Array(0);
      tap.port.postMessage(++capture);
    },
    close: () => {
      tap.port.onmessage = null;
      source.disconnect();
      tap.disconnect();
      for (const t of stream.getTracks()) t.stop();
      void ctx.close();
    },
  };
}

type Playback = { spans: { start: number; duration: number }[]; samples: number; end: number; sealed: boolean; reporting: boolean };

/** Plays the voice's audio in order; flush drops what hasn't played (an interruption, VOX-20). */
export class Player {
  private ctx: AudioContext | null = null;
  private at = 0;
  private playing = new Set<AudioBufferSourceNode>();
  private scheduled = new Map<string, Playback>();
  private timer: ReturnType<typeof setTimeout> | undefined;
  /** How long a reply is held before it starts, in seconds ([voice] buffer_ms, VOX-08). */
  private readonly lead: number;

  constructor(bufferMs = 20) {
    this.lead = Math.max(20, bufferMs) / 1000;
  }

  /** Queues 24 kHz 16-bit PCM after what's queued. */
  play(pcm: Uint8Array, playbackId = "") {
    if (pcm.length < 2) return;
    this.ctx ??= new AudioContext({ sampleRate: 24000 });
    const samples = fromPCM16(pcm);
    const buf = this.ctx.createBuffer(1, samples.length, 24000);
    buf.copyToChannel(samples as Float32Array<ArrayBuffer>, 0);
    const src = this.ctx.createBufferSource();
    src.buffer = buf;
    src.connect(this.ctx.destination);
    // A reply's first piece waits lead, so the pieces after it arrive in
    // time on an uneven connection; the rest follow on.
    const start = Math.max(this.ctx.currentTime + this.lead, this.at);
    src.start(start);
    if (playbackId) {
      const item = this.scheduled.get(playbackId) ?? { spans: [], samples: 0, end: 0, sealed: false, reporting: false };
      const { spans } = item;
      const last = spans.at(-1);
      if (last && last.start + last.duration === start) last.duration += buf.duration;
      else spans.push({ start, duration: buf.duration });
      item.samples += samples.length;
      item.end = start + buf.duration;
      this.scheduled.set(playbackId, item);
    }
    this.at = start + buf.duration;
    this.playing.add(src);
    src.onended = () => this.playing.delete(src);
  }

  private outputTime() {
    const ctx = this.ctx;
    const now = ctx?.getOutputTimestamp?.()?.contextTime;
    // currentTime and onended are render-side, possibly far ahead of the device.
    return ctx && now !== undefined && Number.isFinite(now) && now >= 0 && now <= ctx.currentTime ? now : 0;
  }

  /** VOX-84: the provider has finished this item; acknowledge only when it reaches the output. */
  seal(id: string, report: (id: string, ms: number) => Promise<unknown>) {
    const item = this.scheduled.get(id);
    if (!item || item.sealed || !this.ctx?.getOutputTimestamp) return;
    item.sealed = true;
    if (this.timer === undefined) this.checkPlayed(report);
  }

  private checkPlayed(report: (id: string, ms: number) => Promise<unknown>) {
    this.timer = undefined;
    const now = this.outputTime();
    let waiting = false;
    for (const [id, item] of this.scheduled) {
      if (!item.sealed || item.reporting) continue;
      if (now < item.end) {
        waiting = true;
        continue;
      }
      item.reporting = true;
      void report(id, Math.floor(item.samples / 24)).then(() => {
        if (this.scheduled.get(id) === item) this.scheduled.delete(id);
      }, () => {
        // Keep the item available for the next interruption snapshot.
      });
    }
    if (waiting) this.timer = setTimeout(() => this.checkPlayed(report), 50);
  }

  /** VOX-84: snapshot the output clock before stopping the sources. */
  flush() {
    const played = new Map<string, number>();
    const now = this.outputTime();
    for (const [id, { spans, samples, end }] of this.scheduled) {
      const seconds = spans.reduce((n, s) => n + Math.max(0, Math.min(s.duration, now - s.start)), 0);
      const fullMs = Math.floor(samples / 24);
      played.set(id, now >= end ? fullMs : Math.min(fullMs, Math.floor(seconds * 1000)));
    }
    clearTimeout(this.timer);
    this.timer = undefined;
    this.scheduled.clear();
    for (const s of this.playing) {
      try {
        s.stop();
      } catch {
        // already ended
      }
    }
    this.playing.clear();
    this.at = 0;
    return played;
  }

  /** Whether audio is playing or queued. */
  get busy() {
    return this.playing.size > 0;
  }

  close() {
    this.flush();
    void this.ctx?.close();
    this.ctx = null;
  }

  /** How long what's queued has left to play, in ms (0 when nothing is). */
  get remainingMs() {
    if (!this.ctx || this.playing.size === 0) return 0;
    return Math.max(0, (this.at - this.ctx.currentTime) * 1000);
  }

  /**
   * Closes once what's queued has played, at most maxMs from now: the
   * voice's goodbye is said whole, not cut off as the conversation ends.
   */
  closeAfterPlaying(maxMs = 15000): Promise<void> {
    const wait = Math.min(this.remainingMs + 100, maxMs);
    return new Promise((done) =>
      setTimeout(() => {
        this.close();
        done();
      }, wait),
    );
  }
}
