package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"

	"ofam.dev/o-sqlite/subsystems/values"
)

type diffObject struct {
	values.TableSchema
	primaryKey []string
	indexes    map[string]diffIndex
}

type diffIndex struct {
	values.IndexSchema
	sql string
}

func readDiffObject(ctx context.Context, tx *sql.Tx, schema values.TableSchema) (diffObject, error) {
	object := diffObject{TableSchema: schema, indexes: map[string]diffIndex{}}
	if schema.Name == "" {
		return object, nil
	}
	columns, key, err := tableColumns(ctx, tx, schema.Name)
	if err != nil {
		return object, fmt.Errorf("read columns: %w", err)
	}
	object.Columns = columns
	object.primaryKey = make([]string, len(key))
	for order, column := range key {
		object.primaryKey[order-1] = column
	}
	if schema.Kind != "table" {
		return object, nil
	}

	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM "+diffSource(schema.Name)).Scan(&object.RowCount); err != nil {
		return object, fmt.Errorf("count rows: %w", err)
	}
	indexes, err := tableIndexes(ctx, tx, schema.Name)
	if err != nil {
		return object, fmt.Errorf("read indexes: %w", err)
	}
	for _, index := range indexes {
		object.indexes[values.IdentifierKey(index.Name)] = diffIndex{IndexSchema: index}
	}

	rows, err := tx.QueryContext(ctx, `
		SELECT name, sql FROM main.sqlite_master
		WHERE type = 'index' AND tbl_name = ? COLLATE NOCASE AND sql IS NOT NULL`, schema.Name)
	if err != nil {
		return object, fmt.Errorf("read index DDL: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var name, ddl string
		if err := rows.Scan(&name, &ddl); err != nil {
			return object, fmt.Errorf("read index DDL: %w", err)
		}
		key := values.IdentifierKey(name)
		index := object.indexes[key]
		index.sql = ddl
		object.indexes[key] = index
	}
	return object, rows.Err()
}

func diffSource(name string) string {
	return "main." + values.QuoteIdentifier(name) + " AS src"
}

func commonPrimaryKey(left, right diffObject) []string {
	if left.Kind != "table" {
		return append([]string{}, right.primaryKey...)
	}
	if right.Kind != "table" {
		return append([]string{}, left.primaryKey...)
	}
	if len(left.primaryKey) != len(right.primaryKey) {
		return []string{}
	}
	rightNames := make(map[string]bool, len(right.primaryKey))
	for _, name := range right.primaryKey {
		rightNames[values.IdentifierKey(name)] = true
	}
	for _, name := range left.primaryKey {
		if !rightNames[values.IdentifierKey(name)] {
			return []string{}
		}
	}
	return append([]string{}, left.primaryKey...)
}

func compareObjectSchema(left, right diffObject) values.SchemaDiff {
	diff := values.SchemaDiff{
		LeftKind: left.Kind, RightKind: right.Kind, LeftSQL: left.SQL, RightSQL: right.SQL,
		ColumnsAdded: []string{}, ColumnsRemoved: []string{}, ColumnsChanged: []string{},
		ColumnChanges: []values.ColumnChange{}, IndexesAdded: []string{}, IndexesRemoved: []string{},
		IndexesChanged: []string{}, IndexChanges: []values.IndexChange{},
	}
	leftColumns, rightColumns := columnsByName(left.Columns), columnsByName(right.Columns)
	for _, key := range unionNames(leftColumns, rightColumns) {
		l, hasLeft := leftColumns[key]
		r, hasRight := rightColumns[key]
		switch {
		case !hasLeft:
			diff.ColumnsAdded = append(diff.ColumnsAdded, r.Name)
		case !hasRight:
			diff.ColumnsRemoved = append(diff.ColumnsRemoved, l.Name)
		case compareColumn(l) != compareColumn(r):
			diff.ColumnsChanged = append(diff.ColumnsChanged, l.Name)
			diff.ColumnChanges = append(diff.ColumnChanges, values.ColumnChange{Name: l.Name, Left: l, Right: r})
		}
	}
	for _, key := range unionNames(left.indexes, right.indexes) {
		l, hasLeft := left.indexes[key]
		r, hasRight := right.indexes[key]
		change := values.IndexChange{Name: l.Name, LeftSQL: l.sql, RightSQL: r.sql}
		if hasLeft {
			change.Left = &l.IndexSchema
		}
		if hasRight {
			change.Right = &r.IndexSchema
		}
		switch {
		case !hasLeft:
			change.Name = r.Name
			diff.IndexesAdded = append(diff.IndexesAdded, r.Name)
		case !hasRight:
			diff.IndexesRemoved = append(diff.IndexesRemoved, l.Name)
		case !equalIndex(l, r):
			diff.IndexesChanged = append(diff.IndexesChanged, l.Name)
		default:
			continue
		}
		diff.IndexChanges = append(diff.IndexChanges, change)
	}
	return diff
}

