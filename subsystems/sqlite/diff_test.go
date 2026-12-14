package sqlite_test

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"ofam.dev/o-sqlite/subsystems/sqlite"
	"ofam.dev/o-sqlite/subsystems/values"
)

func diffFixture(t *testing.T, name string, statements ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	engine := openEngine(t, path, false)
	for _, statement := range statements {
		execute(t, engine, statement, 0)
	}
	return path
}

func tableDiff(t *testing.T, left, right, name string, opts sqlite.DiffOptions) values.TableDiff {
	t.Helper()
	diff, err := sqlite.DiffTableRows(t.Context(), left, right, name, opts)
	if err != nil {
		t.Fatal(err)
	}
	return diff
}

func TestCompareSchemaAndRowsFromWAL(t *testing.T) {
	left := diffFixture(t, "before ?#.db",
		"PRAGMA journal_mode=WAL",
		"PRAGMA wal_autocheckpoint=0",
		"CREATE TABLE records(id INTEGER PRIMARY KEY, name TEXT, old INTEGER)",
		"CREATE INDEX rec_name ON records(name) WHERE id > 0",
		"CREATE INDEX rec_old ON records(old)",
		"INSERT INTO records VALUES (1, 'same', 5), (2, 'left', NULL)",
		"CREATE TABLE removed(message TEXT)",
		"INSERT INTO removed VALUES ('left table')",
		"CREATE TABLE stable (x TEXT DEFAULT 'two  spaces')",
		"CREATE VIEW visible AS SELECT 'lower' AS label",
	)
	right := diffFixture(t, "after.db",
		"PRAGMA journal_mode=WAL",
		"PRAGMA wal_autocheckpoint=0",
		"CREATE TABLE records(id INTEGER PRIMARY KEY, name BLOB, extra TEXT)",
		"CREATE INDEX rec_name ON records(name DESC) WHERE id > 0",
		"CREATE INDEX rec_extra ON records(extra)",
		"INSERT INTO records VALUES (1, 'same', 'new'), (3, 'right', NULL)",
		"CREATE TABLE added(message TEXT)",
		"INSERT INTO added VALUES ('right table')",
		"create table stable( x text /* kept literal */ default 'two  spaces' )",
		"CREATE VIEW visible AS SELECT 'LOWER' AS label",
	)

	fileBytes := func(path string) []byte {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	paths := []string{left, left + "-wal", right, right + "-wal"}
	before := make([][]byte, len(paths))
	for i, path := range paths {
		before[i] = fileBytes(path)
	}

	report, err := sqlite.Compare(t.Context(), left, right, sqlite.DiffOptions{Limit: sqlite.DefaultDiffLimit})
	if err != nil {
		t.Fatal(err)
	}
	for i, path := range paths {
		if !bytes.Equal(before[i], fileBytes(path)) {
			t.Errorf("comparison changed %q", path)
		}
	}
	wantSummary := values.DiffSummary{
		TablesOnlyLeft: 1, TablesOnlyRight: 1, TablesChanged: 1, TablesEqual: 1,
		TotalRowsOnlyLeft: 2, TotalRowsOnlyRight: 2, TotalRowsChanged: 1,
	}
	if report.LeftPath != left || report.RightPath != right || report.Summary != wantSummary || len(report.Tables) != 5 {
		t.Fatalf("report summary = %+v; want %+v, with 5 objects", report.Summary, wantSummary)
	}
	record := report.Tables[1]
	if record.Name != "records" || record.Status != values.DiffSchemaChanged || record.LeftRowCount != 2 || record.RightRowCount != 2 ||
		!record.RowsCompared || !slices.Equal(record.PrimaryKey, []string{"id"}) || record.RowIdentity != "primary-key" {
		t.Fatalf("records metadata = %+v", record)
	}
	schema := record.SchemaDiff
	if !slices.Equal(schema.ColumnsAdded, []string{"extra"}) || !slices.Equal(schema.ColumnsRemoved, []string{"old"}) ||
		!slices.Equal(schema.ColumnsChanged, []string{"name"}) || len(schema.ColumnChanges) != 1 ||
		schema.ColumnChanges[0].Left.Type != "TEXT" || schema.ColumnChanges[0].Right.Type != "BLOB" ||
		!slices.Equal(schema.IndexesAdded, []string{"rec_extra"}) || !slices.Equal(schema.IndexesRemoved, []string{"rec_old"}) ||
		!slices.Equal(schema.IndexesChanged, []string{"rec_name"}) || !strings.Contains(schema.IndexChanges[1].RightSQL, "DESC") {
		t.Fatalf("record schema changes = %+v", schema)
	}
	rows := record.SampleRows
	if len(rows) != 3 || rows[0].Kind != values.DiffChanged || rows[1].Kind != values.DiffOnlyLeft || rows[2].Kind != values.DiffOnlyRight ||
		!slices.Equal(rows[0].ChangedCols, []string{"extra", "old"}) || rows[2].Right["id"] != int64(3) {
		t.Fatalf("record rows = %+v", rows)
	}
	if stable := report.Tables[3]; stable.Name != "stable" || stable.Status != values.DiffEqual {
		t.Fatalf("normalized schema should match: %+v", stable)
	}
	if view := report.Tables[4]; view.Name != "visible" || view.ObjectKind != "view" || view.Status != values.DiffSchemaChanged || view.RowsCompared {
		t.Fatalf("view = %+v", view)
	}
}

func TestCompareCompositePrimaryKeys(t *testing.T) {
	ddl := "CREATE TABLE inventory(zone TEXT COLLATE NOCASE, sku INTEGER, note TEXT, PRIMARY KEY(zone, sku DESC)) WITHOUT ROWID"
	left := diffFixture(t, "left.db", ddl,
		"INSERT INTO inventory VALUES ('a', 2, 'same'), ('b', 7, 'old'), ('b', 5, 'left'), ('z', 8, 'same')")
	right := diffFixture(t, "right.db", ddl,
		"INSERT INTO inventory VALUES ('a', 2, 'same'), ('B', 7, 'new'), ('b', 6, 'right'), ('z', 8, 'same')")
	table := tableDiff(t, left, right, "INVENTORY", sqlite.DiffOptions{})
	if table.Status != values.DiffDataChanged || table.RowIdentity != "primary-key" ||
		!slices.Equal(table.PrimaryKey, []string{"zone", "sku"}) ||
		table.RowsOnlyLeft != 1 || table.RowsOnlyRight != 1 || table.RowsChanged != 1 ||
		len(table.SampleRows) != 3 || table.Truncated {
		t.Fatalf("composite diff = %+v", table)
	}
	changed := table.SampleRows[0]
	if changed.Kind != values.DiffChanged || !slices.Equal(changed.Key, []any{"b", int64(7)}) ||
		!slices.Equal(changed.ChangedCols, []string{"note", "zone"}) || changed.Right["zone"] != "B" {
		t.Fatalf("case-folded key = %+v", changed)
	}
}

func TestCompareNullablePrimaryKeysAndTypedValues(t *testing.T) {
	ddl := "CREATE TABLE dates(day DATE PRIMARY KEY, qty, ok BOOLEAN, payload BLOB)"
	left := diffFixture(t, "left.db", ddl,
		"INSERT INTO dates(rowid, day, qty, ok, payload) VALUES (1, '2026-12-12', 9007199254740993, 2, X''), (2, NULL, NULL, 0, NULL)")
	right := diffFixture(t, "right.db", ddl,
		"INSERT INTO dates(rowid, day, qty, ok, payload) VALUES (3, '2026-12-12', 9007199254740992.0, 2, X''), (2, NULL, NULL, 1, X'')")
	table := tableDiff(t, left, right, "dates", sqlite.DiffOptions{})
	if table.RowIdentity != "primary-key+rowid" || table.RowsChanged != 2 ||
		table.RowsOnlyLeft != 0 || table.RowsOnlyRight != 0 {
		t.Fatalf("nullable PK diff = %+v", table)
	}
	byDate, byRowid := table.SampleRows[0], table.SampleRows[1]
	if !slices.Equal(byDate.Key, []any{"2026-12-12"}) || byDate.Left["qty"] != int64(9007199254740993) ||
		byDate.Right["qty"] != 9007199254740992.0 || byDate.Left["ok"] != int64(2) ||
		!slices.Equal(byDate.ChangedCols, []string{"qty"}) {
		t.Fatalf("declared SQLite types changed the stored values: %+v", byDate)
	}
	if !slices.Equal(byRowid.Key, []any{int64(2)}) || !slices.Equal(byRowid.ChangedCols, []string{"ok", "payload"}) {
		t.Fatalf("nullable PK fallback = %+v", byRowid)
	}
}

func TestCompareRowidAndFullRowFallback(t *testing.T) {
	plain := "CREATE TABLE plain(rowid TEXT, payload)"
	shadowed := "CREATE TABLE shadowed(rowid, _rowid_, oid, payload COLLATE NOCASE)"
	left := diffFixture(t, "left.db", plain, shadowed,
		"INSERT INTO plain VALUES ('declared', X'FF')",
		"INSERT INTO shadowed VALUES (1, 2, 3, 'A'), (1, 2, 3, 'A'), (1, 2, 3, 1), (1, 2, 3, X'41')")
	right := diffFixture(t, "right.db", plain, shadowed,
		"INSERT INTO plain VALUES ('declared', X'00')",
		"INSERT INTO shadowed VALUES (1, 2, 3, 'A'), (1, 2, 3, 1.0), (1, 2, 3, X'41'), (1, 2, 3, 'a')")
	table := tableDiff(t, left, right, "plain", sqlite.DiffOptions{})
	if table.RowIdentity != "rowid" || table.RowsChanged != 1 ||
		!slices.Equal(table.SampleRows[0].Key, []any{int64(1)}) ||
		!slices.Equal(table.SampleRows[0].ChangedCols, []string{"payload"}) {
		t.Fatalf("rowid fallback = %+v", table)
	}
	table = tableDiff(t, left, right, "shadowed", sqlite.DiffOptions{})
	if table.RowIdentity != "full-row" || table.RowsChanged != 0 || table.RowsOnlyLeft != 2 || table.RowsOnlyRight != 2 {
		t.Fatalf("multiset fallback = %+v", table)
	}
	for _, row := range table.SampleRows {
		if len(row.Key) != 1 || len(row.Key[0].(string)) != 64 {
			t.Fatalf("full-row sample has invalid key = %+v", row)
		}
	}
}

func TestComparePKAcrossFileEncodings(t *testing.T) {
	ddl := "CREATE TABLE letters(id TEXT PRIMARY KEY, label TEXT) WITHOUT ROWID"
	data := "INSERT INTO letters VALUES ('a', 'same'), ('Ā', 'same'), ('🫟', 'same')"
	left := diffFixture(t, "utf8.db", ddl, data)
	right := diffFixture(t, "utf16.db", "PRAGMA encoding='UTF-16le'", ddl, data, "UPDATE letters SET label='changed' WHERE id='Ā'")
	table := tableDiff(t, left, right, "letters", sqlite.DiffOptions{})
	if table.RowsChanged != 1 || table.RowsOnlyLeft != 0 || table.RowsOnlyRight != 0 ||
		!slices.Equal(table.SampleRows[0].Key, []any{"Ā"}) {
		t.Fatalf("different file encodings changed key order: %+v", table)
	}
}

func TestCompareLimitKeepsExactTotalsAndKindSample(t *testing.T) {
	ddl := "CREATE TABLE change_sets(id INTEGER PRIMARY KEY, note TEXT)"
	const rows = 10000
	left := diffFixture(t, "left.db", ddl,
		"WITH RECURSIVE n(x) AS (VALUES (1) UNION ALL SELECT x+1 FROM n WHERE x<10000) INSERT INTO change_sets SELECT x, 'old' FROM n")
	right := diffFixture(t, "right.db", ddl,
		"WITH RECURSIVE n(x) AS (VALUES (2) UNION ALL SELECT x+1 FROM n WHERE x<10001) INSERT INTO change_sets SELECT x, 'new' FROM n")
	table := tableDiff(t, left, right, "change_sets", sqlite.DiffOptions{Limit: 2})
	if table.LeftRowCount != rows || table.RightRowCount != rows || table.RowsChanged != rows-1 ||
		table.RowsOnlyLeft != 1 || table.RowsOnlyRight != 1 || len(table.SampleRows) != 2 || !table.Truncated {
		t.Fatalf("limited scan = %+v", table)
	}
	table = tableDiff(t, left, right, "change_sets", sqlite.DiffOptions{Limit: 1, Kind: values.DiffOnlyRight})
	if table.RowsChanged != rows-1 || table.Truncated || len(table.SampleRows) != 1 ||
		table.SampleRows[0].Key[0] != int64(rows+1) || table.SampleKind != values.DiffOnlyRight {
		t.Fatalf("filtered sample = %+v", table)
	}
	table = tableDiff(t, left, right, "change_sets", sqlite.DiffOptions{Limit: 1, Summary: true})
	if table.LeftRowCount != rows || table.RightRowCount != rows || table.RowsCompared || table.RowsChanged != 0 || len(table.SampleRows) != 0 {
		t.Fatalf("summary-only counts = %+v", table)
	}
	if _, err := sqlite.DiffTableRows(t.Context(), left, right, "missing", sqlite.DiffOptions{}); !errors.Is(err, sqlite.ErrDiffObjectNotFound) {
		t.Fatalf("unknown table error = %v", err)
	}
}
