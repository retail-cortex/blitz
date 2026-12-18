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

// The page inside an editor (spec_027_parity PAR-INT-02; .agents/specs/014 JB-01):
// VS Code and JetBrains JCEF hosts show the same web bundle in a panel for one
// workspace, with the service's API through the host's proxy, and talk over a
// host-specific adapter. The host sets window.blitzEditor before the page loads.

/** Supported IDE hosts for the embedded web bundle (JB-01). */
export type EditorHostKind = "vscode" | "jetbrains";

/** What the host IDE tells the page as it loads (JB-01). */
export interface EditorConfig {
  /** The workspace the panel is for. */
  dir: string;
  /** The host's proxy to the service. */
  api: string;
  /** Sent with every API call: the proxy refuses calls without it. */
  token: string;
  /** Host IDE identifier; inferred from the active bridge when omitted. */
  host?: EditorHostKind;
  /** Initial IDE theme when the host does not use VS Code body classes. */
  theme?: "light" | "dark";
}

/** Messages the page sends the host IDE. */
export type ToEditor =
  | { type: "ready" }
  | { type: "open"; path: string; line?: number; column?: number }
  | { type: "diff"; diff: string; title: string }
  | { type: "notify"; title: string; body: string };

/** Messages the host IDE sends the page. */
export type FromEditor = { type: "compose"; text: string } | { type: "addToContext"; path: string };

/** Bridge injected by the JetBrains JCEF host via JBCefJSQuery (JB-01). */
export interface JetBrainsBridge {
  /** Sends a JSON-serialized ToEditor payload to the IntelliJ plugin. */
  postMessage(payload: string): void;
  /** Reports whether the JetBrains Look & Feel is currently dark. */
  isDark?: () => boolean;
}

/** Host-specific transport and theme adapter for embedded editor panels (JB-01). */
export interface EditorHostAdapter {
  /** Which IDE host this adapter talks to. */
  readonly kind: EditorHostKind;
  /** Sends a message from the web bundle to the host IDE. */
  postMessage(msg: ToEditor): void;
  /** Subscribes to inbound messages from the host IDE. */
  onMessage(f: (msg: FromEditor) => void): () => void;
  /** Reports whether the host IDE is currently using a dark theme. */
  isDark(): boolean;
  /** Subscribes to IDE theme transitions between light and dark. */
  onThemeChange(f: (dark: boolean) => void): () => void;
}

type VSCodeAPI = { postMessage(msg: unknown): void };

declare global {
  interface Window {
    blitzEditor?: EditorConfig;
    acquireVsCodeApi?: () => VSCodeAPI;
    blitzJetBrains?: JetBrainsBridge;
  }
}

let vscodeApi: VSCodeAPI | undefined;
let cachedAdapter: { kind: EditorHostKind; adapter: EditorHostAdapter } | undefined;

function parseHostPayload(raw: unknown): unknown {
  if (typeof raw !== "string") return raw;
  try {
    return JSON.parse(raw) as unknown;
  } catch {
    return undefined;
  }
}

function isFromEditor(v: unknown): v is FromEditor {
  if (!v || typeof v !== "object") return false;
  const m = v as Record<string, unknown>;
  if (m.type === "compose") return typeof m.text === "string";
  if (m.type === "addToContext") return typeof m.path === "string";
  return false;
}

function parseThemeMessage(v: unknown): boolean | undefined {
  if (!v || typeof v !== "object") return undefined;
  const m = v as Record<string, unknown>;
  if (m.type === "theme" && typeof m.dark === "boolean") return m.dark;
  return undefined;
}

function observeBodyAttributes(attributeFilter: string[], onChange: () => void): () => void {
  if (typeof document === "undefined" || !document.body || typeof MutationObserver === "undefined") {
    return () => {};
  }
  const observer = new MutationObserver(onChange);
  observer.observe(document.body, { attributes: true, attributeFilter });
  return () => observer.disconnect();
}

function createVSCodeAdapter(): EditorHostAdapter {
  const isDark = (): boolean => {
    const c = typeof document === "undefined" ? undefined : document.body?.classList;
    return !!c && (c.contains("vscode-dark") || c.contains("vscode-high-contrast"));
  };
  return {
    kind: "vscode",
    postMessage(msg) {
      vscodeApi ??= window.acquireVsCodeApi?.();
      vscodeApi?.postMessage(msg);
    },
    onMessage(f) {
      const listener = (e: MessageEvent) => {
        if (isFromEditor(e.data)) f(e.data);
      };
      window.addEventListener("message", listener);
      return () => window.removeEventListener("message", listener);
    },
    isDark,
    onThemeChange(f) {
      return observeBodyAttributes(["class"], () => f(isDark()));
    },
  };
}

