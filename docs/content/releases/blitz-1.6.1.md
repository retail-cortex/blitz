---
title: Blitz 1.6.1
weight: 10
---

Blitz 1.6.1 upgrades tabular data across the engine, Desktop IDE, and CLI with **multi-format spreadsheet viewing, formulas, and inline editing**, **typed Excel (`.xlsx`) export**, **lazy-loaded Vega-Lite data visualization**, and **inline expandable review comment threads**.

### What's new & better

- **Multi-format tabular display, spreadsheet editing, & formulas (`TAB-01`–`TAB-09`).**
  - Generalized `pkg/engine/table` around a streaming `RowSource` interface supporting `.csv`, `.tsv`, `.tab`, multi-sheet `.xlsx`, Apache Parquet (`.parquet`), and `.jsonl`/`.ndjson`, with bounded per-column summary statistics (`Distinct`, `Sum`, `Mean`, `Min`, `Max`, `Empty`) and server-side `AggregateTable` grouping/time-bucketing.
  - Added `DataGrid` and `clientTable` across `TableView`, `DataTableView`, `MarkdownTable`, and tabular `ToolRow` previews with sticky headers, Excel-style column letter headers (`A`, `B`, `C`…), bottom `.xlsx` sheet tabs, column stats tooltips, CSV/Markdown copy, multi-cell paste, undo/redo, `FILE_CHANGED` conflict guards, and `READ_ONLY` enforcement.
  - Added live `.xlsx` formula evaluation (`=SUM(B2:B5)`, etc.), an active-cell `fx` formula bar with function/column-range autocomplete, a drag/double-click series fill handle with relative reference shifting and date/number incrementing, and persisted `.xlsx` cell formatting (`Bold`, `Italic`, alignment, `Currency`, `Percent`, `Number`, `Integer`, `Date`).
- **Typed Excel (`.xlsx`) export & reading (`XLS-01`–`XLS-06`).**
  - Added `pkg/xlsx` backed by `github.com/xuri/excelize/v2` with streaming writes, typed numbers/dates/booleans, formula-injection neutralization, frozen headers, auto-filters, auto-fitted column widths, multi-sheet `FromMarkdown`, and native Excel charts or embedded chart PNGs.
  - Added `FileService.ExportTable` and `FileService.RenderXlsx`, the approval-gated `export_xlsx` and read-only `inspect_table` agent tools, Markdown table `.xlsx` export in `EditorPane`, and `blitz data query ... --xlsx` in the CLI.
- **Vega-Lite data visualization (`VIZ-01`–`VIZ-06`).**
  - Added lazy-loaded Vega-Lite rendering (`ChartBlock`) for ```` ```chart ```` and ```` ```vega-lite ```` blocks in chat, Markdown previews, Visual Editor, and PDF/DOCX exports (including relative `data.file` resolution), with Material 3 light/dark theme sync, strict remote-URL blocking (`DSK-24`), pan/zoom, and PNG export.
  - Added a no-code **Chart** tab (`TableChartPanel`) in `TableView` and `DataTableView` with session-persisted chart configuration, server-side `AggregateTable` for large datasets, and direct Excel export with embedded charts.
- **Inline expandable review comment threads (`REV-01`–`REV-02`, `DESK-03`).**
  - Rendered `/plan`, Spec Visual Editor, and Diff review comments inline directly beneath their anchored lines/blocks using a persistent gutter comment icon to expand or collapse threads and edit or reply in place.
