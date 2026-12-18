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

func classifyNumFmt(numFmt int, custom *string) string {
	if custom != nil && *custom != "" {
		c := strings.ToLower(*custom)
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
		}
	}
	switch numFmt {
	case 1, 3:
		return "integer"
	case 2, 4:
		return "number"
	case 5, 6, 7, 8:
		return "currency"
	case 9, 10:
		return "percent"
	case 14, 15, 16, 17, 22:
		return "date"
	}
	return ""
}

func applyFormatPatch(base *excelize.Style, patch CellFormat) *excelize.Style {
	out := &excelize.Style{}
	if base != nil {
		*out = *base
		if base.Font != nil {
			f := *base.Font
			out.Font = &f
		}
		if base.Alignment != nil {
			a := *base.Alignment
			out.Alignment = &a
		}
	}
	if patch.Bold != nil || patch.Italic != nil {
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
	if patch.Align != "" {
		if out.Alignment == nil {
			out.Alignment = &excelize.Alignment{}
		}
		if patch.Align == "default" {
			out.Alignment.Horizontal = ""
		} else {
			out.Alignment.Horizontal = patch.Align
		}
	}
	if patch.NumberFormat != "" {
		switch patch.NumberFormat {
		case "general":
			out.NumFmt = 0
			out.CustomNumFmt = nil
		case "number":
			out.NumFmt = 0
			s := "#,##0.00"
			out.CustomNumFmt = &s
		case "currency":
			out.NumFmt = 0
			s := "$#,##0.00"
			out.CustomNumFmt = &s
		case "percent":
			out.NumFmt = 0
			s := "0.0%"
			out.CustomNumFmt = &s
		case "integer":
			out.NumFmt = 0
			s := "#,##0"
			out.CustomNumFmt = &s
		case "date":
			out.NumFmt = 0
			s := "yyyy-mm-dd"
			out.CustomNumFmt = &s
		}
	}
	return out
}
