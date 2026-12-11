package sqlite

import (
	"context"
	"errors"
	"strings"
	"time"

	"ofam.dev/o-sqlite/subsystems/values"
)

// Execute runs SQL with the arguments passed to the driver. A positive maxRows
// limits the stored rows. TotalRows is the number observed, including the one
// additional row that establishes Truncated. A nonpositive maxRows is unlimited.
func (e *Engine) Execute(ctx context.Context, query string, maxRows int, args ...any) (result values.QueryResult) {
	start := time.Now()
	defer func() {
		result.ElapsedMs = float64(time.Since(start)) / float64(time.Millisecond)
	}()

	result.SQL = query
	rows, err := e.db.QueryContext(ctx, query, args...)
	if err != nil {
		result.Error = err.Error()
		return result
	}
	defer rows.Close()

	columnTypes, err := rows.ColumnTypes()
	if err != nil {
		result.Error = err.Error()
		return result
	}
	result.Columns = make([]string, len(columnTypes))
	result.ColumnTypes = make([]string, len(columnTypes))
	for i, column := range columnTypes {
		result.Columns[i] = column.Name()
		result.ColumnTypes[i] = column.DatabaseTypeName()
	}

	result.Rows = make([][]any, 0)
	dest := make([]any, len(columnTypes))
	for rows.Next() {
		result.TotalRows++
		if maxRows > 0 && len(result.Rows) == maxRows {
			result.Truncated = true
			break
		}

		row := make([]any, len(dest))
		for i := range row {
			dest[i] = &row[i]
		}
		// Scanning into *any preserves driver value types and copies byte slices.
		if err := rows.Scan(dest...); err != nil {
			result.Error = err.Error()
			return result
		}
		result.Rows = append(result.Rows, row)
	}
	if err := rows.Err(); err != nil {
		result.Error = err.Error()
	} else if err := rows.Close(); err != nil {
		result.Error = err.Error()
	}
	return result
}

var likePrefixEscapes = strings.NewReplacer("!", "!!", "%", "!%", "_", "!_")

// DistinctValues returns sorted, unique text representations of non-NULL
// values. The prefix matches literally with SQLite's LIKE case semantics.
// A nonpositive limit returns every match.
func (e *Engine) DistinctValues(ctx context.Context, table, column, prefix string, limit int) ([]string, error) {
	if strings.ContainsRune(table, 0) || strings.ContainsRune(column, 0) {
		return nil, errors.New("SQLite identifiers cannot contain NUL")
	}
	// Qualifying the column prevents SQLite from treating an unknown quoted
	// column as a string literal under its double-quoted string compatibility.
	value := "CAST(src." + values.QuoteIdentifier(column) + " AS TEXT) COLLATE BINARY"
	query := "SELECT DISTINCT match.value FROM (SELECT " + value + " AS value FROM main." +
		values.QuoteIdentifier(table) + " AS src) AS match" +
		" WHERE match.value IS NOT NULL AND match.value LIKE ? ESCAPE '!' ORDER BY match.value LIMIT ?"
	if limit <= 0 {
		limit = -1
	}
	rows, err := e.db.QueryContext(ctx, query, likePrefixEscapes.Replace(prefix)+"%", limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	matches := make([]string, 0)
	for rows.Next() {
		var value string
		if err := rows.Scan(&value); err != nil {
			return nil, err
		}
		matches = append(matches, value)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return matches, nil
}
