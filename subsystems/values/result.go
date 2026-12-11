package values

import (
	"fmt"
	"time"
)

type QueryResult struct {
	SQL         string   `json:"sql"`
	Columns     []string `json:"columns"`
	ColumnTypes []string `json:"columnTypes"`
	Rows        [][]any  `json:"rows"`
	TotalRows   int      `json:"totalRows"`
	ElapsedMs   float64  `json:"elapsedMs"`
	Truncated   bool     `json:"truncated"`
	Error       string   `json:"error"`
}

// CellText renders an SQLite value without display or terminal styling.
func CellText(value any) string {
	switch value := value.(type) {
	case nil:
		return "NULL"
	case []byte:
		return string(value)
	case time.Time:
		return value.Format(time.RFC3339Nano)
	default:
		return fmt.Sprint(value)
	}
}
