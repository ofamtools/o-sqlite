package presentation

import (
	"fmt"
	"path/filepath"
	"strings"

	"ofam.dev/o-sqlite/subsystems/values"
	"ofam.dev/ochazuke/layout"
	"ofam.dev/ochazuke/traits"
	"ofam.dev/ochazuke/ui"
)

// CompareState holds the summary and the current drill-down for the workbench.
type CompareState struct {
	Report    values.DBDiffReport
	Detail    *values.TableDiff
	Layout    string
	Kind      string
	Pending   string
	ErrorName string
	Error     string
}

func comparisonTables(state ViewState) []values.TableDiff {
	if state.Compare == nil {
		return nil
	}
	matcher, _ := traits.CompileFilter(state.SchemaFilter, traits.MatchSubstring, traits.FilterConfig{})
	var tables []values.TableDiff
	for _, table := range state.Compare.Report.Tables {
		if matcher.MatchAny(table.Name, table.Status, table.ObjectKind) {
			tables = append(tables, table)
		}
	}
	return tables
}

// SelectedComparison identifies the focused object in the filtered table list.
func SelectedComparison(state ViewState) (values.TableDiff, bool) {
	tables := comparisonTables(state)
	if len(tables) == 0 {
		return values.TableDiff{}, false
	}
	table := tables[boundedCursor(state.SchemaCursor, len(tables))]
	if detail := state.Compare.Detail; detail != nil && detail.Name == table.Name {
		return *detail, true
	}
	return table, true
}

// CollectionCount reports the size of a workbench collection after filtering.
func CollectionCount(state ViewState, id string) int {
	if state.Compare != nil {
		switch id {
		case SchemaID:
			return len(comparisonTables(state))
		case QueryID:
			return len(comparisonSchemaLines(state))
		case ResultsID:
			return len(comparisonRows(state))
		}
	}
	switch id {
	case SchemaID:
		return len(SchemaItems(state))
	case QueryID:
		return len(ChipItems(state))
	case ResultsID:
		return len(ResultRows(state))
	}
	return 0
}

func projectCompareStatus(node ui.ViewNode, state ViewState) ui.ViewNode {
	if state.Compare == nil {
		return node
	}
	report := state.Compare.Report
	node.Props["runs"] = []ui.InlineRun{
		{Kind: "badge", Text: "o-sqlite", Tone: "badge.accent"},
		{Text: "  " + singleLine(filepath.Base(report.LeftPath)) + " ⇄ " + singleLine(filepath.Base(report.RightPath)) + "  ", Tone: "title"},
		{Kind: "badge", Text: "READ-ONLY", Tone: "badge.info"},
		{Text: "  " + singleLine(state.Theme), Tone: "muted"},
		{Text: "  " + singleLine(state.Status), Tone: "accent"},
	}
	if state.WebURL != "" {
		node.Props["runs"] = append(node.Props["runs"].([]ui.InlineRun), ui.InlineRun{
			Kind: "link", Text: "  " + singleLine(state.WebURL), Href: state.WebURL, Tone: "accent",
		})
	}
	return node
}

func projectCompareRail(node ui.ViewNode, state ViewState) ui.ViewNode {
	tables := comparisonTables(state)
	nodes := make([]ui.TreeNode, 0, len(tables))
	statuses, _ := node.Props["statuses"].(map[string]any)
	for _, table := range tables {
		status, _ := statuses[table.Status].(map[string]any)
		mark, _ := status["text"].(string)
		tone, _ := status["tone"].(string)
		item := ui.TreeNode{
			Label: singleLine(table.Name), Gutter: mark, GutterTone: tone,
		}
		if table.ObjectKind == "view" {
			item.Badge = "view"
		} else {
			item.Badge = fmt.Sprintf("%d → %d", table.LeftRowCount, table.RightRowCount)
			if table.Status == values.DiffEqual && !table.RowsCompared {
				item.Badge += " · counts"
			}
		}
		nodes = append(nodes, item)
	}
	cursor := boundedCursor(state.SchemaCursor, len(nodes))
	node.Scope = SchemaID
	node.Filter = &ui.FilterSpec{Prefix: "tables and views"}
	node.Props["nodes"] = nodes
	node.Props["selected"] = cursor
	node.Props["scrollKey"] = state.SchemaFilter
	node.Facts = collectionFacts(cursor, len(nodes), state.SchemaFilter)
	return node
}

type schemaLine struct{ text, tone string }

