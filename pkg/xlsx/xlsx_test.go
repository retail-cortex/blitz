// Copyright 2026 Retail Cortex
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package xlsx

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/retail-cortex/blitz/pkg/markdown"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/xuri/excelize/v2"
)

func TestRenderAndReadRoundTrip(t *testing.T) {
	// Implements: XLS-01, XLS-02, XLS-03
	dt := time.Date(2026, 3, 15, 0, 0, 0, 0, time.UTC)
	ts := time.Date(2026, 3, 15, 14, 30, 0, 0, time.UTC)

	wb := Workbook{
		Title:  "Sales Report",
		Author: "Blitz",
		Sheets: []Sheet{
			{
				Name: "Summary: Q1/Q2 [2026]",
				Columns: []Column{
					{Name: "Region", Type: TypeString},
					{Name: "Units", Type: TypeInteger},
					{Name: "Revenue", Type: TypeNumber},
					{Name: "Active", Type: TypeBoolean},
					{Name: "Date", Type: TypeDate},
					{Name: "Updated", Type: TypeTimestamp},
				},
				Rows: [][]any{
					{"North", 42, 1234.5, true, dt, ts},
					{"=CMD|' /C calc'!A0", json.Number("7"), json.Number("99.25"), false, "2026-04-01", "2026-04-01T08:00:00Z"},
					{"South", int64(0), math.NaN(), nil, "", ""},
				},
				FreezeHeader: true,
				AutoFilter:   true,
			},
			{
				Name:         "Summary: Q1/Q2 [2026]", // duplicate name should be deduplicated
				Columns:      []Column{{Name: "Note"}},
				Rows:         [][]any{{"Second"}},
				FreezeHeader: true,
			},
		},
	}

	data, err := Render(wb)
	require.NoError(t, err)
	require.NotEmpty(t, data)

	// Verify formula injection defense: cell A3 must not have a formula.
	f, err := excelize.OpenReader(bytes.NewReader(data))
	require.NoError(t, err)
	defer func() { _ = f.Close() }()

	sheets := f.GetSheetList()
	require.Len(t, sheets, 2)
	assert.NotEqual(t, sheets[0], sheets[1])
	assert.LessOrEqual(t, len(sheets[0]), 31)

	formula, err := f.GetCellFormula(sheets[0], "A3")
	require.NoError(t, err)
	assert.Empty(t, formula)
	val, err := f.GetCellValue(sheets[0], "A3")
	require.NoError(t, err)
	assert.Equal(t, "=CMD|' /C calc'!A0", val)

	// Stream back through OpenSheet.
	it, err := OpenSheet(bytes.NewReader(data), "")
	require.NoError(t, err)
	defer func() { _ = it.Close() }()
	assert.Equal(t, sheets, it.Sheets())
	assert.Equal(t, sheets[0], it.ActiveSheet())
	assert.Equal(t, []string{"Region", "Units", "Revenue", "Active", "Date", "Updated"}, it.Columns())

	var readRows [][]string
	for {
		r, err := it.Next()
		if err == io.EOF {
			break
		}
		require.NoError(t, err)
		readRows = append(readRows, r)
	}
	require.Len(t, readRows, 3)
	assert.Equal(t, "North", readRows[0][0])
	assert.Equal(t, "42", readRows[0][1])
}

func TestStreamWriterLargeSheet(t *testing.T) {
	// Implements: XLS-01
	rows := make([][]any, streamRowThreshold+150)
	for i := range rows {
		rows[i] = []any{fmt.Sprintf("item-%d", i), i, float64(i) * 1.5, i%2 == 0, "2026-01-02"}
	}
	wb := Workbook{
		Sheets: []Sheet{{
			Name: "Large",
			Columns: []Column{
				{Name: "Name", Type: TypeString},
				{Name: "Count", Type: TypeInteger},
				{Name: "Amount", Type: TypeNumber},
				{Name: "Ok", Type: TypeBoolean},
				{Name: "Day", Type: TypeDate},
			},
			Rows:         rows,
			FreezeHeader: true,
			AutoFilter:   true,
		}},
	}
	data, err := Render(wb)
	require.NoError(t, err)

	it, err := OpenSheet(bytes.NewReader(data), "Large")
	require.NoError(t, err)
	defer func() { _ = it.Close() }()
	count := 0
	for {
		_, err := it.Next()
		if err == io.EOF {
			break
		}
		require.NoError(t, err)
		count++
	}
	assert.Equal(t, len(rows), count)
}

