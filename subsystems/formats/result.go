// Package formats writes query results in the formats shared by the TUI,
// command line, and web workbench.
package formats

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"ofam.dev/o-sqlite/subsystems/values"
)

// WriteResult writes columns and rows in CSV, JSON, or Markdown. Column order
// and duplicate names are preserved in every format.
func WriteResult(out io.Writer, format string, result values.QueryResult) error {
	switch format {
	case "json":
		encoder := json.NewEncoder(out)
		encoder.SetIndent("", "  ")
		return encoder.Encode(result)
	case "csv":
		writer := csv.NewWriter(out)
		if err := writer.Write(result.Columns); err != nil {
			return err
		}
		for _, row := range result.Rows {
			if err := writer.Write(rowText(row)); err != nil {
				return err
			}
		}
		writer.Flush()
		return writer.Error()
	case "md", "markdown":
		return writeMarkdown(out, result)
	default:
		return fmt.Errorf("unknown result format %q", format)
	}
}

var markdownEscape = strings.NewReplacer(
	"&", "&amp;", "<", "&lt;", ">", "&gt;", "\\", "&#92;", "|", "&#124;",
	"\r\n", "<br>", "\n", "<br>", "\r", "<br>",
)

func writeMarkdown(out io.Writer, result values.QueryResult) error {
	var line strings.Builder
	writeRow := func(cells []string) error {
		line.Reset()
		line.WriteString("| ")
		for i, cell := range cells {
			if i > 0 {
				line.WriteString(" | ")
			}
			line.WriteString(markdownEscape.Replace(cell))
		}
		line.WriteString(" |\n")
		_, err := io.WriteString(out, line.String())
		return err
	}
	if err := writeRow(result.Columns); err != nil {
		return err
	}
	separators := make([]string, len(result.Columns))
	for i := range separators {
		separators[i] = "---"
	}
	if err := writeRow(separators); err != nil {
		return err
	}
	for _, row := range result.Rows {
		if err := writeRow(rowText(row)); err != nil {
			return err
		}
	}
	return nil
}

func rowText(row []any) []string {
	cells := make([]string, len(row))
	for i, value := range row {
		cells[i] = values.CellText(value)
	}
	return cells
}
