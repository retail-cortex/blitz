/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

// Model names as typed in a form: read as the service reads them
// (runtime.ParseModelRef), lowercased where the provider's names always
// are, and checked against the models the providers list.
import type { ListModelsResponse } from "./gen/blitz/v1/config_pb";
import { t } from "./i18n";

/** Providers a "provider/" prefix may name. */
export const knownProviders = ["gemini", "anthropic", "openai", "ollama", "bedrock", "azure", "vertex-anthropic", "api", "enterprise", "antigravity", "claude-acp"];

/** Providers whose model names are always lowercase. */
const lowercaseProviders = new Set(["gemini", "anthropic", "vertex-anthropic", "antigravity", "claude-acp"]);

/**
 * Splits "provider/model" as the service does: a prefix counts only when
 * it's a known provider (any case) with a name after it; otherwise the
 * whole reference is a model of defaultProvider ("meta-llama/llama-4" on
 * openai). Names of providers that are always lowercase are lowercased.
 */
export function parseModelRef(ref: string, defaultProvider: string): { provider: string; name: string; prefixed: boolean } {
  const r = ref.trim();
  let provider = defaultProvider.toLowerCase();
  let name = r;
  let prefixed = false;
  const slash = r.indexOf("/");
  if (slash > 0 && knownProviders.includes(r.slice(0, slash).toLowerCase()) && slash < r.length - 1) {
    provider = r.slice(0, slash).toLowerCase();
    name = r.slice(slash + 1);
    prefixed = true;
  }
  if (lowercaseProviders.has(provider)) name = name.toLowerCase();
  return { provider, name, prefixed };
}

/** Scheduled deprecation metadata for a model. */
export interface ModelDeprecationInfo {
  date: string;
  replacement: string;
}

const msPerDay = 86_400_000;

function parseUTCDate(isoDate: string): number | null {
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(isoDate.trim());
  if (!m) return null;
  const ms = Date.UTC(Number(m[1]), Number(m[2]) - 1, Number(m[3]));
  return Number.isNaN(ms) ? null : ms;
}

function utcDayStart(now: Date): number {
  return Date.UTC(now.getUTCFullYear(), now.getUTCMonth(), now.getUTCDate());
}

/**
 * Urgency tone for a model's deprecation date:
 * - `"danger"` when retired (`date <= today`) or retiring within 30 days
 * - `"warn"` when retiring in more than 30 days
 * - `""` when not deprecated or invalid
 */
export function deprecationSeverity(date: string, now = new Date()): "warn" | "danger" | "" {
  if (!date) return "";
  const target = parseUTCDate(date);
  if (target === null) return "";
  const diffDays = (target - utcDayStart(now)) / msPerDay;
  return diffDays <= 30 ? "danger" : "warn";
}

/** Whether the model's retirement date has already been reached (`date <= today`). */
export function isModelRetired(date: string, now = new Date()): boolean {
  const target = parseUTCDate(date);
  return target !== null && target <= utcDayStart(now);
}

/** Formats a concise deprecation label (`deprecated 2027-01-14 → gpt-6-luna` / `retired ...`). */
export function deprecationNoticeText(date: string, replacement = "", now = new Date()): string {
  if (!date) return "";
  const retired = isModelRetired(date, now);
  if (replacement) return t(retired ? "desktop.models.retired_replace" : "desktop.models.deprecated_replace", { date, replacement });
  return t(retired ? "desktop.models.retired" : "desktop.models.deprecated", { date });
}

/** The models each provider listed; providers that couldn't list, or list only part, aren't in it. */
export interface ModelCatalog {
  defaultProvider: string;
  /** Provider to its model IDs, for providers whose list is complete. */
  listed: Map<string, Set<string>>;
  /** Every model as "provider/id", for suggesting. */
  all: string[];
  /** Deprecation info keyed by `"provider/id"` (lowercase model id). */
  deprecations: Map<string, ModelDeprecationInfo>;
}