func TestChartsNativeAndPNG(t *testing.T) {
	// Implements: XLS-03
	img := image.NewRGBA(image.Rect(0, 0, 16, 16))
	img.Set(0, 0, color.RGBA{R: 255, A: 255})
	var pngBuf bytes.Buffer
	require.NoError(t, png.Encode(&pngBuf, img))

	wb := Workbook{
		Sheets: []Sheet{{
			Name: "Metrics",
			Columns: []Column{
				{Name: "Month", Type: TypeString},
				{Name: "Sales", Type: TypeInteger},
			},
			Rows: [][]any{
				{"Jan", 100},
				{"Feb", 150},
			},
			Charts: []ChartSpec{
				{Type: "col", Title: "Monthly Sales", CategoriesCol: 0, SeriesCols: []int{1}},
				{PNG: pngBuf.Bytes()},
			},
		}},
	}
	data, err := Render(wb)
	require.NoError(t, err)
	require.NotEmpty(t, data)
}

func TestFromStringsAndFromMarkdown(t *testing.T) {
	// Implements: XLS-03
	wb1 := FromStrings("Data", []string{"A", "B"}, []ColumnType{TypeString, TypeInteger}, [][]string{{"x", "10"}, {"y", "20"}})
	b1, err := Render(wb1)
	require.NoError(t, err)
	require.NotEmpty(t, b1)

	md := []byte(`# Q1 Revenue

| Region | Revenue |
| --- | --- |
| North | 100.5 |
| South | 200 |

## Headcount

| Team | Count |
| --- | --- |
| Eng | 12 |
`)
	wb2, err := FromMarkdown(md)
	require.NoError(t, err)
	require.Len(t, wb2.Sheets, 2)
	assert.Equal(t, "Q1 Revenue", wb2.Sheets[0].Name)
	assert.Equal(t, TypeNumber, wb2.Sheets[0].Columns[1].Type)
	assert.Equal(t, "Headcount", wb2.Sheets[1].Name)
	assert.Equal(t, TypeInteger, wb2.Sheets[1].Columns[1].Type)

	b2, err := Render(wb2)
	require.NoError(t, err)
	require.NotEmpty(t, b2)
}

func TestApplyEdits(t *testing.T) {
	// Implements: TAB-07
	wb := Workbook{
		Sheets: []Sheet{
			{
				Name:    "Main",
				Columns: []Column{{Name: "Name"}, {Name: "Score"}},
				Rows:    [][]any{{"Alice", "10"}, {"Bob", "20"}, {"Carol", "30"}},
			},
			{
				Name:    "Keep",
				Columns: []Column{{Name: "K"}},
				Rows:    [][]any{{"untouched"}},
			},
		},
	}
	orig, err := Render(wb)
	require.NoError(t, err)

	updated, err := ApplyEdits(orig, "Main", []Edit{
		{Op: EditUpdateCell, Row: 1, Col: 1, Value: "15"},
		{Op: EditInsertRow, Row: 2, Values: []string{"Dave", "25"}},
		{Op: EditDeleteRows, Rows: []int{4}}, // Carol shifted to row 4
		{Op: EditAddColumn, Name: "Grade"},
		{Op: EditRenameColumn, Col: 0, Name: "Student"},
	})
	require.NoError(t, err)

	it, err := OpenSheet(bytes.NewReader(updated), "Main")
	require.NoError(t, err)
	defer func() { _ = it.Close() }()
	assert.Equal(t, []string{"Student", "Score", "Grade"}, it.Columns())

	var got [][]string
	for {
		r, err := it.Next()
		if err == io.EOF {
			break
		}
		require.NoError(t, err)
		got = append(got, r)
	}
	require.Len(t, got, 3)
	assert.Equal(t, []string{"Alice", "15"}, got[0])
	assert.Equal(t, []string{"Dave", "25"}, got[1])
	assert.Equal(t, []string{"Bob", "20"}, got[2])

	// Other sheet preserved.
	it2, err := OpenSheet(bytes.NewReader(updated), "Keep")
	require.NoError(t, err)
	defer func() { _ = it2.Close() }()
	r, err := it2.Next()
	require.NoError(t, err)
	assert.Equal(t, []string{"untouched"}, r)
}

func TestReadAndEditErrors(t *testing.T) {
	_, err := OpenSheet(bytes.NewReader([]byte("not a zip")), "")
	assert.Error(t, err)

	wb := FromStrings("S1", []string{"A"}, nil, [][]string{{"1"}})
	data, err := Render(wb)
	require.NoError(t, err)

	_, err = OpenSheet(bytes.NewReader(data), "Missing")
	assert.Error(t, err)

	_, err = ApplyEdits(data, "S1", []Edit{{Op: EditUpdateCell, Row: 0, Col: 0, Value: "x"}})
	assert.Error(t, err)

	_, err = ApplyEdits(data, "S1", []Edit{{Op: "bogus"}})
	assert.Error(t, err)
}

