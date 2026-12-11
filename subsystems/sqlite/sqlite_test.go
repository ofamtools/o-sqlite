package sqlite_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"ofam.dev/o-sqlite/subsystems/sqlite"
	"ofam.dev/o-sqlite/subsystems/values"
)

func openEngine(t *testing.T, path string, readOnly bool) *sqlite.Engine {
	t.Helper()
	engine, err := sqlite.Open(path, readOnly)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	return engine
}

func execute(t *testing.T, engine *sqlite.Engine, statement string, maxRows int, args ...any) values.QueryResult {
	t.Helper()
	result := engine.Execute(t.Context(), statement, maxRows, args...)
	if result.Error != "" {
		t.Fatalf("%s: %s", statement, result.Error)
	}
	return result
}

func fixture(t *testing.T) *sqlite.Engine {
	t.Helper()
	path := filepath.Join(t.TempDir(), "work ?#%&.sqlite")
	writer := openEngine(t, path, false)
	statements := []string{
		`CREATE TABLE users (id INTEGER PRIMARY KEY, email TEXT NOT NULL UNIQUE, note TEXT DEFAULT NULL, payload BLOB)`,
		`CREATE TABLE projects (id INTEGER PRIMARY KEY, owner_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE ON UPDATE CASCADE)`,
		`CREATE TABLE tasks (id INTEGER PRIMARY KEY, project_id INTEGER REFERENCES projects(id), assignee_id INTEGER REFERENCES users(id),
			title TEXT NOT NULL, status TEXT NOT NULL DEFAULT 'open', slug TEXT GENERATED ALWAYS AS (lower(title)) VIRTUAL)`,
		`CREATE TABLE tags (id INTEGER PRIMARY KEY, name TEXT NOT NULL)`,
		`CREATE TABLE task_tags (task_id INTEGER REFERENCES Tasks, tag_id INTEGER REFERENCES tags(id), PRIMARY KEY (task_id, tag_id))`,
		`CREATE VIEW open_tasks AS SELECT id, title FROM tasks WHERE status = 'open'`,
		`CREATE INDEX tasks_project_status ON tasks(project_id, status)`,
		`CREATE INDEX tasks_slug_status ON tasks(lower(title), status)`,
		`INSERT INTO users(id, email, payload) VALUES (1, 'ada@example.test', X'00FF'), (2, 'lin@example.test', X'AA')`,
		`INSERT INTO projects VALUES (1, 1)`,
		`INSERT INTO tasks(id, project_id, assignee_id, title, status) VALUES
			(1, 1, 1, 'Fix picker''s search', 'open'), (2, 1, NULL, 'Write tests', 'done'), (3, 1, 2, 'Ship tool', 'open')`,
		`INSERT INTO tags VALUES (1, 'build')`,
		`INSERT INTO task_tags VALUES (1, 1)`,
	}
	for _, statement := range statements {
		execute(t, writer, statement, 0)
	}
	if writer.ReadOnly() {
		t.Fatal("file opened with write access reports read-only")
	}
	reader := openEngine(t, path, true)
	if !reader.ReadOnly() || reader.Path() != path {
		t.Fatalf("Open(%q, true) gave path %q, readOnly %v", path, reader.Path(), reader.ReadOnly())
	}
	return reader
}

