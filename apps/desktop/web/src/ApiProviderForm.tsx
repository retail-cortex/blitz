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

import { useId, useRef, useState, type KeyboardEvent } from "react";
import { mdiCloudDownloadOutline, mdiDeleteOutline, mdiInformationOutline, mdiPlus } from "@mdi/js";
import { defaultModelsPath, defaultPaths, gatewayAPIs, guessedAPI, isModelsURL, listedRows, newHeader, scriptLanguages, tokenPlaceholder, tokenValue, usesToken, type ApiForm, type ApiHeaderRow, type ApiModelRow } from "./apiForm";
import { t } from "./i18n";
import { Button, Icon, IconButton, Switch } from "@blitz/webui";

/**
 * The api provider's fields in the provider card (DSK-61): its endpoint,
 * its headers (values never shown, the token's placeholder aside) and the
 * script that prints the token; where it lists its models, each model's
 * API and, with advanced settings, each API's path (spec_015_models
 * MDL-114–114). The card saves them with the provider. listed gives the
 * models the gateway lists with the saved settings.
 */
export function ApiProviderForm({
  form,
  onChange,
  problems,
  busy,
  onEnter,
  advanced,
  listed,
}: {
  form: ApiForm;
  onChange: (f: ApiForm) => void;
  problems: string[];
  busy: boolean;
  onEnter: (e: KeyboardEvent) => void;
  advanced: boolean;
  listed?: () => Promise<string[]>;
}) {
  const id = useId();
  const [listing, setListing] = useState<{ busy: boolean; error?: string }>({ busy: false });
  const setModel = (i: number, row: Partial<ApiModelRow>) => onChange({ ...form, models: form.models.map((m, j) => (j === i ? { ...m, ...row } : m)) });
  const addModel = useRef<HTMLDivElement>(null);
  const removeModel = (i: number) => {
    onChange({ ...form, models: form.models.filter((_, j) => j !== i) });
    addModel.current?.querySelector("button")?.focus();
  };
  // The form as it is when the list arrives, not as it was when asked: an
  // edit made while it loads is kept.
  const latest = useRef(form);
  latest.current = form;
  const addListed = () => {
    if (!listed) return;
    setListing({ busy: true });
    listed().then(
      (ids) => {
        const now = latest.current;
        const rows = listedRows(now, ids);
        setListing({ busy: false, error: rows.length ? undefined : t("desktop.keys.api.listed_none") });
        if (rows.length) onChange({ ...now, models: [...now.models.filter((m) => m.model.trim()), ...rows] });
      },
      (e: unknown) => setListing({ busy: false, error: e instanceof Error ? e.message : String(e) }),
    );
  };
  const apiOptions = gatewayAPIs.map((a) => (
    <option key={a} value={a}>
      {t(`desktop.keys.api.api.${a}`)}
    </option>
  ));
  const problemsId = `${id}-problems`;
  const described = problems.length ? problemsId : undefined;
  return (
    <div className="stack api-provider" style={{ gap: 12 }}>
      <label className="field single">
        <span className="t-label">{t("desktop.keys.api.endpoint")}</span>
        <input
          className="input mono"
          type="url"
          value={form.baseUrl}
          placeholder={t("desktop.keys.api.endpoint_placeholder")}
          spellCheck={false}
          disabled={busy}
          aria-describedby={`${id}-endpoint-hint ${described ?? ""}`.trim()}
          onChange={(e) => onChange({ ...form, baseUrl: e.target.value })}
          onKeyDown={onEnter}
        />
        <small id={`${id}-endpoint-hint`} className="muted">
          {t("desktop.keys.api.endpoint_hint", { placeholder: tokenPlaceholder })}
        </small>
      </label>
      <HeaderRows legend={t("desktop.keys.api.headers")} rows={form.headers} onRows={(headers) => onChange({ ...form, headers })} busy={busy} onEnter={onEnter} described={described} />
      {usesToken(form) && (
        <div className="stack" style={{ gap: 8 }}>
          <label className="field single">
            <span className="t-label">{t("desktop.keys.api.language")}</span>
            <select className="select" value={form.language} disabled={busy} onChange={(e) => onChange({ ...form, language: e.target.value })}>
              {scriptLanguages.map((l) => (
                <option key={l} value={l}>
                  {t(`desktop.keys.api.language.${l}`)}
                </option>
              ))}
            </select>
          </label>
          <label className="field single">
            <span className="t-label">{t("desktop.keys.api.script")}</span>
            <textarea
              className="input mono"
              rows={4}
              value={form.tokenScript}
              placeholder={t(`desktop.keys.api.script_placeholder.${form.language}`)}
              spellCheck={false}
              disabled={busy}
              aria-describedby={`${id}-script-hint ${described ?? ""}`.trim()}
              onChange={(e) => onChange({ ...form, tokenScript: e.target.value })}
            />
            <small id={`${id}-script-hint`} className="muted">
              {t("desktop.keys.api.script_hint")}
            </small>
          </label>
        </div>
      )}
      <div className="field single">
        <label className="row" style={{ gap: 6 }}>
          <Switch checked={form.listsModels} disabled={busy} label={t("desktop.keys.api.lists_models")} onChange={(listsModels) => onChange({ ...form, listsModels })} />
          <span className="t-label" aria-hidden="true">
            {t("desktop.keys.api.lists_models")}
          </span>
        </label>
        {form.listsModels && (
          <input
            className="input mono"
            aria-label={t("desktop.keys.api.models_path")}
            value={form.modelsPath}
            placeholder={defaultModelsPath}
            spellCheck={false}
            disabled={busy}
            aria-describedby={`${id}-list-hint`}
            onChange={(e) => onChange({ ...form, modelsPath: e.target.value })}
            onKeyDown={onEnter}
          />
        )}
        <small id={`${id}-list-hint`} className="muted">
          {t(form.listsModels ? "desktop.keys.api.models_path_hint" : "desktop.keys.api.no_list_hint")}
        </small>
      </div>
      {form.listsModels && (
        <>
          <HeaderRows
            legend={t("desktop.keys.api.models_headers")}
            hint={t(isModelsURL(form.modelsPath) ? "desktop.keys.api.models_headers_hint_url" : "desktop.keys.api.models_headers_hint")}
            rows={form.modelsHeaders}
            onRows={(modelsHeaders) => onChange({ ...form, modelsHeaders })}
            busy={busy}
            onEnter={onEnter}
            described={described}
          />
          <fieldset className="field single api-models-mapping" aria-describedby={`${id}-mapping-hint ${described ?? ""}`.trim()}>
            <legend className="t-label">{t("desktop.keys.api.models_mapping")}</legend>
            <small id={`${id}-mapping-hint`} className="muted">
              {t("desktop.keys.api.models_mapping_hint")}
            </small>
            <label className="field single">
              <span className="t-body-sm">{t("desktop.keys.api.models_values_path")}</span>
              <input
                className="input mono"
                value={form.modelsValuesPath}
                placeholder={t("desktop.keys.api.models_values_path_placeholder")}
                spellCheck={false}
                disabled={busy}
                onChange={(e) => onChange({ ...form, modelsValuesPath: e.target.value })}
                onKeyDown={onEnter}
              />
            </label>
            <label className="field single">
              <span className="t-body-sm">{t("desktop.keys.api.models_id_path")}</span>
              <input
                className="input mono"
                value={form.modelsIdPath}
                placeholder={t("desktop.keys.api.models_id_path_placeholder")}
                spellCheck={false}
                disabled={busy}
                onChange={(e) => onChange({ ...form, modelsIdPath: e.target.value })}
                onKeyDown={onEnter}
              />
            </label>
            <label className="field single">
              <span className="t-body-sm">{t("desktop.keys.api.models_display_name_path")}</span>
              <input
                className="input mono"
                value={form.modelsDisplayNamePath}
                placeholder={t("desktop.keys.api.models_display_name_path_placeholder")}
                spellCheck={false}
                disabled={busy}
                onChange={(e) => onChange({ ...form, modelsDisplayNamePath: e.target.value })}
                onKeyDown={onEnter}
              />
            </label>
          </fieldset>
        </>
      )}
      <fieldset className="field single api-models" aria-describedby={`${id}-models-hint ${described ?? ""}`.trim()}>
        <legend className="t-label">{t("desktop.keys.api.models")}</legend>
        <small id={`${id}-models-hint`} className="muted">
          {t("desktop.keys.api.models_hint")}
        </small>
        {form.models.map((m, i) => {
          const n = i + 1;
          return (
            <div key={i} className="row wrap" style={{ gap: 8 }}>
              <input
                className="input mono"
                aria-label={t("desktop.keys.api.model_name", { n })}
                value={m.model}
                placeholder={t("desktop.keys.api.model_placeholder")}
                spellCheck={false}
                disabled={busy}
                onChange={(e) => setModel(i, { model: e.target.value, ...(m.api === guessedAPI(m.model) ? { api: guessedAPI(e.target.value) } : {}) })}
                onKeyDown={onEnter}
              />
              <select className="select" aria-label={t("desktop.keys.api.model_api", { n })} value={m.api} disabled={busy} onChange={(e) => setModel(i, { api: e.target.value })}>
                {apiOptions}
              </select>
              <IconButton small icon={mdiDeleteOutline} label={t("desktop.keys.api.remove_model", { n })} disabled={busy} onClick={() => removeModel(i)} />
            </div>
          );
        })}
        <label className="row wrap" style={{ gap: 8 }}>
          <span className="t-body-sm">{t("desktop.keys.api.other_models")}</span>
          <select className="select" value={form.otherApi} disabled={busy} onChange={(e) => onChange({ ...form, otherApi: e.target.value })}>
            <option value="">{t("desktop.keys.api.by_name")}</option>
            {apiOptions}
          </select>
        </label>
        <div ref={addModel} className="row wrap" style={{ gap: 8 }}>
          <Button small icon={mdiPlus} disabled={busy} onClick={() => onChange({ ...form, models: [...form.models, { model: "", api: "responses" }] })}>
            {t("desktop.keys.api.add_model")}
          </Button>
          {listed && form.listsModels && (
            <Button small icon={mdiCloudDownloadOutline} disabled={busy || listing.busy} onClick={addListed}>
              {t("desktop.keys.api.add_listed")}
            </Button>
          )}
        </div>
        {listing.error && <small className="error-text">{listing.error}</small>}
      </fieldset>
      {advanced && (
        <fieldset className="field single api-paths">
          <legend className="t-label">{t("desktop.keys.api.paths")}</legend>
          <small className="muted">{t("desktop.keys.api.paths_hint")}</small>
          {gatewayAPIs.map((a) => {
            // What the path can fill in, offered in a tooltip: none is required (MDL-113).
            const fills = t(a === "gemini" || a === "vertex" ? "desktop.keys.api.fills_google" : "desktop.keys.api.fills", { model: "{model}", method: "{method}" });
            return (
            <label key={a} className="field single">
              <span className="row t-body-sm" style={{ gap: 4 }}>
                {t(`desktop.keys.api.api.${a}`)}
                <span className="fills-tip" role="img" tabIndex={0} title={fills} aria-label={fills}>
                  <Icon path={mdiInformationOutline} size="sm" />
                </span>
              </span>
              <input
                className="input mono"
                value={form.paths[a] ?? ""}
                placeholder={defaultPaths[a]}
                spellCheck={false}
                disabled={busy}
                onChange={(e) => onChange({ ...form, paths: { ...form.paths, [a]: e.target.value } })}
                onKeyDown={onEnter}
              />
            </label>
            );
          })}
        </fieldset>
      )}
      {/* Always present, so a screen reader announces problems as they come. */}
      <ul id={problemsId} className="error-text t-body-sm" aria-live="polite">
        {problems.map((p) => (
          <li key={p}>{t(p)}</li>
        ))}
      </ul>
    </div>
  );
}