// rewriteZip copies an .xlsx zip archive while optionally modifying or omitting entries.
func rewriteZip(t *testing.T, orig []byte, mutate func(name string, content []byte) (newContent []byte, keep bool)) []byte {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(orig), int64(len(orig)))
	require.NoError(t, err)
	var out bytes.Buffer
	zw := zip.NewWriter(&out)
	for _, f := range zr.File {
		rc, err := f.Open()
		require.NoError(t, err)
		b, err := io.ReadAll(rc)
		require.NoError(t, rc.Close())
		require.NoError(t, err)
		nb, keep := mutate(f.Name, b)
		if !keep {
			continue
		}
		w, err := zw.Create(f.Name)
		require.NoError(t, err)
		_, err = w.Write(nb)
		require.NoError(t, err)
	}
	require.NoError(t, zw.Close())
	return out.Bytes()
}

func makeZeroSheetXLSX(t *testing.T) []byte {
	t.Helper()
	base, err := Render(Workbook{Sheets: []Sheet{{Name: "S1"}}})
	require.NoError(t, err)
	return rewriteZip(t, base, func(name string, content []byte) ([]byte, bool) {
		if name == "xl/workbook.xml" {
			s := string(content)
			start := strings.Index(s, "<sheets>")
			end := strings.Index(s, "</sheets>")
			require.Greater(t, start, 0)
			require.Greater(t, end, start)
			s = s[:start] + "<sheets></sheets>" + s[end+len("</sheets>"):]
			return []byte(s), true
		}
		return content, true
	})
}

