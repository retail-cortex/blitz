/**
 * Copyright 2026 Retail Cortex
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

// Top editing toolbar for DataGrid: row/column actions, cell formatting,
// active-cell formula bar with autocomplete, and CSV copy.

import { useRef, useState } from "react";
import { mdiContentCopy, mdiDeleteOutline, mdiFunctionVariant, mdiPlus, mdiTableColumnPlusAfter } from "@mdi/js";
import { Icon, IconButton } from "@blitz/webui";
import { t } from "../i18n";
import { FormatToolbar } from "./FormatToolbar";
import { FormulaSuggest } from "./FormulaSuggest";
import { applyFormulaSuggestion, type CellFormat, type FormulaSuggestion } from "./formula";

/** Props for GridEditBar. */
export interface GridEditBarProps {
  hasSelection: boolean;
  selectedRef: string;
  supportsFormatting: boolean;
  currentFormat: CellFormat;
  formulaDraft: string;
  formulaSuggestions: readonly FormulaSuggestion[];
  suggestIdx: number;
  onFormulaFocus: () => void;
  onFormulaChange: (value: string, cursor: number) => void;
  onFormulaBlur: () => void;
  onFormulaKey: (key: string, prevent: () => void) => void;
  onAcceptSuggestion: (item: FormulaSuggestion, input: HTMLInputElement | null) => void;
  onAddRow: () => void;
  onDeleteSelected: () => void;
  onAddColumn: (name: string) => void;
  onApplyFormat: (patch: CellFormat) => void;
  onCopyCsv: () => void;
}

/** Editing, formatting, and formula-bar controls shown above DataGrid when editable. */
export function GridEditBar(props: GridEditBarProps) {
  const formulaInputRef = useRef<HTMLInputElement>(null);
  const [addingCol, setAddingCol] = useState(false);
  const [newColName, setNewColName] = useState("");

  return (
    <div className="datagrid-editbar row">
      <IconButton icon={mdiPlus} label={t("desktop.table.add_row")} small onClick={props.onAddRow} />
      {props.hasSelection && (
        <IconButton icon={mdiDeleteOutline} label={t("desktop.table.delete_row")} small onClick={props.onDeleteSelected} />
      )}
      {!addingCol ? (
        <IconButton icon={mdiTableColumnPlusAfter} label={t("desktop.table.add_column")} small onClick={() => setAddingCol(true)} />
      ) : (
        <span className="row" style={{ gap: 4 }}>
          <input
            className="input table-filter"
            autoFocus
            value={newColName}
            placeholder={t("desktop.table.column_name")}
            aria-label={t("desktop.table.column_name")}
            onChange={(e) => setNewColName(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Enter" && newColName.trim()) {
                const name = newColName.trim();
                setNewColName("");
                setAddingCol(false);
                props.onAddColumn(name);
              } else if (e.key === "Escape") {
                setAddingCol(false);
                setNewColName("");
              }
            }}
          />
        </span>
      )}
      {props.supportsFormatting && (
        <FormatToolbar current={props.currentFormat} disabled={!props.hasSelection} onApply={props.onApplyFormat} />
      )}
      {props.selectedRef && (
        <span className="datagrid-formulabar row">
          <span className="cell-ref-badge mono t-body-sm">{props.selectedRef}</span>
          <Icon path={mdiFunctionVariant} size="sm" />
          <div className="formula-input-wrap">
            <input
              ref={formulaInputRef}
              className="input formula-input mono"
              value={props.formulaDraft}
              placeholder={t("desktop.table.formula_placeholder")}
              aria-label={props.selectedRef}
              onFocus={props.onFormulaFocus}
              onChange={(e) => props.onFormulaChange(e.target.value, e.target.selectionStart ?? e.target.value.length)}
              onBlur={props.onFormulaBlur}
              onKeyDown={(e) => {
                if (props.formulaSuggestions.length > 0 && (e.key === "Tab" || e.key === "Enter")) {
                  e.preventDefault();
                  props.onAcceptSuggestion(
                    props.formulaSuggestions[props.suggestIdx] ?? props.formulaSuggestions[0],
                    formulaInputRef.current,
                  );
                  return;
                }
                props.onFormulaKey(e.key, () => e.preventDefault());
              }}
            />
            {props.formulaSuggestions.length > 0 && (
              <FormulaSuggest
                items={props.formulaSuggestions}
                activeIndex={props.suggestIdx}
                onSelect={(item) => props.onAcceptSuggestion(item, formulaInputRef.current)}
              />
            )}
          </div>
        </span>
      )}
      <span className="spacer" />
      <IconButton icon={mdiContentCopy} label={t("desktop.table.copy_csv")} small onClick={props.onCopyCsv} />
    </div>
  );
}

export { applyFormulaSuggestion };