func columnsByName(columns []values.ColumnSchema) map[string]values.ColumnSchema {
	index := make(map[string]values.ColumnSchema, len(columns))
	for _, column := range columns {
		index[values.IdentifierKey(column.Name)] = column
	}
	return index
}

func compareColumn(column values.ColumnSchema) values.ColumnSchema {
	column.Name = values.IdentifierKey(column.Name)
	column.Type = normalizedDDL(column.Type)
	column.DefaultValue = normalizedDDL(column.DefaultValue)
	return column
}

func equalIndex(left, right diffIndex) bool {
	return left.Unique == right.Unique && slices.EqualFunc(left.Columns, right.Columns, func(a, b string) bool {
		return values.IdentifierKey(a) == values.IdentifierKey(b)
	}) && normalizedDDL(left.sql) == normalizedDDL(right.sql)
}

func schemaChanged(diff values.SchemaDiff) bool {
	return diff.LeftKind != diff.RightKind ||
		normalizedDDL(diff.LeftSQL) != normalizedDDL(diff.RightSQL) ||
		len(diff.ColumnsAdded)+len(diff.ColumnsRemoved)+len(diff.ColumnsChanged)+len(diff.IndexChanges) > 0
}

// normalizedDDL ignores formatting and comments but retains quoted content
// exactly. In particular a literal's spelling and case can change its value.
func normalizedDDL(ddl string) string {
	var tokens []string
	for len(ddl) > 0 {
		switch {
		case sqlWhitespace(ddl[0]):
			ddl = ddl[1:]
		case strings.HasPrefix(ddl, "--"):
			_, ddl, _ = strings.Cut(ddl, "\n")
		case strings.HasPrefix(ddl, "/*"):
			_, ddl, _ = strings.Cut(ddl[2:], "*/")
		default:
			n, fold := ddlToken(ddl)
			token := ddl[:n]
			if fold {
				token = values.IdentifierKey(token)
			}
			tokens = append(tokens, token)
			ddl = ddl[n:]
		}
	}
	if len(tokens) > 0 && tokens[len(tokens)-1] == ";" {
		tokens = tokens[:len(tokens)-1]
	}
	return strings.Join(tokens, " ")
}

func ddlToken(ddl string) (int, bool) {
	if strings.ContainsRune("'\x22`[", rune(ddl[0])) {
		return quotedDDLToken(ddl), false
	}
	if sqlWord(ddl[0]) {
		i := 1
		for i < len(ddl) && sqlWord(ddl[i]) {
			i++
		}
		if i == 1 && (ddl[0] == 'x' || ddl[0] == 'X') && i < len(ddl) && ddl[i] == '\'' {
			return i + quotedDDLToken(ddl[i:]), true
		}
		return i, true
	}
	for _, op := range []string{"->>", "->", "||", "!=", "<>", "==", "<=", ">=", "<<", ">>"} {
		if strings.HasPrefix(ddl, op) {
			return len(op), false
		}
	}
	return 1, false
}

func quotedDDLToken(ddl string) int {
	quote := ddl[0]
	if quote == '[' {
		if index := strings.IndexByte(ddl, ']'); index >= 0 {
			return index + 1
		}
		return len(ddl)
	}
	for i := 1; i < len(ddl); i++ {
		if ddl[i] == quote {
			if i+1 == len(ddl) || ddl[i+1] != quote {
				return i + 1
			}
			i++
		}
	}
	return len(ddl)
}

func sqlWord(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '$' || c >= 0x80
}

func sqlWhitespace(c byte) bool {
	return c == ' ' || c >= '\t' && c <= '\r'
}
