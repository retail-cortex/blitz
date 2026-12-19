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
	"fmt"
	"strings"

	"github.com/retail-cortex/blitz/pkg/markdown"
	"github.com/yuin/goldmark/ast"
	east "github.com/yuin/goldmark/extension/ast"
)

// FromStrings builds a single-sheet Workbook from string headers, optional
// column types, and string rows (XLS-03).
func FromStrings(name string, headers []string, types []ColumnType, rows [][]string) Workbook {
	cols := make([]Column, len(headers))
	for i, h := range headers {
		ct := TypeString
		if i < len(types) && types[i] != "" {
			ct = types[i]
		}
		cols[i] = Column{Name: h, Type: ct}
	}
	anyRows := make([][]any, len(rows))
	for r, row := range rows {
		ar := make([]any, len(row))
		for c, v := range row {
			ar[c] = v
		}
		anyRows[r] = ar
	}
	return Workbook{
		Sheets: []Sheet{{
			Name:         name,
			Columns:      cols,
			Rows:         anyRows,
			FreezeHeader: true,
			AutoFilter:   true,
		}},
	}
}

// FromMarkdown extracts every GFM table from md into a multi-sheet Workbook,
// naming each sheet after the nearest preceding heading when available (XLS-03).
func FromMarkdown(md []byte) (Workbook, error) {
	doc, src := markdown.Parse(md)
	var sheets []Sheet
	lastHeading := ""
	tableIdx := 0

	err := ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch node := n.(type) {
		case *ast.Heading:
			lastHeading = markdown.PlainText(node, src)
		case *east.Table:
			tableIdx++
			name := lastHeading
			if name == "" {
				name = fmt.Sprintf("Table %d", tableIdx)
			}
			sheet := parseASTTable(name, node, src)
			sheets = append(sheets, sheet)
			return ast.WalkSkipChildren, nil
		}
		return ast.WalkContinue, nil
	})
	if err != nil {
		return Workbook{}, err
	}
	return Workbook{Sheets: sheets}, nil
}

func parseASTTable(name string, tbl *east.Table, src []byte) Sheet {
	var headers []string
	var rows [][]any
	for child := tbl.FirstChild(); child != nil; child = child.NextSibling() {
		switch row := child.(type) {
		case *east.TableHeader:
			for cell := row.FirstChild(); cell != nil; cell = cell.NextSibling() {
				headers = append(headers, strings.TrimSpace(extractNodeText(cell, src)))
			}
		case *east.TableRow:
			var vals []any
			for cell := row.FirstChild(); cell != nil; cell = cell.NextSibling() {
				vals = append(vals, strings.TrimSpace(extractNodeText(cell, src)))
			}
			rows = append(rows, vals)
		}
	}
	cols := make([]Column, len(headers))
	for i, h := range headers {
		cols[i] = Column{Name: h, Type: inferColumnType(rows, i)}
	}
	return Sheet{
		Name:         name,
		Columns:      cols,
		Rows:         rows,
		FreezeHeader: true,
		AutoFilter:   true,
	}
}

func inferColumnType(rows [][]any, colIdx int) ColumnType {
	seen := 0
	allInt := true
	allNum := true
	for _, r := range rows {
		if colIdx >= len(r) {
			continue
		}
		s := strings.TrimSpace(fmt.Sprint(r[colIdx]))
		if s == "" {
			continue
		}
		seen++
		if !isCleanInt(s) {
			allInt = false
		}
		if !isCleanFloat(s) {
			allNum = false
		}
	}
	if seen == 0 {
		return TypeString
	}
	if allInt {
		return TypeInteger
	}
	if allNum {
		return TypeNumber
	}
	return TypeString
}

func isCleanInt(s string) bool {
	if s == "" || s[0] == '+' || s[0] == '=' || s[0] == '@' {
		return false
	}
	for i, r := range s {
		if i == 0 && r == '-' {
			if len(s) == 1 {
				return false
			}
			continue
		}
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func isCleanFloat(s string) bool {
	if s == "" || s[0] == '+' || s[0] == '=' || s[0] == '@' {
		return false
	}
	dots := 0
	digits := 0
	for i, r := range s {
		if i == 0 && r == '-' {
			continue
		}
		if r == '.' {
			dots++
			if dots > 1 {
				return false
			}
			continue
		}
		if r >= '0' && r <= '9' {
			digits++
			continue
		}
		return false
	}
	return digits > 0
}

func extractNodeText(n ast.Node, src []byte) string {
	var b strings.Builder
	_ = ast.Walk(n, func(c ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch t := c.(type) {
		case *ast.Text:
			b.Write(t.Segment.Value(src))
			if t.SoftLineBreak() {
				b.WriteByte(' ')
			}
		case *ast.CodeSpan:
			for gc := t.FirstChild(); gc != nil; gc = gc.NextSibling() {
				if txt, ok := gc.(*ast.Text); ok {
					b.Write(txt.Segment.Value(src))
				}
			}
			return ast.WalkSkipChildren, nil
		}
		return ast.WalkContinue, nil
	})
	return b.String()
}
