/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

// Captures up-to-date desktop, Settings, Workspace Settings (Studio),
// Connectors, and Web Preview screenshots from the Vite dev server running
// with the in-page fake service (?fake) via headless Chrome DevTools Protocol
// (no npm install required; uses Node native WebSocket).
//
// Usage:
//   bazel run //apps/desktop/web:dev   # in another shell or background
//   node .agents/scripts/capture_screenshots.mjs [--only=pattern] [--url=http://localhost:5173/?fake]

import { spawn } from "node:child_process";
import fs from "node:fs";
import path from "node:path";

const CHROME = process.env.CHROME || "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome";
const BASE_URL = argValue("--url") || "http://localhost:5173/?fake";
const ONLY = argValue("--only") || "";
const OUT_ROOT = "docs/static/images";
const OUT_DESKTOP = "docs/static/images/desktop";
const CDP_PORT = Number(process.env.CDP_PORT || 9333);
const DEV_PREFS_KEY = "blitz.desktop.prefs";
const VIEWPORT = { width: 1440, height: 900, deviceScaleFactor: 1.25, mobile: false };

function argValue(flag) {
  const hit = process.argv.find((a) => a.startsWith(`${flag}=`));
  return hit ? hit.slice(flag.length + 1) : "";
}

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

function withParams(baseUrl, params) {
  const u = new URL(baseUrl);
  for (const [k, v] of Object.entries(params)) {
    if (v === true) u.searchParams.set(k, "1");
    else if (v) u.searchParams.set(k, String(v));
  }
  return u.toString();
}

function wanted(name) {
  return !ONLY || name.includes(ONLY);
}

function wantedPair(baseFile, useLightTwin = false) {
  const twin = baseFile.replace(/\.png$/, useLightTwin ? "-light.png" : "-dark.png");
  return wanted(baseFile) || wanted(twin);
}

class CDP {
  constructor(wsUrl) {
    this.ws = new WebSocket(wsUrl);
    this.id = 1;
    this.pending = new Map();
    this.ready = new Promise((resolve, reject) => {
      this.ws.addEventListener("open", resolve);
      this.ws.addEventListener("error", reject);
    });
    this.ws.addEventListener("message", (ev) => {
      const msg = JSON.parse(ev.data);
      if (msg.id && this.pending.has(msg.id)) {
        const { resolve, reject } = this.pending.get(msg.id);
        this.pending.delete(msg.id);
        if (msg.error) reject(new Error(JSON.stringify(msg.error)));
        else resolve(msg.result);
      }
    });
  }

  async send(method, params = {}) {
    await this.ready;
    const id = this.id++;
    return new Promise((resolve, reject) => {
      this.pending.set(id, { resolve, reject });
      this.ws.send(JSON.stringify({ id, method, params }));
    });
  }

  async eval(expression) {
    const res = await this.send("Runtime.evaluate", {
      expression,
      awaitPromise: true,
      returnByValue: true,
    });
    if (res.exceptionDetails) {
      const detail = res.exceptionDetails.exception?.description || res.exceptionDetails.text;
      throw new Error(`Eval failed: ${detail}`);
    }
    return res.result?.value;
  }

  async screenshot(outPath) {
    const { data } = await this.send("Page.captureScreenshot", { format: "png" });
    const buf = Buffer.from(data, "base64");
    fs.mkdirSync(path.dirname(outPath), { recursive: true });
    fs.writeFileSync(outPath, buf);
    console.log(`saved ${outPath} (${buf.length} bytes)`);
    return buf;
  }

  close() {
    this.ws.close();
  }
}

async function waitForCDP(timeoutMs = 15000) {
  const start = Date.now();
  while (Date.now() - start < timeoutMs) {
    try {
      const r = await fetch(`http://127.0.0.1:${CDP_PORT}/json/list`);
      if (r.ok) {
        const list = await r.json();
        const page = list.find((t) => t.type === "page");
        if (page) return page.webSocketDebuggerUrl;
      }
    } catch {}
    await sleep(150);
  }
  throw new Error("Timed out waiting for Chrome DevTools endpoint");
}

async function waitFor(cdp, label, expression, timeoutMs = 8000, intervalMs = 120) {
  const start = Date.now();
  while (Date.now() - start < timeoutMs) {
    const ok = await cdp.eval(`Boolean(${expression})`);
    if (ok) return;
    await sleep(intervalMs);
  }
  throw new Error(`Timed out waiting for: ${label}`);
}

async function setTheme(cdp, { theme, palette = "blitz" }) {
  await cdp.eval(`
    (() => {
      const root = document.documentElement;
      root.dataset.theme = ${JSON.stringify(theme)};
      root.dataset.palette = ${JSON.stringify(palette)};
      root.dataset.glass = ${JSON.stringify(palette === "blitz" ? "on" : "off")};
      try {
        const raw = localStorage.getItem(${JSON.stringify(DEV_PREFS_KEY)});
        const obj = raw ? JSON.parse(raw) : {};
        obj.theme = ${JSON.stringify(theme)};
        if (${JSON.stringify(theme === "dark")}) obj.dark_theme = ${JSON.stringify(palette)};
        else obj.light_theme = ${JSON.stringify(palette)};
        localStorage.setItem(${JSON.stringify(DEV_PREFS_KEY)}, JSON.stringify(obj));
      } catch {}
    })()
  `);
  await cdp.send("Emulation.setEmulatedMedia", {
    features: [{ name: "prefers-color-scheme", value: theme === "dark" ? "dark" : "light" }],
  });
  await sleep(220);
}

