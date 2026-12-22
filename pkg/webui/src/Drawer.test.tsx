/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */


import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import { Dialog } from "./controls";
import { Drawer } from "./Drawer";
import { setTranslator } from "./i18n";

// The app's words for the controls' keys, as an app hands them over.
setTranslator((key) => ({ "desktop.close": "Close" })[key] ?? key);

// What the views would show (not the page's own text).
const [settings, commit, body, foot] = ["Settings", "Commit", "body", "foot"];

describe("Drawer", () => {
  const html = renderToStaticMarkup(
    <Drawer title={settings} onClose={() => {}} footer={<span>{foot}</span>}>
      <p>{body}</p>
    </Drawer>,
  );

  it("is a region beside the page, not a modal", () => {
    expect(html).toContain('role="complementary"');
    expect(html).toContain('aria-label="Settings"');
    expect(html).not.toContain("aria-modal");
  });

  it("has a header with a close button, its body and footer", () => {
    expect(html).toMatch(/<header class="drawer-head">/);
    expect(html).toContain('aria-label="Close"');
    expect(html).toContain("<p>body</p>");
    expect(html).toContain("<footer><span>foot</span></footer>");
  });
});

describe("Drawer kept while closed", () => {
  it("stays mounted, hidden, with open false", () => {
    const html = renderToStaticMarkup(
      <Drawer title={settings} onClose={() => {}} open={false} style={{ height: 320 }}>
        <p>{body}</p>
      </Drawer>,
    );
    expect(html).toMatch(/<aside[^>]* hidden=""[^>]*style="height:320px"/);
    expect(html).toContain("<p>body</p>");
  });

  it("shows when open, whether Escape closes it or not", () => {
    const html = renderToStaticMarkup(
      <Drawer title={settings} onClose={() => {}} escapeCloses={false}>
        <p>{body}</p>
      </Drawer>,
    );
    expect(html).not.toMatch(/<aside[^>]* hidden=""/);
  });
});

describe("Drawer with its header below", () => {
  it("puts the header under the body, the title's place holding what it's given, named by its label", () => {
    const html = renderToStaticMarkup(
      <Drawer title={<span role="tablist">tabs</span>} label="Terminal" headBelow onClose={() => {}}>
        <p>{body}</p>
      </Drawer>,
    );
    expect(html).toContain('aria-label="Terminal"');
    expect(html).toMatch(/<p>body<\/p><\/div><header class="drawer-head below"><div class="drawer-title spacer"><span role="tablist">tabs<\/span><\/div>/);
    expect(html).not.toContain("<h2");
  });
});

describe("Dialog", () => {
  it("keeps the title bar dragging the window over its scrim", () => {
    const html = renderToStaticMarkup(
      <Dialog title={commit} onClose={() => {}}>
        <p>{body}</p>
      </Dialog>,
    );
    expect(html).toMatch(/<div class="scrim"><div class="scrim-drag drag-region" aria-hidden="true"><\/div>/);
    expect(html).toContain('aria-modal="true"');
  });
});
