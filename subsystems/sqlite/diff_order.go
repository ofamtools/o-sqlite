package sqlite

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	driver "modernc.org/sqlite"

	"ofam.dev/o-sqlite/subsystems/values"
)

const (
	primaryKeyIdentity = "primary-key"
	rowidIdentity      = "rowid"
	fullRowIdentity    = "full-row"
	sqlBinary          = "BINARY"
	utf8Binary         = "o_sqlite_diff_utf8_binary"
)

func init() {
	// BINARY indexes in UTF-16 databases use native encoding order. A UTF-8
	// collation gives both snapshots the same order when one uses UTF-16.
	driver.MustRegisterCollationUtf8(utf8Binary, strings.Compare)
}

type diffTerm struct {
	name      string
	collation string
	desc      bool
	typed     bool
}

type diffOrder struct {
	identity string
	terms    []diffTerm
	where    string
}

type pairedDiffOrder struct {
	left, right diffOrder
	pairable    bool
}

func rowOrders(ctx context.Context, left, right diffSnapshot, l, r diffObject, primaryKey []string) ([]pairedDiffOrder, error) {
	if len(primaryKey) == 0 {
		order, err := fallbackOrder(ctx, left, right, l, r)
		return []pairedDiffOrder{order}, err
	}
	lp, err := primaryOrder(ctx, left, l, primaryKey)
	if err != nil {
		return nil, err
	}
	rp, err := primaryOrder(ctx, right, r, primaryKey)
	if err != nil {
		return nil, err
	}
	for i := range lp.terms {
		collation := sqlBinary
		if lp.terms[i].collation == rp.terms[i].collation {
			collation = lp.terms[i].collation
		}
		if collation == sqlBinary && (left.encoding != "UTF-8" || right.encoding != "UTF-8") {
			collation = utf8Binary
		}
		lp.terms[i].collation, rp.terms[i].collation = collation, collation
		rp.terms[i].desc = lp.terms[i].desc
	}
	lNull, err := hasNullKey(ctx, left.tx, l, lp)
	if err != nil {
		return nil, err
	}
	rNull, err := hasNullKey(ctx, right.tx, r, rp)
	if err != nil {
		return nil, err
	}
	orders := []pairedDiffOrder{{left: lp, right: rp, pairable: true}}
	if lNull || rNull {
		fallback, err := fallbackOrder(ctx, left, right, l, r)
		if err != nil {
			return nil, err
		}
		fallback.left.where = nullKey(lp)
		fallback.right.where = nullKey(rp)
		orders[0].left.where = "NOT (" + fallback.left.where + ")"
		orders[0].right.where = "NOT (" + fallback.right.where + ")"
		orders = append(orders, fallback)
	}
	return orders, nil
}

func primaryOrder(ctx context.Context, snapshot diffSnapshot, object diffObject, primaryKey []string) (diffOrder, error) {
	order := diffOrder{identity: primaryKeyIdentity}
	var index string
	err := snapshot.tx.QueryRowContext(ctx,
		`SELECT name FROM pragma_index_list(?, 'main') WHERE origin='pk'`, object.Name).Scan(&index)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return order, fmt.Errorf("read primary key index: %w", err)
	}
	indexTerms := map[string]diffTerm{}
	if index != "" {
		rows, err := snapshot.tx.QueryContext(ctx,
			`SELECT name, coll, "desc" FROM pragma_index_xinfo(?, 'main') WHERE "key" = 1`, index)
		if err != nil {
			return order, fmt.Errorf("read primary key order: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var term diffTerm
			if err := rows.Scan(&term.name, &term.collation, &term.desc); err != nil {
				return order, err
			}
			term.collation = strings.ToUpper(term.collation)
			indexTerms[values.IdentifierKey(term.name)] = term
		}
		if err := rows.Err(); err != nil {
			return order, err
		}
	}

	columns := columnsByName(object.Columns)
	for _, name := range primaryKey {
		key := values.IdentifierKey(name)
		term := indexTerms[key]
		term.name = columns[key].Name
		switch term.collation {
		case "NOCASE", "RTRIM":
		default:
			term.collation = sqlBinary
			if snapshot.encoding != "UTF-8" {
				term.collation = utf8Binary
			}
		}
		order.terms = append(order.terms, term)
	}
	return order, nil
}

