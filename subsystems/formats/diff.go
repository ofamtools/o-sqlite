package formats

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"ofam.dev/o-sqlite/subsystems/values"
)

// WriteDiff writes a database comparison as JSON, Markdown, or a readable table.
func WriteDiff(out io.Writer, format string, report values.DBDiffReport) error {
	switch format {
	case "json":
		encoder := json.NewEncoder(out)
		encoder.SetIndent("", "  ")
		return encoder.Encode(report)
	case "md", "markdown", "table":
		return writeDiff(out, format != "table", report)
	default:
		return fmt.Errorf("unknown diff format %q", format)
	}
}

func writeDiff(out io.Writer, markdown bool, report values.DBDiffReport) error {
	title := "Database comparison"
	if markdown {
		title = "# " + title
	}
	if _, err := fmt.Fprintln(out, title); err != nil {
		return err
	}
	if err := writeDiffGrid(out, markdown, []string{"Source", "Database"}, [][]any{
		{"Left", report.LeftPath}, {"Right", report.RightPath},
	}); err != nil {
		return err
	}
	summary := report.Summary
	if _, err := fmt.Fprintf(out, "\nTables: %d only left, %d only right, %d changed, %d equal\n",
		summary.TablesOnlyLeft, summary.TablesOnlyRight, summary.TablesChanged, summary.TablesEqual); err != nil {
		return err
	}
	if report.SummaryOnly {
		if _, err := fmt.Fprintln(out, "Summary covers schema and row counts."); err != nil {
			return err
		}
	} else if _, err := fmt.Fprintf(out, "Row differences: %d only left, %d only right, %d changed\n",
		summary.TotalRowsOnlyLeft, summary.TotalRowsOnlyRight, summary.TotalRowsChanged); err != nil {
		return err
	}

	rows := make([][]any, 0, len(report.Tables))
	for _, table := range report.Tables {
		var onlyLeft, onlyRight, changed any = "—", "—", "—"
		if table.RowsCompared {
			onlyLeft, onlyRight, changed = table.RowsOnlyLeft, table.RowsOnlyRight, table.RowsChanged
		}
		rows = append(rows, []any{table.Name, table.ObjectKind, table.Status, table.LeftRowCount, table.RightRowCount, onlyLeft, onlyRight, changed})
	}
	if err := writeDiffGrid(out, markdown,
		[]string{"Name", "Kind", "Status", "Left rows", "Right rows", "Only left", "Only right", "Changed"}, rows); err != nil {
		return err
	}
	for _, table := range report.Tables {
		if err := writeTableChanges(out, markdown, table); err != nil {
			return err
		}
	}
	return nil
}

func writeTableChanges(out io.Writer, markdown bool, table values.TableDiff) error {
	if table.Status == values.DiffEqual {
		return nil
	}
	name := cleanTableCell(table.Name)
	if markdown {
		name = "## " + markdownEscape.Replace(name)
	}
	if _, err := fmt.Fprintf(out, "\n%s\n", name); err != nil {
		return err
	}
	if table.Status != values.DiffDataChanged {
		schema := table.SchemaDiff
		if err := writeDiffGrid(out, markdown, []string{"Schema detail", "Value"}, [][]any{
			{"Columns added", strings.Join(schema.ColumnsAdded, ", ")},
			{"Columns removed", strings.Join(schema.ColumnsRemoved, ", ")},
			{"Columns changed", strings.Join(schema.ColumnsChanged, ", ")},
			{"Indexes added", strings.Join(schema.IndexesAdded, ", ")},
			{"Indexes removed", strings.Join(schema.IndexesRemoved, ", ")},
			{"Indexes changed", strings.Join(schema.IndexesChanged, ", ")},
			{"Left DDL", schema.LeftSQL}, {"Right DDL", schema.RightSQL},
		}); err != nil {
			return err
		}
	}
	if len(table.SampleRows) != 0 {
		rows := make([][]any, 0, len(table.SampleRows))
		for _, row := range table.SampleRows {
			keyCells := make([]any, len(row.Key))
			for i, value := range row.Key {
				keyCells[i] = values.DiffCell(value)
			}
			key, err := json.Marshal(keyCells)
			if err != nil {
				return err
			}
			left, err := diffSide(row.Left)
			if err != nil {
				return err
			}
			right, err := diffSide(row.Right)
			if err != nil {
				return err
			}
			rows = append(rows, []any{row.Kind, string(key), strings.Join(row.ChangedCols, ", "), left, right})
		}
		if err := writeDiffGrid(out, markdown, []string{"Change", "Key", "Changed columns", "Left", "Right"}, rows); err != nil {
			return err
		}
	}
	if table.Truncated {
		_, err := fmt.Fprintf(out, "\nShowing %d sampled differences.\n", len(table.SampleRows))
		return err
	}
	return nil
}

func diffSide(side map[string]any) (string, error) {
	if side == nil {
		return "—", nil
	}
	cells := make(map[string]any, len(side))
	for name, value := range side {
		cells[name] = values.DiffCell(value)
	}
	data, err := json.Marshal(cells)
	return string(data), err
}

func writeDiffGrid(out io.Writer, markdown bool, headers []string, rows [][]any) error {
	if _, err := fmt.Fprintln(out); err != nil {
		return err
	}
	if markdown {
		return writeMarkdown(out, values.QueryResult{Columns: headers, Rows: rows})
	}
	writer := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	if _, err := fmt.Fprintln(writer, strings.Join(headers, "\t")); err != nil {
		return err
	}
	for _, row := range rows {
		cells := rowText(row)
		for i, cell := range cells {
			cells[i] = cleanTableCell(cell)
		}
		if _, err := fmt.Fprintln(writer, strings.Join(cells, "\t")); err != nil {
			return err
		}
	}
	return writer.Flush()
}

var tableCellEscape = strings.NewReplacer("\t", "\\t", "\r", "\\r", "\n", "\\n", "\x1b", "\\x1b")

func cleanTableCell(cell string) string { return tableCellEscape.Replace(cell) }
