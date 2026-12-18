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