func TestIntrospect(t *testing.T) {
	engine := fixture(t)
	schema, err := engine.Introspect(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if schema.Path != engine.Path() || len(schema.Tables) != 5 || len(schema.Views) != 1 {
		t.Fatalf("schema shape: %#v", schema)
	}
	view := schema.Views[0]
	if view.Kind != "view" || view.Name != "open_tasks" || view.RowCount != 2 || !strings.HasPrefix(view.SQL, "CREATE VIEW") {
		t.Fatalf("view metadata: %#v", view)
	}
	tasks, ok := schema.Table("tasks")
	if !ok || tasks.Kind != "table" || tasks.RowCount != 3 || !strings.HasPrefix(tasks.SQL, "CREATE TABLE") {
		t.Fatalf("tasks metadata: %#v", tasks)
	}
	wantColumns := []values.ColumnSchema{
		{Name: "id", Type: "INTEGER", PrimaryKey: true},
		{Name: "project_id", Type: "INTEGER"},
		{Name: "assignee_id", Type: "INTEGER"},
		{Name: "title", Type: "TEXT", NotNull: true},
		{Name: "status", Type: "TEXT", NotNull: true, DefaultValue: "'open'"},
		{Name: "slug", Type: "TEXT"},
	}
	if !slices.Equal(tasks.Columns, wantColumns) {
		t.Fatalf("tasks columns: %#v", tasks.Columns)
	}
	users, ok := schema.Table("users")
	if !ok || users.Columns[2].DefaultValue != "NULL" {
		t.Fatalf("expected an explicit NULL default in %#v", users)
	}

	wantKey := values.ForeignKey{
		FromTable: "projects", FromColumn: "owner_id", ToTable: "users", ToColumn: "id",
		OnUpdate: "CASCADE", OnDelete: "CASCADE",
	}
	implicitKey := values.ForeignKey{
		FromTable: "task_tags", FromColumn: "task_id", ToTable: "Tasks", ToColumn: "id",
		OnUpdate: "NO ACTION", OnDelete: "NO ACTION",
	}
	if len(schema.ForeignKeys) != 5 || !slices.Contains(schema.ForeignKeys, wantKey) || !slices.Contains(schema.ForeignKeys, implicitKey) {
		t.Fatalf("foreign keys: %#v", schema.ForeignKeys)
	}

	indexes := make(map[string]values.IndexSchema)
	for _, index := range schema.Indexes {
		indexes[index.Name] = index
	}
	project := indexes["tasks_project_status"]
	slug := indexes["tasks_slug_status"]
	unique := indexes["sqlite_autoindex_users_1"]
	if len(indexes) != 4 || project.Table != "tasks" || project.Unique ||
		!slices.Equal(project.Columns, []string{"project_id", "status"}) ||
		!slices.Equal(slug.Columns, []string{"", "status"}) ||
		!unique.Unique || !slices.Equal(unique.Columns, []string{"email"}) {
		t.Fatalf("indexes: %#v", indexes)
	}
}

func TestExecute(t *testing.T) {
	engine := fixture(t)
	statement := "SELECT id, email, payload FROM users WHERE email LIKE ? ORDER BY id"
	capped := execute(t, engine, statement, 1, "%@example.test")
	if capped.SQL != statement || capped.ElapsedMs <= 0 || !capped.Truncated || capped.TotalRows != 2 || len(capped.Rows) != 1 {
		t.Fatalf("capped result: %#v", capped)
	}
	if !slices.Equal(capped.Columns, []string{"id", "email", "payload"}) ||
		!slices.Equal(capped.ColumnTypes, []string{"INTEGER", "TEXT", "BLOB"}) {
		t.Fatalf("column metadata: %v %v", capped.Columns, capped.ColumnTypes)
	}
	row := capped.Rows[0]
	blob, ok := row[2].([]byte)
	if row[0] != int64(1) || row[1] != "ada@example.test" || !ok || !slices.Equal(blob, []byte{0, 255}) {
		t.Fatalf("typed row: %#v", row)
	}

	for _, cap := range []int{0, 2} {
		result := execute(t, engine, statement, cap, "%@example.test")
		if result.Truncated || result.TotalRows != 2 || len(result.Rows) != 2 {
			t.Fatalf("cap %d: %#v", cap, result)
		}
	}
	write := engine.Execute(t.Context(), "DELETE FROM users", 0)
	if write.Error == "" {
		t.Fatal("read-only main database accepted a write")
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if result := engine.Execute(ctx, "SELECT 1", 0); !strings.Contains(result.Error, context.Canceled.Error()) {
		t.Fatalf("canceled query: %#v", result)
	}
	if _, err := engine.Introspect(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled introspection: %v", err)
	}
}

func TestExecuteBuiltQuery(t *testing.T) {
	engine := fixture(t)
	schema, err := engine.Introspect(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	title := values.ColumnRef{Table: "tasks", Column: "title"}
	owner := values.ColumnRef{Table: "projects", Column: "owner_id"}
	const wantedTitle = "Fix picker's search"
	query := (values.QuerySpec{}).
		AddSelectColumns(schema, []values.ColumnRef{title, owner}, "").
		AddFilter(schema, values.FilterClause{Column: title, Op: values.OpEqual, Values: []string{wantedTitle}}, false)
	statement, params := query.BuildSQL()
	result := execute(t, engine, statement, 1, params...)
	if result.Truncated || result.TotalRows != 1 || len(result.Rows) != 1 ||
		!slices.Equal(result.Rows[0], []any{wantedTitle, int64(1)}) {
		t.Fatalf("query %q with %v: %#v", statement, params, result)
	}
}

func TestDistinctValues(t *testing.T) {
	engine := openEngine(t, ":memory:", true)
	if engine.ReadOnly() {
		t.Fatal("private in-memory database reports read-only")
	}
	execute(t, engine, `CREATE TABLE "odd""table" ("choice""text" TEXT, value TEXT)`, 0)
	execute(t, engine, `INSERT INTO "odd""table" VALUES
		('a%_one', 'ignored'), ('a%_two', 'ignored'), ('a%_one', 'ignored'),
		('aX_one', 'ignored'), ('a%Xone', 'ignored'), ('a!one', 'ignored'), (NULL, 'ignored')`, 0)
	for _, tc := range []struct {
		prefix string
		limit  int
		want   []string
	}{
		{"a%_", 0, []string{"a%_one", "a%_two"}},
		{"A%_", 1, []string{"a%_one"}},
		{"a!", 1, []string{"a!one"}},
		{"absent", -1, []string{}},
	} {
		got, err := engine.DistinctValues(t.Context(), `odd"table`, `choice"text`, tc.prefix, tc.limit)
		if err != nil || !slices.Equal(got, tc.want) {
			t.Fatalf("prefix %q limit %d: got %v, err %v, want %v", tc.prefix, tc.limit, got, err, tc.want)
		}
	}
	if _, err := engine.DistinctValues(t.Context(), `odd"table`, "missing", "", 10); err == nil {
		t.Fatal("unknown column was accepted")
	}

	schema, err := engine.Introspect(t.Context())
	if err != nil || len(schema.Tables) != 1 || schema.Tables[0].Name != `odd"table` || schema.Tables[0].RowCount != 7 {
		t.Fatalf("quoted table in persistent in-memory database: %#v, err %v", schema, err)
	}
}

func TestOpenRejectsMissingReadOnlyAndInvalidDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "invalid.sqlite")
	if engine, err := sqlite.Open(path, true); err == nil {
		engine.Close()
		t.Fatal("read-only Open accepted a missing file")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("read-only Open changed the missing file: %v", err)
	}
	if err := os.WriteFile(path, []byte("plain text"), 0o600); err != nil {
		t.Fatal(err)
	}
	if engine, err := sqlite.Open(path, true); err == nil {
		engine.Close()
		t.Fatal("Open accepted a non-SQLite file")
	}
}
