// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package xlsx

import (
	"encoding/json"
	"strings"

	"github.com/xuri/excelize/v2"
)

// CellFormat describes display formatting persisted on an .xlsx cell.
type CellFormat struct {
	NumberFormat string `json:"num_fmt,omitempty"`
	Bold         *bool  `json:"bold,omitempty"`
	Italic       *bool  `json:"italic,omitempty"`
	Align        string `json:"align,omitempty"`
}

func (cf CellFormat) isEmpty() bool {
	return cf.NumberFormat == "" && cf.Bold == nil && cf.Italic == nil && cf.Align == ""
}

func encodeCellFormat(cf CellFormat) string {
	if cf.isEmpty() {
		return ""
	}
	b, err := json.Marshal(cf)
	if err != nil {
		return ""
	}
	return string(b)
}

func parseCellFormat(raw string) (CellFormat, error) {
	var cf CellFormat
	if strings.TrimSpace(raw) == "" {
		return cf, nil
	}
	err := json.Unmarshal([]byte(raw), &cf)
	return cf, err
}

func formatFromStyle(st *excelize.Style) CellFormat {
	if st == nil {
		return CellFormat{}
	}
	var cf CellFormat
	if st.Font != nil {
		if st.Font.Bold {
			v := true
			cf.Bold = &v
		}
		if st.Font.Italic {
			v := true
			cf.Italic = &v
		}
	}
	if st.Alignment != nil {
		switch strings.ToLower(st.Alignment.Horizontal) {
		case "left", "center", "right":
			cf.Align = strings.ToLower(st.Alignment.Horizontal)
		}
	}
	cf.NumberFormat = classifyNumFmt(st.NumFmt, st.CustomNumFmt)
	return cf
}

var builtinNumFmts = map[int]string{
	1:  "integer",
	3:  "integer",
	2:  "number",
	4:  "number",
	5:  "currency",
	6:  "currency",
	7:  "currency",
	8:  "currency",
	9:  "percent",
	10: "percent",
	14: "date",
	15: "date",
	16: "date",
	17: "date",
	22: "date",
}

func classifyNumFmt(numFmt int, custom *string) string {
	if custom != nil && *custom != "" {
		if kind := classifyCustomNumFmt(*custom); kind != "" {
			return kind
		}
	}
	return builtinNumFmts[numFmt]
}

func classifyCustomNumFmt(raw string) string {
	c := strings.ToLower(raw)
	switch {
	case strings.Contains(c, "%"):
		return "percent"
	case strings.ContainsAny(c, "$€£¥"):
		return "currency"
	case strings.Contains(c, "yyyy") || strings.Contains(c, "yy-mm"):
		return "date"
	case strings.Contains(c, ".0"):
		return "number"
	case strings.Contains(c, "#,##0") || c == "0":
		return "integer"
	default:
		return ""
	}
}

var namedCustomNumFmts = map[string]string{
	"number":   "#,##0.00",
	"currency": "$#,##0.00",
	"percent":  "0.0%",
	"integer":  "#,##0",
	"date":     "yyyy-mm-dd",
}

func applyFormatPatch(base *excelize.Style, patch CellFormat) *excelize.Style {
	out := cloneStyle(base)
	patchFont(out, patch)
	patchAlignment(out, patch.Align)
	patchNumberFormat(out, patch.NumberFormat)
	return out
}

func cloneStyle(base *excelize.Style) *excelize.Style {
	out := &excelize.Style{}
	if base == nil {
		return out
	}
	*out = *base
	if base.Font != nil {
		f := *base.Font
		out.Font = &f
	}
	if base.Alignment != nil {
		a := *base.Alignment
		out.Alignment = &a
	}
	return out
}

func patchFont(out *excelize.Style, patch CellFormat) {
	if patch.Bold == nil && patch.Italic == nil {
		return
	}
	if out.Font == nil {
		out.Font = &excelize.Font{}
	}
	if patch.Bold != nil {
		out.Font.Bold = *patch.Bold
	}
	if patch.Italic != nil {
		out.Font.Italic = *patch.Italic
	}
}

func patchAlignment(out *excelize.Style, align string) {
	if align == "" {
		return
	}
	if out.Alignment == nil {
		out.Alignment = &excelize.Alignment{}
	}
	if align == "default" {
		out.Alignment.Horizontal = ""
		return
	}
	out.Alignment.Horizontal = align
}

func patchNumberFormat(out *excelize.Style, numFmt string) {
	if numFmt == "" {
		return
	}
	if numFmt == "general" {
		out.NumFmt = 0
		out.CustomNumFmt = nil
		return
	}
	if fmtStr, ok := namedCustomNumFmts[numFmt]; ok {
		out.NumFmt = 0
		out.CustomNumFmt = &fmtStr
	}
}