func comparisonSchemaLines(state ViewState) []schemaLine {
	entry, ok := SelectedComparison(state)
	if !ok {
		return nil
	}
	diff := entry.SchemaDiff
	lines := []schemaLine{{entry.Name + " · " + entry.Status, "title"}}
	if diff.LeftKind != diff.RightKind && diff.LeftKind != "" && diff.RightKind != "" {
		lines = append(lines, schemaLine{diff.LeftKind + " → " + diff.RightKind, "warning"})
	}
	for _, column := range diff.ColumnsAdded {
		lines = append(lines, schemaLine{"+ column " + column, "success"})
	}
	for _, column := range diff.ColumnsRemoved {
		lines = append(lines, schemaLine{"- column " + column, "error"})
	}
	for _, column := range diff.ColumnChanges {
		label := "~ column " + column.Name
		if column.Left.Type != column.Right.Type {
			label += " · " + column.Left.Type + " → " + column.Right.Type
		}
		lines = append(lines, schemaLine{label, "warning"})
	}
	for _, index := range diff.IndexesAdded {
		lines = append(lines, schemaLine{"+ index " + index, "success"})
	}
	for _, index := range diff.IndexesRemoved {
		lines = append(lines, schemaLine{"- index " + index, "error"})
	}
	for _, index := range diff.IndexesChanged {
		lines = append(lines, schemaLine{"~ index " + index, "warning"})
	}
	lines = appendDDL(lines, diff.LeftSQL, diff.RightSQL)
	for _, index := range diff.IndexChanges {
		lines = appendDDL(lines, index.LeftSQL, index.RightSQL)
	}
	matcher, _ := traits.CompileFilter(state.QueryFilter, traits.MatchSubstring, traits.FilterConfig{})
	visible := lines[:0]
	for _, line := range lines {
		if matcher.Match(line.text) {
			visible = append(visible, line)
		}
	}
	return visible
}

func appendDDL(lines []schemaLine, left, right string) []schemaLine {
	if left == right {
		if left != "" {
			lines = append(lines, schemaLine{left, "muted"})
		}
		return lines
	}
	if left != "" {
		lines = append(lines, schemaLine{"− " + left, "error"})
	}
	if right != "" {
		lines = append(lines, schemaLine{"+ " + right, "success"})
	}
	return lines
}

func projectCompareSchema(node ui.ViewNode, state ViewState) ui.ViewNode {
	lines := comparisonSchemaLines(state)
	cursor := boundedCursor(state.ChipCursor, len(lines))
	node.Scope = QueryID
	node.Filter = &ui.FilterSpec{Prefix: "schema differences"}
	node.Facts = collectionFacts(cursor, len(lines), state.QueryFilter)
	node.Focusable = len(lines) == 0
	if state.QueryOffset != nil {
		node.Props["offset"] = *state.QueryOffset
	}
	addTraits(&node, collectionTraits()...)
	for i, line := range lines {
		child := textNode(line.text, line.tone)
		child.ID, child.Focusable = indexedID(node.ID+"-line", i), i == cursor
		node.Children = append(node.Children, child)
	}
	if len(lines) == 0 {
		node.Children = append(node.Children, textNode("No matching schema", "muted"))
	}
	return node
}

func projectCompareResultsPanel(panel ui.ViewNode, state ViewState) ui.ViewNode {
	if state.Compare == nil {
		return panel
	}
	comparison := state.Compare
	panel.Badges = append(panel.Badges,
		ui.Badge{Text: comparison.Kind, Tone: "badge.info"},
		ui.Badge{Text: comparison.Layout, Tone: "muted"},
	)
	table, ok := SelectedComparison(state)
	var note ui.ViewNode
	switch {
	case !ok:
		note = textNode("Select a table to compare", "muted")
	case table.ObjectKind == "view":
		note = textNode("View schema comparison", "muted")
	case comparison.Pending == table.Name:
		note = textNode("Comparing rows…", "info")
	case comparison.ErrorName == table.Name && comparison.Error != "":
		note = textNode(comparison.Error, "error")
	case !table.RowsCompared:
		note = textNode("Enter in the table list to compare rows", "muted")
	case (comparison.Detail == nil || comparison.Detail.Name != table.Name) &&
		table.RowsOnlyLeft+table.RowsOnlyRight+table.RowsChanged > 0:
		note = textNode("Enter in the table list to reload its row sample", "muted")
	default:
		panel.Badges = append(panel.Badges, ui.Badge{
			Text: fmt.Sprintf("%d left · %d right · %d changed", table.RowsOnlyLeft, table.RowsOnlyRight, table.RowsChanged),
			Tone: "badge.info",
		})
		if table.Truncated {
			note = textNode(fmt.Sprintf("Showing %d sampled row differences", len(table.SampleRows)), "warning")
		} else if len(comparisonRows(state)) == 0 {
			note = textNode("No matching row differences", "muted")
		}
	}
	if note.Kind != "" {
		note.Box = layout.Constraints{MaxH: 2}
		panel.Children = append([]ui.ViewNode{note}, panel.Children...)
	}
	return panel
}

func comparisonRows(state ViewState) []values.RowDiff {
	table, ok := SelectedComparison(state)
	if !ok {
		return nil
	}
	matcher, _ := traits.CompileFilter(state.ResultFilter, traits.MatchSubstring, traits.FilterConfig{})
	var rows []values.RowDiff
	for _, row := range table.SampleRows {
		if state.Compare.Kind != "" && state.Compare.Kind != "all" && state.Compare.Kind != row.Kind {
			continue
		}
		if matcher.MatchAny(row.Kind, keyText(row.Key)) ||
			matchesRowSide(matcher, row.Left) || matchesRowSide(matcher, row.Right) {
			rows = append(rows, row)
		}
	}
	return rows
}

func matchesRowSide(matcher traits.Matcher, cells map[string]any) bool {
	for key, value := range cells {
		if matcher.MatchAny(key, compareCellText(value)) {
			return true
		}
	}
	return false
}

func keyText(key []any) string {
	parts := make([]string, len(key))
	for i, value := range key {
		parts[i] = compareCellText(value)
	}
	return strings.Join(parts, " · ")
}