func TestWriteAndRenderEdgeCases(t *testing.T) {
	t.Run("empty workbook creates default Sheet1", func(t *testing.T) {
		data, err := Render(Workbook{})
		require.NoError(t, err)
		it, err := OpenSheet(bytes.NewReader(data), "")
		require.NoError(t, err)
		defer func() { _ = it.Close() }()
		assert.Equal(t, []string{"Sheet1"}, it.Sheets())
	})

	t.Run("render returns error on invalid PNG chart", func(t *testing.T) {
		_, err := Render(Workbook{
			Sheets: []Sheet{{
				Name:   "BadChart",
				Charts: []ChartSpec{{PNG: []byte("not a valid png")}},
			}},
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "embed chart png")
	})

	t.Run("render returns error on invalid sheet names with single quotes", func(t *testing.T) {
		_, err := Render(Workbook{
			Sheets: []Sheet{{Name: "'leading'"}},
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "rename sheet")

		_, err = Render(Workbook{
			Sheets: []Sheet{{Name: "Valid"}, {Name: "'second'"}},
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "new sheet")
	})

	t.Run("writeTypedCell and writeStringOrTyped all types", func(t *testing.T) {
		wb := Workbook{
			Sheets: []Sheet{{
				Name: "Types",
				Columns: []Column{
					{Name: "U64", Type: TypeInteger},
					{Name: "BadNum", Type: TypeNumber},
					{Name: "Custom", Type: TypeOther},
					{Name: "BoolStr", Type: TypeBoolean},
					{Name: "BadDate", Type: TypeDate},
					{Name: "LongText", Type: TypeString},
				},
				Rows: [][]any{
					{
						uint64(42),
						json.Number("NaN"),
						struct{ A int }{A: 7},
						"true",
						"not-a-date",
						strings.Repeat("x", 60),
						"extra-col-beyond-headers",
					},
				},
			}},
		}
		data, err := Render(wb)
		require.NoError(t, err)
		it, err := OpenSheet(bytes.NewReader(data), "Types")
		require.NoError(t, err)
		defer func() { _ = it.Close() }()
		row, err := it.Next()
		require.NoError(t, err)
		assert.Equal(t, "42", row[0])
		assert.Equal(t, "NaN", row[1])
		assert.Equal(t, "{7}", row[2])
		assert.Equal(t, "TRUE", strings.ToUpper(row[3]))
		assert.Equal(t, "not-a-date", row[4])
	})

	t.Run("mapChartType covers all chart types", func(t *testing.T) {
		cases := []struct {
			name string
			in   string
			want excelize.ChartType
		}{
			{"bar", "bar", excelize.Bar},
			{"line", "LINE", excelize.Line},
			{"area", " area ", excelize.Area},
			{"pie", "pie", excelize.Pie},
			{"scatter", "scatter", excelize.Scatter},
			{"default", "col", excelize.Col},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				assert.Equal(t, tc.want, mapChartType(tc.in))
			})
		}
	})

	t.Run("attachCharts edge cases and errors", func(t *testing.T) {
		f := excelize.NewFile()
		defer func() { _ = f.Close() }()

		// 0 columns -> anchorCol clamped to 2; invalid/empty chart specs skipped cleanly.
		err := attachCharts(f, "Sheet1", Sheet{
			Rows: [][]any{{"Jan", 10}},
			Charts: []ChartSpec{
				{Type: "bar"}, // no SeriesCols -> continue
				{Type: "line", CategoriesCol: -1, SeriesCols: []int{0}}, // bad CategoriesCol -> continue
				{Type: "pie", CategoriesCol: 0, SeriesCols: []int{-1}},  // all SeriesCols bad -> len(series)==0 -> continue
			},
		})
		require.NoError(t, err)

		// Anchor column beyond Excel max triggers CoordinatesToCellName error.
		err = attachCharts(f, "Sheet1", Sheet{
			Columns: make([]Column, 16383),
			Charts:  []ChartSpec{{Type: "bar"}},
		})
		assert.Error(t, err)

		// AddChart on nonexistent sheet triggers error.
		err = attachCharts(f, "DoesNotExist", Sheet{
			Columns: []Column{{Name: "A"}, {Name: "B"}},
			Rows:    [][]any{{"Jan", 10}},
			Charts:  []ChartSpec{{Type: "bar", Title: "T", CategoriesCol: 0, SeriesCols: []int{1}}},
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "add chart")
	})

	t.Run("writeSheet error paths", func(t *testing.T) {
		f := excelize.NewFile()
		defer func() { _ = f.Close() }()
		styles, err := newWorkbookStyles(f)
		require.NoError(t, err)

		// Stream mode on missing sheet fails NewStreamWriter.
		err = writeSheet(f, "Missing", Sheet{Rows: make([][]any, streamRowThreshold+1)}, styles)
		assert.Error(t, err)

		// Stream mode with >16384 columns on row 200 (past computeColWidths's 200-row sample) fails sw.SetRow.
		fStream := excelize.NewFile()
		defer func() { _ = fStream.Close() }()
		stStream, err := newWorkbookStyles(fStream)
		require.NoError(t, err)
		streamRows := make([][]any, streamRowThreshold+1)
		streamRows[200] = make([]any, 16385)
		err = writeSheet(fStream, "Sheet1", Sheet{Rows: streamRows}, stStream)
		assert.Error(t, err)

		// Non-stream mode with >16384 nil cells on row 200 fails CoordinatesToCellName.
		fWide := excelize.NewFile()
		defer func() { _ = fWide.Close() }()
		stWide, err := newWorkbookStyles(fWide)
		require.NoError(t, err)
		wideRows := make([][]any, 201)
		wideRows[200] = make([]any, 16385)
		err = writeSheet(fWide, "Sheet1", Sheet{Rows: wideRows}, stWide)
		assert.Error(t, err)

		// Non-stream mode on missing sheet with columns fails SetCellStr.
		err = writeSheet(f, "Missing", Sheet{Columns: []Column{{Name: "A"}}}, styles)
		assert.Error(t, err)

		// Non-stream mode on missing sheet with no columns fails writeTypedCell.
		err = writeSheet(f, "Missing", Sheet{Rows: [][]any{{"v"}}}, styles)
		assert.Error(t, err)
	})

	t.Run("toStreamCell covers all types and fallbacks", func(t *testing.T) {
		styles := workbookStyles{header: 1, integer: 2, number: 3, date: 4, timestamp: 5}
		dt := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
		ts := time.Date(2026, 5, 1, 14, 30, 0, 0, time.UTC)

		cases := []struct {
			name      string
			val       any
			ct        ColumnType
			wantStyle int
			wantVal   any
		}{
			{"nil", nil, TypeString, 0, nil},
			{"int", 5, TypeInteger, styles.integer, 5},
			{"int64", int64(9), TypeInteger, styles.integer, int64(9)},
			{"float64", 1.5, TypeNumber, styles.number, 1.5},
			{"float64 NaN", math.NaN(), TypeNumber, 0, "NaN"},
			{"float64 Inf", math.Inf(1), TypeNumber, 0, "+Inf"},
			{"bool", true, TypeBoolean, 0, true},
			{"time date", dt, TypeDate, styles.date, dt},
			{"time timestamp", ts, TypeTimestamp, styles.timestamp, ts},
			{"empty string", "", TypeString, 0, nil},
			{"string integer", "42", TypeInteger, styles.integer, int64(42)},
			{"string number", "3.25", TypeNumber, styles.number, 3.25},
			{"string date", "2026-05-01", TypeDate, styles.date, dt},
			{"string timestamp", "2026-05-01T14:30:00Z", TypeTimestamp, styles.timestamp, ts},
			{"string invalid date", "nope", TypeDate, 0, "nope"},
			{"default fallback", uint64(7), TypeOther, 0, "7"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				got := toStreamCell(tc.val, tc.ct, styles)
				assert.Equal(t, tc.wantStyle, got.StyleID)
				assert.Equal(t, tc.wantVal, got.Value)
			})
		}
	})

	t.Run("sanitizeSheetName edge cases", func(t *testing.T) {
		used := map[string]int{}
		assert.Equal(t, "Sheet1", sanitizeSheetName("??*", 1, used))
		long := strings.Repeat("a", 40)
		s1 := sanitizeSheetName(long, 2, used)
		assert.Len(t, []rune(s1), 31)
		s2 := sanitizeSheetName(long, 3, used)
		assert.Len(t, []rune(s2), 31)
		assert.NotEqual(t, s1, s2)
	})
}

func TestConvertEdgeCases(t *testing.T) {
	t.Run("FromMarkdown without heading, code spans, negative numbers, and empty columns", func(t *testing.T) {
		md := []byte("| Code | NegInt | NegFloat | Empty | Weird |\n" +
			"| --- | --- | --- | --- | --- |\n" +
			"| `foo` | -10 | -1.5 |  | - |\n" +
			"| `bar` |  | 2.5 |  | 1.2.3 |\n" +
			"| baz | 20 | 3 |  | +5 |\n")
		wb, err := FromMarkdown(md)
		require.NoError(t, err)
		require.Len(t, wb.Sheets, 1)
		s := wb.Sheets[0]
		assert.Equal(t, "Table 1", s.Name)
		assert.Equal(t, TypeString, s.Columns[0].Type)
		assert.Equal(t, TypeInteger, s.Columns[1].Type)
		assert.Equal(t, TypeNumber, s.Columns[2].Type)
		assert.Equal(t, TypeString, s.Columns[3].Type)
		assert.Equal(t, TypeString, s.Columns[4].Type)
		assert.Equal(t, "foo", s.Rows[0][0])
	})

	t.Run("inferColumnType jagged rows and clean number checks", func(t *testing.T) {
		rows := [][]any{{"1"}, {"2", "3"}}
		assert.Equal(t, TypeInteger, inferColumnType(rows, 1))

		assert.False(t, isCleanInt(""))
		assert.False(t, isCleanInt("+1"))
		assert.False(t, isCleanInt("=1"))
		assert.False(t, isCleanInt("@1"))
		assert.False(t, isCleanInt("-"))
		assert.True(t, isCleanInt("-42"))

		assert.False(t, isCleanFloat(""))
		assert.False(t, isCleanFloat("+1.0"))
		assert.False(t, isCleanFloat("=1.0"))
		assert.False(t, isCleanFloat("@1.0"))
		assert.False(t, isCleanFloat("1.2.3"))
		assert.True(t, isCleanFloat("-3.14"))
	})

	t.Run("extractNodeText handles soft line breaks", func(t *testing.T) {
		doc, src := markdown.Parse([]byte("hello\nworld\n"))
		got := extractNodeText(doc, src)
		assert.Equal(t, "hello world", got)
	})
}

func TestReadAndEditComprehensive(t *testing.T) {
	t.Run("OpenSheet preserves blank rows so row indices stay aligned", func(t *testing.T) {
		f := excelize.NewFile()
		defer func() { _ = f.Close() }()
		require.NoError(t, f.SetCellStr("Sheet1", "A1", "Name"))
		require.NoError(t, f.SetCellStr("Sheet1", "A2", "Alice"))
		// Row 3 intentionally left blank (with empty string cell).
		require.NoError(t, f.SetCellStr("Sheet1", "A3", ""))
		require.NoError(t, f.SetCellStr("Sheet1", "A4", "Bob"))
		var buf bytes.Buffer
		require.NoError(t, f.Write(&buf))

		it, err := OpenSheet(bytes.NewReader(buf.Bytes()), "")
		require.NoError(t, err)
		defer func() { _ = it.Close() }()
		r1, err := it.Next()
		require.NoError(t, err)
		assert.Equal(t, []string{"Alice"}, r1)
		r2, err := it.Next()
		require.NoError(t, err)
		assert.Empty(t, r2)
		r3, err := it.Next()
		require.NoError(t, err)
		assert.Equal(t, []string{"Bob"}, r3)
		_, err = it.Next()
		assert.ErrorIs(t, err, io.EOF)
	})

	t.Run("zero-sheet workbook errors on OpenSheet and ApplyEdits", func(t *testing.T) {
		zeroSheet := makeZeroSheetXLSX(t)
		_, err := OpenSheet(bytes.NewReader(zeroSheet), "")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "no sheets")

		_, err = ApplyEdits(zeroSheet, "", nil)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "no sheets")
	})

	t.Run("corrupt worksheet XML and invalid sheet name errors on OpenSheet", func(t *testing.T) {
		base, err := Render(FromStrings("S1", []string{"A"}, nil, [][]string{{"1"}, {"2"}}))
		require.NoError(t, err)

		// Invalid sheet name in workbook.xml triggers f.Rows(target) error.
		badSheetName := rewriteZip(t, base, func(name string, content []byte) ([]byte, bool) {
			if name == "xl/workbook.xml" {
				return []byte(strings.ReplaceAll(string(content), `name="S1"`, `name="'bad'"`)), true
			}
			return content, true
		})
		_, err = OpenSheet(bytes.NewReader(badSheetName), "")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "read sheet")

		// Invalid cell coordinate in header row triggers rows.Columns() error in OpenSheet.
		badHeaderCell := rewriteZip(t, base, func(name string, content []byte) ([]byte, bool) {
			if name == "xl/worksheets/sheet1.xml" {
				return []byte(`<?xml version="1.0"?><worksheet><sheetData><row r="1"><c r="INVALID"><v>1</v></c></row></sheetData></worksheet>`), true
			}
			return content, true
		})
		_, err = OpenSheet(bytes.NewReader(badHeaderCell), "")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "read header row")

		// Invalid cell coordinate in data row triggers it.rows.Columns() error in Next().
		badDataCell := rewriteZip(t, base, func(name string, content []byte) ([]byte, bool) {
			if name == "xl/worksheets/sheet1.xml" {
				return []byte(`<?xml version="1.0"?><worksheet><sheetData><row r="1"><c r="A1" t="inlineStr"><is><t>H</t></is></c></row><row r="2"><c r="INVALID"><v>1</v></c></row></sheetData></worksheet>`), true
			}
			return content, true
		})
		it, err := OpenSheet(bytes.NewReader(badDataCell), "")
		require.NoError(t, err)
		_, err = it.Next()
		assert.Error(t, err)
		_ = it.Close()

		// First row exceeding Excel TotalRows leaves rows.err set so Next() returns it.rows.Error().
		maxRowOverflow := rewriteZip(t, base, func(name string, content []byte) ([]byte, bool) {
			if name == "xl/worksheets/sheet1.xml" {
				return []byte(`<?xml version="1.0"?><worksheet><sheetData><row r="1048577"><c r="A1"><v>1</v></c></row></sheetData></worksheet>`), true
			}
			return content, true
		})
		it2, err := OpenSheet(bytes.NewReader(maxRowOverflow), "")
		require.NoError(t, err)
		_, err = it2.Next()
		assert.Error(t, err)
		_ = it2.Close()
	})

	t.Run("ApplyEdits propagates worksheet write errors on corrupt tail XML", func(t *testing.T) {
		base, err := Render(FromStrings("S1", []string{"A"}, nil, [][]string{{"1"}}))
		require.NoError(t, err)
		// Valid row 1 so readHeaderCols succeeds via SAX, followed by malformed XML so
		// workSheetReader (full XML unmarshal) fails during each mutation.
		corruptTail := rewriteZip(t, base, func(name string, content []byte) ([]byte, bool) {
			if name == "xl/worksheets/sheet1.xml" {
				return []byte(`<?xml version="1.0"?><worksheet><sheetData><row r="1"><c r="A1" t="inlineStr"><is><t>A</t></is></c></row></sheetData></broken>`), true
			}
			return content, true
		})
		ops := []struct {
			name string
			edit Edit
		}{
			{"update_cell", Edit{Op: EditUpdateCell, Row: 1, Col: 0, Value: "x"}},
			{"insert_row_append", Edit{Op: EditInsertRow, Row: 0, Values: []string{"x"}}},
			{"delete_rows", Edit{Op: EditDeleteRows, Rows: []int{1}}},
			{"add_column", Edit{Op: EditAddColumn, Name: "B"}},
			{"rename_column", Edit{Op: EditRenameColumn, Col: 0, Name: "NewA"}},
		}
		for _, tc := range ops {
			t.Run(tc.name, func(t *testing.T) {
				_, err := ApplyEdits(corruptTail, "S1", []Edit{tc.edit})
				assert.Error(t, err)
			})
		}
	})

	t.Run("ApplyEdits default sheet, empty sheet append, delete noop/dupes, and error cases", func(t *testing.T) {
		// Invalid zip bytes.
		_, err := ApplyEdits([]byte("not a zip"), "", nil)
		assert.Error(t, err)

		// Empty sheet (no header row) with append insert (excelRow < 2 -> 2).
		emptyFile := excelize.NewFile()
		var emptyBuf bytes.Buffer
		require.NoError(t, emptyFile.Write(&emptyBuf))
		require.NoError(t, emptyFile.Close())

		out, err := ApplyEdits(emptyBuf.Bytes(), "", []Edit{
			{Op: EditInsertRow, Row: 0, Values: []string{"first"}},
		})
		require.NoError(t, err)
		f, err := excelize.OpenReader(bytes.NewReader(out))
		require.NoError(t, err)
		val, err := f.GetCellValue("Sheet1", "A2")
		require.NoError(t, err)
		assert.Equal(t, "first", val)
		require.NoError(t, f.Close())

		// Populated sheet: append row, empty delete, dupes/zero delete.
		pop, err := Render(FromStrings("S1", []string{"A", "B"}, nil, [][]string{{"1", "2"}, {"3", "4"}}))
		require.NoError(t, err)
		out2, err := ApplyEdits(pop, "", []Edit{
			{Op: EditInsertRow, Row: 0, Values: []string{"5", "6"}},
			{Op: EditDeleteRows, Rows: nil},
			{Op: EditDeleteRows, Rows: []int{0, 2, 2}},
		})
		require.NoError(t, err)
		it, err := OpenSheet(bytes.NewReader(out2), "")
		require.NoError(t, err)
		defer func() { _ = it.Close() }()
		var rows [][]string
		for {
			r, err := it.Next()
			if err == io.EOF {
				break
			}
			require.NoError(t, err)
			rows = append(rows, r)
		}
		assert.Equal(t, [][]string{{"1", "2"}, {"5", "6"}}, rows)

		// Error cases.
		errCases := []struct {
			name  string
			sheet string
			edit  Edit
		}{
			{"missing sheet", "Missing", Edit{}},
			{"update col overflow", "S1", Edit{Op: EditUpdateCell, Row: 1, Col: 20000, Value: "x"}},
			{"insert row overflow", "S1", Edit{Op: EditInsertRow, Row: 2000000, Values: []string{"x"}}},
			{"add column empty name", "S1", Edit{Op: EditAddColumn, Name: ""}},
			{"rename column negative col", "S1", Edit{Op: EditRenameColumn, Col: -1, Name: "X"}},
			{"rename column empty name", "S1", Edit{Op: EditRenameColumn, Col: 0, Name: ""}},
			{"rename column col overflow", "S1", Edit{Op: EditRenameColumn, Col: 20000, Name: "X"}},
		}
		for _, tc := range errCases {
			t.Run(tc.name, func(t *testing.T) {
				_, err := ApplyEdits(pop, tc.sheet, []Edit{tc.edit})
				assert.Error(t, err)
			})
		}
	})

	t.Run("ApplyEdits consecutive blank rows, typed values, and formula evaluation", func(t *testing.T) {
		base, err := Render(Workbook{
			Sheets: []Sheet{{
				Name: "Data",
				Columns: []Column{
					{Name: "Item", Type: TypeString},
					{Name: "Qty", Type: TypeInteger},
					{Name: "Price", Type: TypeNumber},
					{Name: "Total", Type: TypeNumber},
				},
				Rows: [][]any{
					{"Widget", 2, 10.5, nil},
					{"Gadget", 3, 20.0, nil},
				},
			}},
		})
		require.NoError(t, err)

		// Append two blank rows consecutively, then write formulas and typed values.
		step1, err := ApplyEdits(base, "Data", []Edit{
			{Op: EditInsertRow, Row: 0, Values: []string{"", "", "", ""}},
		})
		require.NoError(t, err)
		step2, err := ApplyEdits(step1, "Data", []Edit{
			{Op: EditInsertRow, Row: 0, Values: nil},
			{Op: EditUpdateCell, Row: 1, Col: 3, Value: "=B2*C2"},
			{Op: EditUpdateCell, Row: 2, Col: 3, Value: "=B3*C3"},
			{Op: EditUpdateCell, Row: 3, Col: 0, Value: "Subtotal"},
			{Op: EditUpdateCell, Row: 3, Col: 3, Value: "=SUM(D2:D3)"},
			{Op: EditUpdateCell, Row: 4, Col: 0, Value: "true"},
			{Op: EditUpdateCell, Row: 4, Col: 1, Value: "42"},
			{Op: EditUpdateCell, Row: 4, Col: 2, Value: "1.25"},
			{Op: EditUpdateCell, Row: 4, Col: 3, Value: "=UNKNOWNFUNC(A1)"},
		})
		require.NoError(t, err)

		it, err := OpenSheet(bytes.NewReader(step2), "Data")
		require.NoError(t, err)
		defer func() { _ = it.Close() }()

		var rows [][]string
		var formulas [][]string
		for {
			r, err := it.Next()
			if err == io.EOF {
				break
			}
			require.NoError(t, err)
			rows = append(rows, r)
			formulas = append(formulas, it.RowFormulas())
		}
		require.Len(t, rows, 4)
		assert.Equal(t, "21", rows[0][3])
		assert.Equal(t, []string{"", "", "", "=B2*C2"}, formulas[0])
		assert.Equal(t, "60", rows[1][3])
		assert.Equal(t, []string{"", "", "", "=B3*C3"}, formulas[1])
		assert.Equal(t, "Subtotal", rows[2][0])
		assert.Equal(t, "81", rows[2][3])
		assert.Equal(t, []string{"", "", "", "=SUM(D2:D3)"}, formulas[2])
		assert.Equal(t, "TRUE", rows[3][0])
		assert.Equal(t, "42", rows[3][1])
		assert.Equal(t, "1.25", rows[3][2])
		assert.Equal(t, "#ERR", rows[3][3])
		assert.Equal(t, []string{"", "", "", "=UNKNOWNFUNC(A1)"}, formulas[3])
	})

	t.Run("ApplyEdits format_cells and RowFormats round-trip", func(t *testing.T) {
		base, err := Render(FromStrings("Fmt", []string{"Item", "Price", "Rate"}, nil, [][]string{
			{"Widget", "12.5", "0.25"},
			{"Gadget", "30", "0.5"},
		}))
		require.NoError(t, err)

		// Apply bold + currency + right align, then percent + italic + center.
		out, err := ApplyEdits(base, "Fmt", []Edit{
			{Op: EditFormatCells, Rows: []int{1, 2}, Columns: []int{1}, Value: `{"num_fmt":"currency","bold":true,"align":"right"}`},
			{Op: EditFormatCells, Rows: []int{1}, Columns: []int{2}, Value: `{"num_fmt":"percent","italic":true,"align":"center"}`},
			{Op: EditFormatCells, Rows: []int{2}, Columns: []int{2}, Value: `{"num_fmt":"number","align":"left"}`},
			{Op: EditFormatCells, Rows: []int{2}, Columns: []int{0}, Value: `{"num_fmt":"integer"}`},
			{Op: EditFormatCells, Rows: []int{1}, Columns: []int{0}, Value: `{"num_fmt":"date"}`},
			{Op: EditFormatCells, Rows: []int{1}, Columns: []int{0}, Value: `{"num_fmt":"general","align":"default"}`},
		})
		require.NoError(t, err)

		// Invalid JSON format returns error; empty format parses to zero value.
		_, err = ApplyEdits(base, "Fmt", []Edit{{Op: EditFormatCells, Row: 1, Col: 1, Value: "{bad"}})
		require.Error(t, err)

		// Single Row/Col fallback + out-of-range skip + style helpers.
		singleOut, err := ApplyEdits(base, "Fmt", []Edit{
			{Op: EditFormatCells, Row: 1, Col: 1, Value: `{"bold":true}`},
			{Op: EditFormatCells, Rows: []int{0, 1}, Columns: []int{-1, 1}, Value: `{"align":"center"}`},
			{Op: EditFormatCells, Row: 1, Col: 0, Value: ""},
		})
		require.NoError(t, err)
		assert.NotEmpty(t, singleOut)
		assert.Equal(t, CellFormat{}, formatFromStyle(nil))
		assert.Equal(t, "currency", classifyNumFmt(5, nil))
		assert.Equal(t, "percent", classifyNumFmt(9, nil))
		assert.Equal(t, "date", classifyNumFmt(14, nil))
		patched := applyFormatPatch(&excelize.Style{Alignment: &excelize.Alignment{Horizontal: "left"}}, CellFormat{Align: "right"})
		assert.Equal(t, "right", patched.Alignment.Horizontal)

		it, err := OpenSheet(bytes.NewReader(out), "Fmt")
		require.NoError(t, err)
		defer func() { _ = it.Close() }()

		_, err = it.Next()
		require.NoError(t, err)
		f1 := it.RowFormats()
		require.Len(t, f1, 3)
		assert.Contains(t, f1[1], `"num_fmt":"currency"`)
		assert.Contains(t, f1[1], `"bold":true`)
		assert.Contains(t, f1[1], `"align":"right"`)
		assert.Contains(t, f1[2], `"num_fmt":"percent"`)
		assert.Contains(t, f1[2], `"italic":true`)
		assert.Contains(t, f1[2], `"align":"center"`)

		_, err = it.Next()
		require.NoError(t, err)
		f2 := it.RowFormats()
		require.Len(t, f2, 3)
		assert.Contains(t, f2[0], `"num_fmt":"integer"`)
		assert.Contains(t, f2[2], `"num_fmt":"number"`)
		assert.Contains(t, f2[2], `"align":"left"`)
	})
}
