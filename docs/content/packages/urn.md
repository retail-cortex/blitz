---
title: "urn"
weight: 30
---

Canonical Blitz resource names (`urn:blitz:...`). Source: [`pkg/urn`](https://github.com/retail-cortex/blitz/tree/main/pkg/urn).

## Purpose

`pkg/urn` parses, validates, and constructs canonical ID-based Uniform Resource Names such as `urn:blitz:workspaces:<uuid>`, `urn:blitz:plugins:<name>`, `urn:blitz:runs:<run-id>`, and `urn:blitz:artifacts:<workspace-id>:<artifact-id>`.

## Used by

`pkg/engine/pluginindex`, `pkg/engine/search`, `pkg/engine/graph`, `pkg/service`, and `pkg/enterprise`.

Spec: [URNs](../about/specs/spec_055_urns.md).
