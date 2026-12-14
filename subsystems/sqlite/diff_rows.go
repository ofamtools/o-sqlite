package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"

	"ofam.dev/o-sqlite/subsystems/values"
)

type diffCursor struct {
	rows         *sql.Rows
	order        diffOrder
	columns      []string
	keyPositions []int
	buffer       []any
	pointers     []any
}

func openDiffCursor(ctx context.Context, tx *sql.Tx, object diffObject, order diffOrder, limit int) (*diffCursor, error) {
	cursor := &diffCursor{order: order}
	positions := make(map[string]int, len(object.Columns))
	selects := make([]string, 0, len(object.Columns)+1)
	for _, column := range object.Columns {
		positions[values.IdentifierKey(column.Name)] = len(selects)
		cursor.columns = append(cursor.columns, column.Name)
		// Select an expression so the driver returns the stored SQLite value
		// without converting declared DATE, TIMESTAMP or BOOLEAN columns.
		selects = append(selects, "+"+diffColumn(column.Name))
	}
	var ordering []string
	for _, term := range order.terms {
		position, exists := positions[values.IdentifierKey(term.name)]
		if !exists {
			position = len(selects)
			selects = append(selects, "+"+diffColumn(term.name))
		}
		cursor.keyPositions = append(cursor.keyPositions, position)
		ordering = append(ordering, term.orderBy()...)
	}
	query := "SELECT " + strings.Join(selects, ", ") + " FROM " + diffSource(object.Name)
	if order.where != "" {
		query += " WHERE " + order.where
	}
	query += " ORDER BY " + strings.Join(ordering, ", ")
	if limit > 0 {
		query += " LIMIT " + strconv.Itoa(limit)
	}
	rows, err := tx.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	cursor.rows = rows
	cursor.buffer = make([]any, len(selects))
	cursor.pointers = make([]any, len(selects))
	for i := range cursor.buffer {
		cursor.pointers[i] = &cursor.buffer[i]
	}
	return cursor, nil
}

func (c *diffCursor) next() (bool, error) {
	if !c.rows.Next() {
		return false, c.rows.Err()
	}
	return true, c.rows.Scan(c.pointers...)
}

func (c *diffCursor) row() map[string]any {
	row := make(map[string]any, len(c.columns))
	for i, name := range c.columns {
		row[name] = c.buffer[i]
	}
	return row
}

func (c *diffCursor) key() []any {
	if c.order.identity == fullRowIdentity {
		return []any{fullRowKey(c)}
	}
	key := make([]any, len(c.keyPositions))
	for i, position := range c.keyPositions {
		key[i] = c.buffer[position]
	}
	return key
}

func compareTableRows(ctx context.Context, table *values.TableDiff, left, right diffSnapshot, l, r diffObject, opts DiffOptions) error {
	orders, err := rowOrders(ctx, left, right, l, r, table.PrimaryKey)
	if err != nil {
		return err
	}
	table.RowIdentity = orders[0].left.identity
	table.RowsCompared = true
	for i, order := range orders {
		if i > 0 {
			table.RowIdentity += "+" + order.left.identity
		}
		if order.pairable {
			if err := mergeTableRows(ctx, table, left, right, l, r, order, opts); err != nil {
				return err
			}
			continue
		}
		// Different column sets with no common identity have no equal
		// full rows. Count either side and read only its requested sample.
		if err := scanOneSide(ctx, table, left.tx, l, order.left, opts, true); err != nil {
			return fmt.Errorf("left table rows: %w", err)
		}
		if err := scanOneSide(ctx, table, right.tx, r, order.right, opts, false); err != nil {
			return fmt.Errorf("right table rows: %w", err)
		}
	}
	return nil
}

func sampleOneSide(ctx context.Context, table *values.TableDiff, snapshot diffSnapshot, object diffObject, opts DiffOptions, isLeft bool) error {
	var order diffOrder
	if len(object.primaryKey) > 0 {
		primary, err := primaryOrder(ctx, snapshot, object, object.primaryKey)
		if err != nil {
			return err
		}
		order = primary
	} else {
		rowid, err := rowidName(ctx, snapshot.tx, object)
		if err != nil {
			return err
		}
		order = rowidOrder(rowid)
		if rowid == "" {
			columns := columnsByName(object.Columns)
			order = fullRowOrder(columns, unionNames(columns, nil), snapshot.encoding)
		}
	}
	table.RowIdentity = order.identity
	table.RowsCompared = true
	return scanOneSide(ctx, table, snapshot.tx, object, order, opts, isLeft)
}

