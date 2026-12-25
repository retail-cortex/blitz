/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

// Visual 3-slot horizontal strip for arranging the workspace frames
// (Files, Content, Chat) in Settings › Appearance › Layout & Reading
// (Implements: DESK-14).
import { useRef, useState } from "react";
import {
  mdiChevronLeft,
  mdiChevronRight,
  mdiCodeBraces,
  mdiFileTreeOutline,
  mdiMessageTextOutline,
  mdiRestore,
} from "@mdi/js";
import { Button, Icon, IconButton } from "@blitz/webui";
import { t } from "./i18n";
import { DEFAULT_PANE_ORDER, isDefaultPaneOrder, movePane, type PaneId, type PaneOrder } from "./paneLayout";

function paneIcon(pane: PaneId): string {
  switch (pane) {
    case "files":
      return mdiFileTreeOutline;
    case "content":
      return mdiCodeBraces;
    case "chat":
      return mdiMessageTextOutline;
  }
}

function paneName(pane: PaneId): string {
  switch (pane) {
    case "files":
      return t("desktop.settings.pane_order.files");
    case "content":
      return t("desktop.settings.pane_order.content");
    case "chat":
      return t("desktop.settings.pane_order.chat");
  }
}

interface SlotProps {
  pane: PaneId;
  index: number;
  count: number;
  isDragging: boolean;
  isDropTarget: boolean;
  slotRef: (el: HTMLDivElement | null) => void;
  onMove: (from: number, to: number, refocus?: boolean) => void;
  onDragStart: (index: number) => void;
  onDragHover: (index: number | null) => void;
  onDropAt: (index: number, rawData: string) => void;
  onDragEnd: () => void;
}

function PaneOrderSlot({ pane, index, count, isDragging, isDropTarget, slotRef, onMove, onDragStart, onDragHover, onDropAt, onDragEnd }: SlotProps) {
  const name = paneName(pane);
  const slotClass = ["pane-order-slot", pane === "content" ? "pane-order-flex" : "", isDragging ? "dragging" : "", isDropTarget ? "drop-target" : ""]
    .filter(Boolean)
    .join(" ");

  const handleKeyDown = (e: React.KeyboardEvent<HTMLDivElement>) => {
    if (e.target !== e.currentTarget) return;
    if (e.key === "ArrowLeft" && index > 0) {
      e.preventDefault();
      onMove(index, index - 1, true);
    } else if (e.key === "ArrowRight" && index < count - 1) {
      e.preventDefault();
      onMove(index, index + 1, true);
    }
  };

  return (
    <div
      ref={slotRef}
      role="listitem"
      tabIndex={0}
      draggable
      data-pane={pane}
      className={slotClass}
      aria-label={t("desktop.settings.pane_order.slot_hint", { pane: name })}
      onKeyDown={handleKeyDown}
      onDragStart={(e) => {
        onDragStart(index);
        e.dataTransfer?.setData("text/plain", String(index));
        if (e.dataTransfer) e.dataTransfer.effectAllowed = "move";
      }}
      onDragOver={(e) => {
        e.preventDefault();
        if (e.dataTransfer) e.dataTransfer.dropEffect = "move";
        onDragHover(index);
      }}
      onDragLeave={(e) => {
        if (!e.currentTarget.contains(e.relatedTarget as Node | null)) onDragHover(null);
      }}
      onDrop={(e) => {
        e.preventDefault();
        onDropAt(index, e.dataTransfer?.getData("text/plain") ?? "");
      }}
      onDragEnd={onDragEnd}
    >
      <div className="pane-order-slot-head">
        <Icon path={paneIcon(pane)} size="sm" />
        <span className="t-label pane-order-slot-name">{name}</span>
      </div>
      <div className="pane-order-slot-actions">
        <IconButton
          icon={mdiChevronLeft}
          small
          label={t("desktop.settings.pane_order.move_left", { pane: name })}
          disabled={index === 0}
          onClick={() => onMove(index, index - 1)}
        />
        <IconButton
          icon={mdiChevronRight}
          small
          label={t("desktop.settings.pane_order.move_right", { pane: name })}
          disabled={index === count - 1}
          onClick={() => onMove(index, index + 1)}
        />
      </div>
    </div>
  );
}

/**
 * Interactive 3-slot horizontal strip allowing users to arrange the Files,
 * Content, and Chat frames left-to-right via drag-and-drop, arrow buttons, or
 * keyboard arrow keys, with a Reset action when non-default (Implements: DESK-14).
 */
export function PaneOrderControl({
  value,
  onChange,
}: {
  value: PaneOrder;
  onChange: (next: PaneOrder) => void;
}) {
  const [dragIndex, setDragIndex] = useState<number | null>(null);
  const [dropIndex, setDropIndex] = useState<number | null>(null);
  const slotRefs = useRef<(HTMLDivElement | null)[]>([]);

  const move = (from: number, to: number, refocus = false) => {
    const next = movePane(value, from, to);
    if (next === value) return;
    onChange(next);
    if (refocus) requestAnimationFrame(() => slotRefs.current[to]?.focus());
  };

  const handleDropAt = (index: number, rawData: string) => {
    const parsed = rawData !== "" ? Number(rawData) : Number.NaN;
    const from = dragIndex !== null ? dragIndex : parsed;
    setDragIndex(null);
    setDropIndex(null);
    if (Number.isInteger(from) && from !== index) move(from, index);
  };

  return (
    <div className="pane-order-control">
      <div className="pane-order-strip" role="list" aria-label={t("desktop.settings.pane_order.strip")}>
        {value.map((pane, index) => (
          <PaneOrderSlot
            key={pane}
            pane={pane}
            index={index}
            count={value.length}
            isDragging={dragIndex === index}
            isDropTarget={dropIndex === index && dragIndex !== null && dragIndex !== index}
            slotRef={(el) => {
              slotRefs.current[index] = el;
            }}
            onMove={move}
            onDragStart={setDragIndex}
            onDragHover={(idx) => setDropIndex((cur) => (idx === null ? (cur === index ? null : cur) : idx))}
            onDropAt={handleDropAt}
            onDragEnd={() => {
              setDragIndex(null);
              setDropIndex(null);
            }}
          />
        ))}
      </div>
      {!isDefaultPaneOrder(value) && (
        <div className="pane-order-footer">
          <Button variant="text" small icon={mdiRestore} onClick={() => onChange([...DEFAULT_PANE_ORDER] as PaneOrder)}>
            {t("desktop.settings.pane_order.reset")}
          </Button>
        </div>
      )}
    </div>
  );
}
