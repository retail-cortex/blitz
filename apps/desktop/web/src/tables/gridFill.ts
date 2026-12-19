/**
 * Copyright 2026 Retail Cortex
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

// Pure selection bounds & series-fill computation helpers for DataGrid.

import { generateFillValue } from "./formula";

/** Zero-based cell coordinates inside DataGrid. */
export interface GridCoord {
  rIdx: number;
  cIdx: number;
}

/** Normalized inclusive selection rectangle inside DataGrid. */
export interface GridBounds {
  rMin: number;
  rMax: number;
  cMin: number;
  cMax: number;
}

/** Computes the fill axis and target cell bounds when dragging the fill handle from sel to target. */
export function computeFillBounds(sel: GridBounds, target: GridCoord): { axis: "row" | "col"; bounds: GridBounds } | null {
  const drDown = target.rIdx - sel.rMax;
  const drUp = sel.rMin - target.rIdx;
  const dcRight = target.cIdx - sel.cMax;
  const dcLeft = sel.cMin - target.cIdx;
  const maxVert = Math.max(drDown, drUp);
  const maxHoriz = Math.max(dcRight, dcLeft);
  if (maxVert <= 0 && maxHoriz <= 0) return null;
  if (maxVert >= maxHoriz) {
    return drDown > 0
      ? { axis: "row", bounds: { rMin: sel.rMax + 1, rMax: target.rIdx, cMin: sel.cMin, cMax: sel.cMax } }
      : { axis: "row", bounds: { rMin: target.rIdx, rMax: sel.rMin - 1, cMin: sel.cMin, cMax: sel.cMax } };
  }
  return dcRight > 0
    ? { axis: "col", bounds: { rMin: sel.rMin, rMax: sel.rMax, cMin: sel.cMax + 1, cMax: target.cIdx } }
    : { axis: "col", bounds: { rMin: sel.rMin, rMax: sel.rMax, cMin: target.cIdx, cMax: sel.cMin - 1 } };
}

/** Returns true when (rIdx, cIdx) falls inside b. */
export function inGridBounds(b: GridBounds | null, rIdx: number, cIdx: number): boolean {
  return !!b && rIdx >= b.rMin && rIdx <= b.rMax && cIdx >= b.cMin && cIdx <= b.cMax;
}

/** Generates batched update_cell edits for filling bounds from selBounds along axis. */
export function buildFillEdits(
  selBounds: GridBounds,
  bounds: GridBounds,
  axis: "row" | "col",
  rows: readonly { number: number }[],
  cellInputValue: (rIdx: number, cIdx: number) => string,
): Array<{ op: "update_cell"; row: number; col: number; value: string }> {
  const edits: Array<{ op: "update_cell"; row: number; col: number; value: string }> = [];
  if (axis === "row") {
    const srcRows = selBounds.rMax - selBounds.rMin + 1;
    const down = bounds.rMin > selBounds.rMax;
    for (let r = bounds.rMin; r <= bounds.rMax; r++) {
      const targetRow = rows[r];
      if (!targetRow) continue;
      const dist = down ? r - selBounds.rMax : r - selBounds.rMin;
      const srcR = selBounds.rMin + (((dist % srcRows) + srcRows) % srcRows);
      const step = r - srcR;
      for (let c = bounds.cMin; c <= bounds.cMax; c++) {
        edits.push({ op: "update_cell", row: targetRow.number, col: c, value: generateFillValue(cellInputValue(srcR, c), step, "row") });
      }
    }
    return edits;
  }
  const srcCols = selBounds.cMax - selBounds.cMin + 1;
  const right = bounds.cMin > selBounds.cMax;
  for (let c = bounds.cMin; c <= bounds.cMax; c++) {
    const dist = right ? c - selBounds.cMax : c - selBounds.cMin;
    const srcC = selBounds.cMin + (((dist % srcCols) + srcCols) % srcCols);
    const step = c - srcC;
    for (let r = bounds.rMin; r <= bounds.rMax; r++) {
      const targetRow = rows[r];
      if (!targetRow) continue;
      edits.push({ op: "update_cell", row: targetRow.number, col: c, value: generateFillValue(cellInputValue(r, srcC), step, "col") });
    }
  }
  return edits;
}
