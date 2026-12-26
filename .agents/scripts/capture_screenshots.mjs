/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

// Captures up-to-date desktop, Settings, and Studio screenshots from the Vite
// dev server running with the in-page fake service (?fake) via headless Chrome
// DevTools Protocol (no npm install required; uses Node 26 native WebSocket).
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
const CDP_PORT = 9333;
const DEV_PREFS_KEY = "blitz.desktop.prefs";

function argValue(flag) {
  const hit = process.argv.find((a) => a.startsWith(`${flag}=`));
  return hit ? hit.slice(flag.length + 1) : "";
}

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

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
      throw new Error(`Eval failed: ${res.exceptionDetails.text}`);
    }
    return res.result?.value;
  }

  async screenshot(outPath) {
    const { data } = await this.send("Page.captureScreenshot", { format: "png" });
    fs.mkdirSync(path.dirname(outPath), { recursive: true });
    fs.writeFileSync(outPath, Buffer.from(data, "base64"));
    console.log(`saved ${outPath}`);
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

function wanted(name) {
  return !ONLY || name.includes(ONLY);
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
  await sleep(250);
}

async function clickButtonByTextOrLabel(cdp, text, scopeSelector = "body") {
  const ok = await cdp.eval(`
    (() => {
      const root = document.querySelector(${JSON.stringify(scopeSelector)}) || document;
      const target = ${JSON.stringify(text)};
      const els = [...root.querySelectorAll('button, [role="tab"], [role="menuitem"]')];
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
      match.click();
      return true;
    })()
  `);
  await sleep(450);
  return ok;
}

async function closeDrawerIfOpen(cdp) {
  await cdp.eval(`
    (() => {
      const btn = document.querySelector('.drawer button[aria-label*="Close"], .drawer-head button[aria-label*="Close"], .drawer button[title*="Close"]');
      if (btn) btn.click();
      // Dismiss any snackbar toast so it doesn't cover the shot.
      const toastClose = document.querySelector('.snackbar button, .toast button');
      if (toastClose) toastClose.click();
    })()
  `);
  await sleep(300);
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
  await sleep(250);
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
  await sleep(350);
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
  if (!ok) throw new Error("Could not open Studio (no active workspace?)");
  await sleep(450);
}

async function selectSettingsEntry(cdp, entryLabel, subTabLabel) {
  await clickButtonByTextOrLabel(cdp, entryLabel, ".settings-drawer .settings-nav");
  await sleep(200);
  if (subTabLabel) {
    await clickButtonByTextOrLabel(cdp, subTabLabel, ".settings-drawer .settings-pane [role='tablist']");
  }
  await sleep(350);
}

async function selectStudioEntry(cdp, entryLabel, subTabLabel) {
  await clickButtonByTextOrLabel(cdp, entryLabel, ".studio-drawer .settings-nav");
  await sleep(250);
  if (subTabLabel) {
    await clickButtonByTextOrLabel(cdp, subTabLabel, ".studio-drawer .settings-pane [role='tablist']");
  }
  await sleep(400);
}

async function clickFirstItem(cdp, selector) {
  const ok = await cdp.eval(`
    (() => {
      const el = document.querySelector(${JSON.stringify(selector)});
      if (!el) return false;
      el.click();
      return true;
    })()
  `);
  await sleep(400);
  return ok;
}

async function openFileInTree(cdp, fileName) {
  // Expand folders if needed and click discount.go or README.md
  await cdp.eval(`
    (() => {
      const items = [...document.querySelectorAll('.tree button, .tree .list-item, .files button')];
      for (const name of ['internal', 'cart']) {
        const dir = items.find(el => (el.textContent || '').trim() === name);
        if (dir) dir.click();
      }
    })()
  `);
  await sleep(250);
  await cdp.eval(`
    (() => {
      const items = [...document.querySelectorAll('.tree button, .tree .list-item, .files button, .tree-row')];
      const f = items.find(el => (el.textContent || '').trim().includes(${JSON.stringify(fileName)}));
      if (f) f.click();
    })()
  `);
  await sleep(450);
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
      "--window-size=1440,900",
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
    await cdp.send("Emulation.setDeviceMetricsOverride", {
      width: 1440,
      height: 900,
      deviceScaleFactor: 1.25,
      mobile: false,
    });

    const initialPrefs = {
      theme: "dark",
      light_theme: "blitz",
      dark_theme: "blitz",
      transparency: "on",
      density: "comfortable",
      width: "full",
      advanced: true,
      active: "/home/me/shop",
      workspaces: [{ dir: "/home/me/shop", name: "Shop", open: true, last: Date.now() }],
    };

    await cdp.send("Page.addScriptToEvaluateOnNewDocument", {
      source: `localStorage.setItem(${JSON.stringify(DEV_PREFS_KEY)}, ${JSON.stringify(JSON.stringify(initialPrefs))});`,
    });

    await cdp.send("Page.navigate", { url: BASE_URL });
    await sleep(2200);

    // Dismiss the Project settings trust dialog if shown on the fake workspace.
    const dismissed = await clickButtonByTextOrLabel(cdp, "Trust", "[role='dialog'], .dialog, body");
    console.log("Dismissed trust dialog:", dismissed);
    await sleep(400);
    await cdp.eval(`
      (() => {
        document.querySelectorAll('.snackbar button, .toast button, [role="status"] button').forEach(b => b.click());
      })()
    `);
    await sleep(400);

    // Verify no modal dialog remains blocking the view.
    const blockingDialog = await cdp.eval(`document.querySelectorAll('[role="dialog"]').length`);
    console.log("Remaining dialogs:", blockingDialog);

    const info = await cdp.eval(`({
      title: document.title,
      menuButtons: [...document.querySelectorAll('nav.menubar button')].map(b => b.getAttribute('aria-label') || b.textContent.trim()),
      dataTheme: document.documentElement.dataset.theme,
    })`);
    console.log("Loaded app:", JSON.stringify(info));

    async function capturePair(basePath, useDarkPrimary = false) {
      if (useDarkPrimary) {
        if (wanted(basePath)) {
          await setTheme(cdp, { theme: "dark", palette: "blitz" });
          await cdp.screenshot(basePath);
        }
        const lightPath = basePath.replace(/\.png$/, "-light.png");
        if (wanted(lightPath)) {
          await setTheme(cdp, { theme: "light", palette: "blitz" });
          await cdp.screenshot(lightPath);
        }
      } else {
        if (wanted(basePath)) {
          await setTheme(cdp, { theme: "light", palette: "blitz" });
          await cdp.screenshot(basePath);
        }
        const darkPath = basePath.replace(/\.png$/, "-dark.png");
        if (wanted(darkPath)) {
          await setTheme(cdp, { theme: "dark", palette: "blitz" });
          await cdp.screenshot(darkPath);
        }
      }
    }

    // Open discount.go so the main desktop shots show code in the editor.
    await openFileInTree(cdp, "discount.go");

    // 1. Main desktop screenshots
    if (wanted("desktop.png") || wanted("desktop-light.png")) {
      await capturePair(`${OUT_ROOT}/desktop.png`, true);
    }

    if (wanted("desktop-changes.png")) {
      await setTheme(cdp, { theme: "dark", palette: "blitz" });
      await clickButtonByTextOrLabel(cdp, "Changes", "nav.menubar");
      await sleep(250);
      await clickButtonByTextOrLabel(cdp, "Session", "[role='menu']");
      await sleep(450);
      await cdp.screenshot(`${OUT_ROOT}/desktop-changes.png`);
      await closeDrawerIfOpen(cdp);
    }

    if (wanted("desktop-one-dark-pro.png")) {
      await setTheme(cdp, { theme: "dark", palette: "one-dark-pro" });
      await cdp.screenshot(`${OUT_ROOT}/desktop-one-dark-pro.png`);
    }
    if (wanted("desktop-one-light.png")) {
      await setTheme(cdp, { theme: "light", palette: "one-light" });
      await cdp.screenshot(`${OUT_ROOT}/desktop-one-light.png`);
    }
    await setTheme(cdp, { theme: "light", palette: "blitz" });

    // 2. Settings drawer screenshots
    const settingsShots = [
      { file: "settings-providers.png", entry: "AI Providers", tab: "Providers" },
      { file: "settings-appearance.png", entry: "Appearance" },
      { file: "settings-resources.png", entry: "Resources", tab: "Agents" },
      { file: "settings-permissions.png", entry: "Permissions", tab: "Permissions" },
      { file: "settings-jobs.png", entry: "Jobs" },
      { file: "settings-service.png", entry: "System", tab: "Service" },
      { file: "settings-mcp.png", entry: "Resources", tab: "Connectors" },
    ];

    if (settingsShots.some((s) => wanted(s.file) || wanted(s.file.replace(".png", "-dark.png")))) {
      await openSettings(cdp);
      for (const s of settingsShots) {
        if (!wanted(s.file) && !wanted(s.file.replace(".png", "-dark.png"))) continue;
        await selectSettingsEntry(cdp, s.entry, s.tab);
        await capturePair(`${OUT_DESKTOP}/${s.file}`);
      }
      await closeDrawerIfOpen(cdp);
    }

    // 3. Studio drawer screenshots (list + edit twins matching existing filenames)
    const studioShots = [
      { file: "studio-overview.png", entry: "Overview" },
      { file: "settings-workspace.png", entry: "Settings" },
      { file: "studio-agents.png", entry: "Resources", tab: "Agents", editFile: "studio-agents-edit.png" },
      { file: "studio-skills.png", entry: "Resources", tab: "Skills", editFile: "studio-skills-edit.png" },
      { file: "studio-evals.png", entry: "Resources", tab: "Evals", editFile: "studio-evals-edit.png" },
      { file: "studio-jobs.png", entry: "Jobs", editFile: "studio-jobs-edit.png" },
      { file: "studio-workflows.png", entry: "Workflows", editFile: "studio-workflows-edit.png" },
      { file: "studio-rules.png", entry: "Rules", editFile: "studio-rules-edit.png" },
      { file: "studio-guardrails.png", entry: "Guardrails", editFile: "studio-guardrails-edit.png" },
      { file: "studio-secrets.png", entry: "Secrets" },
      { file: "connectors-list.png", entry: "Resources", tab: "Connectors" },
    ];

    if (studioShots.some((s) => wanted(s.file) || wanted(s.file.replace(".png", "-dark.png")) || (s.editFile && (wanted(s.editFile) || wanted(s.editFile.replace(".png", "-dark.png")))))) {
      await openStudio(cdp);
      for (const s of studioShots) {
        const needList = wanted(s.file) || wanted(s.file.replace(".png", "-dark.png"));
        const needEdit = s.editFile && (wanted(s.editFile) || wanted(s.editFile.replace(".png", "-dark.png")));
        if (!needList && !needEdit) continue;
        await selectStudioEntry(cdp, s.entry, s.tab);
        if (needList) {
          await capturePair(`${OUT_DESKTOP}/${s.file}`);
        }
        if (needEdit) {
          const clicked = await cdp.eval(`
            (() => {
              const pane = document.querySelector('.studio-drawer .settings-pane');
              if (!pane) return false;
              const items = [...pane.querySelectorAll('button.list-item, .list > button, .item-row, .card-row, table tbody tr, .row-click')];
              const pick = items.find(el => {
                const txt = (el.textContent || '').trim();
                return txt && !txt.startsWith('half-done') && !el.closest('[role="tablist"]') && !el.closest('.side-head');
              }) || items.find(el => !el.closest('[role="tablist"]'));
              if (!pick) return false;
              pick.click();
              return true;
            })()
          `);
          if (clicked) {
            await sleep(500);
            await capturePair(`${OUT_DESKTOP}/${s.editFile}`);
          } else {
            console.log(`skip edit ${s.editFile}: no selectable list item`);
          }
        }
      }
      await closeDrawerIfOpen(cdp);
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
