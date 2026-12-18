---
title: Blitz 1.6.1
weight: 1
---

Blitz 1.6.1 upgrades tabular data across the engine, Desktop IDE, and CLI with **multi-format table viewing and inline editing**, **typed Excel (`.xlsx`) export**, and **lazy-loaded Vega-Lite data visualization**.

### What's new & better

- **Multi-format tabular display & inline editing (`TAB-01`–`TAB-09`).**
  - Generalized `pkg/engine/table` around a streaming `RowSource` interface supporting `.csv`, `.tsv`, `.tab`, multi-sheet `.xlsx`, Apache Parquet (`.parquet`), and `.jsonl`/`.ndjson`, with bounded per-column summary statistics (`Distinct`, `Sum`, `Mean`, `Min`, `Max`, `Empty`) and server-side `AggregateTable` grouping/time-bucketing.
  - Added `DataGrid` and `clientTable` across `TableView`, `DataTableView`, `MarkdownTable`, and tabular `ToolRow` previews with sticky headers, type-aware cell formatting, column stats tooltips, CSV/Markdown copy, and inline cell/row/column editing with multi-cell paste, undo/redo, `FILE_CHANGED` conflict guards, and `READ_ONLY` enforcement.
- **Typed Excel (`.xlsx`) export & reading (`XLS-01`–`XLS-06`).**
  - Added `pkg/xlsx` backed by `github.com/xuri/excelize/v2` with streaming writes, typed numbers/dates/booleans, formula-injection neutralization, frozen headers, auto-filters, auto-fitted column widths, multi-sheet `FromMarkdown`, and native Excel charts or embedded chart PNGs.
  - Added `FileService.ExportTable` and `FileService.RenderXlsx`, the approval-gated `export_xlsx` and read-only `inspect_table` agent tools, Markdown table `.xlsx` export in `EditorPane`, and `blitz data query ... --xlsx` in the CLI.
- **Vega-Lite data visualization (`VIZ-01`–`VIZ-06`).**
  - Added lazy-loaded Vega-Lite rendering (`ChartBlock`) for ```` ```chart ```` and ```` ```vega-lite ```` blocks in chat, Markdown previews, Visual Editor, and PDF/DOCX exports, with Material 3 light/dark theme sync, strict remote-URL blocking (`DSK-24`), pan/zoom, and PNG export.
  - Added a no-code **Chart** tab (`TableChartPanel`) in `TableView` and `DataTableView` backed by server-side `AggregateTable` for large datasets and direct Excel export with embedded charts.
