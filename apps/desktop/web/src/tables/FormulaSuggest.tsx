/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import type { FormulaSuggestion } from "./formula";

/** Props for the FormulaSuggest autocomplete menu. */
export interface FormulaSuggestProps {
  items: readonly FormulaSuggestion[];
  activeIndex: number;
  onSelect: (item: FormulaSuggestion) => void;
}

/** Floating autocomplete list shown when editing a "=" formula in DataGrid. */
export function FormulaSuggest({ items, activeIndex, onSelect }: FormulaSuggestProps) {
  if (items.length === 0) return null;
  return (
    <div className="formula-suggest" role="listbox">
      {items.map((item, idx) => (
        <button
          key={`${item.kind}-${item.label}`}
          type="button"
          role="option"
          aria-selected={idx === activeIndex}
          className={`formula-suggest-item${idx === activeIndex ? " active" : ""}`}
          onMouseDown={(e) => {
            // Prevent input blur before inserting suggestion.
            e.preventDefault();
            onSelect(item);
          }}
        >
          <span className="formula-suggest-name mono">{item.label}</span>
          <span className="formula-suggest-detail t-body-sm muted ellipsis">{item.detail}</span>
        </button>
      ))}
    </div>
  );
}