/**
 * Header rows (the gateway's, the model list's): a name, a value never
 * shown (the token's placeholder aside; empty keeps the saved one), and
 * whether it's the token.
 */
function HeaderRows({
  legend,
  hint,
  rows,
  onRows,
  busy,
  onEnter,
  described,
}: {
  legend: string;
  hint?: string;
  rows: ApiHeaderRow[];
  onRows: (rows: ApiHeaderRow[]) => void;
  busy: boolean;
  onEnter: (e: KeyboardEvent) => void;
  described?: string;
}) {
  const id = useId();
  const setRow = (i: number, row: Partial<ApiHeaderRow>) => onRows(rows.map((h, j) => (j === i ? { ...h, ...row } : h)));
  const add = useRef<HTMLDivElement>(null);
  // The row's button goes with it: focus moves to Add, not to the page.
  const removeRow = (i: number) => {
    onRows(rows.filter((_, j) => j !== i));
    add.current?.querySelector("button")?.focus();
  };
  return (
    <fieldset className="field single api-headers" aria-describedby={[hint ? `${id}-hint` : "", described ?? ""].join(" ").trim() || undefined}>
      <legend className="t-label">{legend}</legend>
      {hint && (
        <small id={`${id}-hint`} className="muted">
          {hint}
        </small>
      )}
      {rows.map((h, i) => {
        const n = i + 1;
        return (
          <div key={i} className="row wrap" style={{ gap: 8 }}>
            <input
              className="input mono"
              aria-label={t("desktop.keys.api.header_name", { n })}
              value={h.name}
              placeholder={t("desktop.keys.api.name_placeholder")}
              spellCheck={false}
              disabled={busy}
              onChange={(e) => setRow(i, { name: e.target.value })}
              onKeyDown={onEnter}
            />
            {h.useToken ? (
              <input className="input mono" aria-label={t("desktop.keys.api.header_value", { n })} value={tokenValue(h)} readOnly disabled={busy} />
            ) : (
              <input
                className="input mono"
                type="password"
                autoComplete="off"
                aria-label={t("desktop.keys.api.header_value", { n })}
                value={h.value}
                placeholder={t(h.hasValue ? "desktop.keys.api.value_keep" : "desktop.keys.api.value_placeholder")}
                spellCheck={false}
                disabled={busy}
                onChange={(e) => setRow(i, { value: e.target.value })}
                onKeyDown={onEnter}
              />
            )}
            <label className="row" style={{ gap: 6 }}>
              <Switch checked={h.useToken} disabled={busy} label={t("desktop.keys.api.use_token_for", { n })} onChange={(useToken) => setRow(i, { useToken, value: "" })} />
              <span className="t-body-sm" aria-hidden="true">
                {t("desktop.keys.api.use_token")}
              </span>
            </label>
            <IconButton small icon={mdiDeleteOutline} label={t("desktop.keys.api.remove_header", { n })} disabled={busy} onClick={() => removeRow(i)} />
          </div>
        );
      })}
      <div ref={add}>
        <Button small icon={mdiPlus} disabled={busy} onClick={() => onRows([...rows, newHeader()])}>
          {t("desktop.keys.api.add_header")}
        </Button>
      </div>
    </fieldset>
  );
}