async function dismissToasts(cdp) {
  await cdp.eval(`
    (() => {
      document.querySelectorAll('.snackbar button, .toast button').forEach(b => b.click());
      document.querySelectorAll('.snackbar, .toast').forEach(el => {
        if (el.offsetParent !== null) el.remove();
      });
    })()
  `);
  await sleep(120);
}

async function assertCleanView(cdp, label, { allowDialog = false } = {}) {
  await dismissToasts(cdp);
  const issues = await cdp.eval(`
    (() => {
      const errs = [];
      const toasts = [...document.querySelectorAll('.snackbar, .toast')].filter(el => el.offsetParent !== null);
      if (toasts.length > 0) errs.push('visible snackbar/toast: ' + toasts.map(t => t.textContent?.trim()).join('; '));
      if (!${JSON.stringify(allowDialog)}) {
        const dialogs = [...document.querySelectorAll('[role="dialog"], .dialog[aria-modal="true"]')].filter(el => el.offsetParent !== null);
        if (dialogs.length > 0) errs.push('unexpected modal dialog: ' + dialogs.map(d => d.textContent?.trim().slice(0, 80)).join('; '));
      }
      return errs;
    })()
  `);
  if (issues.length > 0) {
    throw new Error(`Clean view assertion failed for ${label}: ${issues.join(" | ")}`);
  }
}

async function setInputValue(cdp, selector, value) {
  const ok = await cdp.eval(`
    (() => {
      const el = document.querySelector(${JSON.stringify(selector)});
      if (!el) return false;
      const proto = el.tagName === 'TEXTAREA' ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype;
      const setter = Object.getOwnPropertyDescriptor(proto, 'value')?.set;
      if (!setter) return false;
      el.focus();
      setter.call(el, ${JSON.stringify(value)});
      el.dispatchEvent(new Event('input', { bubbles: true }));
      el.dispatchEvent(new Event('change', { bubbles: true }));
      return true;
    })()
  `);
  if (!ok) throw new Error(`Could not set input value on ${selector}`);
  await sleep(120);
}

async function clickButtonByTextOrLabel(cdp, text, scopeSelector = "body") {
  const ok = await cdp.eval(`
    (() => {
      const root = document.querySelector(${JSON.stringify(scopeSelector)}) || document;
      const target = ${JSON.stringify(text)};
      const els = [...root.querySelectorAll('button, [role="tab"], [role="menuitem"], [role="radio"]')].filter(
        el => !el.disabled && el.offsetParent !== null
      );
      const match = els.find(el => {
        const lbl = (el.getAttribute('aria-label') || el.getAttribute('title') || '').trim();
        const txt = (el.textContent || '').trim();
        return lbl === target || txt === target;
      }) || els.find(el => {
        const lbl = (el.getAttribute('aria-label') || el.getAttribute('title') || '').trim();
        const txt = (el.textContent || '').trim();
        return lbl.includes(target) || txt.includes(target);
      });
      if (!match) return false;
      match.scrollIntoView({ block: 'nearest' });
      match.click();
      return true;
    })()
  `);
  await sleep(350);
  return ok;
}

async function closeDrawerIfOpen(cdp) {
  await cdp.eval(`
    (() => {
      const btn = document.querySelector('.drawer button[aria-label*="Close"], .drawer-head button[aria-label*="Close"], .drawer button[title*="Close"]');
      if (btn) btn.click();
    })()
  `);
  await sleep(300);
  await dismissToasts(cdp);
}

async function ensureAdvanced(cdp) {
  await cdp.eval(`
    (() => {
      const sw = document.querySelector('.settings-drawer .drawer-switch input[type="checkbox"], .settings-drawer [role="switch"]');
      if (sw) {
        const on = sw.getAttribute('aria-checked') === 'true' || sw.checked === true;
        if (!on) sw.click();
      }
    })()
  `);
  await sleep(220);
}

async function openSettings(cdp) {
  await closeDrawerIfOpen(cdp);
  const ok = await cdp.eval(`
    (() => {
      const btn = [...document.querySelectorAll('nav.menubar button')].find(b =>
        (b.getAttribute('aria-label') || '').includes('every workspace')
      );
      if (!btn) return false;
      btn.click();
      return true;
    })()
  `);
  if (!ok) throw new Error("Could not open global Settings");
  await waitFor(cdp, "Settings drawer", "document.querySelector('.settings-drawer:not(.studio-drawer)')");
  await ensureAdvanced(cdp);
}

async function openStudio(cdp) {
  await closeDrawerIfOpen(cdp);
  const ok = await cdp.eval(`
    (() => {
      const btn = document.querySelector('nav.menubar .menubar-ws-settings button');
      if (!btn) return false;
      btn.click();
      return true;
    })()
  `);
  if (!ok) throw new Error("Could not open Workspace Settings (no active workspace?)");
  await waitFor(cdp, "Workspace Settings drawer", "document.querySelector('.studio-drawer')");
  await sleep(300);
}

async function selectSettingsEntry(cdp, entryLabel, subTabLabel) {
  const ok = await clickButtonByTextOrLabel(cdp, entryLabel, ".settings-drawer:not(.studio-drawer) .settings-nav");
  if (!ok) throw new Error(`Could not select Settings entry "${entryLabel}"`);
  await sleep(200);
  if (subTabLabel) {
    const tabOk = await clickButtonByTextOrLabel(cdp, subTabLabel, ".settings-drawer:not(.studio-drawer) .settings-pane [role='tablist']");
    if (!tabOk) throw new Error(`Could not select Settings sub-tab "${subTabLabel}" under "${entryLabel}"`);
  }
  await sleep(350);
}

