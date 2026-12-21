/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import { EditorSelection, EditorState } from "@codemirror/state";
import { describe, expect, it } from "vitest";
import { tabAction } from "./codemirror";

// Where the cursor is (|) and what Tab does there.
describe("Tab", () => {
  it.each([
    ["|fmt.Println()", "indent"],
    ["    |x := 1", "indent"],
    ["\t\t|", "indent"],
    ["x :=|", "complete"],
    ["fmt.|", "complete"],
    ["os.pa|", "complete"],
    ["x := 1 |", "insert"],
    ["x\t|", "insert"],
  ])("%j: %s", (text, want) => {
    const at = text.indexOf("|");
    const state = EditorState.create({ doc: text.replace("|", ""), selection: EditorSelection.cursor(at) });
    expect(tabAction(state)).toBe(want);
  });

  it("indents over a selection, and completes only when every cursor is in a word", () => {
    const doc = "foo\nbar ";
    expect(tabAction(EditorState.create({ doc, selection: EditorSelection.range(0, 3) }))).toBe("indent");
    const two = (a: number, b: number) => EditorState.create({ doc, selection: EditorSelection.create([EditorSelection.cursor(a), EditorSelection.cursor(b)]), extensions: EditorState.allowMultipleSelections.of(true) });
    expect(tabAction(two(3, 7))).toBe("complete"); // one in a word, one after a blank
    expect(tabAction(two(0, 4))).toBe("indent");
  });
});
