---
title: Presentations and documents
weight: 58
---

Blitz includes built-in viewing, editing, charting, and export pipelines for spreadsheets (`.xlsx`), tabular datasets, interactive Vega-Lite charts, Word documents (`.docx`), PowerPoint decks (`.pptx`), and standalone HTML slides.

## Tabular data grids & inline editing

Blitz reads `.csv`, `.tsv`, `.tab`, `.xlsx`, `.parquet`, `.jsonl`, and `.ndjson` files through a shared `DataGrid` view (used for both workspace files and SQL/data query results) with:

- Sticky headers, type-aware cell formatting, keyboard navigation, and copy actions (CSV/Markdown).
- Bounded per-column summary statistics (`Distinct`, `Sum`, `Mean`, `Min`, `Max`, `Empty`).
- Server-side aggregations (`count`, `sum`, `avg`, `min`, `max` grouped by up to two dimensions with date bucketing or numeric bins).
- Inline cell editing, multi-cell TSV/CSV paste, row/column mutations, and local undo/redo for CSV/TSV and `.xlsx` files, guarded by read-only checks, SHA-256 optimistic concurrency, and atomic writes.

For database queries, `blitz data query` also supports `--xlsx <path>` (see [Databases](databases.md)).

## Charts (Vega-Lite)

Render charts directly in chat messages, Markdown previews, and the Visual Editor using fenced ```` ```chart ```` or ```` ```vega-lite ```` blocks:

- Accepts either a compact shorthand JSON spec (`type`, `title`, `data`, `x`, `y`, `series`) or full Vega-Lite v5 JSON.
- Supports inline `data.values` or workspace-relative `data.file` (resolved through Blitz's table APIs). Remote URLs and unsafe JS expressions are blocked.
- Syncs automatically with light/dark themes, supports pan/zoom, source toggle, and PNG/SVG export, and renders inside the **Chart** tab of any table view.
- During PDF and `.docx` export, charts render in light theme (rasterized to 2× PNG for `.docx`).

## Office and slide exports

Agents and the desktop UI can export structured artifacts with approval gating and `/undo` checkpointing:

| Tool | Output |
|---|---|
| `export_xlsx` | Multi-sheet Excel workbooks (`pkg/xlsx/`) with typed cells, formula-injection neutralization, frozen headers, auto-filters, and optional charts |
| `export_pptx` | 16:9 PowerPoint slide decks (`pkg/pptx/`) |
| `export_html_slides` | Standalone interactive HTML slide presentations |
| `export_docx` | Word documents (`pkg/docx/`) with rendered charts and tables |
| `export_pdf` | PDF documents |

Pair these with `inspect_table` to analyze CSV, TSV, Excel, Parquet, and JSONL schemas, stats, and aggregations before building charts or exports. See [Images](images.md) for attaching visuals and media.
