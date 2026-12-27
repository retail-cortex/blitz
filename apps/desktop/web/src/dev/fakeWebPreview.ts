/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

// In-page Electron web-preview bridge stand-in for ?fake&webpreview
// (used for deterministic desktop-web-preview.png and desktop-save-web.png captures
// without modifying production code).

interface PreviewBounds {
  x: number;
  y: number;
  width: number;
  height: number;
}

interface PreviewEntry {
  id: string;
  url: string;
  title: string;
  visible: boolean;
  bounds?: PreviewBounds;
  el?: HTMLDivElement;
}

const PREVIEW_METHODS = [
  "PreviewOpen",
  "PreviewBounds",
  "PreviewVisible",
  "PreviewNavigate",
  "PreviewClose",
  "PreviewCapture",
  "PreviewContent",
  "PreviewConsole",
  "PreviewPicture",
  "PreviewPrintPDF",
  "PreviewPickElement",
  "PreviewCancelPick",
  "OpenURL",
] as const;

// 1x1 transparent PNG and minimal valid PDF encoded as base64.
const SAMPLE_PNG_BASE64 = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNkYAAAAAYAAjCB0C8AAAAASUVORK5CYII=";
const SAMPLE_PDF_BASE64 = btoa("%PDF-1.4\n1 0 obj<<>>endobj\ntrailer<<>>\n%%EOF\n");

const SAMPLE_SHOP_HTML = `<!doctype html>
<html lang="en">
<head><meta charset="utf-8"><title>Shop · Cart</title></head>
<body>
  <header><h1>Shop</h1></header>
  <main>
    <h2>Your cart</h2>
    <ul>
      <li>Apples (3) — $3.33</li>
      <li>Pears (3) — $3.33</li>
      <li>Plums (3) — $3.34</li>
    </ul>
    <p>Coupon SAVE15 applied: 15% off</p>
    <p><strong>Total: $8.49</strong></p>
    <button>Check out</button>
  </main>
</body>
</html>`;

const SAMPLE_CONSOLE_ERRORS = [
  "TypeError: ApplyCoupon rounded each line before summing (got $8.49, expected $8.50) at http://localhost:3000/cart.js:42:15",
];