async function selectStudioEntry(cdp, entryLabel, subTabLabel) {
  // If a slide-detail is open from a previous capture, navigate cleanly back or switch entry.
  const ok = await clickButtonByTextOrLabel(cdp, entryLabel, ".studio-drawer .settings-nav");
  if (!ok) throw new Error(`Could not select Workspace Settings entry "${entryLabel}"`);
  await sleep(220);
  if (subTabLabel) {
    const tabOk = await clickButtonByTextOrLabel(cdp, subTabLabel, ".studio-drawer .settings-pane [role='tablist']");
    if (!tabOk) throw new Error(`Could not select Workspace Settings tab "${subTabLabel}" under "${entryLabel}"`);
  }
  await sleep(350);
}

async function ensureFilesShelfOpen(cdp) {
  const isOpen = await cdp.eval("Boolean(document.querySelector('.files-shelf'))");
  if (!isOpen) {
    const clicked = await cdp.eval(`
      (() => {
        const btn = document.querySelector('.files-rail:not(.pane-rail) button[aria-label*="Show files"], .files-rail:not(.pane-rail) button');
        if (!btn) return false;
        btn.click();
        return true;
      })()
    `);
    if (!clicked) throw new Error("Could not expand collapsed .files-shelf from .files-rail");
    await waitFor(cdp, ".files-shelf expanded", "document.querySelector('.files-shelf .files-tree')");
  }
  await sleep(200);
}

async function openFileInTree(cdp, relativePath) {
  await ensureFilesShelfOpen(cdp);
  const parts = relativePath.split("/").filter(Boolean);
  const fileName = parts[parts.length - 1];
  const folders = parts.slice(0, -1);

  // Expand each ancestor folder in order, waiting for its children to appear.
  let prefix = "";
  for (const folder of folders) {
    prefix = prefix ? `${prefix}/${folder}` : folder;
    await waitFor(
      cdp,
      `folder row "${prefix}"`,
      `[...document.querySelectorAll('.files-shelf .files-tree [role="treeitem"], .files-shelf .files-tree .tree-row')].some(el => {
        const dp = el.getAttribute('data-path') || '';
        const txt = (el.querySelector('.tree-name')?.textContent || el.textContent || '').trim();
        return dp === ${JSON.stringify(prefix)} || txt === ${JSON.stringify(folder)} || dp.startsWith(${JSON.stringify(prefix + "/")});
      })`,
    );
    await cdp.eval(`
      (() => {
        const rows = [...document.querySelectorAll('.files-shelf .files-tree [role="treeitem"], .files-shelf .files-tree .tree-row')];
        const target = rows.find(el => {
          const dp = el.getAttribute('data-path') || '';
          const txt = (el.querySelector('.tree-name')?.textContent || el.textContent || '').trim();
          return dp === ${JSON.stringify(prefix)} || txt === ${JSON.stringify(folder)};
        });
        if (target && target.getAttribute('aria-expanded') !== 'true') {
          target.click();
        }
      })()
    `);
    await sleep(250);
  }

  // Click the target file row.
  await waitFor(
    cdp,
    `file row "${relativePath}"`,
    `[...document.querySelectorAll('.files-shelf .files-tree [role="treeitem"], .files-shelf .files-tree .tree-row')].some(el => {
      const dp = el.getAttribute('data-path') || '';
      const txt = (el.querySelector('.tree-name')?.textContent || el.textContent || '').trim();
      return dp === ${JSON.stringify(relativePath)} || txt === ${JSON.stringify(fileName)};
    })`,
  );
  const clicked = await cdp.eval(`
    (() => {
      const rows = [...document.querySelectorAll('.files-shelf .files-tree [role="treeitem"], .files-shelf .files-tree .tree-row')];
      const f = rows.find(el => {
        const dp = el.getAttribute('data-path') || '';
        const txt = (el.querySelector('.tree-name')?.textContent || el.textContent || '').trim();
        return dp === ${JSON.stringify(relativePath)} || txt === ${JSON.stringify(fileName)};
      });
      if (!f) return false;
      f.click();
      return true;
    })()
  `);
  if (!clicked) throw new Error(`Could not click file "${relativePath}" in tree`);

  // Wait for the editor tab and editor pane content to render.
  await waitFor(
    cdp,
    `editor tab "${fileName}"`,
    `[...document.querySelectorAll('.editor-tabs .editor-tab, .editor-tabs [role="tab"]')].some(t => (t.textContent || '').includes(${JSON.stringify(fileName)})) && Boolean(document.querySelector('.editor-pane .cm-content, .editor-pane .editor-body'))`,
  );
  await sleep(350);
}

async function navigateAndPrepare(cdp, url, initialPrefs) {
  const origin = new URL(url).origin;
  const currentOrigin = await cdp.eval(`location.origin`).catch(() => "");
  if (currentOrigin !== origin) {
    await cdp.send("Page.navigate", { url });
    await waitFor(cdp, "app origin loaded", `location.origin === ${JSON.stringify(origin)}`, 15000);
  }
  await cdp.eval(`localStorage.setItem(${JSON.stringify(DEV_PREFS_KEY)}, ${JSON.stringify(JSON.stringify(initialPrefs))});`);
  await cdp.send("Page.navigate", { url });
  await waitFor(cdp, "app menubar loaded", "document.querySelector('nav.menubar button')", 15000);
  await sleep(900);

  // Dismiss any trust dialog if present (e.g. non-shot URL).
  const hasDialog = await cdp.eval("document.querySelectorAll('[role=\"dialog\"]').length > 0");
  if (hasDialog) {
    await clickButtonByTextOrLabel(cdp, "Trust", "[role='dialog'], .dialog, body");
    await sleep(350);
  }
  await dismissToasts(cdp);
}

