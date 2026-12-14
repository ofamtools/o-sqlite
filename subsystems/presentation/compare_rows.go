package presentation

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"ofam.dev/o-sqlite/subsystems/values"
	"ofam.dev/ochazuke/ui"
)

type comparePart struct {
	prefix string
	sides  []string
}

func compareParts(node *ui.ViewNode, id string) []comparePart {
	if node == nil {
		return nil
	}
	styles, _ := node.Props["layouts"].(map[string]any)
	style, _ := styles[id].([]any)
	parts := make([]comparePart, 0, len(style))
	for _, item := range style {
		config, _ := item.(map[string]any)
		part := comparePart{}
		part.prefix, _ = config["prefix"].(string)
		sides, _ := config["sides"].([]any)
		for _, side := range sides {
			if name, ok := side.(string); ok {
				part.sides = append(part.sides, name)
			}
		}
		if len(part.sides) > 0 {
			parts = append(parts, part)
		}
	}
	return parts
}

// HasComparisonLayout reports whether the workbench has that named layout.
func HasComparisonLayout(state ViewState, name string) bool {
	return state.Layout != nil && len(compareParts(state.Layout.ByID(ResultsID), name)) > 0
}

// ResultColumnCount is the size of the active result column viewport.
func ResultColumnCount(state ViewState) int {
	if state.Compare == nil || state.Layout == nil {
		return len(state.Result.Columns)
	}
	table, _ := SelectedComparison(state)
	parts := compareParts(state.Layout.ByID(ResultsID), state.Compare.Layout)
	return 2 + len(parts)*len(comparisonColumns(table.SampleRows))
}

func comparisonColumns(rows []values.RowDiff) []string {
	names := map[string]string{}
	for _, row := range rows {
		for _, side := range []map[string]any{row.Left, row.Right} {
			for name := range side {
				id := values.IdentifierKey(name)
				if _, seen := names[id]; !seen {
					names[id] = name
				}
			}
		}
	}
	columns := make([]string, 0, len(names))
	for _, id := range slices.Sorted(maps.Keys(names)) {
		columns = append(columns, names[id])
	}
	return columns
}

func compareRowSide(cells map[string]any) map[string]any {
	byID := make(map[string]any, len(cells))
	for name, value := range cells {
		byID[values.IdentifierKey(name)] = value
	}
	return byID
}

func projectCompareRows(node ui.ViewNode, state ViewState) ui.ViewNode {
	if state.Compare == nil {
		return node
	}
	table, _ := SelectedComparison(state)
	parts := compareParts(&node, state.Compare.Layout)
	properties := comparisonColumns(table.SampleRows)
	names := []string{"Kind", "Key"}
	for _, property := range properties {
		for _, part := range parts {
			names = append(names, part.prefix+singleLine(property))
		}
	}
	offset := boundedCursor(state.ResultColumn, len(names))
	columns := make([]map[string]any, 0, len(names)-offset)
	for i := offset; i < len(names); i++ {
		columns = append(columns, map[string]any{"key": strconv.Itoa(i), "title": names[i]})
	}
	rows := make([]ui.TableRowSpec, 0, len(table.SampleRows))
	kindTones, _ := node.Props["rowTones"].(map[string]any)
	for _, row := range comparisonRows(state) {
		rowTone, _ := kindTones[row.Kind].(string)
		key := singleLine(keyText(row.Key))
		row.Left, row.Right = compareRowSide(row.Left), compareRowSide(row.Right)
		cells := []any{row.Kind, key}
		tones := []string{rowTone, "muted"}
		for _, property := range properties {
			for _, part := range parts {
				cell, tone := comparisonCell(row, property, part.sides, rowTone)
				cells = append(cells, cell)
				tones = append(tones, tone)
			}
		}
		rows = append(rows, ui.TableRowSpec{Cells: cells[offset:], CellTones: tones[offset:]})
	}
	cursor := boundedCursor(state.ResultCursor, len(rows))
	node.Scope = ResultsID
	node.Filter = &ui.FilterSpec{Prefix: "row differences"}
	node.Facts = collectionFacts(cursor, len(rows), state.ResultFilter)
	node.Facts["atLeft"], node.Facts["atRight"] = offset == 0, offset >= len(names)-1
	node.Props["columns"] = columns
	node.Props["rows"] = rows
	node.Props["selected"] = cursor
	node.Props["columnOffset"] = offset
	node.Props["scrollKey"] = fmt.Sprint(table.Name, "\n", state.Compare.Kind, "\n", state.ResultFilter)
	return node
}

func comparisonCell(row values.RowDiff, name string, sides []string, tone string) (string, string) {
	name = values.IdentifierKey(name)
	changed := slices.ContainsFunc(row.ChangedCols, func(column string) bool {
		return values.IdentifierKey(column) == name
	})
	var cells []string
	var present bool
	for _, side := range sides {
		from := row.Left
		if side == "right" {
			from = row.Right
		}
		value, exists := from[name]
		present = present || exists
		if !exists && row.Kind != values.DiffChanged && len(sides) > 1 {
			continue
		}
		text := "—"
		if exists {
			text = singleLine(compareCellText(value))
		}
		cells = append(cells, text)
		if !changed && row.Kind == values.DiffChanged {
			break
		}
	}
	if !present {
		return "—", "muted"
	}
	if !changed && row.Kind == values.DiffChanged {
		tone = ""
	}
	return strings.Join(cells, " → "), tone
}

func compareCellText(value any) string {
	return values.CellText(values.DiffCell(value))
}
