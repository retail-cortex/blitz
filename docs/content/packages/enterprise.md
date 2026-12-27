---
title: "enterprise"
weight: 22
---

Organization service discovery, sign-in, and client helpers. Source: [`pkg/enterprise`](https://github.com/retail-cortex/blitz/tree/main/pkg/enterprise).

## Purpose

`pkg/enterprise` connects Blitz to an organization's service: discovering advertised capabilities, authenticating through the organization's identity provider, and managing organization-scoped tokens and requests.

## Used by

`pkg/service`, `pkg/orgsync`, `pkg/gitcred`, and `apps/cli`.

Spec: [enterprise](../about/specs/spec_053_enterprise.md).
