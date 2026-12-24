# Playwright Fixtures, State Isolation, Network Boundaries & Accessibility

## 1. Typed Custom Fixtures (`test.extend`) Over Shared `let` Globals

Replace mutable `let page; beforeEach(...)` boilerplate with composable, worker-isolated typed fixtures in `e2e/fixtures.ts` — including automatic zero-console-error and zero-uncaught-exception guards:

```ts
import { test as base, expect } from "@playwright/test";

export const test = base.extend<{ assertCleanConsole: void }>({
  assertCleanConsole: [
    async ({ page }, use) => {
      const errors: string[] = [];
      page.on("pageerror", (err) => errors.push(err.message));
      page.on("console", (msg) => {
        if (msg.type() === "error") errors.push(msg.text());
      });
      await use();
      expect(errors, "unexpected browser console/page errors").toEqual([]);
    },
    { auto: true },
  ],
});

export { expect };
```

## 2. Fast Authentication (`storageState`) & API Data Seeding

- **Authenticate once per run via a `setup` project:** perform UI or API sign-in in `e2e/auth.setup.ts`, save `await page.context().storageState({ path: "playwright/.auth/user.json" })`, and declare `dependencies: ["setup"]` + `use: { storageState: "playwright/.auth/user.json" }` on authenticated browser projects. (Keep `playwright/.auth/` in `.gitignore`!)
- **Seed test state through `request` (`APIRequestContext`), not slow UI clicks:** when testing "edit invoice", create the invoice via `await request.post("/api/invoices", { data: ... })` inside the test or fixture with a unique per-test slug (`testInfo.parallelIndex` / `crypto.randomUUID()`), then navigate directly to `/invoices/${id}` so parallel workers never collide.

## 3. Deterministic Network, Clock & Visual Controls

- **Third-party boundary stubbing (`page.route`):** test your real frontend + backend integration wherever possible, and use `await page.route("https://api.stripe.com/**", ...)` strictly to isolate external third-party SaaS dependencies, slow webhooks, or 500/429 failure-recovery states.
- **Coordinate async mutations without sleeps:** pair clicks that trigger background saves with `const respPromise = page.waitForResponse((r) => r.url().includes("/api/save") && r.request().method() === "POST"); await saveBtn.click(); await respPromise;` followed by a visible web-first `await expect(...)` assertion.
- **Deterministic clocks (`page.clock`):** freeze or fast-forward countdowns, session expiry banners, and polling intervals via `await page.clock.install({ time: new Date("2026-06-01T12:00:00Z") })` and `await page.clock.fastForward("05:00")` instead of waiting in real wall time.

## 4. Parameterized Flows, Page Objects & Accessibility Audits

- **Declarative parameterized E2E specs (zero `if`/`else` inside `test()`):** iterate a typed table at the outer `describe` scope so Playwright registers each case as an independent, parallelizable test title:

  ```ts
  for (const tc of [
    { role: "viewer", canDelete: false },
    { role: "admin", canDelete: true },
  ]) {
    test(`${tc.role} delete button visibility`, async ({ page }) => {
      await page.goto(`/projects/1?as=${tc.role}`);
      await expect(page.getByRole("button", { name: "Delete project" })).toBeVisible({ visible: tc.canDelete });
    });
  }
  ```

- **Thin, action-oriented Page Objects:** when 3+ specs drive a complex editor or checkout wizard, encapsulate locators and user actions (`await editor.rename("Draft 2")`), keeping `expect(...)` assertions inside the test body where intent stays explicit.
- **WCAG AA Accessibility Audits (`@axe-core/playwright`):** run `const results = await new AxeBuilder({ page }).analyze(); expect(results.violations).toEqual([]);` on key routes, dialogs, and both light and dark themes.
