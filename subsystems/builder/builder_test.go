package builder_test

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"ofam.dev/o-sqlite/subsystems/builder"
	"ofam.dev/o-sqlite/subsystems/sqlite"
	"ofam.dev/o-sqlite/subsystems/values"
)

func TestTablePrefix(t *testing.T) {
	s := builder.NewSession(testSchema(), nil, 200)
	s.Trigger(values.PrefixTable)
	step := activeStep(t, s, "tables")
	if !step.MultiSelect || len(step.Options) != 4 {
		t.Fatalf("table picker = %#v", step)
	}
	if view := option(t, step, "open_orders"); view.Badge != "view" ||
		!strings.Contains(view.Detail, "2 rows") || !strings.Contains(view.Detail, "1 column") {
		t.Fatalf("view metadata = %#v", view)
	}
	s.MoveCursor(1)
	s.MoveCursor(-1)
	setFilter(t, s, "USER")
	commit(t, s)
	assertSQL(t, s, `SELECT *
FROM "users"
LIMIT 200`, nil)
	s.Trigger(values.PrefixTable)
	if users := option(t, activeStep(t, s, "tables"), "users"); users.Selected || !strings.Contains(users.Detail, "Already in query") {
		t.Fatalf("existing FROM missing its query membership marker: %#v", users)
	}

	s.Clear()
	s.Trigger(values.PrefixTable)
	s.ToggleID("users")
	setFilter(t, s, "orders")
	s.ToggleCurrent()
	commit(t, s)
	assertSQL(t, s, `SELECT *
FROM "users"
LEFT JOIN "orders" ON "orders"."user_id" = "users"."id"`, nil)
}

func TestColumnPrefixBeforeAndAfterTable(t *testing.T) {
	s := builder.NewSession(testSchema(), nil, 0)
	handleInput(t, s, "#email")
	step := activeStep(t, s, "columns")
	if !step.MultiSelect || step.Options[0].Label != "users.email" || s.Snapshot().Input != "#email" {
		t.Fatalf("column prefix snapshot = %#v", s.Snapshot())
	}
	s.ToggleCurrent()
	setFilter(t, s, "orders.total")
	s.ToggleCurrent()
	commit(t, s)
	assertSQL(t, s, `SELECT "users"."email", "orders"."total"
FROM "users"
LEFT JOIN "orders" ON "orders"."user_id" = "users"."id"`, nil)

	s.Clear()
	handleInput(t, s, "@orders")
	commit(t, s)
	s.Trigger(values.PrefixColumn)
	step = activeStep(t, s, "columns")
	for _, item := range step.Options {
		if !strings.HasPrefix(item.Label, "orders.") {
			t.Fatalf("column escaped active table: %#v", item)
		}
	}
	if id, foreign := option(t, step, "orders.id"), option(t, step, "orders.user_id"); !strings.Contains(id.Badge, "PK") || !strings.Contains(foreign.Badge, "FK") || !strings.Contains(foreign.Badge, "INTEGER") {
		t.Fatalf("column badges = %#v, %#v", id, foreign)
	}
	s.ToggleID("orders.status")
	s.ToggleID("orders.total")
	commit(t, s)
	assertSQL(t, s, `SELECT "orders"."status", "orders"."total"
FROM "orders"`, nil)
}

