package values

import (
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestQueryBuildSQLInClauseOrder(t *testing.T) {
	const table = `odd"table`
	group := ColumnRef{table, `odd"column`}
	amount := ColumnRef{"amounts", "value"}
	schema := DatabaseSchema{
		Tables: []TableSchema{
			{Name: table, Columns: []ColumnSchema{{Name: "id"}, {Name: group.Column}}},
			{Name: "amounts", Columns: []ColumnSchema{{Name: "owner"}, {Name: "value"}}},
		},
		ForeignKeys: []ForeignKey{{FromTable: "amounts", FromColumn: "owner", ToTable: table, ToColumn: "id"}},
	}

	q := (QuerySpec{}).
		AddGroupBy(schema, []ColumnRef{group, group}).
		AddOrderBy(schema, []ColumnRef{amount}, false).
		AddOrderBy(schema, []ColumnRef{amount}, true).
		AddTables(schema, []string{"AMOUNTS", table}).
		AddFilter(schema, FilterClause{Column: group, Op: OpIn, Values: []string{"x", "y'\n--"}}, false).
		AddFilter(schema, FilterClause{Combinator: "OR", Column: group, Op: OpIsNull}, false).
		AddSelectColumns(schema, []ColumnRef{group}, "").
		AddSelectColumns(schema, []ColumnRef{amount, amount}, "sum").
		AddFilter(schema, FilterClause{Column: amount, Op: OpGreater, Values: []string{"7"}}, true).
		WithDistinct(true).WithLimit(4).WithOffset(2)

	wantSQL := `SELECT DISTINCT "odd""table"."odd""column", SUM("amounts"."value")
FROM "odd""table"
LEFT JOIN "amounts" ON "amounts"."owner" = "odd""table"."id"
WHERE "odd""table"."odd""column" IN (?, ?) OR "odd""table"."odd""column" IS NULL
GROUP BY "odd""table"."odd""column"
HAVING "amounts"."value" > ?
ORDER BY "amounts"."value" DESC
LIMIT 4
OFFSET 2`
	gotSQL, params := q.BuildSQL()
	if gotSQL != wantSQL || !reflect.DeepEqual(params, []any{"x", "y'\n--", "7"}) {
		t.Fatalf("BuildSQL() = %s with %v", gotSQL, params)
	}
	if got := q.PreviewSQL(); got != wantSQL+"\n"+`-- params: ["x","y'\n--","7"]` {
		t.Errorf("PreviewSQL() = %s", got)
	}
	if got := q.ActiveTables(); !slices.Equal(got, []string{table, "amounts"}) {
		t.Errorf("ActiveTables() = %v", got)
	}
}

func TestQueryOffsetRawAndStructuralTokens(t *testing.T) {
	q := (QuerySpec{From: "tasks"}).WithOffset(5)
	if got, params := q.BuildSQL(); got != "SELECT *\nFROM \"tasks\"\nLIMIT -1\nOFFSET 5" || len(params) != 0 {
		t.Errorf("offset-only BuildSQL() = %q, %v", got, params)
	}
	if got, _ := q.WithRawSQL("SELECT 13;").BuildSQL(); got != "SELECT 13;" {
		t.Errorf("raw BuildSQL() = %q", got)
	}
	if got, _ := q.Clear().BuildSQL(); got != "" {
		t.Errorf("cleared BuildSQL() = %q", got)
	}
	col := ColumnRef{"tasks", "id"}
	for name, spec := range map[string]QuerySpec{
		"aggregate": {From: "tasks", Select: []SelectExpr{{Column: col, Aggregate: " arbitrary sql "}}},
		"join":      {From: "tasks", Joins: []JoinClause{{Kind: " arbitrary sql ", Table: "users"}}},
		"operator":  {From: "tasks", Where: []FilterClause{{Column: col, Op: " arbitrary sql "}}},
	} {
		t.Run(name, func(t *testing.T) {
			if got, params := spec.BuildSQL(); got != "" || params != nil {
				t.Errorf("invalid spec compiled to %q, %v", got, params)
			}
		})
	}
}

func TestQueryMutationsOwnAllSlices(t *testing.T) {
	schema := DatabaseSchema{}
	id := ColumnRef{"users", "id"}
	conditions := []JoinCondition{{Left: id, Right: ColumnRef{"jobs", "user_id"}}}
	filterValues := []string{"first"}
	spec := (QuerySpec{}).
		AddSelectColumns(schema, []ColumnRef{id}, "").
		AddJoin(JoinClause{Kind: JoinLeft, Table: "jobs", On: conditions}).
		AddFilter(schema, FilterClause{Column: id, Op: OpIn, Values: filterValues}, false).
		AddFilter(schema, FilterClause{Column: id, Op: OpNotEqual, Values: filterValues}, true)
	mutated := spec.WithLimit(6)
	mutated.Select[0].Column.Column = "changed"
	mutated.Where[0].Values[0] = "changed"
	mutated.Having[0].Values[0] = "changed"
	mutated.Joins[0].On[0].Left.Column = "changed"
	conditions[0].Left.Column = "changed"
	filterValues[0] = "changed"
	if spec.Select[0].Column != id || spec.Where[0].Values[0] != "first" ||
		spec.Having[0].Values[0] != "first" || spec.Joins[0].On[0].Left != id {
		t.Fatalf("mutation changed its input snapshot: %#v", spec)
	}
}

func TestQueryRemoveChipKeepsIndependentSources(t *testing.T) {
	user := ColumnRef{"users", "id"}
	job := ColumnRef{"j", "id"}
	topic := ColumnRef{"topics", "id"}
	spec := (QuerySpec{From: "users"}).
		AddJoin(JoinClause{Kind: JoinLeft, Table: "jobs", Alias: "j",
			On: []JoinCondition{{Left: user, Right: ColumnRef{"j", "user_id"}}}}).
		AddJoin(JoinClause{Kind: JoinInner, Table: "notes", Alias: "n",
			On: []JoinCondition{{Left: job, Right: ColumnRef{"n", "job_id"}}}}).
		AddJoin(JoinClause{Kind: JoinCross, Table: "topics"}).
		AddSelectColumns(DatabaseSchema{}, []ColumnRef{user, job, topic, {"n", "id"}}, "").
		WithLimit(10)

	byID := make(map[string]ClauseChip)
	for _, chip := range spec.Chips() {
		if _, found := byID[chip.ID]; found {
			t.Fatalf("duplicate chip %s", chip.ID)
		}
		byID[chip.ID] = chip
	}
	if got := byID["join:0"]; got.Prefix != "/" || !strings.Contains(got.Label, "jobs AS j") {
		t.Errorf("join:0 = %#v", got)
	}
	if updated := spec.RemoveChip(byID["select:1"].ID); len(updated.Select) != 3 || updated.Select[1].Column != topic {
		t.Errorf("select chip removed wrong position: %#v", updated.Select)
	}

	withoutFrom := spec.RemoveChip(byID["from"].ID)
	got, _ := withoutFrom.BuildSQL()
	want := `SELECT "jobs"."id", "topics"."id", "n"."id"
FROM "jobs"
INNER JOIN "notes" AS "n" ON "jobs"."id" = "n"."job_id"
CROSS JOIN "topics"
LIMIT 10`
	if got != want {
		t.Fatalf("after removing FROM:\n%s", got)
	}
	withoutJobs := spec.RemoveChip(byID["join:0"].ID)
	if got, _ := withoutJobs.BuildSQL(); got != `SELECT "users"."id", "topics"."id"
FROM "users"
CROSS JOIN "topics"
LIMIT 10` {
		t.Errorf("after removing join:\n%s", got)
	}
	if !reflect.DeepEqual(spec, spec.RemoveChip("join:-1")) {
		t.Error("an unknown chip changed the query")
	}
}

func TestQueryPromoteSourceWithQualifierCollision(t *testing.T) {
	spec := QuerySpec{
		From: "users",
		Joins: []JoinClause{
			{Kind: JoinLeft, Table: "tasks", Alias: "t"},
			{Kind: JoinLeft, Table: "tags", Alias: "tasks"},
		},
		Select: []SelectExpr{{Column: ColumnRef{"t", "id"}}, {Column: ColumnRef{"tasks", "id"}}},
	}
	got, _ := spec.RemoveChip("from").BuildSQL()
	want := `SELECT "tasks"."id", "t"."id"
FROM "tasks"
LEFT JOIN "tags" AS "t"`
	if got != want {
		t.Fatalf("after removing FROM:\n%s", got)
	}
}

func TestQueryBackfillsTablesWithoutKnownRelationships(t *testing.T) {
	schema := DatabaseSchema{}
	users := ColumnRef{"users", "name"}
	projects := ColumnRef{"projects", "name"}
	tasks := ColumnRef{"tasks", "id"}
	q := (QuerySpec{}).
		AddFilter(schema, FilterClause{Column: users, Op: OpIsNotNull}, false).
		AddSelectColumns(schema, []ColumnRef{projects}, "").
		AddOrderBy(schema, []ColumnRef{tasks}, true)
	if got := q.ActiveTables(); !slices.Equal(got, []string{"users", "projects", "tasks"}) {
		t.Fatalf("auto-placed tables = %v", got)
	}
	for _, join := range q.Joins {
		if join.Kind != JoinCross || len(join.On) != 0 {
			t.Fatalf("unrelated table auto-join = %#v", join)
		}
	}
}
