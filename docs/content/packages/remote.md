---
title: "remote"
weight: 26
---

Scoped remote-control transports and authorization. Source: [`pkg/remote`](https://github.com/retail-cortex/blitz/tree/main/pkg/remote).

## Purpose

`pkg/remote` implements scoped remote-control authorization, outbound-only Slack Socket Mode and direct mTLS / org-relay transports, and connectivity- and sleep-aware exponential backoff reconnection.

## Used by

`pkg/service` and `apps/cli`.
