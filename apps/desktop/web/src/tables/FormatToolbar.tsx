/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import { mdiFormatAlignCenter, mdiFormatAlignLeft, mdiFormatAlignRight, mdiFormatBold, mdiFormatItalic } from "@mdi/js";
import { IconButton } from "@blitz/webui";
import { t } from "../i18n";
import type { CellFormat } from "./formula";

/** Props for FormatToolbar. */
export interface FormatToolbarProps {
  current: CellFormat;
  disabled: boolean;
  onApply: (patch: CellFormat) => void;
}

/** Compact spreadsheet formatting controls (bold, italic, alignment, number format). */
export function FormatToolbar({ current, disabled, onApply }: FormatToolbarProps) {
  return (
    <span className="format-toolbar row">
      <IconButton
        icon={mdiFormatBold}
        label={t("desktop.table.bold")}
        small
        disabled={disabled}
        className={current.bold ? "format-active" : undefined}
        onClick={() => onApply({ bold: !current.bold })}
      />
      <IconButton
        icon={mdiFormatItalic}
        label={t("desktop.table.italic")}
        small
        disabled={disabled}
        className={current.italic ? "format-active" : undefined}
        onClick={() => onApply({ italic: !current.italic })}
      />
      <IconButton
        icon={mdiFormatAlignLeft}
        label={t("desktop.table.align_left")}
        small
        disabled={disabled}
        className={current.align === "left" ? "format-active" : undefined}
        onClick={() => onApply({ align: current.align === "left" ? "default" : "left" })}
      />
      <IconButton
        icon={mdiFormatAlignCenter}
        label={t("desktop.table.align_center")}
        small
        disabled={disabled}
        className={current.align === "center" ? "format-active" : undefined}
        onClick={() => onApply({ align: current.align === "center" ? "default" : "center" })}
      />
      <IconButton
        icon={mdiFormatAlignRight}
        label={t("desktop.table.align_right")}
        small
        disabled={disabled}
        className={current.align === "right" ? "format-active" : undefined}
        onClick={() => onApply({ align: current.align === "right" ? "default" : "right" })}
      />
      <select
        className="input format-select"
        aria-label={t("desktop.table.number_format")}
        disabled={disabled}
        value={current.num_fmt || "general"}
        onChange={(e) => onApply({ num_fmt: e.target.value as CellFormat["num_fmt"] })}
      >
        <option value="general">{t("desktop.table.fmt.general")}</option>
        <option value="number">{t("desktop.table.fmt.number")}</option>
        <option value="currency">{t("desktop.table.fmt.currency")}</option>
        <option value="percent">{t("desktop.table.fmt.percent")}</option>
        <option value="integer">{t("desktop.table.fmt.integer")}</option>
        <option value="date">{t("desktop.table.fmt.date")}</option>
      </select>
    </span>
  );
}