/** An empty catalog: format checks only. */
export const emptyCatalog: ModelCatalog = { defaultProvider: "", listed: new Map(), all: [], deprecations: new Map() };

/** Makes a catalog from ListModels. */
export function catalogFrom(r: Pick<ListModelsResponse, "providers" | "defaultProvider">): ModelCatalog {
  const listed = new Map<string, Set<string>>();
  const all: string[] = [];
  const deprecations = new Map<string, ModelDeprecationInfo>();
  for (const p of r.providers) {
    if (p.error) continue;
    for (const id of p.ids) all.push(`${p.provider}/${id}`);
    if (!p.note && p.ids.length > 0) listed.set(p.provider, new Set(p.ids));
    for (const m of p.models ?? []) {
      if (m.deprecationDate) {
        deprecations.set(`${p.provider.toLowerCase()}/${m.id.toLowerCase()}`, {
          date: m.deprecationDate,
          replacement: m.replacementModel ?? "",
        });
      }
    }
  }
  return { defaultProvider: r.defaultProvider, listed, all, deprecations };
}

/** What a model field holds: the reference to save, and what's wrong with it. */
export interface ModelCheck {
  /** Trimmed and, for gemini and anthropic, lowercased. */
  value: string;
  /** An i18n key: the reference can't be a model name. Blocks saving. */
  error?: string;
  /** An i18n key and its parameters: the provider doesn't list it or the model is deprecated. */
  warning?: { key: string; params: Record<string, string>; tone?: "warn" | "danger" };
}

/**
 * Checks a typed model reference. Empty is fine (the field's default). A
 * name with spaces, or a known provider with no name after it, is an error;
 * a name the provider's list lacks or a deprecated model is a warning (it's sent as written).
 * defaultProvider, when given, wins over the catalog's.
 */
export function checkModelRef(ref: string, catalog: ModelCatalog, defaultProvider = catalog.defaultProvider, now = new Date()): ModelCheck {
  const trimmed = ref.trim();
  if (!trimmed) return { value: "" };
  if (/\s/.test(trimmed)) return { value: trimmed, error: "desktop.model.spaces" };
  const slash = trimmed.indexOf("/");
  if (slash > 0 && slash === trimmed.length - 1 && knownProviders.includes(trimmed.slice(0, slash).toLowerCase())) {
    return { value: trimmed, error: "desktop.model.no_name" };
  }
  const { provider, name, prefixed } = parseModelRef(trimmed, defaultProvider);
  const value = prefixed ? `${provider}/${name}` : name;
  const ids = catalog.listed.get(provider);
  if (ids && !ids.has(name)) return { value, warning: { key: "desktop.model.unlisted", params: { provider, model: name }, tone: "warn" } };
  const dep = catalog.deprecations.get(`${provider.toLowerCase()}/${name.toLowerCase()}`);
  if (dep) {
    const tone = deprecationSeverity(dep.date, now) || "warn";
    const retired = isModelRetired(dep.date, now);
    const key = retired
      ? dep.replacement
        ? "desktop.model.retired_replace"
        : "desktop.model.retired"
      : dep.replacement
      ? "desktop.model.deprecated_replace"
      : "desktop.model.deprecated";
    return { value, warning: { key, params: { date: dep.date, replacement: dep.replacement }, tone } };
  }
  return { value };
}

/**
 * The suggestions for a model field: extras, then the catalog's, without
 * repeats. With provider, only that provider's models, by their bare
 * names: a field for one provider never offers another's.
 */
export function modelOptions(catalog: ModelCatalog, extras: string[] = [], provider = ""): string[] {
  const listed = provider ? catalog.all.filter((m) => m.startsWith(`${provider}/`)).map((m) => m.slice(provider.length + 1)) : catalog.all;
  return [...new Set([...extras.filter(Boolean), ...listed])];
}
