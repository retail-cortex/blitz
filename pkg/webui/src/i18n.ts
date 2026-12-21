/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

/*
 * The controls' words come from the app that uses them: it hands its
 * translator to setTranslator at start (Blitz's desktop page its i18n's t;
 * the enterprise console its own, over the same catalogs). Until then a
 * key is shown as itself.
 */

type Translator = (key: string, params?: Record<string, string | number>) => string;

let translate: Translator = (key) => key;

/** setTranslator makes translate the controls' words. */
export function setTranslator(translator: Translator) {
  translate = translator;
}

/** t is a key's words, in the app's language. */
export function t(key: string, params?: Record<string, string | number>): string {
  return translate(key, params);
}
