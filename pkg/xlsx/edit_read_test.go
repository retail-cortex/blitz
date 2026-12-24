// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package xlsx

import (
	"archive/zip"
	"bytes"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/xuri/excelize/v2"
)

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

	got := readAllRows(t, it)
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

func TestOpenSheetPreservesBlankRows(t *testing.T) {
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
}

func TestZeroSheetWorkbookErrors(t *testing.T) {
	zeroSheet := makeZeroSheetXLSX(t)
	_, err := OpenSheet(bytes.NewReader(zeroSheet), "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no sheets")

	_, err = ApplyEdits(zeroSheet, "", nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no sheets")
}

func replaceZipEntry(t *testing.T, orig []byte, entry string, body []byte) []byte {
	t.Helper()
	return rewriteZip(t, orig, func(name string, content []byte) ([]byte, bool) {
		if name == entry {
			return body, true
		}
		return content, true
	})
}

func TestOpenSheetCorruptXMLAndInvalidSheet(t *testing.T) {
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
	badHeaderCell := replaceZipEntry(t, base, "xl/worksheets/sheet1.xml",
		[]byte(`<?xml version="1.0"?><worksheet><sheetData><row r="1"><c r="INVALID"><v>1</v></c></row></sheetData></worksheet>`))
	_, err = OpenSheet(bytes.NewReader(badHeaderCell), "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "read header row")

	// Invalid cell coordinate in data row triggers it.rows.Columns() error in Next().
	badDataCell := replaceZipEntry(t, base, "xl/worksheets/sheet1.xml",
		[]byte(`<?xml version="1.0"?><worksheet><sheetData><row r="1"><c r="A1" t="inlineStr"><is><t>H</t></is></c></row><row r="2"><c r="INVALID"><v>1</v></c></row></sheetData></worksheet>`))
	it, err := OpenSheet(bytes.NewReader(badDataCell), "")
	require.NoError(t, err)
	_, err = it.Next()
	assert.Error(t, err)
	_ = it.Close()

	// First row exceeding Excel TotalRows leaves rows.err set so Next() returns it.rows.Error().
	maxRowOverflow := replaceZipEntry(t, base, "xl/worksheets/sheet1.xml",
		[]byte(`<?xml version="1.0"?><worksheet><sheetData><row r="1048577"><c r="A1"><v>1</v></c></row></sheetData></worksheet>`))
	it2, err := OpenSheet(bytes.NewReader(maxRowOverflow), "")
	require.NoError(t, err)
	_, err = it2.Next()
	assert.Error(t, err)
	_ = it2.Close()
}

func TestApplyEditsCorruptTailXML(t *testing.T) {
	base, err := Render(FromStrings("S1", []string{"A"}, nil, [][]string{{"1"}}))
	require.NoError(t, err)
	// Valid row 1 so readHeaderCols succeeds via SAX, followed by malformed XML so
	// workSheetReader (full XML unmarshal) fails during each mutation.
	corruptTail := replaceZipEntry(t, base, "xl/worksheets/sheet1.xml",
		[]byte(`<?xml version="1.0"?><worksheet><sheetData><row r="1"><c r="A1" t="inlineStr"><is><t>A</t></is></c></row></sheetData></broken>`))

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
}

func TestApplyEditsDefaultAndEmptySheet(t *testing.T) {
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
	assert.Equal(t, [][]string{{"1", "2"}, {"5", "6"}}, readAllRows(t, it))
}

func TestApplyEditsErrorCases(t *testing.T) {
	pop, err := Render(FromStrings("S1", []string{"A", "B"}, nil, [][]string{{"1", "2"}, {"3", "4"}}))
	require.NoError(t, err)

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
		{"format cells invalid json", "S1", Edit{Op: EditFormatCells, Row: 1, Col: 1, Value: "{bad"}},
	}
	for _, tc := range errCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ApplyEdits(pop, tc.sheet, []Edit{tc.edit})
			assert.Error(t, err)
		})
	}
}

func TestApplyEditsBlankRowsAndFormulas(t *testing.T) {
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

	rows, formulas := readAllRowsAndFormulas(t, it)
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
}

func TestApplyEditsFormatCellsAndRoundTrip(t *testing.T) {
	base, err := Render(FromStrings("Fmt", []string{"Item", "Price", "Rate"}, nil, [][]string{
		{"Widget", "12.5", "0.25"},
		{"Gadget", "30", "0.5"},
	}))
	require.NoError(t, err)

	out, err := ApplyEdits(base, "Fmt", []Edit{
		{Op: EditFormatCells, Rows: []int{1, 2}, Columns: []int{1}, Value: `{"num_fmt":"currency","bold":true,"align":"right"}`},
		{Op: EditFormatCells, Rows: []int{1}, Columns: []int{2}, Value: `{"num_fmt":"percent","italic":true,"align":"center"}`},
		{Op: EditFormatCells, Rows: []int{2}, Columns: []int{2}, Value: `{"num_fmt":"number","align":"left"}`},
		{Op: EditFormatCells, Rows: []int{2}, Columns: []int{0}, Value: `{"num_fmt":"integer"}`},
		{Op: EditFormatCells, Rows: []int{1}, Columns: []int{0}, Value: `{"num_fmt":"date"}`},
		{Op: EditFormatCells, Rows: []int{1}, Columns: []int{0}, Value: `{"num_fmt":"general","align":"default"}`},
	})
	require.NoError(t, err)

	// Single Row/Col fallback + out-of-range skip + empty format.
	singleOut, err := ApplyEdits(base, "Fmt", []Edit{
		{Op: EditFormatCells, Row: 1, Col: 1, Value: `{"bold":true}`},
		{Op: EditFormatCells, Rows: []int{0, 1}, Columns: []int{-1, 1}, Value: `{"align":"center"}`},
		{Op: EditFormatCells, Row: 1, Col: 0, Value: ""},
	})
	require.NoError(t, err)
	assert.NotEmpty(t, singleOut)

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
}

func TestStyleFormatHelpers(t *testing.T) {
	assert.Equal(t, CellFormat{}, formatFromStyle(nil))

	cases := []struct {
		name   string
		numFmt int
		custom *string
		want   string
	}{
		{"builtin currency", 5, nil, "currency"},
		{"builtin percent", 9, nil, "percent"},
		{"builtin date", 14, nil, "date"},
		{"builtin integer", 1, nil, "integer"},
		{"builtin number", 2, nil, "number"},
		{"builtin unknown", 99, nil, ""},
		{"custom fallback to builtin", 3, strPtr("general"), "integer"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, classifyNumFmt(tc.numFmt, tc.custom))
		})
	}

	patched := applyFormatPatch(
		&excelize.Style{Alignment: &excelize.Alignment{Horizontal: "left"}},
		CellFormat{Align: "right"},
	)
	assert.Equal(t, "right", patched.Alignment.Horizontal)
}
