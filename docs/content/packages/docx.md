---
title: "docx"
weight: 21
---

Pure-Go Markdown-to-Word (`.docx`, Office Open XML) writer and reader. Source: [`pkg/docx`](https://github.com/retail-cortex/blitz/tree/main/pkg/docx).

## Purpose

`pkg/docx` converts GitHub-flavoured Markdown (parsed via `pkg/markdown`) into `.docx` documents including inline formatting, tables, lists, code blocks, and math (`math.go`, `math_lex.go`), and provides read helpers (`read.go`) for previewing and inspecting `.docx` files.

## Used by

The `export_docx` tool, `/export`, the desktop app's **Export as Word** action, and `//pkg/docx:docx_test` (which verifies rendering across all pages under `docs/content/`).

Spec: [file tools](../about/specs/spec_006_filetools.md) (`FS-75`).
