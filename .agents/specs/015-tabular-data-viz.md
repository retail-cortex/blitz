# 015 — Tabular Data Display, Inline Editing, Excel Export, and Data Visualization

## Overview
Upgrade Blitz's tabular data capabilities across the Go engine, Connect RPC layer, Desktop UI, and CLI for v1.6.1.

## Requirements

### Tabular Display & Multi-Format Viewing
- **TAB-01**: `pkg/engine/table` MUST generalize reading via a `RowSource` interface supporting `.csv`, `.tsv`, `.tab`, `.xlsx`, `.parquet`, `.jsonl`, and `.ndjson` files.
- **TAB-02**: `pkg/engine/table` MUST compute bounded per-column summary statistics (`Distinct`, `Sum`, `Mean`, `Min`, `Max`, `Empty`) during table reads.
- **TAB-03**: `pkg/engine/table` MUST support server-side `Aggregate` queries (up to 2 `group_by` dimensions with date bucketing or numeric histogram bins, and `count`/`sum`/`avg`/`min`/`max` measures) with bounded group memory.
- **TAB-04**: Desktop UI MUST provide a shared `DataGrid` component used by `TableView` (workspace files) and `DataTableView` (SQL/data results) with sticky headers, type-aware cell formatting, column stats, keyboard navigation, and copy actions.
- **TAB-05**: `Markdown.tsx` MUST render GFM tables with copy (CSV/Markdown), `.xlsx` export, interactive sort/filter, and inline chart toggle.
- **TAB-06**: `MessageEntries.tsx` MUST detect structured tabular tool outputs and render a collapsible `DataTableView` preview.

### Inline Table Editing
- **TAB-07**: `pkg/engine/table` and `pkg/xlsx` MUST support targeted edits (`UpdateCell`, `InsertRow`, `DeleteRows`, `AddColumn`, `RenameColumn`) for CSV/TSV and `.xlsx` files.
- **TAB-08**: `Workspace.EditTable` and `FileService.EditTable` MUST enforce `READ_ONLY` mount checks (`FIL-11`), optimistic-concurrency SHA-256 `version` checks (`FIL-15`), atomic writes, and user-edit notifications (`FIL-20`).
- **TAB-09**: `DataGrid` and `TableView` MUST support inline cell editing, multi-cell TSV/CSV paste, row/column mutations, and local undo/redo, while coordinating with open CodeMirror buffers.

### Excel (`.xlsx`) Export & Reading
- **XLS-01**: `pkg/xlsx` MUST wrap `github.com/xuri/excelize/v2` for reading, editing, and writing `.xlsx` workbooks with streaming support for large sheets.
- **XLS-02**: `pkg/xlsx` MUST preserve typed cells (numbers, ISO dates/timestamps, booleans, nulls), neutralize formula injection on untrusted strings (`SetCellStr`), and apply frozen headers, auto-filters, and bounded column widths.
- **XLS-03**: `pkg/xlsx` MUST support multi-sheet workbooks, `FromDataTable`, `FromRows`, `FromMarkdown`, and optional native Excel charts or embedded PNG charts.
- **XLS-04**: `FileService` MUST expose `ExportTable` (exporting filtered/sorted workspace tables to `.xlsx` or `.csv`) and `RenderXlsx` (rendering structured sheets or Markdown tables to `.xlsx` bytes).
- **XLS-05**: `pkg/engine/tools/export_xlsx.go` MUST provide an approval-gated `export_xlsx` agent tool with `/undo` checkpointing, and `inspect_table.go` MUST provide bounded schema/stats/sample inspection for tabular files.
- **XLS-06**: `blitz data query` CLI MUST support `--xlsx <path>` to export query results directly to `.xlsx`.

### Data Visualization (Vega-Lite)
- **VIZ-01**: Desktop UI MUST lazy-load `vega` and `vega-lite` in a separate Vite chunk (`apps/desktop/web/src/charts/`).
- **VIZ-02**: The Vega-Lite loader MUST block all remote/network URLs (`DSK-24`) and disable unsafe JS expressions; workspace-local `data.file` references MUST resolve through `FileService.ReadTable` / `AggregateTable`.
- **VIZ-03**: `ChartBlock.tsx` MUST render ```` ```chart ```` and ```` ```vega-lite ```` fenced blocks in chat, Markdown previews, and Visual Editor with M3 light/dark theme sync, pan/zoom, source toggle, and PNG/SVG export.
- **VIZ-04**: `TableChartPanel.tsx` MUST provide a no-code **Chart** tab inside `TableView` and `DataTableView` backed by `AggregateTable` for large files.
- **VIZ-05**: `printPage.ts` and `EditorPane.tsx` MUST render `.chart-block` elements in light theme for PDF export and rasterize them to 2× PNGs for DOCX export.
- **VIZ-06**: Agent system prompts MUST document the ```` ```chart ```` fenced JSON schema alongside `## Diagrams`.
