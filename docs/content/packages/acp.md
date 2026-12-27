---
title: "acp"
weight: 20
---

Agent Client Protocol (ACP) adapter for driving external agent hosts and models such as Google Antigravity. Source: [`pkg/acp`](https://github.com/retail-cortex/blitz/tree/main/pkg/acp).

## Purpose

`pkg/acp` implements the ACP wire protocol client over stdio using `github.com/coder/acp-go-sdk`, allowing Blitz to host or delegate to external ACP-compatible agent servers while translating session lifecycle, modes, and streaming updates to Blitz's internal contracts.

## Used by

`pkg/service/server` and `apps/cli` (`blitz acp`).