func scanOneSide(ctx context.Context, table *values.TableDiff, tx *sql.Tx, object diffObject, order diffOrder, opts DiffOptions, isLeft bool) error {
	count := object.RowCount
	if order.where != "" {
		query := "SELECT count(*) FROM " + diffSource(object.Name) + " WHERE " + order.where
		if err := tx.QueryRowContext(ctx, query).Scan(&count); err != nil {
			return err
		}
	}
	kind := values.DiffOnlyRight
	if isLeft {
		kind = values.DiffOnlyLeft
		table.RowsOnlyLeft += count
	} else {
		table.RowsOnlyRight += count
	}
	if count == 0 || !wantsSample(kind, opts) {
		return nil
	}
	limit := opts.Limit
	if limit > 0 {
		limit -= len(table.SampleRows)
		if count > int64(limit) {
			table.Truncated = true
		}
		if limit <= 0 {
			return nil
		}
	}
	cursor, err := openDiffCursor(ctx, tx, object, order, limit)
	if err != nil {
		return err
	}
	defer cursor.rows.Close()
	for ok, err := cursor.next(); ok || err != nil; ok, err = cursor.next() {
		if err != nil {
			return err
		}
		sample := values.RowDiff{Key: cursor.key(), Kind: kind, ChangedCols: []string{}}
		if isLeft {
			sample.Left = cursor.row()
		} else {
			sample.Right = cursor.row()
		}
		table.SampleRows = append(table.SampleRows, sample)
	}
	return nil
}

func mergeTableRows(ctx context.Context, table *values.TableDiff, left, right diffSnapshot, l, r diffObject, order pairedDiffOrder, opts DiffOptions) error {
	lr, err := openDiffCursor(ctx, left.tx, l, order.left, 0)
	if err != nil {
		return fmt.Errorf("open left row scan: %w", err)
	}
	defer lr.rows.Close()
	rr, err := openDiffCursor(ctx, right.tx, r, order.right, 0)
	if err != nil {
		return fmt.Errorf("open right row scan: %w", err)
	}
	defer rr.rows.Close()

	leftOK, leftErr := lr.next()
	rightOK, rightErr := rr.next()
	fields := matchDiffColumns(lr.columns, rr.columns)
	for leftOK || rightOK || leftErr != nil || rightErr != nil {
		if leftErr != nil {
			return fmt.Errorf("read left row: %w", leftErr)
		}
		if rightErr != nil {
			return fmt.Errorf("read right row: %w", rightErr)
		}
		switch {
		case !rightOK:
			recordRowDiff(table, opts, values.DiffOnlyLeft, lr, nil, nil)
			leftOK, leftErr = lr.next()
		case !leftOK:
			recordRowDiff(table, opts, values.DiffOnlyRight, nil, rr, nil)
			rightOK, rightErr = rr.next()
		default:
			direction := compareRowKeys(lr, rr)
			if direction < 0 {
				recordRowDiff(table, opts, values.DiffOnlyLeft, lr, nil, nil)
				leftOK, leftErr = lr.next()
			} else if direction > 0 {
				recordRowDiff(table, opts, values.DiffOnlyRight, nil, rr, nil)
				rightOK, rightErr = rr.next()
			} else {
				sample := wantsSample(values.DiffChanged, opts) && (opts.Limit == 0 || len(table.SampleRows) < opts.Limit)
				if changed, columns := diffColumns(fields, lr.buffer, rr.buffer, sample); changed {
					recordRowDiff(table, opts, values.DiffChanged, lr, rr, columns)
				}
				leftOK, leftErr = lr.next()
				rightOK, rightErr = rr.next()
			}
		}
	}
	return nil
}

func recordRowDiff(table *values.TableDiff, opts DiffOptions, kind string, left, right *diffCursor, fields []string) {
	switch kind {
	case values.DiffOnlyLeft:
		table.RowsOnlyLeft++
	case values.DiffOnlyRight:
		table.RowsOnlyRight++
	case values.DiffChanged:
		table.RowsChanged++
	}
	if !wantsSample(kind, opts) {
		return
	}
	if opts.Limit > 0 && len(table.SampleRows) >= opts.Limit {
		table.Truncated = true
		return
	}
	if fields == nil {
		fields = []string{}
	}
	sample := values.RowDiff{Kind: kind, ChangedCols: fields}
	if left != nil {
		sample.Key = left.key()
		sample.Left = left.row()
	}
	if right != nil {
		if sample.Key == nil {
			sample.Key = right.key()
		}
		sample.Right = right.row()
	}
	table.SampleRows = append(table.SampleRows, sample)
}

func wantsSample(kind string, opts DiffOptions) bool {
	return opts.Kind == "" || opts.Kind == "all" || opts.Kind == kind
}

type diffField struct {
	name        string
	left, right int
}

func matchDiffColumns(left, right []string) []diffField {
	leftFields := diffColumnPositions(left)
	rightFields := diffColumnPositions(right)
	keys := unionNames(leftFields, rightFields)
	fields := make([]diffField, 0, len(keys))
	for _, key := range keys {
		field := diffField{left: -1, right: -1}
		if column, exists := leftFields[key]; exists {
			field.left, field.name = column, left[column]
		}
		if column, exists := rightFields[key]; exists {
			field.right = column
			if field.name == "" {
				field.name = right[column]
			}
		}
		fields = append(fields, field)
	}
	return fields
}

func diffColumnPositions(columns []string) map[string]int {
	positions := make(map[string]int, len(columns))
	for i, column := range columns {
		positions[values.IdentifierKey(column)] = i
	}
	return positions
}

func diffColumns(fields []diffField, left, right []any, retain bool) (bool, []string) {
	var changed []string
	for _, field := range fields {
		if field.left >= 0 && field.right >= 0 && sameDiffValue(left[field.left], right[field.right]) {
			continue
		}
		if !retain {
			return true, nil
		}
		changed = append(changed, field.name)
	}
	return len(changed) > 0, changed
}
