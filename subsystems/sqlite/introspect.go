package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"

	"ofam.dev/o-sqlite/subsystems/values"
)

// Introspect reads the main database schema and row counts in one read
// transaction so every table, view, index, and foreign key shares a snapshot.
func (e *Engine) Introspect(ctx context.Context) (values.DatabaseSchema, error) {
	tx, err := e.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return values.DatabaseSchema{}, fmt.Errorf("begin schema snapshot: %w", err)
	}
	defer tx.Rollback()

	objects, err := schemaObjects(ctx, tx)
	if err != nil {
		return values.DatabaseSchema{}, fmt.Errorf("list SQLite schema objects: %w", err)
	}
	schema := values.DatabaseSchema{Path: e.Path()}
	primaryKeys := make(map[string]map[int]string, len(objects))
	for _, object := range objects {
		columns, primaryKey, err := tableColumns(ctx, tx, object.Name)
		if err != nil {
			return values.DatabaseSchema{}, fmt.Errorf("read columns of %q: %w", object.Name, err)
		}
		object.Columns = columns
		primaryKeys[values.IdentifierKey(object.Name)] = primaryKey

		query := "SELECT count(*) FROM main." + values.QuoteIdentifier(object.Name)
		if err := tx.QueryRowContext(ctx, query).Scan(&object.RowCount); err != nil {
			return values.DatabaseSchema{}, fmt.Errorf("count rows of %q: %w", object.Name, err)
		}
		switch object.Kind {
		case "table":
			schema.Tables = append(schema.Tables, object)
		case "view":
			schema.Views = append(schema.Views, object)
		}
	}

	for _, table := range schema.Tables {
		keys, err := tableForeignKeys(ctx, tx, table.Name, primaryKeys)
		if err != nil {
			return values.DatabaseSchema{}, fmt.Errorf("read foreign keys of %q: %w", table.Name, err)
		}
		indexes, err := tableIndexes(ctx, tx, table.Name)
		if err != nil {
			return values.DatabaseSchema{}, fmt.Errorf("read indexes of %q: %w", table.Name, err)
		}
		schema.ForeignKeys = append(schema.ForeignKeys, keys...)
		schema.Indexes = append(schema.Indexes, indexes...)
	}
	if err := tx.Commit(); err != nil {
		return values.DatabaseSchema{}, fmt.Errorf("finish schema snapshot: %w", err)
	}
	return schema, nil
}

func schemaObjects(ctx context.Context, tx *sql.Tx) ([]values.TableSchema, error) {
	return schemaObjectsMatching(ctx, tx, "")
}

func schemaObjectsMatching(ctx context.Context, tx *sql.Tx, name string) ([]values.TableSchema, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT name, type, sql
		FROM main.sqlite_master
		WHERE type IN ('table', 'view') AND (? = '' OR name = ? COLLATE NOCASE)
		ORDER BY name`, name, name)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var objects []values.TableSchema
	for rows.Next() {
		var object values.TableSchema
		if err := rows.Scan(&object.Name, &object.Kind, &object.SQL); err != nil {
			return nil, err
		}
		objects = append(objects, object)
	}
	return objects, rows.Err()
}

func tableColumns(ctx context.Context, tx *sql.Tx, table string) ([]values.ColumnSchema, map[int]string, error) {
	// table_xinfo extends table_info to include generated and virtual-table columns.
	rows, err := tx.QueryContext(ctx, "PRAGMA main.table_xinfo("+values.QuoteIdentifier(table)+")")
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()

	var columns []values.ColumnSchema
	primaryKey := make(map[int]string)
	for rows.Next() {
		var column values.ColumnSchema
		var position, notNull, pk, hidden int
		var defaultValue sql.NullString
		if err := rows.Scan(&position, &column.Name, &column.Type, &notNull, &defaultValue, &pk, &hidden); err != nil {
			return nil, nil, err
		}
		column.NotNull = notNull != 0
		column.PrimaryKey = pk > 0
		column.DefaultValue = defaultValue.String
		if column.PrimaryKey {
			primaryKey[pk] = column.Name
		}
		columns = append(columns, column)
	}
	return columns, primaryKey, rows.Err()
}

func tableForeignKeys(ctx context.Context, tx *sql.Tx, table string, primaryKeys map[string]map[int]string) ([]values.ForeignKey, error) {
	rows, err := tx.QueryContext(ctx, "PRAGMA main.foreign_key_list("+values.QuoteIdentifier(table)+")")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var keys []values.ForeignKey
	for rows.Next() {
		key := values.ForeignKey{FromTable: table}
		var id, sequence int
		var toColumn sql.NullString
		var match string
		if err := rows.Scan(&id, &sequence, &key.ToTable, &key.FromColumn, &toColumn, &key.OnUpdate, &key.OnDelete, &match); err != nil {
			return nil, err
		}
		if toColumn.Valid {
			key.ToColumn = toColumn.String
		} else {
			// REFERENCES parent with no column list uses the parent PK in key order.
			key.ToColumn = primaryKeys[values.IdentifierKey(key.ToTable)][sequence+1]
		}
		keys = append(keys, key)
	}
	return keys, rows.Err()
}

func tableIndexes(ctx context.Context, tx *sql.Tx, table string) ([]values.IndexSchema, error) {
	rows, err := tx.QueryContext(ctx, "PRAGMA main.index_list("+values.QuoteIdentifier(table)+")")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var indexes []values.IndexSchema
	for rows.Next() {
		index := values.IndexSchema{Table: table}
		var sequence, unique, partial int
		var origin string
		if err := rows.Scan(&sequence, &index.Name, &unique, &origin, &partial); err != nil {
			return nil, err
		}
		index.Unique = unique != 0
		indexes = append(indexes, index)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	slices.SortFunc(indexes, func(a, b values.IndexSchema) int {
		return strings.Compare(a.Name, b.Name)
	})
	for i := range indexes {
		columns, err := indexColumns(ctx, tx, indexes[i].Name)
		if err != nil {
			return nil, fmt.Errorf("read index %q: %w", indexes[i].Name, err)
		}
		indexes[i].Columns = columns
	}
	return indexes, nil
}

func indexColumns(ctx context.Context, tx *sql.Tx, index string) ([]string, error) {
	rows, err := tx.QueryContext(ctx, "PRAGMA main.index_info("+values.QuoteIdentifier(index)+")")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var columns []string
	for rows.Next() {
		var sequence, position int
		var name sql.NullString
		if err := rows.Scan(&sequence, &position, &name); err != nil {
			return nil, err
		}
		// SQLite reports a NULL column name for an expression or rowid entry.
		columns = append(columns, name.String)
	}
	return columns, rows.Err()
}
