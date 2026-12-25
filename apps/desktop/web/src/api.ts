/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

// Clients for the Blitz service. The desktop app's Go side forwards
// /blitz.v1.* requests from this page to the service's Unix socket, so
// the page talks to its own origin. A development build can use a fake
// service instead (see dev/fake.ts).
import { createClient, type Interceptor, type Transport } from "@connectrpc/connect";
import { createConnectTransport } from "@connectrpc/connect-web";
import { ConfigService } from "./gen/blitz/v1/config_pb";
import { EnvironmentService } from "./gen/blitz/v1/environment_pb";
import { FileService } from "./gen/blitz/v1/file_pb";
import { LanguageService } from "./gen/blitz/v1/language_pb";
import { ScratchService } from "./gen/blitz/v1/scratch_pb";
import { SessionService } from "./gen/blitz/v1/session_pb";
import { TerminalService } from "./gen/blitz/v1/terminal_pb";
import { VoiceService } from "./gen/blitz/v1/voice_pb";
import { WorkerService } from "./gen/blitz/v1/worker_pb";
import { WorkspaceService } from "./gen/blitz/v1/workspace_pb";
import { isUnavailable } from "./errors";
import { editorConfig } from "./host";

type Listener = () => void;
const lost = new Set<Listener>();

/** Calls f whenever a call finds the service unreachable. */
export function onServiceLost(f: Listener): () => void {
  lost.add(f);
  return () => lost.delete(f);
}

/** Reports that the service can't be reached (from a failed stream, say). */
export function serviceLost() {
  lost.forEach((f) => f());
}

const watchAvailability: Interceptor = (next) => async (req) => {
  try {
    return await next(req);
  } catch (e) {
    if (isUnavailable(e)) serviceLost();
    throw e;
  }
};

// The page talks to its own origin (tests import this without a window),
// or inside an editor to the extension's proxy, with its token.
const editor = editorConfig();
const origin = editor?.api ?? (typeof window === "undefined" ? "http://localhost" : window.location.origin);
const withToken: Interceptor = (next) => (req) => {
  req.header.set("x-blitz-token", editor!.token);
  return next(req);
};
let transport: Transport = createConnectTransport({ baseUrl: origin, interceptors: editor ? [withToken, watchAvailability] : [watchAvailability] });

/** Replaces the transport (development: the fake service). */
export function setTransport(t: Transport) {
  transport = t;
  clients = make();
}

const make = () => ({
  sessions: createClient(SessionService, transport),
  workspaces: createClient(WorkspaceService, transport),
  workers: createClient(WorkerService, transport),
  config: createClient(ConfigService, transport),
  environment: createClient(EnvironmentService, transport),
  files: createClient(FileService, transport),
  language: createClient(LanguageService, transport),
  scratches: createClient(ScratchService, transport),
  terminals: createClient(TerminalService, transport),
  voices: createClient(VoiceService, transport),
});
let clients = make();

// Proxies, so a transport swapped in before the first render is used.
export const sessions = new Proxy({} as ReturnType<typeof make>["sessions"], { get: (_, k) => Reflect.get(clients.sessions, k) });
/** WorkspaceService: agents, models, settings, permissions, checkpoints, images and the rest. */
export const workspaces = new Proxy({} as ReturnType<typeof make>["workspaces"], { get: (_, k) => Reflect.get(clients.workspaces, k) });
/** WorkerService: the workspace's workers and their runs. */
export const workers = new Proxy({} as ReturnType<typeof make>["workers"], { get: (_, k) => Reflect.get(clients.workers, k) });
/** ConfigService: providers, API keys and the settings files. */
export const config = new Proxy({} as ReturnType<typeof make>["config"], { get: (_, k) => Reflect.get(clients.config, k) });
/** EnvironmentService: workspace language servers, runtimes, sandbox installs and version pins (Implements: ENV-05, ENV-06, ENV-07). */
export const environment = new Proxy({} as ReturnType<typeof make>["environment"], { get: (_, k) => Reflect.get(clients.environment, k) });
/** FileService: the workspace's files, for the Files shelf and the editor. */
export const files = new Proxy({} as ReturnType<typeof make>["files"], { get: (_, k) => Reflect.get(clients.files, k) });
/** LanguageService: the workspace's language servers, for the editor. */
export const language = new Proxy({} as ReturnType<typeof make>["language"], { get: (_, k) => Reflect.get(clients.language, k) });
/** ScratchService: workspace-scoped and global persistent scratch files (Implements: SCR-01..SCR-10). */
export const scratches = new Proxy({} as ReturnType<typeof make>["scratches"], { get: (_, k) => Reflect.get(clients.scratches, k) });
/** TerminalService: the workspace's terminals (spec_062_terminal). */
export const terminals = new Proxy({} as ReturnType<typeof make>["terminals"], { get: (_, k) => Reflect.get(clients.terminals, k) });
/** VoiceService: talking to Blitz (spec_063_voice). */
export const voices = new Proxy({} as ReturnType<typeof make>["voices"], { get: (_, k) => Reflect.get(clients.voices, k) });
