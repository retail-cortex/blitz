/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

// The drawer: the views (Settings, Docs, Changes, History, an agent,
// Workers, the inbox, Licenses) slide down from under the top menu as a
// sheet over the window's middle (the Files shelf, the editor, the chat
// and the pinned input) to the status bar. The title bar stays: its menus
// work and it moves the window. Only its ✕ or Escape (with the focus in it) closes it.
import { createContext, useCallback, useContext, useEffect, useLayoutEffect, useMemo, useRef, useState, type CSSProperties, type ReactNode, type RefObject } from "react";
import { createPortal } from "react-dom";
import { mdiClose, mdiUndoVariant } from "@mdi/js";
import { t } from "./i18n";
import { Button, Icon, IconButton } from "./buttons";
import { Dialog } from "./dialog";
import { DrawerClaims, type Ask, type Claim } from "./drawerClaims";

interface DrawerState {
  slot: HTMLElement | null;
  current: number | null;
  claim: (c: Claim) => () => void;
  requestClose: (c: Claim) => void;
}

const DrawerContext = createContext<DrawerState | null>(null);
const DrawerSlotContext = createContext<(el: HTMLElement | null) => void>(() => {});

function DiscardDialog({ pending, clear }: { pending: Ask; clear: () => void }) {
  const keep = () => {
    pending.keep();
    clear();
  };
  const discard = () => {
    pending.discard();
    clear();
  };
  return createPortal(
    <Dialog
      title={t("desktop.agents.discard_title")}
      icon={mdiUndoVariant}
      onClose={keep}
      footer={
        <>
          <Button onClick={keep}>{t("desktop.cancel")}</Button>
          <Button variant="filled" danger onClick={discard}>
            {t("desktop.agents.discard")}
          </Button>
        </>
      }
    >
      <p>{t("desktop.agents.discard_body", { name: pending.name })}</p>
    </Dialog>,
    document.body,
  );
}

/**
 * Holds the window's one drawer: a drawer that opens closes the one that
 * was open (asking first when it has unsaved changes).
 */
export function DrawerProvider({ children }: { children: ReactNode }) {
  const [slot, setSlot] = useState<HTMLElement | null>(null);
  const [current, setCurrent] = useState<number | null>(null);
  const [pending, setPending] = useState<Ask | null>(null);
  const [claims] = useState(() => new DrawerClaims(setCurrent, setPending));
  const claim = useCallback((c: Claim) => claims.claim(c), [claims]);
  const requestClose = useCallback((c: Claim) => claims.requestClose(c), [claims]);
  const value = useMemo<DrawerState>(() => ({ slot, current, claim, requestClose }), [slot, current, claim, requestClose]);
  const clear = useCallback(() => setPending(null), []);
  return (
    <DrawerContext.Provider value={value}>
      <DrawerSlotContext.Provider value={setSlot}>{children}</DrawerSlotContext.Provider>
      {pending && <DiscardDialog pending={pending} clear={clear} />}
    </DrawerContext.Provider>
  );
}

/** The frame the drawer slides down in: the main area under the title bar. */
export function DrawerSlot() {
  const set = useContext(DrawerSlotContext);
  return <div className="drawer-slot" ref={set} />;
}

/** Escape closes the drawer when focus is inside and no modal or completion menu is open. */
function useDrawerEscape(ref: RefObject<HTMLElement | null>, enabled: boolean, close: () => void) {
  useEffect(() => {
    const el = ref.current;
    if (!el || !enabled) return;
    const key = (e: KeyboardEvent) => {
      if (e.key !== "Escape" || e.defaultPrevented || document.querySelector('[aria-modal="true"]')) return;
      if ((e.target as HTMLElement | null)?.closest?.(".suggest-field")?.querySelector(".command-menu")) return;
      e.preventDefault();
      close();
    };
    el.addEventListener("keydown", key);
    return () => el.removeEventListener("keydown", key);
  }, [ref, enabled, close]);
}

/** Moves focus into the drawer when shown and restores it when hidden. */
function useDrawerFocus(ref: RefObject<HTMLElement | null>, shown: boolean) {
  useEffect(() => {
    if (!shown) return;
    const before = document.activeElement as HTMLElement | null;
    const el = ref.current;
    const first = el?.querySelector<HTMLElement>("[data-autofocus]") ?? el?.querySelector<HTMLElement>("input, textarea, select, [autofocus]");
    (first ?? el)?.focus({ preventScroll: true });
    return () => {
      if (before?.isConnected && (!document.activeElement || document.activeElement === document.body || el?.contains(document.activeElement))) {
        before.focus({ preventScroll: true });
      }
    };
  }, [ref, shown]);
}

