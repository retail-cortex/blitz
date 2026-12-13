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

import type { RefObject } from "react";
import type { CommandArgHint, CommandArgOption, CommandSection, CommandSpec } from "../commands";
import { t } from "../i18n";

/** Categorized `/` command completion popup matching `/help`'s groups. */
export function SlashCommandMenu({
  menuRef,
  sections,
  pick,
  onSelect,
}: {
  menuRef: RefObject<HTMLDivElement | null>;
  sections: readonly CommandSection[];
  pick: number;
  onSelect: (c: CommandSpec) => void;
}) {
  let idx = 0;
  return (
    <div ref={menuRef} className="command-menu" role="listbox" aria-label={t("desktop.commands")}>
      {sections.map((sec) => (
        <div key={sec.id} className="command-section" role="group" aria-label={sec.title}>
          <div className="command-group">{sec.title}</div>
          {sec.commands.map((c) => {
            const i = idx++;
            return (
              <button
                key={`${sec.id}:${c.name}`}
                type="button"
                role="option"
                aria-selected={i === pick}
                className={`command-option ${i === pick ? "on" : ""}`}
                onMouseDown={(e) => {
                  e.preventDefault(); // keep the focus in the field
                  onSelect(c);
                }}
              >
                <code>/{c.name}</code>
                {c.args && <span className="muted mono t-body-sm">{c.args}</span>}
                <span className="spacer ellipsis muted t-body-sm">{c.description}</span>
                {c.source !== "builtin" && <span className="chip static command-source">{c.source}</span>}
              </button>
            );
          })}
        </div>
      ))}
      <div className="command-hint t-body-sm muted">
        <kbd>↑</kbd>
        <kbd>↓</kbd> {t("desktop.keys.choose")} · <kbd>{t("desktop.keys.tab")}</kbd> {t("desktop.keys.complete")} · <kbd>{t("desktop.keys.esc")}</kbd> {t("desktop.keys.close")}
      </div>
    </div>
  );
}

/** Command argument usage hint and optional completable subcommand/value list for `/cmd …`. */
export function CommandArgMenu({
  menuRef,
  hint,
  pick,
  onSelect,
}: {
  menuRef: RefObject<HTMLDivElement | null>;
  hint: CommandArgHint;
  pick: number;
  onSelect: (opt: CommandArgOption) => void;
}) {
  const hasOptions = hint.options.length > 0;
  return (
    <div
      ref={hasOptions ? menuRef : undefined}
      className="command-menu command-arg-menu"
      role={hasOptions ? "listbox" : "note"}
      aria-label={t("desktop.commands")}
    >
      <div className="command-usage">
        <code>{hint.usage}</code>
        <span className="spacer ellipsis muted t-body-sm">{hint.command.description}</span>
      </div>
      {hint.options.map((opt, i) => (
        <button
          key={opt.value}
          type="button"
          role="option"
          aria-selected={i === pick}
          className={`command-option ${i === pick ? "on" : ""}`}
          onMouseDown={(e) => {
            e.preventDefault(); // keep the focus in the field
            onSelect(opt);
          }}
        >
          <code>{opt.value}</code>
          {opt.detail && <span className="spacer ellipsis muted t-body-sm">{opt.detail}</span>}
        </button>
      ))}
      {hasOptions && (
        <div className="command-hint t-body-sm muted">
          <kbd>↑</kbd>
          <kbd>↓</kbd> {t("desktop.keys.choose")} · <kbd>{t("desktop.keys.tab")}</kbd> {t("desktop.keys.complete")} · <kbd>{t("desktop.keys.esc")}</kbd> {t("desktop.keys.close")}
        </div>
      )}
    </div>
  );
}