async function capturePair(cdp, basePath, { useDarkPrimary = false, allowDialog = false } = {}) {
  const captured = {};
  if (useDarkPrimary) {
    if (wanted(basePath)) {
      await setTheme(cdp, { theme: "dark", palette: "blitz" });
      await assertCleanView(cdp, basePath, { allowDialog });
      captured.dark = await cdp.screenshot(basePath);
    }
    const lightPath = basePath.replace(/\.png$/, "-light.png");
    if (wanted(lightPath)) {
      await setTheme(cdp, { theme: "light", palette: "blitz" });
      await assertCleanView(cdp, lightPath, { allowDialog });
      captured.light = await cdp.screenshot(lightPath);
    }
  } else {
    if (wanted(basePath)) {
      await setTheme(cdp, { theme: "light", palette: "blitz" });
      await assertCleanView(cdp, basePath, { allowDialog });
      captured.light = await cdp.screenshot(basePath);
    }
    const darkPath = basePath.replace(/\.png$/, "-dark.png");
    if (wanted(darkPath)) {
      await setTheme(cdp, { theme: "dark", palette: "blitz" });
      await assertCleanView(cdp, darkPath, { allowDialog });
      captured.dark = await cdp.screenshot(darkPath);
    }
  }
  return captured;
}

function assertBuffersDiffer(label, a, b) {
  if (!a || !b) return;
  if (Buffer.compare(a, b) === 0) {
    throw new Error(`Byte-diff assertion failed for ${label}: list and edit screenshots are identical!`);
  }
}

async function captureHeroAndDesktopShots(cdp, basePrefs) {
  const needHero =
    wantedPair("desktop.png", true) ||
    wanted("desktop-one-dark-pro.png") ||
    wanted("desktop-one-light.png") ||
    wanted("desktop-changes.png") ||
    wantedPair("desktop-scratches.png") ||
    wantedPair("desktop-reasoning.png");
  if (!needHero) return;

  await navigateAndPrepare(cdp, withParams(BASE_URL, { shot: "hero" }), { ...basePrefs, files: true });
  await openFileInTree(cdp, "internal/cart/discount.go");

  // Trigger the deterministic hero turn so the active conversation shows task list + approval card.
  await setInputValue(cdp, '.composer textarea, textarea[aria-label="Message"]', "Fix the coupon rounding bug in internal/cart/discount.go");
  const sent = await clickButtonByTextOrLabel(cdp, "Send", ".composer-bar");
  if (!sent) throw new Error("Could not submit hero prompt");
  await waitFor(cdp, "hero task list and approval card", "Boolean(document.querySelector('.tasks')) && Boolean(document.querySelector('.card.approval'))", 8000);
  await sleep(350);

  if (wantedPair("desktop.png", true)) {
    await capturePair(cdp, `${OUT_ROOT}/desktop.png`, { useDarkPrimary: true });
  }
  if (wanted("desktop-one-dark-pro.png")) {
    await setTheme(cdp, { theme: "dark", palette: "one-dark-pro" });
    await assertCleanView(cdp, "desktop-one-dark-pro.png");
    await cdp.screenshot(`${OUT_ROOT}/desktop-one-dark-pro.png`);
  }
  if (wanted("desktop-one-light.png")) {
    await setTheme(cdp, { theme: "light", palette: "one-light" });
    await assertCleanView(cdp, "desktop-one-light.png");
    await cdp.screenshot(`${OUT_ROOT}/desktop-one-light.png`);
  }
  await setTheme(cdp, { theme: "light", palette: "blitz" });

  if (wanted("desktop-changes.png")) {
    await setTheme(cdp, { theme: "dark", palette: "blitz" });
    const openedMenu = await clickButtonByTextOrLabel(cdp, "Changes", "nav.menubar");
    if (!openedMenu) throw new Error("Could not open Changes menu");
    await sleep(200);
    const clickedSession = await clickButtonByTextOrLabel(cdp, "Session", "[role='menu']");
    if (!clickedSession) throw new Error("Could not click Session in Changes menu");
    await waitFor(cdp, "Changes drawer", "document.querySelector('.drawer')");
    await sleep(350);
    await assertCleanView(cdp, "desktop-changes.png");
    await cdp.screenshot(`${OUT_ROOT}/desktop-changes.png`);
    await closeDrawerIfOpen(cdp);
  }

  if (wantedPair("desktop-scratches.png")) {
    await ensureFilesShelfOpen(cdp);
    await waitFor(cdp, "scratch.sql row in Scratches section", "document.querySelector('button.scratch-row[data-scratch-path*=\"scratch.sql\"]')");
    await cdp.eval("document.querySelector('button.scratch-row[data-scratch-path*=\"scratch.sql\"]').click()");
    await waitFor(cdp, "scratch tab open with badge", "document.querySelector('.scratch-tab-badge')");
    await sleep(300);
    await capturePair(cdp, `${OUT_DESKTOP}/desktop-scratches.png`);
  }

  if (wantedPair("desktop-reasoning.png")) {
    const openedReasoning = await cdp.eval(`
      (() => {
        const btn = document.querySelector('.reasoning-trigger button');
        if (!btn || btn.disabled) return false;
        btn.click();
        return true;
      })()
    `);
    if (!openedReasoning) throw new Error("Could not open Reasoning drawer");
    await waitFor(cdp, "Reasoning drawer content", "document.querySelector('.drawer svg, .drawer .reasoning-graph, .drawer .reasoning-summary, .drawer .reasoning-pane')");
    await sleep(400);
    await capturePair(cdp, `${OUT_DESKTOP}/desktop-reasoning.png`);
    await closeDrawerIfOpen(cdp);
  }
}

