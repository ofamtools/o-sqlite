package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"

	"ofam.dev/o-sqlite/subsystems/values"
)

const DefaultDiffLimit = 200

// ErrDiffObjectNotFound indicates that neither database has the requested name.
var ErrDiffObjectNotFound = errors.New("table or view does not exist in either database")

// DiffOptions controls the tables and rows included in a comparison. Limit
// bounds the sample of each table (zero means unlimited). Kind restricts the
// sample to one row kind; empty and "all" include every kind. The row totals
// are exact even when a sample is filtered or truncated.
type DiffOptions struct {
	Table   string
	Limit   int
	Summary bool
	Kind    string
}

// Compare reads the files using independent read-only SQLite snapshots.
// Writers may continue to commit in WAL mode while the comparison runs.
func Compare(ctx context.Context, leftPath, rightPath string, opts DiffOptions) (values.DBDiffReport, error) {
	report := values.DBDiffReport{
		LeftPath: leftPath, RightPath: rightPath, SummaryOnly: opts.Summary,
		Tables: []values.TableDiff{},
	}
	if err := validateDiffOptions(opts); err != nil {
		return report, err
	}
	left, err := beginDiffSnapshot(ctx, leftPath, opts.Table)
	if err != nil {
		return report, fmt.Errorf("left database: %w", err)
	}
	defer left.close()

	right, err := beginDiffSnapshot(ctx, rightPath, opts.Table)
	if err != nil {
		return report, fmt.Errorf("right database: %w", err)
	}
	defer right.close()

	keys := unionNames(left.objects, right.objects)
	if len(keys) == 0 && opts.Table != "" {
		return report, fmt.Errorf("%q: %w", opts.Table, ErrDiffObjectNotFound)
	}
	for _, key := range keys {
		table, err := compareObject(ctx, left, right, key, opts)
		if err != nil {
			return report, fmt.Errorf("compare %q: %w", key, err)
		}
		report.Tables = append(report.Tables, table)
		appendDiffSummary(&report.Summary, table)
	}
	return report, nil
}

// DiffTableRows compares a single selected table or view. It uses the exact
// same schema and row comparison as a report restricted to that name.
func DiffTableRows(ctx context.Context, leftPath, rightPath, table string, opts DiffOptions) (values.TableDiff, error) {
	if table == "" {
		return values.TableDiff{}, fmt.Errorf("table or view name is required")
	}
	opts.Table = table
	report, err := Compare(ctx, leftPath, rightPath, opts)
	if err != nil {
		return values.TableDiff{}, err
	}
	return report.Tables[0], nil
}

func validateDiffOptions(opts DiffOptions) error {
	if opts.Limit < 0 {
		return fmt.Errorf("diff limit must be zero or greater")
	}
	switch opts.Kind {
	case "", "all", values.DiffOnlyLeft, values.DiffOnlyRight, values.DiffChanged:
		return nil
	default:
		return fmt.Errorf("unknown row diff kind %q", opts.Kind)
	}
}

type diffSnapshot struct {
	engine   *Engine
	tx       *sql.Tx
	objects  map[string]values.TableSchema
	encoding string
}

func beginDiffSnapshot(ctx context.Context, path, table string) (diffSnapshot, error) {
	if path == ":memory:" {
		return diffSnapshot{}, fmt.Errorf("comparison requires an existing database file")
	}
	engine, err := openEngine(ctx, path, true)
	if err != nil {
		return diffSnapshot{}, err
	}
	tx, err := engine.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		engine.Close()
		return diffSnapshot{}, fmt.Errorf("begin read snapshot: %w", err)
	}
	snapshot := diffSnapshot{engine: engine, tx: tx, objects: map[string]values.TableSchema{}}
	if _, err := tx.ExecContext(ctx, "PRAGMA temp_store=FILE"); err != nil {
		snapshot.close()
		return diffSnapshot{}, fmt.Errorf("configure SQLite sort spill: %w", err)
	}
	if err := tx.QueryRowContext(ctx, "PRAGMA main.encoding").Scan(&snapshot.encoding); err != nil {
		snapshot.close()
		return diffSnapshot{}, fmt.Errorf("read database encoding: %w", err)
	}
	objects, err := schemaObjectsMatching(ctx, tx, table)
	if err != nil {
		snapshot.close()
		return diffSnapshot{}, fmt.Errorf("read schema: %w", err)
	}
	for _, object := range objects {
		snapshot.objects[values.IdentifierKey(object.Name)] = object
	}
	return snapshot, nil
}