function normalizePreviewUrl(raw: string): string {
  const trimmed = raw.trim();
  if (!trimmed) return "http://localhost:3000/";
  if (/^https?:\/\//i.test(trimmed)) return trimmed;
  return `http://${trimmed}${trimmed.includes("/") ? "" : "/"}`;
}

function titleForUrl(url: string): string {
  try {
    const u = new URL(url);
    if (u.hostname === "localhost" || u.hostname === "127.0.0.1") return "Shop · Cart";
    return u.hostname;
  } catch {
    return "Shop · Cart";
  }
}

function buildMockShopContent(): HTMLDivElement {
  const root = document.createElement("div");
  root.style.cssText =
    "width:100%;height:100%;background:#ffffff;color:#1b2230;font-family:-apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,sans-serif;overflow:auto;box-sizing:border-box;";

  const header = document.createElement("div");
  header.style.cssText = "background:#2a3d73;color:#ffffff;padding:18px 28px;font-size:20px;font-weight:700;letter-spacing:-0.01em;";
  header.textContent = "Shop";

  const main = document.createElement("div");
  main.style.cssText = "padding:28px;max-width:560px;";

  const h2 = document.createElement("h2");
  h2.style.cssText = "margin:0 0 18px 0;font-size:24px;font-weight:700;color:#111827;";
  h2.textContent = "Your cart";

  const items: readonly [string, string][] = [
    ["Apples (3)", "$3.33"],
    ["Pears (3)", "$3.33"],
    ["Plums (3)", "$3.34"],
  ];
  const list = document.createElement("div");
  list.style.cssText = "display:flex;flex-direction:column;gap:10px;margin-bottom:14px;";
  for (const [label, price] of items) {
    const row = document.createElement("div");
    row.style.cssText =
      "display:flex;justify-content:space-between;align-items:center;padding:14px 16px;border-radius:10px;background:#f8fafc;border:1px solid #e5e7eb;font-size:15px;";
    const left = document.createElement("span");
    left.textContent = label;
    const right = document.createElement("span");
    right.style.fontWeight = "600";
    right.textContent = price;
    row.append(left, right);
    list.append(row);
  }

  const coupon = document.createElement("div");
  coupon.style.cssText =
    "padding:12px 16px;border-radius:10px;background:#eaf6ec;color:#1e6b35;font-size:14px;font-weight:500;margin-bottom:18px;";
  coupon.textContent = "Coupon SAVE15 applied: 15% off";

  const divider = document.createElement("hr");
  divider.style.cssText = "border:none;border-top:1px solid #e5e7eb;margin:0 0 16px 0;";

  const totalRow = document.createElement("div");
  totalRow.style.cssText = "display:flex;justify-content:space-between;align-items:center;padding:0 16px;margin-bottom:20px;font-size:18px;font-weight:700;";
  const totalLabel = document.createElement("span");
  totalLabel.textContent = "Total";
  const totalVal = document.createElement("span");
  totalVal.textContent = "$8.49";
  totalRow.append(totalLabel, totalVal);

  const btn = document.createElement("div");
  btn.style.cssText =
    "display:inline-block;padding:10px 20px;border-radius:8px;background:#2a3d73;color:#ffffff;font-size:14px;font-weight:600;";
  btn.textContent = "Check out";

  main.append(h2, list, coupon, divider, totalRow, btn);
  root.append(header, main);
  return root;
}

const activePreviews = new Map<string, PreviewEntry>();
let installedBridge = false;

function ensureOverlay(entry: PreviewEntry): HTMLDivElement | undefined {
  if (typeof document === "undefined" || !document.body) return undefined;
  if (!entry.el) {
    const el = document.createElement("div");
    el.className = "fake-web-preview-overlay";
    el.dataset.previewId = entry.id;
    el.style.cssText = "position:fixed;z-index:4;pointer-events:none;overflow:hidden;border-radius:0 0 10px 10px;display:none;";
    el.append(buildMockShopContent());
    document.body.append(el);
    entry.el = el;
  }
  return entry.el;
}

function syncOverlay(entry: PreviewEntry): void {
  const el = ensureOverlay(entry);
  if (!el) return;
  if (entry.bounds) {
    el.style.left = `${Math.round(entry.bounds.x)}px`;
    el.style.top = `${Math.round(entry.bounds.y)}px`;
    el.style.width = `${Math.round(entry.bounds.width)}px`;
    el.style.height = `${Math.round(entry.bounds.height)}px`;
  }
  el.style.display = entry.visible && entry.bounds && entry.bounds.width > 0 && entry.bounds.height > 0 ? "block" : "none";
}

/** Installs an in-page mock window.blitzElectron preview bridge when ?fake&webpreview is active. */
export function installFakeWebPreview(): void {
  if (typeof window === "undefined") return;
  const win = window as unknown as { blitzElectron?: unknown };
  if (win.blitzElectron && !installedBridge) return;

  const listeners = new Map<string, Set<(arg: unknown) => void>>();
  const emit = (event: string, arg: unknown) => {
    for (const fn of [...(listeners.get(event) ?? [])]) fn(arg);
  };

  win.blitzElectron = {
    methods: PREVIEW_METHODS,
    nativeGlass: false,
    on(event: string, fn: (arg: unknown) => void) {
      let set = listeners.get(event);
      if (!set) {
        set = new Set();
        listeners.set(event, set);
      }
      set.add(fn);
      return () => set.delete(fn);
    },
    async call(method: string, ...args: unknown[]): Promise<unknown> {
      switch (method) {
        case "PreviewOpen": {
          const [id, rawUrl] = args as [string, string];
          const url = normalizePreviewUrl(rawUrl ?? "");
          const title = titleForUrl(url);
          const existing = activePreviews.get(id);
          const entry: PreviewEntry = existing ? { ...existing, url, title } : { id, url, title, visible: true };
          activePreviews.set(id, entry);
          syncOverlay(entry);
          queueMicrotask(() => {
            emit("preview:state", { id, url, title, loading: false, back: false, forward: false });
          });
          return url;
        }
        case "PreviewBounds": {
          const [id, bounds] = args as [string, PreviewBounds];
          const entry = activePreviews.get(id);
          if (entry && bounds) {
            entry.bounds = bounds;
            syncOverlay(entry);
          }
          return undefined;
        }
        case "PreviewVisible": {
          const [id, visible] = args as [string, boolean];
          const entry = activePreviews.get(id);
          if (entry) {
            entry.visible = Boolean(visible);
            syncOverlay(entry);
          }
          return undefined;
        }
        case "PreviewNavigate": {
          const [id] = args as [string, string];
          const entry = activePreviews.get(id);
          if (entry) {
            queueMicrotask(() => {
              emit("preview:state", { id, url: entry.url, title: entry.title, loading: false, back: false, forward: false });
            });
          }
          return undefined;
        }
        case "PreviewClose": {
          const [id] = args as [string];
          const entry = activePreviews.get(id);
          entry?.el?.remove();
          activePreviews.delete(id);
          return undefined;
        }
        case "PreviewContent": {
          const [id] = args as [string];
          const entry = activePreviews.get(id);
          return {
            url: entry?.url ?? "http://localhost:3000/",
            title: entry?.title ?? "Shop · Cart",
            html: SAMPLE_SHOP_HTML,
            selection: "",
          };
        }
        case "PreviewConsole":
          return [...SAMPLE_CONSOLE_ERRORS];
        case "PreviewCapture":
          return SAMPLE_PNG_BASE64;
        case "PreviewPrintPDF":
          return SAMPLE_PDF_BASE64;
        case "PreviewPicture":
          return { ext: "png", data: SAMPLE_PNG_BASE64 };
        case "PreviewPickElement":
          return null;
        case "PreviewCancelPick":
          return false;
        case "OpenURL":
          return undefined;
        default:
          return undefined;
      }
    },
  };
  installedBridge = true;
}

/** Removes the mock window.blitzElectron preview bridge and any mounted overlays (for tests). */
export function uninstallFakeWebPreview(): void {
  for (const entry of activePreviews.values()) {
    entry.el?.remove();
  }
  activePreviews.clear();
  if (installedBridge && typeof window !== "undefined") {
    delete (window as unknown as { blitzElectron?: unknown }).blitzElectron;
  }
  installedBridge = false;
}
