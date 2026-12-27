---
title: Blitz 1.5.2
weight: 13
---

Blitz 1.5.2 is a patch release focused on **Desktop `/` command discovery and completion**, **Gemini/Vertex and Enterprise voice support**, **Enterprise provider activation**, and **flexible Custom API model discovery**.

### Get started

1. Update Blitz. It updates itself, or run `sudo apt upgrade` or `brew upgrade --cask blitz`, or download it from the [GitHub release](https://github.com/retail-cortex/blitz/releases/tag/v1.5.2).
2. Restart the Blitz service when prompted so the updated daemon and desktop runtime take effect.
3. Type `/` in the Desktop composer to browse all commands by category, press `Tab` to complete commands and arguments, or open **Settings → Providers → Custom API** to configure model discovery response mapping.

### What's new & better

- **Categorized `/` command menu & `Tab` completion.**
  - Typing `/` in the Desktop composer now displays all matching commands grouped into `/help` categories (`Session`, `Agents`, `Work`, `Workspace`, `Safety`, `Extensions`, `Settings`, plus custom/workspace commands) instead of a truncated 12-item list.
  - Pressing `Tab` completes the selected command without moving focus away from the composer, and typing `/command ` displays usage hints and `Tab`/`Enter`-completable subcommands and options (such as `/mode`, `/effort`, `/theme`, `/skills`, `/agents`, and `/rules`).
- **Custom API tab & model discovery fallback (`ENG-07`, `MDL-116`, `DESK-13`).**
  - Renamed the gateway configuration tab on **Settings → Providers** from **Organization** to **Custom API**.
  - When a Custom API `models_path` endpoint returns a non-standard JSON shape, Blitz now accepts user-configured JSON paths (`models_values_path`, `models_id_path`, and optional `models_display_name_path`) or—when no JSON paths are set and a working LLM is configured—sends a redacted, bounded copy of the response to the LLM to extract model IDs and display names.
- **Enterprise provider activation & Cloud Voice support.**
  - **Enterprise** is now listed on **Settings → Providers** with the same **Active / Activate / Deactivate** controls as other policy-allowed providers.
  - **Cloud Voice** works seamlessly when connected to **Enterprise** (using your Enterprise text model alongside Google Cloud Speech-to-Text / Text-to-Speech) and falls back automatically in `Auto` voice mode when Live Voice is unavailable.

### Fixes & hardening

- **Gemini & Vertex AI voice model dropdowns.** Fixed Vertex AI Live WebSocket regional endpoint selection (`us-central1` when `location` is unset or `global`), added base `publishers/google/models` querying (`QueryBase: true`) and ADC file/env-key detection in model listing, stopped caching live-probe errors for 10 minutes, invalidated the live voice cache on config changes, and fixed `refreshModelCatalog("")` so workspace-scoped model dropdowns refresh immediately after saving provider settings.