func (s diffSnapshot) close() {
	_ = s.tx.Rollback()
	_ = s.engine.Close()
}

func compareObject(ctx context.Context, left, right diffSnapshot, key string, opts DiffOptions) (values.TableDiff, error) {
	l, err := readDiffObject(ctx, left.tx, left.objects[key])
	if err != nil {
		return values.TableDiff{}, fmt.Errorf("left database: %w", err)
	}
	r, err := readDiffObject(ctx, right.tx, right.objects[key])
	if err != nil {
		return values.TableDiff{}, fmt.Errorf("right database: %w", err)
	}
	table := values.TableDiff{
		Name: l.Name, ObjectKind: l.Kind, LeftRowCount: l.RowCount, RightRowCount: r.RowCount,
		SchemaDiff: compareObjectSchema(l, r), PrimaryKey: commonPrimaryKey(l, r),
		SampleKind: opts.Kind, SampleRows: []values.RowDiff{},
	}
	if table.SampleKind == "" {
		table.SampleKind = "all"
	}
	if table.Name == "" {
		table.Name = r.Name
	}
	if r.Kind == "table" || table.ObjectKind == "" {
		table.ObjectKind = r.Kind
	}
	switch {
	case l.Name == "":
		table.Status = values.DiffOnlyRight
	case r.Name == "":
		table.Status = values.DiffOnlyLeft
	case schemaChanged(table.SchemaDiff):
		table.Status = values.DiffSchemaChanged
	case l.RowCount != r.RowCount:
		table.Status = values.DiffDataChanged
	default:
		table.Status = values.DiffEqual
	}

	switch {
	case opts.Summary || table.ObjectKind == "view":
		// A table on only one side has exact differences from counts alone.
		if l.Kind != "table" {
			table.RowsOnlyRight = r.RowCount
		}
		if r.Kind != "table" {
			table.RowsOnlyLeft = l.RowCount
		}
	case l.Kind != "table":
		err = sampleOneSide(ctx, &table, right, r, opts, false)
	case r.Kind != "table":
		err = sampleOneSide(ctx, &table, left, l, opts, true)
	default:
		err = compareTableRows(ctx, &table, left, right, l, r, opts)
	}
	if err != nil {
		return values.TableDiff{}, err
	}
	if table.Status == values.DiffEqual && table.RowsOnlyLeft+table.RowsOnlyRight+table.RowsChanged > 0 {
		table.Status = values.DiffDataChanged
	}
	return table, nil
}

func appendDiffSummary(summary *values.DiffSummary, table values.TableDiff) {
	if table.ObjectKind != "table" {
		return
	}
	switch table.Status {
	case values.DiffOnlyLeft:
		summary.TablesOnlyLeft++
	case values.DiffOnlyRight:
		summary.TablesOnlyRight++
	case values.DiffEqual:
		summary.TablesEqual++
	default:
		summary.TablesChanged++
	}
	summary.TotalRowsOnlyLeft += table.RowsOnlyLeft
	summary.TotalRowsOnlyRight += table.RowsOnlyRight
	summary.TotalRowsChanged += table.RowsChanged
}

func unionNames[T any](left, right map[string]T) []string {
	keys := make([]string, 0, len(left)+len(right))
	for key := range left {
		keys = append(keys, key)
	}
	for key := range right {
		if _, present := left[key]; !present {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)
	return keys
}
