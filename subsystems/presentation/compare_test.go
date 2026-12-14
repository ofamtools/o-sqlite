package presentation

import (
	"slices"
	"strings"
	"testing"

	"ofam.dev/o-sqlite/subsystems/catalog"
	"ofam.dev/o-sqlite/subsystems/values"
	"ofam.dev/ochazuke/ui"
)

func TestCompareProjection(t *testing.T) {
	cfg, err := catalog.LoadDefaults()
	if err != nil {
		t.Fatal(err)
	}
	page := cfg.Pages["compare"]
	entries := []values.TableDiff{
		{Name: "audit", Status: values.DiffOnlyLeft, LeftRowCount: 1},
		{
			Name: "widgets", ObjectKind: "table", Status: values.DiffSchemaChanged,
			LeftRowCount: 2, RightRowCount: 3, RowsCompared: true,
			SchemaDiff: values.SchemaDiff{
				LeftSQL:  "CREATE TABLE widgets (price TEXT)",
				RightSQL: "CREATE TABLE widgets (price INTEGER)",
				ColumnChanges: []values.ColumnChange{
					{Name: "price", Left: values.ColumnSchema{Type: "TEXT"}, Right: values.ColumnSchema{Type: "INTEGER"}},
				},
			},
			SampleRows: []values.RowDiff{
				{Kind: values.DiffChanged, Key: []any{1}, Left: map[string]any{"price": "old", "label": "same"}, Right: map[string]any{"PRICE": 20, "LABEL": "same"}, ChangedCols: []string{"price"}},
				{Kind: values.DiffOnlyRight, Key: []any{2}, Right: map[string]any{"PRICE": 35}},
			},
		},
	}
	state := ViewState{
		Layout:       &page.Layout,
		FocusID:      SchemaID,
		SchemaFilter: "widgets",
		Compare:      &CompareState{Report: values.DBDiffReport{Tables: entries}, Layout: "split", Kind: "all", Detail: &entries[1]},
	}

	tree, focus := Project(state)
	tableList, _ := tree.ByID(SchemaID).Props["nodes"].([]ui.TreeNode)
	if focus != SchemaID || len(tableList) != 1 || tableList[0].Label != "widgets" ||
		tableList[0].Gutter != "~" || tableList[0].Badge != "2 → 3" {
		t.Fatalf("unexpected filtered rail (focus %q): %#v", focus, tableList)
	}
	var schema []string
	for _, line := range tree.ByID(QueryID).Children {
		text, _ := line.Props["text"].(string)
		schema = append(schema, text)
	}
	if got := strings.Join(schema, "\n"); !strings.Contains(got, "price · TEXT → INTEGER") ||
		!strings.Contains(got, "− CREATE TABLE") || !strings.Contains(got, "+ CREATE TABLE") {
		t.Fatalf("unexpected schema diff: %s", got)
	}
	grid := tree.ByID(ResultsID)
	rows, _ := grid.Props["rows"].([]ui.TableRowSpec)
	if len(rows) != 2 || !slices.Equal(rows[0].Cells, []any{"changed", "1", "same", "same", "old", "20"}) ||
		!slices.Equal(rows[0].CellTones[2:], []string{"", "", "warning", "warning"}) {
		t.Fatalf("unexpected split rows: %#v", rows)
	}

	state.Compare.Layout, state.Compare.Kind = "unified", values.DiffChanged
	tree, _ = Project(state)
	rows, _ = tree.ByID(ResultsID).Props["rows"].([]ui.TableRowSpec)
	if len(rows) != 1 || !slices.Equal(rows[0].Cells, []any{"changed", "1", "same", "old → 20"}) {
		t.Fatalf("unexpected unified rows: %#v", rows)
	}
}
