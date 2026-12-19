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
	"unicode/utf8"

	"github.com/xuri/excelize/v2"
)

func attachCharts(f *excelize.File, sheetName string, s Sheet) error {
	anchorCol := max(len(s.Columns)+2, 2)
	anchorRow := 2
	for _, ch := range s.Charts {
		anchor, err := excelize.CoordinatesToCellName(anchorCol, anchorRow)
		if err != nil {
			return err
		}
		if len(ch.PNG) > 0 {
			if err := f.AddPictureFromBytes(sheetName, anchor, &excelize.Picture{
				Extension: ".png",
				File:      ch.PNG,
				Format:    &excelize.GraphicOptions{ScaleX: 0.5, ScaleY: 0.5},
			}); err != nil {
				return fmt.Errorf("embed chart png: %w", err)
			}
			anchorRow += 22
			continue
		}
		series := buildChartSeries(sheetName, ch, len(s.Rows))
		if len(series) == 0 {
			continue
		}
		if err := f.AddChart(sheetName, anchor, &excelize.Chart{
			Type:   mapChartType(ch.Type),
			Series: series,
			Title:  excelize.ChartTitle{Paragraph: []excelize.RichTextRun{{Text: ch.Title}}},
		}); err != nil {
			return fmt.Errorf("add chart: %w", err)
		}
		anchorRow += 18
	}
	return nil
}

func buildChartSeries(sheetName string, ch ChartSpec, rowCount int) []excelize.ChartSeries {
	if len(ch.SeriesCols) == 0 || rowCount == 0 {
		return nil
	}
	catCol, err := excelize.ColumnNumberToName(ch.CategoriesCol + 1)
	if err != nil {
		return nil
	}
	lastRow := 1 + rowCount
	catRange := fmt.Sprintf("'%s'!$%s$2:$%s$%d", sheetName, catCol, catCol, lastRow)
	var series []excelize.ChartSeries
	for _, sc := range ch.SeriesCols {
		valCol, err := excelize.ColumnNumberToName(sc + 1)
		if err != nil {
			continue
		}
		series = append(series, excelize.ChartSeries{
			Name:       fmt.Sprintf("'%s'!$%s$1", sheetName, valCol),
			Categories: catRange,
			Values:     fmt.Sprintf("'%s'!$%s$2:$%s$%d", sheetName, valCol, valCol, lastRow),
		})
	}
	return series
}

func mapChartType(t string) excelize.ChartType {
	switch strings.ToLower(strings.TrimSpace(t)) {
	case "bar":
		return excelize.Bar
	case "line":
		return excelize.Line
	case "area":
		return excelize.Area
	case "pie":
		return excelize.Pie
	case "scatter":
		return excelize.Scatter
	default:
		return excelize.Col
	}
}

func sanitizeSheetName(raw string, index int, used map[string]int) string {
	name := strings.TrimSpace(raw)
	replacer := strings.NewReplacer(":", "-", "\\", "-", "/", "-", "?", "", "*", "", "[", "(", "]", ")")
	name = replacer.Replace(name)
	if name == "" {
		name = fmt.Sprintf("Sheet%d", index)
	}
	runes := []rune(name)
	if len(runes) > 31 {
		name = string(runes[:31])
	}
	base := name
	for {
		key := strings.ToLower(name)
		if _, exists := used[key]; !exists {
			used[key] = 1
			return name
		}
		used[strings.ToLower(base)]++
		suffix := fmt.Sprintf(" (%d)", used[strings.ToLower(base)])
		br := []rune(base)
		maxBase := 31 - utf8.RuneCountInString(suffix)
		if len(br) > maxBase {
			br = br[:maxBase]
		}
		name = string(br) + suffix
	}
}