function DrawerHeader({
  title,
  icon,
  headerActions,
  headBelow,
  onClose,
}: {
  title: ReactNode;
  icon?: string;
  headerActions?: ReactNode;
  headBelow: boolean;
  onClose: () => void;
}) {
  return (
    <header className={headBelow ? "drawer-head below" : "drawer-head"}>
      {icon && <Icon path={icon} className="muted" />}
      {typeof title === "string" ? <h2 className="t-title spacer">{title}</h2> : <div className="drawer-title spacer">{title}</div>}
      {headerActions}
      <IconButton icon={mdiClose} label={t("desktop.close")} onClick={onClose} />
    </header>
  );
}

interface DrawerProps {
  /** Its title, or what stands in the header in its place (a terminal's tabs). */
  title: ReactNode;
  icon?: string;
  onClose: () => void;
  footer?: ReactNode;
  /** Beside the title, before ✕ (a chip, buttons). */
  headerActions?: ReactNode;
  /** A class for the drawer (what's in it, laid out its own way). */
  className?: string;
  /** Unsaved changes: closing asks first. */
  dirty?: boolean;
  /** Bumped to close it from outside (its menu button again), as its ✕ does: asking first when dirty. */
  closeRequest?: number;
  /** Whether it's shown: false keeps it mounted and hidden, not holding the drawer. */
  open?: boolean;
  /** Whether Escape closes it (not where Escape is the content's, as in a terminal). */
  escapeCloses?: boolean;
  /** The header under the body, not over it (a terminal's: the shell's lines start at the top). */
  headBelow?: boolean;
  /** Its name for the accessibility tree, when the title isn't text. */
  label?: string;
  /** Its own size (a height the user dragged it to). */
  style?: CSSProperties;
  children: ReactNode;
}

let nextId = 0;

/**
 * A view in the drawer: the counterpart of Dialog for what's browsed or
 * edited for a while, with the window's whole middle to lay it out. ✕ or
 * Escape, with the focus inside it and no dialog over it, closes it. A drawer with unsaved changes (dirty) asks before it closes,
 * or before another drawer takes its place. One that keeps what it shows
 * alive while closed (a terminal's) stays mounted, hidden, with open
 * false, and holds the drawer only while open.
 */
export function Drawer({
  title,
  icon,
  onClose,
  footer,
  headerActions,
  className = "",
  dirty = false,
  closeRequest = 0,
  open = true,
  escapeCloses = true,
  headBelow = false,
  label,
  style,
  children,
}: DrawerProps) {
  const host = useContext(DrawerContext);
  const ref = useRef<HTMLElement>(null);
  const [id] = useState(() => ++nextId);
  const name = label ?? (typeof title === "string" ? title : undefined);
  const live = useRef({ onClose, dirty, name });
  live.current = { onClose, dirty, name };
  const me = useMemo<Claim>(
    () => ({ id, close: () => live.current.onClose(), dirty: () => live.current.dirty, name: () => live.current.name ?? "" }),
    [id],
  );
  const claim = host?.claim;
  useLayoutEffect(() => (open ? claim?.(me) : undefined), [claim, me, open]);
  const close = useCallback(() => (host ? host.requestClose(me) : me.close()), [host, me]);
  const shown = open && (!host || host.current === id);
  const closeAsked = useRef(closeRequest);
  useEffect(() => {
    if (closeRequest === closeAsked.current) return;
    closeAsked.current = closeRequest;
    close();
  }, [closeRequest, close]);
  useDrawerEscape(ref, shown && escapeCloses, close);
  useDrawerFocus(ref, shown);

  if (host && !host.slot) return null;
  const head = <DrawerHeader title={title} icon={icon} headerActions={headerActions} headBelow={headBelow} onClose={close} />;
  const drawer = (
    <aside ref={ref} className={`drawer ${className}`} hidden={!shown} style={style} role="complementary" aria-label={name} tabIndex={-1}>
      {!headBelow && head}
      <div className="body">{children}</div>
      {headBelow && head}
      {footer && <footer>{footer}</footer>}
    </aside>
  );
  return host ? createPortal(drawer, host.slot!) : drawer;
}
