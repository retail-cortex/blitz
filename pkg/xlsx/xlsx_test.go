// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package xlsx

import (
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

func readAllRows(t *testing.T, it *RowIterator) [][]string {
	t.Helper()
	var rows [][]string
	for {
		r, err := it.Next()
		if err == io.EOF {
			return rows
		}
		require.NoError(t, err)
		rows = append(rows, r)
	}
}

func readAllRowsAndFormulas(t *testing.T, it *RowIterator) ([][]string, [][]string) {
	t.Helper()
	var rows [][]string
	var formulas [][]string
	for {
		r, err := it.Next()
		if err == io.EOF {
			return rows, formulas
		}
		require.NoError(t, err)
		rows = append(rows, r)
		formulas = append(formulas, it.RowFormulas())
	}
}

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

	readRows := readAllRows(t, it)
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
	assert.Len(t, readAllRows(t, it), len(rows))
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

func TestRenderEmptyAndErrorCases(t *testing.T) {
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
		_, err := Render(Workbook{Sheets: []Sheet{{Name: "'leading'"}}})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "rename sheet")

		_, err = Render(Workbook{Sheets: []Sheet{{Name: "Valid"}, {Name: "'second'"}}})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "new sheet")
	})
}

func TestWriteTypedCellAndStringParsing(t *testing.T) {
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
}

func TestMapChartType(t *testing.T) {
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
}

func TestAttachChartsEdgeCases(t *testing.T) {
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
}

func TestWriteSheetErrorPaths(t *testing.T) {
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
}

func TestToStreamCell(t *testing.T) {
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
}

func TestSanitizeSheetName(t *testing.T) {
	used := map[string]int{}
	assert.Equal(t, "Sheet1", sanitizeSheetName("??*", 1, used))
	long := strings.Repeat("a", 40)
	s1 := sanitizeSheetName(long, 2, used)
	assert.Len(t, []rune(s1), 31)
	s2 := sanitizeSheetName(long, 3, used)
	assert.Len(t, []rune(s2), 31)
	assert.NotEqual(t, s1, s2)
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
