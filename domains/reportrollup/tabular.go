package reportrollup

import (
	"fmt"
	"math"
	"strconv"
	"unicode/utf8"
)

// TabularWorkbook writes a flat result plus the exact filter context. Text
// cells are always inline strings, including formula-like user names.
func TabularWorkbook(headers []string, rows [][]any, context string) ([]byte, error) {
	if len(headers) == 0 || len(headers) > 16384 || len(rows) >= 1048576 {
		return nil, fmt.Errorf("spreadsheet dimensions exceeded")
	}
	header := make([]cell, len(headers))
	widths := make([]float64, len(headers))
	for i, h := range headers {
		header[i] = boldStrCell(h)
		widths[i] = float64(min(46, max(18, utf8.RuneCountInString(h)*2+3)))
	}
	for _, row := range rows {
		if len(row) != len(headers) {
			return nil, fmt.Errorf("row width differs from header")
		}
		for i, x := range row {
			if s, ok := x.(string); ok {
				size := utf8.RuneCountInString(s)
				if size > 32767 {
					return nil, fmt.Errorf("spreadsheet cell exceeds limit")
				}
				widths[i] = max(widths[i], float64(min(56, size+3)))
			}
		}
	}
	sheets := []sheetSheet{{name: "Report", rows: [][]cell{header}, widths: widths, dataCount: len(rows), dataRow: func(index int) []cell {
		out := make([]cell, len(headers))
		for i, value := range rows[index] {
			switch v := value.(type) {
			case int64:
				if v > 999999999999999 || v < -999999999999999 {
					out[i] = strCell(strconv.FormatInt(v, 10))
				} else {
					out[i] = intCell(v)
				}
			case int:
				out[i] = intCell(int64(v))
			case float64:
				if !math.IsNaN(v) && !math.IsInf(v, 0) {
					out[i] = numCell(v)
				}
			case nil:
				out[i] = strCell("")
			default:
				out[i] = strCell(fmt.Sprint(value))
			}
		}
		return out
	}}}
	if context != "" {
		sheets = append(sheets, sheetSheet{name: "Filters", rows: [][]cell{{strCell(context)}}, widths: []float64{110}})
	}
	return buildWorkbookBytes(sheets)
}
