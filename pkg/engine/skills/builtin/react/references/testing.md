# React Testing Best Practices (`@testing-library/react` + Vitest / Jest)

## 1. User-Centric Query Hierarchy & Realistic Interactions

- **Query the accessibility tree the way a user or screen reader finds elements:**
  1. `screen.getByRole("button", { name: /save changes/i })` (first choice for buttons, links, headings, textboxes, checkboxes, tabs, dialogs, alerts, status banners)
  2. `screen.getByLabelText("Workspace name")` (form fields)
  3. `screen.getByPlaceholderText(...)` / `screen.getByText(...)` (static copy)
  4. `screen.getByTestId(...)` **only** as an escape hatch for canvas/chart/code-editor containers without semantic roles — never query by `.querySelector(".css-class")`.
- **Choose the right query variant for timing & absence:**
  - `getBy*`: element is synchronously present now.
  - `await screen.findBy*`: element appears asynchronously after an RPC/fetch/transition (replaces manual `waitFor` loops).
  - `screen.queryBy*`: **strictly** for asserting an element is *not* rendered (`expect(screen.queryByRole("dialog")).not.toBeInTheDocument()`).
- **Always instantiate `userEvent.setup()`:**

  ```tsx
  const user = userEvent.setup();
  renderWithProviders(<InviteForm />);

  await user.type(screen.getByLabelText("Email"), "ana@example.com");
  await user.click(screen.getByRole("button", { name: "Send invite" }));

  expect(await screen.findByRole("status")).toHaveTextContent("Invitation sent");
  ```

  Prefer `userEvent` over `fireEvent` because `userEvent` dispatches realistic focus, pointer, keyboard (`await user.keyboard("{Escape}")`, `{Tab}`), and disabled-element checks. Reserve `fireEvent` strictly for synthetic DOM events `userEvent` does not simulate (e.g. `scroll`, custom drag/resize events).

## 2. Declarative State Matrices (Zero Brute-Force Branching)

- Verify every component across its four core visual states (**empty**, **loading**, **error**, **populated**) using `it.each` tables with zero `if`/`else` branching inside test bodies (passing `react.audit` `test-branching`):

  ```tsx
  it.each([
    { name: "empty state", items: [], error: undefined, wantRole: "status", wantText: "No connectors configured" },
    { name: "error banner", items: [], error: "Connection refused", wantRole: "alert", wantText: "Connection refused" },
  ])("renders $name", ({ items, error, wantRole, wantText }) => {
    render(<ConnectorList items={items} error={error} />);
    expect(screen.getByRole(wantRole)).toHaveTextContent(wantText);
  });
  ```

- Assert semantic DOM matchers (`@testing-library/jest-dom`: `toBeVisible()`, `toBeDisabled()`, `toHaveAccessibleName()`, `toHaveAttribute("aria-expanded", "true")`, `toHaveFocus()`) — never inspect internal React hook state or component instances.

## 3. Clean Harness Helpers, Boundary Mocking & Accessibility Checks

- **`renderWithProviders` helper:** centralize router, theme, i18n, and query-client boilerplate (with `retry: false` on test `QueryClient`s so error states settle immediately) in one reusable `renderWithProviders(ui, options)` helper.
- **Mock at the network/RPC boundary, not child components:**
  - Use MSW (`msw/node`) or typed Connect/RPC client fakes injected via context/props rather than `vi.mock("./ChildComponent")`, which hides broken prop contracts and accessibility regressions in children.
  - Test custom hooks through a real consuming component whenever possible; use `renderHook` from `@testing-library/react` only for reusable headless library hooks.
- **Automated accessibility & console discipline:** fail tests on unexpected `console.error` / React key/act warnings, verify keyboard-only navigation (`Tab`, `Enter`, `Space`, `Escape`), and run `axe` (`vitest-axe` / `jest-axe` `expect(await axe(container)).toHaveNoViolations()`) on dialogs, forms, and menus.
