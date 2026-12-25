---
name: react
description: Write, test, and refactor React components and hooks in TypeScript cleanly (modular components/hooks, LSP AST navigation, local/derived state, WCAG accessibility, React Testing Library + userEvent + MSW)
tags: [react, typescript, frontend, testing-library, accessibility, development]
version: "2.2.0"
author: "Blitz"
category: development
agents: [conductor, architect, sentinel, arbiter]
trigger_phrases:
  - build a react component
  - change the react page
  - fix the front end
  - add a form in react
  - react hook
execution_hints:
  hitl_tier: TIER_1_AUTO_READ
scripts:
  - name: audit
    description: Analyze React/TSX files for oversized components, index keys, clickable divs, unsafe any, repeated literals (DRY), and test branching
    language: builtin
    entry_point: react.audit
---
# React Engineering, Accessibility & Testability

## 1. Look First (`lsp` AST & Existing UI System)

- Read `package.json` (React 18/19 version, framework: Vite/Next.js/Remix, state/query layer, Testing Library setup), `tsconfig.json`, and 2–3 sibling components. Never invent a new visual style; reuse the project's existing design-system primitives, layout conventions, icons, i18n helpers, and CSS/Tailwind tokens.
- **Navigate with `lsp` (`typescript-language-server`) first:** use `lsp` `outline` to inspect component/hook signatures and line ranges before reading large files; use `symbols` and `references` to find existing UI primitives, context providers, and custom hooks.
- Load progressive references via `read_skill_file`:
  - `references/components.md`: testable component/hook/reducer decomposition, effect elimination, accessible forms/dialogs, and rendering performance.
  - `references/testing.md`: `@testing-library/react`, `@testing-library/user-event`, `getByRole` query hierarchy, MSW network fakes, `it.each` state matrices, and `jest-axe` accessibility assertions.
  - (Activate `typescript` for shared `.ts` domain modules, and `playwright` for live browser verification and end-to-end specs.)

## 2. Design for Testability, State Hygiene & Accessibility

- **Testable separation (pure `.ts` + headless `use*.ts` + focused `.tsx`):** keep components under ~200–250 lines by extracting pure state transitions/selectors into plain `.ts` functions (unit-testable with zero DOM), stateful orchestration into custom `use*.ts` hooks, and rendering into small presentational components with strict typed props (never `any`).
- **Derived state & minimal effects:** keep state close to its consumer; compute filtered/sorted/derived values directly during render instead of syncing mirrored `useState` inside `useEffect`. Reserve `useEffect` strictly for synchronizing with external systems (DOM APIs, subscriptions, timers) with complete dependency arrays and deterministic cleanup.
- **Semantic HTML & WCAG AA accessibility:** use native interactive elements (`<button type="button">`, `<a href>`, `<label>`-associated inputs, `<dialog>`/ARIA landmarks — never clickable `<div>`s), stable domain IDs for list `key`s (never array index on dynamic lists), keyboard focus management (`Escape`, `Tab`, focus return), and light/dark contrast.

## 3. Test & Audit (Testing Library + `userEvent` + MSW)

- Test UI behavior the way a user and screen reader experience it: render with `@testing-library/react`, drive interactions via `await userEvent.setup().click(...)` / `.type(...)` / `.keyboard(...)`, query by accessible role and name (`getByRole`, `getByLabelText`, `findByRole`), mock APIs at the network edge with MSW (`msw`), and cover empty, loading, error, and populated states declaratively with `it.each` (zero `if`/`else` test loops). Read `references/testing.md`.
- Run `run_skill_script` (`skill: "react", script: "audit"`, optional `args: ["<dir>"]`) when authoring, reviewing, or refactoring React components.

## 4. Check It (SDLC & Visual Gates)

Before calling work done:
1. `tsc --noEmit` and `lsp` `diagnostics` pass with zero errors, and the linter/formatter is clean.
2. Component/hook unit tests pass in Vitest/Jest.
3. For visible UI changes, verify the running application (`browser` tool when available, checking `console` for zero runtime errors/warnings) across empty, loading, error, keyboard-navigation, and populated states.