async function captureSettingsShots(cdp) {
  const settingsShots = [
    { file: "settings-providers.png", entry: "AI Providers", tab: "Providers & keys" },
    {
      file: "settings-providers-api.png",
      entry: "AI Providers",
      tab: "Providers & keys",
      prepare: async () => {
        const ok = await clickButtonByTextOrLabel(cdp, "Custom API", ".provider-settings");
        if (!ok) throw new Error("Could not select Custom API tab in ProviderSettings");
        await waitFor(cdp, "Custom API form inputs", "document.querySelector('.provider-settings input')");
        await cdp.eval(`
          (() => {
            const inputs = [...document.querySelectorAll('.provider-settings input')];
            const endpoint = inputs.find(i => (i.placeholder || '').includes('http') || (i.value || '').includes('http'));
            if (endpoint && !endpoint.value) {
              const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set;
              setter?.call(endpoint, 'https://llm-gateway.example.com/v1');
              endpoint.dispatchEvent(new Event('input', { bubbles: true }));
            }
          })()
        `);
        await sleep(250);
      },
    },
    {
      file: "settings-tiers.png",
      entry: "AI Providers",
      tab: "Model Tiering",
      verify: "document.querySelectorAll('.settings-drawer .settings-pane input, .settings-drawer .settings-pane select, .settings-drawer .settings-pane [role=\"switch\"]').length > 0",
    },
    {
      file: "settings-oauth.png",
      entry: "AI Providers",
      tab: "OAuth",
      verify: "document.querySelector('.settings-drawer .settings-pane')?.textContent?.includes('Google') && document.querySelector('.settings-drawer .settings-pane')?.textContent?.includes('GitHub')",
    },
    { file: "settings-personality.png", entry: "AI Personalization", tab: "Personality" },
    { file: "settings-appearance.png", entry: "Appearance" },
    { file: "settings-resources.png", entry: "Resources", tab: "Agents" },
    { file: "settings-mcp.png", entry: "Resources", tab: "Connectors" },
    {
      file: "settings-plugins.png",
      entry: "Plugins",
      verify: "document.querySelector('.settings-drawer .settings-pane')?.textContent?.includes('harness-kit')",
    },
    { file: "settings-browser.png", entry: "Browser" },
    { file: "settings-jobs.png", entry: "Jobs" },
    { file: "settings-permissions.png", entry: "Permissions", tab: "Permissions" },
    { file: "settings-service.png", entry: "System", tab: "Service" },
  ];

  if (!settingsShots.some((s) => wantedPair(s.file))) return;

  await openSettings(cdp);
  for (const s of settingsShots) {
    if (!wantedPair(s.file)) continue;
    await selectSettingsEntry(cdp, s.entry, s.tab);
    if (s.prepare) await s.prepare();
    if (s.verify) await waitFor(cdp, `verify ${s.file}`, s.verify);
    await capturePair(cdp, `${OUT_DESKTOP}/${s.file}`);
  }
  await closeDrawerIfOpen(cdp);
}

async function openStudioEditView(cdp, shot) {
  const clicked = await cdp.eval(`
    (() => {
      const pane = document.querySelector('.studio-drawer .settings-pane');
      if (!pane) return false;
      const el = pane.querySelector(${JSON.stringify(shot.editSelector)});
      if (!el) return false;
      el.scrollIntoView({ block: 'nearest' });
      el.click();
      return true;
    })()
  `);
  if (!clicked) {
    throw new Error(`Could not open edit view for ${shot.editFile} using selector: ${shot.editSelector}`);
  }
  await waitFor(cdp, `slide-pane open for ${shot.editFile}`, "document.querySelector('.studio-drawer .settings-pane .slide-pane.is-open .slide-detail:not([inert])')");
  await sleep(300);

  if (shot.afterOpen) {
    await shot.afterOpen();
  }

  // Verify the edit form inputs or workflow canvas actually rendered.
  await waitFor(cdp, `edit DOM assertion for ${shot.editFile}`, shot.editVerify);
  await sleep(300);
}

