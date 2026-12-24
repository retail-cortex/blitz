# React Component Architecture, State Hygiene & Accessibility

## 1. Testable Decomposition (Pure Logic -> Hooks -> Presentational Views)

- **Keep component files under ~200–250 lines:** when a component mixes data fetching, complex validation, keyboard handling, and a deep JSX tree, split along three clean seams:
  1. **Pure `.ts` domain helpers & reducers:** validation, sorting, filtering, formatting, and `(state, action) => nextState` reducer transitions — fast, deterministic unit tests without JSDOM.
  2. **Focused custom hooks (`useOrderEditor.ts`):** coordinate async mutations, timers, or subscriptions and return a typed view-model + action callbacks.
  3. **Presentational `.tsx` components:** pure props-in, JSX-out views that are trivial to render across every UI state (`empty`, `loading`, `error`, `ready`) in Testing Library.
- **Reuse design-system primitives & DRY tokens:** compose the repository's existing buttons, dialogs, inputs, badges, i18n catalogs, and theme variables rather than duplicating ad-hoc markup or long inline class/style strings.
- **Strict, explicit props:** type props with named `interface`s (`readonly` collections, discriminated union variants when modes are mutually exclusive, `React.ReactNode` for slots; never `any`).

## 2. State Locality & Eliminating Redundant `useEffect`

- **Derive during render:** never copy props into `useState` or run `useEffect(() => setFiltered(items.filter(...)), [items, query])` — compute `const filtered = filterItems(items, query)` directly during render (wrapping in `useMemo` only when profiling shows an expensive calculation).
- **Reset state via `key`, not effects:** when switching the active entity (`<AgentForm key={agent.id} agent={agent} />`), let React reset subtree state cleanly via `key` rather than resetting fields inside `useEffect`.
- **Event handlers own user-triggered side effects:** trigger analytics, saves, notifications, and navigation inside the click/submit handler that caused them, not indirectly through state-flag `useEffect` chains.
- **External synchronization effects:** when `useEffect` is genuinely needed (DOM `ResizeObserver`, WebSocket/RPC stream, `window` key listener, timer), thread `AbortController` or unsubscribe in the returned cleanup function and satisfy exhaustive-deps without eslint-disable suppressions.

## 3. Lists, Forms, Accessibility (WCAG AA) & Performance

- **Stable keys:** always key dynamic, filterable, or reorderable lists by a stable domain identifier (`item.id`), never array index (`key={i}` causes subtle input/selection state corruption).
- **Resilient forms:** associate every control with an explicit `<label htmlFor={id}>` (`useId()`), disable or guard duplicate submissions while pending, link inline validation messages via `aria-describedby` + `aria-invalid`, and preserve user input on recoverable server errors.
- **Keyboard & assistive-tech semantics:**
  - Use `<button type="button">` for actions and `<a href="...">` for navigation — never `<div onClick={...}>` or `<span onClick={...}>`.
  - Provide accessible names (`aria-label` on icon-only buttons, meaningful `alt` on informative images, `alt=""` on decorative icons).
  - Manage focus explicitly when opening/closing modals, drawers, or comboboxes, and announce async status/errors with `role="status"` / `role="alert"`.
- **Measure before memoizing:** virtualize large 500+ row lists/tables, lazy-load heavy routes/editors (`React.lazy` + `<Suspense>`), and profile before sprinkling `useCallback`/`React.memo` everywhere.
