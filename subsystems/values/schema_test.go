package values

import (
	"reflect"
	"testing"
)

func TestSchemaLookupAndJoinHints(t *testing.T) {
	schema := DatabaseSchema{
		Tables: []TableSchema{
			{Name: "users", Columns: []ColumnSchema{{Name: "id"}, {Name: "email"}}},
			{Name: "tasks", Columns: []ColumnSchema{{Name: "id"}, {Name: "user_id"}, {Name: "kind_id"}}},
			{Name: "kinds", Columns: []ColumnSchema{{Name: "id"}}},
			{Name: "task_tags", Columns: []ColumnSchema{{Name: "task_id"}}},
		},
		Views: []TableSchema{
			{Name: "active_tasks", Kind: "view", Columns: []ColumnSchema{{Name: "title"}}},
		},
		ForeignKeys: []ForeignKey{
			{FromTable: "tasks", FromColumn: "user_id", ToTable: "users", ToColumn: "id"},
			{FromTable: "tasks", FromColumn: "kind_id", ToTable: "kinds", ToColumn: "id"},
		},
	}
	wantNames := []string{"users", "tasks", "kinds", "task_tags", "active_tasks"}
	if got := schema.AllTableNames(); !reflect.DeepEqual(got, wantNames) {
		t.Fatalf("AllTableNames() = %v, want %v", got, wantNames)
	}
	view, ok := schema.Table("ACTIVE_TASKS")
	if !ok || view.Kind != "view" {
		t.Fatalf("Table returned %#v, %v", view, ok)
	}
	view.Columns[0].Name = "modified"
	wantColumns := []ColumnRef{{Table: "active_tasks", Column: "title"}}
	if got := schema.ColumnsFor([]string{"active_tasks", "ACTIVE_TASKS"}); !reflect.DeepEqual(got, wantColumns) {
		t.Fatalf("ColumnsFor(view) = %v, want %v", got, wantColumns)
	}
	if got := len(schema.ColumnsFor(nil)); got != 8 {
		t.Errorf("ColumnsFor(nil) lists %d columns, want 8", got)
	}

	got := schema.SuggestedJoins([]string{"task_tags", "USERS", "kinds", "users"}, "tasks")
	want := []JoinHint{
		{Left: ColumnRef{"tasks", "user_id"}, Right: ColumnRef{"users", "id"}, FromFK: true, Reason: "Foreign key"},
		{Left: ColumnRef{"tasks", "kind_id"}, Right: ColumnRef{"kinds", "id"}, FromFK: true, Reason: "Foreign key"},
		{Left: ColumnRef{"task_tags", "task_id"}, Right: ColumnRef{"tasks", "id"}, Reason: "Matching column names"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("SuggestedJoins(tasks) = %#v, want %#v", got, want)
	}
	if got := schema.SuggestedJoins([]string{"tasks"}, "users"); !reflect.DeepEqual(got, want[:1]) {
		t.Errorf("reverse FK suggestions = %#v, want %#v", got, want[:1])
	}
}
