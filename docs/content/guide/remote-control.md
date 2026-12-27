---
title: Remote control bridge
weight: 59
---

Blitz's remote control bridge (`pkg/remote/`) lets you monitor active `blitzd` sessions and approve turns away from your desk without relying on third-party mesh VPNs such as Tailscale.

## Transports

- **Slack Socket Mode**: Connects over an outbound-only WebSocket using a strict Slack `user_id` allowlist. No inbound ports or public webhooks are required.
- **Direct mTLS & org-relay**: Streams session events directly over mutually authenticated TLS (`pkg/service/network.go`) or through your organization's Blitz relay.

## Scoped authorization & fail-closed approvals

- Remote connections use scoped tokens separating read-only **`observe`** access from **`approve`/`run`** actions.
- Unauthenticated requests fail with `401`; insufficient scopes fail with `403`.
- Persistent **`DECISION_ALWAYS`** approvals are rejected from remote clients by default, keeping long-lived permission changes local to your machine.

## Sleep, wake, and offline resilience

All remote streams and watchers use connectivity- and sleep-aware exponential backoff with full jitter:

- Authentication failures (`401`, `403`, or revoked certificates) stop immediately rather than looping.
- Offline and reconnecting states surface directly in `blitz-tray` and the desktop app without draining battery or causing retry storms when a laptop sleeps or changes networks.
