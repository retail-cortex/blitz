# 013. Remote Control, Slack & Mobile Bridge

Status: draft
Depends on: 001-overview.md, 003-security-sandboxing.md, 005-service-daemon.md

## Context
`blitzd` coordinates live multi-client sessions over Connect RPC, but users away from their desk cannot monitor or approve turns from Slack or mobile/web. Remote access must avoid third-party mesh VPNs (no Tailscale) and must handle mobile laptops going offline or sleeping without battery drain or retry storms.

## Goals
- Expose live `blitzd` sessions to a Slack Socket Mode bot (outbound-only WebSocket) and a direct mTLS / org-relay remote client.
- Enforce strict scoped authorization and fail-closed approval rules for remote actions.
- Handle laptop sleep/wake and offline transitions safely with connectivity-aware exponential backoff.

## Non-goals
- Depending on Tailscale or any third-party mesh VPN.
- Allowing remote clients to grant `DECISION_ALWAYS` persistent permissions by default.

## Requirements
- `REM-01`: `pkg/remote/` must implement scoped remote-control tokens (`observe` vs `approve`/`run`), rejecting unauthenticated requests (`401`) and insufficient scopes (`403`), and rejecting `DECISION_ALWAYS` from remote clients by default.
- `REM-02`: Remote transport must support outbound-only Slack Socket Mode (with strict Slack `user_id` allowlist) and direct mTLS (`pkg/service/network.go`) / org-relay streaming without Tailscale.
- `REM-03`: All remote streams and watchers must use connectivity- and sleep-aware exponential backoff with full jitter, stop immediately on `401`/`403`/revoked-cert errors, and surface offline/reconnecting state in `blitz-tray` and Desktop Studio.

## Done when
Slack Socket Mode and mTLS remote-control clients can observe and approve `blitzd` turns safely, offline/sleep backoff prevents retry storms, and `-race` security tests pass.