async function captureStudioAndConnectorShots(cdp) {
  const studioShots = [
    { file: "studio-overview.png", entry: "Overview" },
    {
      file: "settings-workspace.png",
      entry: "Settings",
      prepare: async () => {
        // Expand "Language servers & toolchains" so EnvironmentService + LanguageService state is visible.
        await cdp.eval(`
          (() => {
            const heads = [...document.querySelectorAll('.studio-drawer .panel-section-head')];
            const lsp = heads.find(h => (h.textContent || '').includes('Language') || (h.textContent || '').includes('Toolchain'));
            if (lsp && lsp.getAttribute('aria-expanded') !== 'true') lsp.click();
          })()
        `);
        await sleep(350);
      },
    },
    {
      file: "studio-specs.png",
      entry: "Specs",
      verify: "document.querySelector('.studio-drawer .settings-pane')?.textContent?.includes('Overview')",
    },
    {
      file: "studio-agents.png",
      entry: "Resources",
      tab: "Agents",
      editFile: "studio-agents-edit.png",
      editSelector: ".slide-list .list-item.agent-row:not(.has-problem) button.row-open",
      editVerify: "document.querySelectorAll('.studio-drawer .slide-detail:not([inert]) input, .studio-drawer .slide-detail:not([inert]) textarea').length >= 2",
    },
    {
      file: "studio-skills.png",
      entry: "Resources",
      tab: "Skills",
      editFile: "studio-skills-edit.png",
      editSelector: ".slide-list .list-item.agent-row button.row-open",
      editVerify: "document.querySelectorAll('.studio-drawer .slide-detail:not([inert]) input, .studio-drawer .slide-detail:not([inert]) textarea').length >= 2",
    },
    {
      file: "studio-evals.png",
      entry: "Resources",
      tab: "Evals",
      editFile: "studio-evals-edit.png",
      editSelector: ".slide-list .list-item button.row-open",
      afterOpen: async () => {
        await cdp.eval(`
          (() => {
            const firstCase = document.querySelector('.studio-drawer .slide-detail:not([inert]) .eval-case button.row-open');
            if (firstCase && firstCase.getAttribute('aria-expanded') !== 'true') firstCase.click();
          })()
        `);
        await sleep(250);
      },
      editVerify: "document.querySelectorAll('.studio-drawer .slide-detail:not([inert]) input, .studio-drawer .slide-detail:not([inert]) textarea').length >= 2",
    },
    {
      file: "studio-plugins.png",
      entry: "Plugins",
      verify: "document.querySelector('.studio-drawer .studio-plugins')?.textContent?.includes('harness-kit')",
    },
    {
      file: "studio-jobs.png",
      entry: "Jobs",
      editFile: "studio-jobs-edit.png",
      editSelector: ".workers-pane .slide-list button.list-item:not(.has-problem)",
      afterOpen: async () => {
        const clickedEdit = await clickButtonByTextOrLabel(cdp, "Edit", ".studio-drawer .workers-pane .slide-detail");
        if (!clickedEdit) throw new Error("Could not click Edit button in WorkerView for studio-jobs-edit.png");
      },
      editVerify: "document.querySelectorAll('.studio-drawer .workers-pane .slide-detail:not([inert]) input, .studio-drawer .workers-pane .slide-detail:not([inert]) textarea').length >= 2",
    },
    {
      file: "studio-workflows.png",
      entry: "Workflows",
      editFile: "studio-workflows-edit.png",
      editSelector: ".slide-list .list-item button.row-open",
      editVerify: "Boolean(document.querySelector('.studio-drawer .flow-detail:not([inert]) .flow-canvas'))",
    },
    {
      file: "studio-sift.png",
      entry: "Self-Improve",
      prepare: async () => {
        await waitFor(cdp, "seeded SIFT run row", "document.querySelector('.studio-drawer .sift-pane .sift-run-row button.list-item')");
        await cdp.eval("document.querySelector('.studio-drawer .sift-pane .sift-run-row button.list-item').click()");
        await waitFor(
          cdp,
          "SIFT archive table and diff preview",
          "document.querySelectorAll('.studio-drawer .sift-nodes-table tbody tr').length >= 2 && Boolean(document.querySelector('.studio-drawer .sift-diff-section .diff, .studio-drawer .sift-diff-section pre, .studio-drawer .sift-diff-section table'))",
        );
        await sleep(300);
      },
    },
    {
      file: "studio-rules.png",
      entry: "Rules",
      editFile: "studio-rules-edit.png",
      editSelector: ".slide-list .list-item.rule-row button.row-open",
      editVerify: "document.querySelectorAll('.studio-drawer .slide-detail:not([inert]) input, .studio-drawer .slide-detail:not([inert]) textarea').length >= 2",
    },
    {
      file: "studio-guardrails.png",
      entry: "Guardrails",
      editFile: "studio-guardrails-edit.png",
      editSelector: ".slide-list .list-item.guardrail-row button.row-open",
      editVerify: "document.querySelectorAll('.studio-drawer .slide-detail:not([inert]) input, .studio-drawer .slide-detail:not([inert]) textarea, .studio-drawer .slide-detail:not([inert]) select, .studio-drawer .slide-detail:not([inert]) [role=\"switch\"]').length >= 1",
    },
    { file: "studio-secrets.png", entry: "Secrets" },
  ];

  const needStudio = studioShots.some((s) => wantedPair(s.file) || (s.editFile && wantedPair(s.editFile)));
  const needConnectors =
    wantedPair("connectors-list.png") ||
    wantedPair("connectors-postgres.png") ||
    wantedPair("connectors-tested.png") ||
    wantedPair("connectors-try.png") ||
    wantedPair("connectors-builder-done.png");

  if (!needStudio && !needConnectors) return;

  await openStudio(cdp);

  for (const s of studioShots) {
    const needList = wantedPair(s.file);
    const needEdit = Boolean(s.editFile && wantedPair(s.editFile));
    if (!needList && !needEdit) continue;

    await selectStudioEntry(cdp, s.entry, s.tab);
    if (s.prepare) await s.prepare();
    if (s.verify) await waitFor(cdp, `verify ${s.file}`, s.verify);

    let listShots = {};
    if (needList) {
      listShots = await capturePair(cdp, `${OUT_DESKTOP}/${s.file}`);
    } else if (needEdit) {
      // Capture in-memory reference light screenshot for byte-diff verification when --only targets edit only.
      await setTheme(cdp, { theme: "light", palette: "blitz" });
      const { data } = await cdp.send("Page.captureScreenshot", { format: "png" });
      listShots.light = Buffer.from(data, "base64");
    }

    if (needEdit) {
      await openStudioEditView(cdp, s);
      const editShots = await capturePair(cdp, `${OUT_DESKTOP}/${s.editFile}`);
      assertBuffersDiffer(`${s.file} vs ${s.editFile} (light)`, listShots.light, editShots.light);
      assertBuffersDiffer(`${s.file} vs ${s.editFile} (dark)`, listShots.dark, editShots.dark);
    }
  }

  if (needConnectors) {
    await selectStudioEntry(cdp, "Resources", "Connectors");
    await waitFor(cdp, "Connectors list", "document.querySelector('.studio-drawer .connectors-pane .slide-list button.row-open')");

    let listShots = {};
    if (wantedPair("connectors-list.png")) {
      listShots = await capturePair(cdp, `${OUT_DESKTOP}/connectors-list.png`);
    }

    const needPostgresFlow =
      wantedPair("connectors-postgres.png") ||
      wantedPair("connectors-tested.png") ||
      wantedPair("connectors-try.png") ||
      wantedPair("connectors-builder-done.png");

    if (needPostgresFlow) {
      const openedShop = await cdp.eval(`
        (() => {
          const btns = [...document.querySelectorAll('.studio-drawer .connectors-pane .slide-list button.row-open')];
          const shop = btns.find(b => (b.textContent || '').includes('shop')) || btns[0];
          if (!shop) return false;
          shop.click();
          return true;
        })()
      `);
      if (!openedShop) throw new Error("Could not open 'shop' Postgres connector");
      await waitFor(cdp, "Postgres connector form", "document.querySelector('.studio-drawer .connectors-pane.is-open .slide-detail:not([inert]) input')");
      await sleep(300);

      if (wantedPair("connectors-postgres.png")) {
        await cdp.eval("document.querySelector('.studio-drawer .connectors-pane .slide-detail')?.scrollTo(0, 0)");
        await sleep(150);
        const pgShots = await capturePair(cdp, `${OUT_DESKTOP}/connectors-postgres.png`);
        assertBuffersDiffer("connectors-list vs connectors-postgres (light)", listShots.light, pgShots.light);
        assertBuffersDiffer("connectors-list vs connectors-postgres (dark)", listShots.dark, pgShots.dark);
      }

      if (wantedPair("connectors-tested.png")) {
        await cdp.eval("document.querySelector('.studio-drawer .connectors-pane .rule-try')?.scrollIntoView({ block: 'center' })");
        await sleep(200);
        const clickedTest = await clickButtonByTextOrLabel(cdp, "Test", ".studio-drawer .connectors-pane .rule-try");
        if (!clickedTest) throw new Error("Could not click Test button on shop connector");
        await waitFor(cdp, "connector test outcome", "document.querySelector('.studio-drawer .connectors-pane .rule-try')?.textContent?.includes('db__shop_')");
        await sleep(250);
        await capturePair(cdp, `${OUT_DESKTOP}/connectors-tested.png`);
      }

      if (wantedPair("connectors-try.png")) {
        await cdp.eval("document.querySelector('.studio-drawer .connectors-pane .db-query')?.scrollIntoView({ block: 'center' })");
        await sleep(200);
        await setInputValue(cdp, '.studio-drawer .connectors-pane .db-query .db-param input[placeholder*="limit"], .studio-drawer .connectors-pane .db-query .db-param input:nth-of-type(3)', "10");
        const clickedTry = await clickButtonByTextOrLabel(cdp, "Try it", ".studio-drawer .connectors-pane .db-query");
        if (!clickedTry) throw new Error("Could not click Try it button on top_customers query");
        await waitFor(cdp, "query Try it result", "document.querySelector('.studio-drawer .connectors-pane .db-result')?.textContent?.includes('Ada Lovelace')");
        await sleep(250);
        await capturePair(cdp, `${OUT_DESKTOP}/connectors-try.png`);
      }

      if (wantedPair("connectors-builder-done.png")) {
        const openedBuilder = await clickButtonByTextOrLabel(cdp, "Write a query", ".studio-drawer .connectors-pane .slide-detail");
        if (!openedBuilder) throw new Error("Could not click Write a query button");
        await waitFor(cdp, "QueryBuilder dialog textarea", "document.querySelector('[role=\"dialog\"] textarea')");
        await setInputValue(cdp, '[role="dialog"] textarea', "Top customers who spent the most last month");
        const clickedWrite = await clickButtonByTextOrLabel(cdp, "Write it", "[role='dialog']");
        if (!clickedWrite) throw new Error("Could not click Write it in QueryBuilder dialog");
        await waitFor(cdp, "QueryBuilder drafted SQL", "Boolean(document.querySelector('[role=\"dialog\"] textarea.draft-text'))", 8000);
        await sleep(300);
        await capturePair(cdp, `${OUT_DESKTOP}/connectors-builder-done.png`, { allowDialog: true });
        await clickButtonByTextOrLabel(cdp, "Close", "[role='dialog']");
        await sleep(250);
      }
    }
  }

  await closeDrawerIfOpen(cdp);
}

