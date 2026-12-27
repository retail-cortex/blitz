---
title: "oauth"
weight: 23
---

OAuth 2.0 PKCE authentication, keychain token persistence, and scoped token broker. Source: [`pkg/oauth`](https://github.com/retail-cortex/blitz/tree/main/pkg/oauth).

## Purpose

`pkg/oauth` implements OAuth 2.0 PKCE (`S256`) loopback authentication flows, compact OS keychain credential persistence, thread-safe access token refresh, and a scoped loopback token broker for Blitz plugins declaring `[[oauth]]` requirements.

## Used by

`pkg/service/server` (`ConfigService` OAuth RPCs), `apps/cli` (`blitz oauth`), and plugin execution in `pkg/engine`.
