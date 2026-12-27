---
title: AI Providers
weight: 10
---

## Providers & keys

Where Blitz's models come from: the provider, its key or sign-in, and the default model. These are the global settings every workspace uses unless it sets its own.

![Providers & keys: Gemini in use with its key in the keychain, Anthropic's key in the settings file, the others not set up](../../../../images/desktop/settings-providers.png)

The list shows every provider at once, each with where it stands: a key **in the keychain** or **found in the environment**, **Signed in**, a Google Cloud or Anthropic Console sign-in **found on this machine**, Ollama **running on this machine**, or **Not set up**. The one Blitz uses says **In use**; **Use** switches to one that's ready, and **Set up** opens one found on this machine on its sign-in.

1. Pick a provider: Gemini, Anthropic, OpenAI, Ollama, or **Custom gateway** for your company's gateway. Its form opens below the list.
2. Paste its API key (**Get a key** opens the provider's page for one). Blitz tries it as you paste and says whether it works and how many models it reaches, before anything is saved. Keys go into the macOS Keychain (the Secret Service on Linux); the settings file only refers to them. A key written in the settings file has **Secure** to move it to the keychain.
3. Or, with **Show advanced** on, choose how it signs in under **Sign in with**: an **API key**, **Google Cloud (ADC)**, or an account (**Google account (OAuth)**, **Anthropic account (OAuth)**), then press **Sign in**.
4. Optionally, set the **Default model**. Empty, Blitz uses the provider's own default.
5. Press **Save and use** (**Save** for the one in use). If the model still isn't available, the form says why.

**Your company's gateway.** Pick **Custom gateway** and fill in the **Endpoint**, a row per header (**Use the token** puts the script's token in that header), and the **Token script**, which runs on the service's machine at the start of each session and prints the token. Header values you've saved aren't shown again; leave one empty to keep it.

![The API provider: endpoint, two headers, one using the token, and a shell token script](../../../../images/desktop/settings-providers-api.png)

Bedrock, Azure, and Claude on Vertex AI can be configured in the settings file. [Providers](../../../guide/providers.md) covers every provider, its key or sign-in, and checking it works.

## Model Tiering

Configure complexity-based model routing across **Lightweight**, **Mid**, and **Frontier** tiers, plus automatic escalation, edge compression, diff verification, and dynamic reasoning effort. See [Model Tiering](../../../guide/model-tiering.md).

![Settings › AI Providers › Model Tiering: tier model assignments and routing toggles](../../../../images/desktop/settings-tiers.png)

## OAuth

Connect built-in presets (such as Google and GitHub) or add custom OAuth 2.0 providers for plugins. Tokens are stored in the OS keychain and exposed only to plugins that declare them. You can also manage these from the CLI with `blitz oauth`. See [OAuth](../../../guide/oauth.md).

![Settings › AI Providers › OAuth: built-in presets and custom OAuth 2.0 providers](../../../../images/desktop/settings-oauth.png)

## Organization

Connect to and sign in with your organization's Blitz Enterprise service, accept terms, and inspect organization details and published catalogs. See [Organization](../../../guide/organization.md).