func TestMultiTargetJoinWithCompositeON(t *testing.T) {
	ctx := t.Context()
	engine, err := sqlite.Open(":memory:", false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	for _, sql := range []string{
		`CREATE TABLE users (id INTEGER PRIMARY KEY, tenant_id INTEGER, email TEXT)`,
		`CREATE TABLE orders (id INTEGER PRIMARY KEY, user_id INTEGER REFERENCES users(id), tenant_id INTEGER)`,
		`CREATE TABLE shipments (id INTEGER PRIMARY KEY, order_id INTEGER REFERENCES orders(id))`,
		`INSERT INTO users VALUES (1, 9, 'user@example.net')`,
		`INSERT INTO orders VALUES (10, 1, 9), (11, 1, 10)`,
		`INSERT INTO shipments VALUES (100, 10), (101, 11)`,
	} {
		if result := engine.Execute(ctx, sql, 0); result.Error != "" {
			t.Fatalf("%s: %s", sql, result.Error)
		}
	}
	schema, err := engine.Introspect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	s := builder.NewSession(schema, engine, 0)
	s.QuickAddTable("users")
	openKeyword(t, s, "join")
	tableStep := activeStep(t, s, "join-tables")
	if !tableStep.MultiSelect || tableStep.Options[0].ID != "orders" ||
		tableStep.Options[0].Badge != "FK" || !tableStep.Options[0].Recommended {
		t.Fatalf("join table options = %#v", tableStep.Options)
	}
	s.ToggleCurrent()
	s.ToggleID("shipments")
	commit(t, s)
	step := activeStep(t, s, "join-on")
	fk := step.Options[0]
	if !step.MultiSelect || fk.Label != "orders.user_id = users.id" || !fk.Recommended {
		t.Fatalf("first ON option = %#v", fk)
	}
	s.ToggleID(fk.ID)
	s.ToggleID(option(t, step, "users.tenant_id = orders.tenant_id").ID)
	commit(t, s)
	step = activeStep(t, s, "join-on")
	if step.Options[0].Label != "shipments.order_id = orders.id" || !step.Options[0].Recommended {
		t.Fatalf("second join FK = %#v", step.Options[0])
	}
	if len(s.Spec().Joins) != 0 || !s.BackStep() || len(activeStep(t, s, "join-on").SelectedIDs) != 2 {
		t.Fatal("join was applied before completion or backtracking lost composite selection")
	}
	commit(t, s)
	commit(t, s)

	assertSQL(t, s, `SELECT *
FROM "users"
LEFT JOIN "orders" ON "orders"."user_id" = "users"."id" AND "users"."tenant_id" = "orders"."tenant_id"
LEFT JOIN "shipments" ON "shipments"."order_id" = "orders"."id"`, nil)
	sql, args := s.Spec().BuildSQL()
	if result := engine.Execute(ctx, sql, 0, args...); result.Error != "" || result.TotalRows != 1 {
		t.Fatalf("composite join result = %#v", result)
	}
	if !s.Undo() || len(s.Spec().Joins) != 0 || !s.Redo() || len(s.Spec().Joins) != 2 {
		t.Fatal("the chained join did not make one undoable edit")
	}
}

func TestCrossJoinFromEmptyQuery(t *testing.T) {
	s := builder.NewSession(testSchema(), nil, 0)
	openKeyword(t, s, "cross join")
	activeStep(t, s, "join-tables")
	s.ToggleID("users")
	s.ToggleID("orders")
	s.ToggleID("shipments")
	commit(t, s)
	if s.Snapshot().Step != nil {
		t.Fatal("CROSS JOIN opened an ON picker")
	}
	assertSQL(t, s, `SELECT *
FROM "users"
CROSS JOIN "orders"
CROSS JOIN "shipments"`, nil)
}

func TestFilterINMultipleColumnsAndSampledValues(t *testing.T) {
	var calls []sampleCall
	sampler := sampleFunc(func(_ context.Context, table, column, prefix string, limit int) ([]string, error) {
		calls = append(calls, sampleCall{table, column, prefix, limit})
		if prefix == "queue" {
			return []string{"queued"}, nil
		}
		return []string{"paid's receipt", "queued"}, nil
	})
	s := builder.NewSession(testSchema(), sampler, 0)
	openKeyword(t, s, "where")
	handleInput(t, s, "#orders.status")
	step := activeStep(t, s, "filter-columns")
	if s.Snapshot().ActivePrefix != values.PrefixKeyword || step.Filter != "orders.status" {
		t.Fatalf("prefixed follow-up replaced the wizard: %#v", s.Snapshot())
	}
	s.ToggleCurrent()
	s.ToggleID("orders.channel")
	commit(t, s)
	chooseOperator(t, s, "IN")
	step = activeStep(t, s, "filter-values")
	if !step.AllowFreeText || !step.MultiSelect || len(step.Options) != 2 {
		t.Fatalf("IN values = %#v", step)
	}
	s.ToggleID("paid's receipt")
	setFilter(t, s, "queue")
	s.ToggleCurrent()
	commit(t, s)
	if want := []sampleCall{
		{"orders", "status", "", 50}, {"orders", "channel", "", 50},
		{"orders", "status", "queue", 50}, {"orders", "channel", "queue", 50},
	}; !slices.Equal(calls, want) {
		t.Fatalf("sampling calls = %#v, want %#v", calls, want)
	}
	assertSQL(t, s, `SELECT *
FROM "orders"
WHERE "orders"."status" IN (?, ?) AND "orders"."channel" IN (?, ?)`,
		[]any{"paid's receipt", "queued", "paid's receipt", "queued"})
	if !strings.Contains(s.Snapshot().PreviewSQL, `-- params: ["paid's receipt","queued","paid's receipt","queued"]`) {
		t.Fatalf("preview = %q", s.Snapshot().PreviewSQL)
	}
}

func TestFilterNullOperatorsAndCombinators(t *testing.T) {
	sampler := sampleFunc(func(context.Context, string, string, string, int) ([]string, error) {
		t.Fatal("null operator sampled")
		return nil, nil
	})
	s := builder.NewSession(testSchema(), sampler, 0)
	openFilter(t, s, "where", "orders.status", "IS NULL")
	openFilter(t, s, "or", "orders.channel", "IS NOT NULL")
	openFilter(t, s, "and", "orders.total", "IS NOT NULL")
	openKeyword(t, s, "group by")
	s.ToggleID("orders.status")
	commit(t, s)
	openFilter(t, s, "having", "orders.status", "IS NOT NULL")
	if s.Snapshot().Step != nil {
		t.Fatal("null operator opened a value step")
	}
	assertSQL(t, s, `SELECT *
FROM "orders"
WHERE "orders"."status" IS NULL OR "orders"."channel" IS NOT NULL AND "orders"."total" IS NOT NULL
GROUP BY "orders"."status"
HAVING "orders"."status" IS NOT NULL`, nil)
}

func TestFreeTextFiltersAndChoosingScalarSuggestion(t *testing.T) {
	s := builder.NewSession(testSchema(), (*sqlite.Engine)(nil), 0)
	openFilter(t, s, "where", "orders.status", "IN")
	handleInput(t, s, "one, two, three")
	commit(t, s)
	assertSQL(t, s, `SELECT *
FROM "orders"
WHERE "orders"."status" IN (?, ?, ?)`, []any{"one", "two", "three"})

	sampler := sampleFunc(func(context.Context, string, string, string, int) ([]string, error) {
		return []string{"queued"}, nil
	})
	s = builder.NewSession(testSchema(), sampler, 0)
	openFilter(t, s, "where", "orders.status", "=")
	setFilter(t, s, "que")
	s.ToggleCurrent()
	commit(t, s)
	openFilter(t, s, "and", "orders.channel", "NOT LIKE")
	handleInput(t, s, "  /%  ")
	commit(t, s)
	assertSQL(t, s, `SELECT *
FROM "orders"
WHERE "orders"."status" = ? AND "orders"."channel" NOT LIKE ?`, []any{"queued", "  /%  "})
}

func TestSamplingErrorKeepsFreeTextAvailable(t *testing.T) {
	failed := errors.New("sampling failed")
	s := builder.NewSession(testSchema(), sampleFunc(func(context.Context, string, string, string, int) ([]string, error) {
		return nil, failed
	}), 0)
	openKeyword(t, s, "where")
	s.ToggleID("orders.status")
	commit(t, s)
	s.ToggleID("=")
	if err := s.Commit(t.Context()); !errors.Is(err, failed) {
		t.Fatalf("sampling error = %v", err)
	}
	if err := s.SetFilter("queued"); !errors.Is(err, failed) {
		t.Fatalf("live sampling error = %v", err)
	}
	commit(t, s)
	assertSQL(t, s, `SELECT *
FROM "orders"
WHERE "orders"."status" = ?`, []any{"queued"})
}

func TestSampleRetryClampsCursor(t *testing.T) {
	failed := errors.New("partial sample")
	calls := 0
	s := builder.NewSession(testSchema(), sampleFunc(func(context.Context, string, string, string, int) ([]string, error) {
		calls++
		if calls == 1 {
			return []string{"queued", "done"}, failed
		}
		return []string{"queued"}, nil
	}), 0)
	openKeyword(t, s, "where")
	s.ToggleID("orders.status")
	commit(t, s)
	s.ToggleID("=")
	if err := s.Commit(t.Context()); !errors.Is(err, failed) {
		t.Fatalf("initial sample error = %v", err)
	}
	s.MoveCursor(1)
	if step := activeStep(t, s, "filter-values"); step.Cursor != 1 {
		t.Fatalf("cursor on partial sample = %d, want 1", step.Cursor)
	}
	setFilter(t, s, "")
	if step := activeStep(t, s, "filter-values"); step.Cursor != 0 || len(step.Options) != 1 {
		t.Fatalf("step after retry = %#v", step)
	}
	s.ToggleCurrent()
	commit(t, s)
	assertSQL(t, s, `SELECT *
FROM "orders"
WHERE "orders"."status" = ?`, []any{"queued"})
}

func TestModifiersGroupingAndAggregates(t *testing.T) {
	s := builder.NewSession(testSchema(), nil, 200)
	s.QuickAddTable("orders")
	openKeyword(t, s, "count")
	s.ToggleID("*")
	s.ToggleID("orders.status")
	commit(t, s)
	openKeyword(t, s, "group by")
	s.ToggleID("orders.status")
	s.ToggleID("orders.channel")
	commit(t, s)
	openKeyword(t, s, "order by")
	s.ToggleID("orders.status")
	s.ToggleID("orders.channel")
	commit(t, s)
	setFilter(t, s, "desc")
	commit(t, s)
	openKeyword(t, s, "distinct")
	openKeyword(t, s, "limit")
	if step := activeStep(t, s, "limit"); !step.AllowFreeText || len(step.Options) != 6 {
		t.Fatalf("limit picker = %#v", step)
	}
	setFilter(t, s, "not a number")
	if err := s.Commit(t.Context()); err == nil || s.Spec().Limit != 200 {
		t.Fatal("invalid limit input was applied")
	}
	if step := activeStep(t, s, "limit"); step.Filter != "not a number" {
		t.Fatalf("invalid limit input was lost: %#v", step)
	}
	setFilter(t, s, "42")
	commit(t, s)
	openKeyword(t, s, "offset")
	s.ToggleID("25")
	commit(t, s)
	assertSQL(t, s, `SELECT DISTINCT COUNT(*), COUNT("orders"."status")
FROM "orders"
GROUP BY "orders"."status", "orders"."channel"
ORDER BY "orders"."status" DESC, "orders"."channel" DESC
LIMIT 42
OFFSET 25`, nil)
	openKeyword(t, s, "distinct")
	if s.Spec().Distinct {
		t.Fatal("DISTINCT did not toggle off")
	}
	openKeyword(t, s, "clear")
	if !reflect.DeepEqual(s.Spec(), values.QuerySpec{}) {
		t.Fatalf("/clear left clauses: %#v", s.Spec())
	}
}

func TestBackCancelHistoryAndSnapshotOwnership(t *testing.T) {
	s := builder.NewSession(testSchema(), nil, 0)
	s.QuickAddColumn(values.ColumnRef{Table: "users", Column: "email"})
	baseline := s.Spec()
	openKeyword(t, s, "order by")
	setFilter(t, s, "email")
	s.ToggleCurrent()
	commit(t, s)
	if !s.BackStep() {
		t.Fatal("direction step had no previous step")
	}
	step := activeStep(t, s, "order-columns")
	if step.Filter != "email" || !slices.Equal(step.SelectedIDs, []string{"users.email"}) {
		t.Fatalf("backtracked state = %#v", step)
	}
	snapshot := s.Snapshot()
	if len(snapshot.Trail) != 2 {
		t.Fatalf("trail = %v", snapshot.Trail)
	}
	snapshot.Spec.Select[0].Column.Column = "wrong"
	snapshot.Chips[0].Label = "wrong"
	snapshot.Step.Options[0].Label = "wrong"
	snapshot.Step.SelectedIDs[0] = "wrong"
	snapshot.Trail[0] = "wrong"
	current := s.Snapshot()
	if !reflect.DeepEqual(current.Spec, baseline) || current.Chips[0].Label != "users" ||
		current.Step.Options[0].Label != "users.email" || current.Step.SelectedIDs[0] != "users.email" ||
		current.Trail[0] == "wrong" {
		t.Fatalf("snapshot aliases session state: %#v", current)
	}
	s.Cancel()
	if snapshot := s.Snapshot(); snapshot.Step != nil || snapshot.ActivePrefix != values.PrefixNone || len(snapshot.Trail) != 0 {
		t.Fatalf("Cancel left wizard state = %#v", snapshot)
	}

	s.RemoveChip("select:0")
	if len(s.Spec().Select) != 0 || !s.Undo() || !reflect.DeepEqual(s.Spec(), baseline) || !s.Redo() || len(s.Spec().Select) != 0 {
		t.Fatal("RemoveChip, Undo or Redo failed")
	}
	if !s.Undo() {
		t.Fatal("could not return to the baseline")
	}
	handleInput(t, s, "SELECT")
	handleInput(t, s, "SELECT 42")
	if !reflect.DeepEqual(s.Spec(), baseline) {
		t.Fatal("typing raw SQL mutated the query before commit")
	}
	commit(t, s)
	if s.Snapshot().PreviewSQL != "SELECT 42" || s.Redo() {
		t.Fatal("raw edit did not discard redo or update preview")
	}
	if !s.Undo() || !reflect.DeepEqual(s.Spec(), baseline) {
		t.Fatal("raw typing was not a single history entry")
	}
	s.SetRawSQL("SELECT 7")
	s.RemoveChip("rawSQL")
	if !reflect.DeepEqual(s.Spec(), baseline) {
		t.Fatal("removing the raw SQL chip did not restore structured preview")
	}
}

func TestRankingAndQualifiedIdentifierCollisions(t *testing.T) {
	s := builder.NewSession(values.DatabaseSchema{Tables: []values.TableSchema{
		{Name: "fi_lte_r"}, {Name: "xxfilter"}, {Name: "x.filter"},
		{Name: "filter_rows"}, {Name: "filter"}, {Name: "different"},
	}}, nil, 0)
	handleInput(t, s, "@FILTER")
	var ranked []string
	for _, item := range activeStep(t, s, "tables").Options {
		ranked = append(ranked, item.Label)
	}
	if want := []string{"filter", "filter_rows", "x.filter", "xxfilter", "fi_lte_r"}; !slices.Equal(ranked, want) {
		t.Fatalf("ranked = %v, want %v", ranked, want)
	}

	s = builder.NewSession(values.DatabaseSchema{Tables: []values.TableSchema{
		{Name: "a.b", Columns: []values.ColumnSchema{{Name: "c"}}},
		{Name: "a", Columns: []values.ColumnSchema{{Name: "b.c"}}},
	}}, nil, 0)
	s.Trigger(values.PrefixColumn)
	options := activeStep(t, s, "columns").Options
	if len(options) != 2 || options[0].Label != options[1].Label || options[0].ID == options[1].ID {
		t.Fatalf("ambiguous identifier options = %#v", options)
	}
	for _, choice := range options {
		s.ToggleID(choice.ID)
	}
	commit(t, s)
	assertSQL(t, s, `SELECT "a.b"."c", "a"."b.c"
FROM "a.b"
CROSS JOIN "a"`, nil)
}

type sampleCall struct {
	table, column, prefix string
	limit                 int
}

type sampleFunc func(context.Context, string, string, string, int) ([]string, error)

func (f sampleFunc) DistinctValues(ctx context.Context, table, column, prefix string, limit int) ([]string, error) {
	return f(ctx, table, column, prefix, limit)
}

func testSchema() values.DatabaseSchema {
	return values.DatabaseSchema{
		Tables: []values.TableSchema{
			{Name: "users", Columns: []values.ColumnSchema{
				{Name: "id", Type: "INTEGER", PrimaryKey: true}, {Name: "email", Type: "TEXT"},
			}},
			{Name: "orders", Columns: []values.ColumnSchema{
				{Name: "id", Type: "INTEGER", PrimaryKey: true}, {Name: "user_id", Type: "INTEGER"},
				{Name: "total", Type: "REAL"}, {Name: "status", Type: "TEXT"}, {Name: "channel", Type: "TEXT"},
			}},
			{Name: "shipments", Columns: []values.ColumnSchema{{Name: "order_id", Type: "INTEGER"}}},
		},
		Views: []values.TableSchema{
			{Name: "open_orders", RowCount: 2, Columns: []values.ColumnSchema{{Name: "id", Type: "INTEGER"}}},
		},
		ForeignKeys: []values.ForeignKey{
			{FromTable: "orders", FromColumn: "user_id", ToTable: "users", ToColumn: "id"},
			{FromTable: "shipments", FromColumn: "order_id", ToTable: "orders", ToColumn: "id"},
		},
	}
}

func activeStep(t *testing.T, s *builder.Session, id string) values.WizardStep {
	t.Helper()
	step := s.Snapshot().Step
	if step == nil || step.ID != id {
		t.Fatalf("step = %#v, want %q", step, id)
	}
	return *step
}

func option(t *testing.T, step values.WizardStep, id string) values.OptionItem {
	t.Helper()
	for _, item := range step.Options {
		if item.ID == id {
			return item
		}
	}
	t.Fatalf("no option %q in %q: %#v", id, step.ID, step.Options)
	return values.OptionItem{}
}

func setFilter(t *testing.T, s *builder.Session, filter string) {
	t.Helper()
	if err := s.SetFilter(filter); err != nil {
		t.Fatal(err)
	}
}

func handleInput(t *testing.T, s *builder.Session, text string) {
	t.Helper()
	if err := s.HandleInput(text); err != nil {
		t.Fatal(err)
	}
}

func commit(t *testing.T, s *builder.Session) {
	t.Helper()
	if err := s.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func openKeyword(t *testing.T, s *builder.Session, name string) {
	t.Helper()
	handleInput(t, s, "/"+name)
	activeStep(t, s, "keywords")
	commit(t, s)
}

func chooseOperator(t *testing.T, s *builder.Session, op string) {
	t.Helper()
	step := activeStep(t, s, "filter-operator")
	s.ToggleID(option(t, step, op).ID)
	commit(t, s)
}

func openFilter(t *testing.T, s *builder.Session, keyword, column, op string) {
	t.Helper()
	openKeyword(t, s, keyword)
	s.ToggleID(option(t, activeStep(t, s, "filter-columns"), column).ID)
	commit(t, s)
	chooseOperator(t, s, op)
}

func assertSQL(t *testing.T, s *builder.Session, wantSQL string, wantParams []any) {
	t.Helper()
	sql, params := s.Spec().BuildSQL()
	if sql != wantSQL || !slices.Equal(params, wantParams) {
		t.Fatalf("SQL = %q %v, want %q %v", sql, params, wantSQL, wantParams)
	}
}