async function captureWebPreviewShots(cdp, basePrefs) {
  const needPreview = wanted("desktop-web-preview.png");
  const needSave = wanted("desktop-save-web.png");
  if (!needPreview && !needSave) return;

  await navigateAndPrepare(cdp, withParams(BASE_URL, { shot: "webpreview", webpreview: true }), { ...basePrefs, files: true });
  await setTheme(cdp, { theme: "dark", palette: "blitz" });
  await ensureFilesShelfOpen(cdp);

  // Open a web preview tab via the menubar "Open web page…" button.
  const openedWeb = await clickButtonByTextOrLabel(cdp, "Open web page", "nav.menubar");
  if (!openedWeb) throw new Error("Could not click 'Open web page…' in menubar (is ?webpreview installed?)");
  await waitFor(cdp, "web preview address bar", "document.querySelector('.web-address')");

  // Navigate to http://localhost:3000/ and submit the address form.
  await setInputValue(cdp, ".web-address", "http://localhost:3000/");
  await cdp.eval(`
    (() => {
      const form = document.querySelector('.web-address-form');
      if (form) form.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }));
    })()
  `);
  await waitFor(
    cdp,
    "fake web preview overlay visible",
    "(() => { const el = document.querySelector('.fake-web-preview-overlay'); return Boolean(el && getComputedStyle(el).display !== 'none'); })()",
  );
  await sleep(350);

  // Attach the page and console errors to chat and populate the composer prompt.
  if (await clickButtonByTextOrLabel(cdp, "Add to chat", ".web-bar")) {
    await sleep(180);
    await clickButtonByTextOrLabel(cdp, "The page", "[role='menu'], .menu");
    await sleep(220);
  }
  if (await clickButtonByTextOrLabel(cdp, "Add to chat", ".web-bar")) {
    await sleep(180);
    await clickButtonByTextOrLabel(cdp, "Console errors", "[role='menu'], .menu");
    await sleep(220);
  }
  await setInputValue(cdp, '.composer textarea, textarea[aria-label="Message"]', "The cart shows $8.49 but the server charges $8.50. Why?");
  await sleep(250);

  if (needPreview) {
    await assertCleanView(cdp, "desktop-web-preview.png");
    await cdp.screenshot(`${OUT_ROOT}/desktop-web-preview.png`);
  }

  if (needSave) {
    const clickedSave = await clickButtonByTextOrLabel(cdp, "Save to workspace", ".web-bar");
    if (!clickedSave) throw new Error("Could not click 'Save to workspace' in web preview toolbar");
    await waitFor(cdp, "SaveWebDialog", "document.querySelector('[role=\"dialog\"] input[list]')");
    await setInputValue(cdp, '[role="dialog"] input[list]', "docs/web");
    await sleep(250);
    await assertCleanView(cdp, "desktop-save-web.png", { allowDialog: true });
    await cdp.screenshot(`${OUT_ROOT}/desktop-save-web.png`);
  }
}

