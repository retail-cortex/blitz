/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

// Modal dialogs and transient top-center snackbars.
import { createContext, useCallback, useContext, useEffect, useRef, useState, type ReactNode, type RefObject } from "react";
import { mdiClose } from "@mdi/js";
import { Button, Icon, IconButton } from "./buttons";
import { t } from "./i18n";

/** The elements Tab reaches inside el, in order. */
function focusables(el: HTMLElement): HTMLElement[] {
  return [...el.querySelectorAll<HTMLElement>('a[href], button, input, select, textarea, [tabindex]:not([tabindex="-1"])')].filter(
    (x) => !x.hasAttribute("disabled") && x.tabIndex >= 0 && x.getClientRects().length > 0,
  );
}

/**
 * What a modal layer does (a dialog, a palette: ref, marked aria-modal):
 * only the topmost answers keys; Escape closes it unless something inside
 * used the key; Tab and Shift+Tab move through everything inside it,
 * buttons too (WebKit skips them by default), and stay inside (an editor
 * may keep Tab); it focuses what asks for it ([data-autofocus]), else its
 * first field, else itself, and gives the focus back when it closes.
 */
export function useModal(ref: RefObject<HTMLElement | null>, onClose: () => void) {
  const closeRef = useRef(onClose);
  closeRef.current = onClose;
  useEffect(() => {
    const top = () => {
      const all = document.querySelectorAll('[aria-modal="true"]');
      return all[all.length - 1] === ref.current;
    };
    const key = (e: KeyboardEvent) => {
      if (!top() || !ref.current) return;
      if (e.key === "Escape" && !e.defaultPrevented) closeRef.current();
      if (e.key === "Tab" && !e.defaultPrevented) {
        const items = focusables(ref.current);
        if (!items.length) return;
        e.preventDefault();
        const at = items.indexOf(document.activeElement as HTMLElement);
        const next = at < 0 ? (e.shiftKey ? items.length - 1 : 0) : (at + (e.shiftKey ? -1 : 1) + items.length) % items.length;
        items[next].focus();
      }
    };
    document.addEventListener("keydown", key);
    const before = document.activeElement as HTMLElement | null;
    const first = ref.current?.querySelector<HTMLElement>("[data-autofocus]") ?? ref.current?.querySelector<HTMLElement>("input, textarea, select, [autofocus]");
    (first ?? ref.current)?.focus();
    return () => {
      document.removeEventListener("keydown", key);
      if (before?.isConnected) before.focus({ preventScroll: true });
    };
  }, [ref]);
}

/**
 * A modal dialog, for a short form or a question. Escape or its own
 * buttons close it, never a click beside it: a click meant for the window
 * (moving it by the title bar, which still drags over the scrim) mustn't
 * lose what's in it. What's browsed for a while opens in a Drawer.
 */
export function Dialog({
  title,
  icon,
  onClose,
  footer,
  wide,
  large,
  className = "",
  headerActions,
  closeButton,
  children,
}: {
  title: ReactNode;
  icon?: string;
  onClose: () => void;
  footer?: ReactNode;
  wide?: boolean;
  /** Most of the window (Settings). */
  large?: boolean;
  /** A class for the dialog (what's in it, laid out its own way). */
  className?: string;
  /** Beside the title, at the right (a chip, buttons). */
  headerActions?: ReactNode;
  /** A close button at the header's right: for dialogs that are views. */
  closeButton?: boolean;
  children: ReactNode;
}) {
  const ref = useRef<HTMLDivElement>(null);
  useModal(ref, onClose);
  return (
    <div className="scrim">
      <div className="scrim-drag drag-region" aria-hidden />
      <div className={`dialog ${wide ? "wide" : ""} ${large ? "large" : ""} ${className}`} role="dialog" aria-modal="true" tabIndex={-1} ref={ref}>
        <header>
          {icon && <Icon path={icon} size="lg" className="muted" />}
          <h2 className="t-headline spacer">{title}</h2>
          {headerActions}
          {closeButton && <IconButton icon={mdiClose} label={t("desktop.close")} onClick={onClose} />}
        </header>
        <div className="body">{children}</div>
        {footer && <footer>{footer}</footer>}
      </div>
    </div>
  );
}

type Snack = { id: number; text: string; top?: number; action?: { label: string; run: () => void }; error?: boolean };
const SnackContext = createContext<(text: string, opts?: { action?: Snack["action"]; error?: boolean }) => void>(() => {});

/** The headers a snackbar mustn't cover: the top bar, and the panes'
 *  tab strips and toolbars under it. */
const snackClear = ".topbar, .editor-tabs, .editor-head, .files-head, .side-head, .panel-head, .drawer-head";

/** Where a snackbar goes: just below the top bar and the pane headers
 *  under it (the window's middle 640 px, the snackbar's widest), wherever
 *  a banner has pushed them, or undefined to leave it to the stylesheet. */
export function snackTop(
  doc: Pick<Document, "querySelectorAll"> | undefined = globalThis.document,
  width: number = globalThis.innerWidth ?? 0,
): number | undefined {
  const left = width / 2 - 320;
  const right = width / 2 + 320;
  let bottom: number | undefined;
  for (const el of doc?.querySelectorAll(snackClear) ?? []) {
    const r = el.getBoundingClientRect();
    if (r.height === 0 || r.right <= left || r.left >= right) continue;
    bottom = Math.max(bottom ?? 0, r.bottom);
  }
  return bottom === undefined ? undefined : Math.round(bottom) + 8;
}

function SnackToast({ snack, dismiss }: { snack: Snack; dismiss: () => void }) {
  const runAction = () => {
    snack.action?.run();
    dismiss();
  };
  return (
    <div className="snackbar" role="status" style={snack.top === undefined ? undefined : { top: snack.top }}>
      <span className="spacer">{snack.text}</span>
      {snack.action && <Button onClick={runAction}>{snack.action.label}</Button>}
      <IconButton icon={mdiClose} label={t("desktop.dismiss")} small onClick={dismiss} />
    </div>
  );
}

/** Shows short messages at the top center of the window, below the top bar
 *  and the pane headers, one at a time. */
export function SnackbarProvider({ children }: { children: ReactNode }) {
  const [snack, setSnack] = useState<Snack | null>(null);
  const next = useRef(0);
  const show = useCallback((text: string, opts?: { action?: Snack["action"]; error?: boolean }) => {
    setSnack({ id: ++next.current, text, top: snackTop(), ...opts });
  }, []);
  const dismiss = useCallback(() => setSnack(null), []);
  useEffect(() => {
    if (!snack) return;
    const timer = setTimeout(() => setSnack((s) => (s?.id === snack.id ? null : s)), snack.error ? 8000 : 4000);
    return () => clearTimeout(timer);
  }, [snack]);
  return (
    <SnackContext.Provider value={show}>
      {children}
      {snack && <SnackToast snack={snack} dismiss={dismiss} />}
    </SnackContext.Provider>
  );
}

/** Shows a short message at the top of the window (inside SnackbarProvider). */
export const useSnackbar = () => useContext(SnackContext);