func hasNullKey(ctx context.Context, tx *sql.Tx, object diffObject, order diffOrder) (bool, error) {
	columns := columnsByName(object.Columns)
	for _, term := range order.terms {
		if columns[values.IdentifierKey(term.name)].NotNull {
			continue
		}
		var found bool
		err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM "+diffSource(object.Name)+" WHERE "+nullKey(order)+")").Scan(&found)
		return found, err
	}
	return false, nil
}

func nullKey(order diffOrder) string {
	nulls := make([]string, len(order.terms))
	for i, term := range order.terms {
		nulls[i] = diffColumn(term.name) + " IS NULL"
	}
	return strings.Join(nulls, " OR ")
}

func fallbackOrder(ctx context.Context, left, right diffSnapshot, l, r diffObject) (pairedDiffOrder, error) {
	lr, err := rowidName(ctx, left.tx, l)
	if err != nil {
		return pairedDiffOrder{}, err
	}
	rr, err := rowidName(ctx, right.tx, r)
	if err != nil {
		return pairedDiffOrder{}, err
	}
	if lr != "" && rr != "" {
		return pairedDiffOrder{left: rowidOrder(lr), right: rowidOrder(rr), pairable: true}, nil
	}
	leftColumns, rightColumns := columnsByName(l.Columns), columnsByName(r.Columns)
	keys := unionNames(leftColumns, rightColumns)
	return pairedDiffOrder{
		left:     fullRowOrder(leftColumns, keys, left.encoding),
		right:    fullRowOrder(rightColumns, keys, right.encoding),
		pairable: len(leftColumns) == len(keys) && len(rightColumns) == len(keys),
	}, nil
}

func rowidName(ctx context.Context, tx *sql.Tx, object diffObject) (string, error) {
	var withoutRowid bool
	err := tx.QueryRowContext(ctx,
		`SELECT wr FROM pragma_table_list WHERE schema='main' AND name=? COLLATE NOCASE`, object.Name).Scan(&withoutRowid)
	if err != nil {
		return "", fmt.Errorf("read table rowid metadata: %w", err)
	}
	if withoutRowid {
		return "", nil
	}
	columns := columnsByName(object.Columns)
	for _, alias := range []string{"rowid", "_rowid_", "oid"} {
		if _, shadowed := columns[alias]; !shadowed {
			return alias, nil
		}
	}
	return "", nil
}

func rowidOrder(name string) diffOrder {
	return diffOrder{identity: rowidIdentity, terms: []diffTerm{{name: name}}}
}

func fullRowOrder(columns map[string]values.ColumnSchema, keys []string, encoding string) diffOrder {
	order := diffOrder{identity: fullRowIdentity}
	collation := sqlBinary
	if encoding != "UTF-8" {
		collation = utf8Binary
	}
	for _, key := range keys {
		if column, exists := columns[key]; exists {
			order.terms = append(order.terms, diffTerm{name: column.Name, typed: true, collation: collation})
		}
	}
	return order
}

func diffColumn(name string) string {
	return "src." + values.QuoteIdentifier(name)
}

func (t diffTerm) orderBy() []string {
	column := diffColumn(t.name)
	order := column
	if t.collation != "" {
		order += " COLLATE " + values.QuoteIdentifier(t.collation)
	}
	if t.desc {
		order += " DESC"
	}
	if t.typed {
		return []string{order, "typeof(" + column + ")"}
	}
	return []string{order}
}

func compareDiffText(a, b, collation string) int {
	switch collation {
	case "RTRIM":
		return strings.Compare(strings.TrimRight(a, " "), strings.TrimRight(b, " "))
	case "NOCASE":
		// SQLite NOCASE folds ASCII, stopping the content comparison at NUL.
		for i := 0; i < min(len(a), len(b)); i++ {
			if order := cmp.Compare(asciiLower(a[i]), asciiLower(b[i])); order != 0 {
				return order
			}
			if a[i] == 0 {
				break
			}
		}
		return cmp.Compare(len(a), len(b))
	default:
		return strings.Compare(a, b)
	}
}

func asciiLower(c byte) byte {
	if c >= 'A' && c <= 'Z' {
		return c + ('a' - 'A')
	}
	return c
}
