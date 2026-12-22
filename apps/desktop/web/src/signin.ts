/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

// Which provider sign-in a setup uses (SignInPanel.tsx): the auth
// method's (adc, and Gemini's oauth: Google Cloud; Claude's oauth: an
// Anthropic account), or a cloud
// provider's (Bedrock: AWS; Azure: Entra ID; Claude on Vertex: Google).

/** The sign-in for an auth method and provider ("" for none: an API key). */
export function signInProvider(method: string, provider: string): string {
  if (method === "adc" || provider === "vertex-anthropic" || (method === "oauth" && provider === "gemini")) return "google";
  if (method === "oauth" && provider === "anthropic") return "anthropic";
  if (provider === "bedrock") return "aws";
  if (provider === "azure") return "azure";
  return "";
}