function jetBrainsBodyTheme(): boolean | undefined {
  if (typeof document === "undefined" || !document.body) return undefined;
  const c = document.body.classList;
  if (c?.contains("jetbrains-dark")) return true;
  if (c?.contains("jetbrains-light")) return false;
  const attr = document.body.dataset?.jetbrainsTheme;
  if (attr === "dark") return true;
  if (attr === "light") return false;
  return undefined;
}

function createJetBrainsAdapter(): EditorHostAdapter {
  let latestTheme: boolean | undefined;
  const isDark = (): boolean => {
    const bridge = typeof window === "undefined" ? undefined : window.blitzJetBrains;
    if (typeof bridge?.isDark === "function") return Boolean(bridge.isDark());
    const fromBody = jetBrainsBodyTheme();
    if (fromBody !== undefined) return fromBody;
    if (latestTheme !== undefined) return latestTheme;
    return editorConfig()?.theme === "dark";
  };
  const notify = (f: (dark: boolean) => void, dark: boolean) => {
    latestTheme = dark;
    f(dark);
  };
  return {
    kind: "jetbrains",
    postMessage(msg) {
      window.blitzJetBrains?.postMessage(JSON.stringify(msg));
    },
    onMessage(f) {
      const listener = (e: MessageEvent) => {
        const parsed = parseHostPayload(e.data);
        if (isFromEditor(parsed)) f(parsed);
      };
      window.addEventListener("message", listener);
      return () => window.removeEventListener("message", listener);
    },
    isDark,
    onThemeChange(f) {
      const onMessage = (e: MessageEvent) => {
        const dark = parseThemeMessage(parseHostPayload(e.data));
        if (dark !== undefined) notify(f, dark);
      };
      const onCustom = (e: Event) => {
        const detail = (e as CustomEvent<{ dark?: unknown }>).detail;
        if (detail && typeof detail.dark === "boolean") notify(f, detail.dark);
      };
      window.addEventListener("message", onMessage);
      window.addEventListener("blitz:theme", onCustom);
      const stopBody = observeBodyAttributes(["class", "data-jetbrains-theme"], () => notify(f, isDark()));
      return () => {
        window.removeEventListener("message", onMessage);
        window.removeEventListener("blitz:theme", onCustom);
        stopBody();
      };
    },
  };
}

/** The editor the page is in, or undefined in the desktop app or a browser. */
export function editorConfig(): EditorConfig | undefined {
  return typeof window === "undefined" ? undefined : window.blitzEditor;
}

/** Which IDE host is active, or undefined outside an editor panel (JB-01). */
export function editorHostKind(): EditorHostKind | undefined {
  const cfg = editorConfig();
  if (!cfg) return undefined;
  if (cfg.host === "jetbrains" || cfg.host === "vscode") return cfg.host;
  if (typeof window.blitzJetBrains?.postMessage === "function") return "jetbrains";
  return "vscode";
}

/** The active host adapter, or undefined outside an editor panel (JB-01). */
export function editorHost(): EditorHostAdapter | undefined {
  const kind = editorHostKind();
  if (!kind) return undefined;
  if (cachedAdapter?.kind === kind) return cachedAdapter.adapter;
  const adapter = kind === "jetbrains" ? createJetBrainsAdapter() : createVSCodeAdapter();
  cachedAdapter = { kind, adapter };
  return adapter;
}

/** Clears cached host adapter state (intended for tests; JB-01). */
export function resetEditorHost(): void {
  vscodeApi = undefined;
  cachedAdapter = undefined;
}

/** Sends the host IDE a message (nothing outside an editor). */
export function toEditor(msg: ToEditor): void {
  editorHost()?.postMessage(msg);
}

/** Calls f with each message from the host IDE. */
export function onEditorMessage(f: (msg: FromEditor) => void): () => void {
  const host = editorHost();
  if (host) return host.onMessage(f);
  if (typeof window === "undefined") return () => {};
  const listener = (e: MessageEvent) => {
    if (isFromEditor(e.data)) f(e.data);
  };
  window.addEventListener("message", listener);
  return () => window.removeEventListener("message", listener);
}

/** Whether the host IDE's theme is dark (JB-01). */
export function editorIsDark(): boolean {
  const host = editorHost();
  if (host) return host.isDark();
  const c = typeof document === "undefined" ? undefined : document.body?.classList;
  return !!c && (c.contains("vscode-dark") || c.contains("vscode-high-contrast"));
}

/** Calls f whenever the host IDE's theme switches between light and dark (JB-01). */
export function onEditorThemeChange(f: (dark: boolean) => void): () => void {
  const host = editorHost();
  if (host) return host.onThemeChange(f);
  return observeBodyAttributes(["class"], () => f(editorIsDark()));
}