function verifyDesktopDarkTwins() {
  if (!fs.existsSync(OUT_DESKTOP)) return;
  const pngs = fs.readdirSync(OUT_DESKTOP).filter((f) => f.endsWith(".png") && !f.endsWith("-dark.png"));
  const missing = pngs.filter((f) => !fs.existsSync(path.join(OUT_DESKTOP, f.replace(/\.png$/, "-dark.png"))));
  if (missing.length > 0) {
    throw new Error(`Missing -dark.png twins in ${OUT_DESKTOP}: ${missing.join(", ")}`);
  }
  console.log(`verified dark twins for all ${pngs.length} screenshots in ${OUT_DESKTOP}`);
}

async function main() {
  fs.mkdirSync(".agents/scratch", { recursive: true });
  const userDataDir = fs.mkdtempSync(".agents/scratch/blitz-shot-");
  const chrome = spawn(
    CHROME,
    [
      "--headless=new",
      "--disable-gpu",
      "--no-sandbox",
      `--remote-debugging-port=${CDP_PORT}`,
      `--user-data-dir=${userDataDir}`,
      `--window-size=${VIEWPORT.width},${VIEWPORT.height}`,
      "about:blank",
    ],
    { stdio: "ignore" },
  );

  const waitExit = new Promise((resolve) => chrome.once("exit", resolve));

  try {
    const wsUrl = await waitForCDP();
    const cdp = new CDP(wsUrl);
    await cdp.send("Page.enable");
    await cdp.send("Runtime.enable");
    await cdp.send("Emulation.setDeviceMetricsOverride", VIEWPORT);

    const initialPrefs = {
      theme: "dark",
      light_theme: "blitz",
      dark_theme: "blitz",
      transparency: "on",
      density: "comfortable",
      width: "full",
      advanced: true,
      files: true,
      active: "/home/me/shop",
      workspaces: [{ dir: "/home/me/shop", name: "Shop", open: true, last: Date.now() }],
    };

    await cdp.send("Page.addScriptToEvaluateOnNewDocument", {
      source: `localStorage.setItem(${JSON.stringify(DEV_PREFS_KEY)}, ${JSON.stringify(JSON.stringify(initialPrefs))});`,
    });

    // Ensure the app is loaded even if --only skips hero shots.
    const willRunHero =
      wantedPair("desktop.png", true) ||
      wanted("desktop-one-dark-pro.png") ||
      wanted("desktop-one-light.png") ||
      wanted("desktop-changes.png") ||
      wantedPair("desktop-scratches.png") ||
      wantedPair("desktop-reasoning.png");

    if (willRunHero) {
      await captureHeroAndDesktopShots(cdp, initialPrefs);
    } else if (
      !ONLY ||
      !["desktop-web-preview", "desktop-save-web"].some((k) => ONLY.includes(k))
    ) {
      await navigateAndPrepare(cdp, withParams(BASE_URL, { shot: "settings" }), initialPrefs);
    }

    await captureSettingsShots(cdp);
    await captureStudioAndConnectorShots(cdp);
    await captureWebPreviewShots(cdp, initialPrefs);

    if (!ONLY) {
      verifyDesktopDarkTwins();
    }

    cdp.close();
  } finally {
    chrome.kill("SIGTERM");
    await Promise.race([waitExit, sleep(2000)]);
    try {
      fs.rmSync(userDataDir, { recursive: true, force: true });
    } catch {}
  }
}

main().catch((err) => {
  console.error(err);
  process.exit(1);
});
