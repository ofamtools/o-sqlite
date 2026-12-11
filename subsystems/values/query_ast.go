package values

import (
	"slices"
	"strings"
)

// ColumnRef is qualified when Table is present. Table may name a join alias.
type ColumnRef struct {
	Table  string `json:"table"`
	Column string `json:"column"`
}

func (c ColumnRef) String() string {
	if c.Table == "" {
		return c.Column
	}
	return c.Table + "." + c.Column
}

func (c ColumnRef) Valid() bool {
	return validIdentifier(c.Column) && !strings.ContainsRune(c.Table, 0)
}

func (c ColumnRef) same(other ColumnRef) bool {
	return IdentifierKey(c.Table) == IdentifierKey(other.Table) &&
		IdentifierKey(c.Column) == IdentifierKey(other.Column)
}

type SelectExpr struct {
	Column    ColumnRef `json:"column"`
	Aggregate string    `json:"aggregate"`
	Alias     string    `json:"alias"`
}

type JoinKind string

const (
	JoinInner JoinKind = "INNER JOIN"
	JoinLeft  JoinKind = "LEFT JOIN"
	JoinRight JoinKind = "RIGHT JOIN"
	JoinCross JoinKind = "CROSS JOIN"
)

type JoinCondition struct {
	Left  ColumnRef `json:"left"`
	Op    string    `json:"op"`
	Right ColumnRef `json:"right"`
}

type JoinClause struct {
	Kind  JoinKind        `json:"kind"`
	Table string          `json:"table"`
	Alias string          `json:"alias"`
	On    []JoinCondition `json:"on"`
}

func (j JoinClause) qualifier() string {
	if j.Alias != "" {
		return j.Alias
	}
	return j.Table
}

type FilterOp string

const (
	OpEqual        FilterOp = "="
	OpNotEqual     FilterOp = "!="
	OpGreater      FilterOp = ">"
	OpGreaterEqual FilterOp = ">="
	OpLess         FilterOp = "<"
	OpLessEqual    FilterOp = "<="
	OpLike         FilterOp = "LIKE"
	OpNotLike      FilterOp = "NOT LIKE"
	OpIn           FilterOp = "IN"
	OpIsNull       FilterOp = "IS NULL"
	OpIsNotNull    FilterOp = "IS NOT NULL"
)

type FilterClause struct {
	Combinator string    `json:"combinator"`
	Column     ColumnRef `json:"column"`
	Op         FilterOp  `json:"op"`
	Values     []string  `json:"values"`
}

type OrderClause struct {
	Column ColumnRef `json:"column"`
	Desc   bool      `json:"desc"`
}

type ClauseChip struct {
	ID     string `json:"id"`
	Kind   string `json:"kind"`
	Prefix string `json:"prefix"`
	Label  string `json:"label"`
}

// QuerySpec keeps clauses in SQL order independently of the order of edits.
type QuerySpec struct {
	From     string         `json:"from"`
	Select   []SelectExpr   `json:"select"`
	Distinct bool           `json:"distinct"`
	Joins    []JoinClause   `json:"joins"`
	Where    []FilterClause `json:"where"`
	GroupBy  []ColumnRef    `json:"groupBy"`
	Having   []FilterClause `json:"having"`
	OrderBy  []OrderClause  `json:"orderBy"`
	Limit    int            `json:"limit"`
	Offset   int            `json:"offset"`
	RawSQL   string         `json:"rawSQL"`
}

// Clone copies all mutable storage so callers can safely edit a snapshot.
func (q QuerySpec) Clone() QuerySpec {
	q.Select = slices.Clone(q.Select)
	q.Joins = slices.Clone(q.Joins)
	for i := range q.Joins {
		q.Joins[i].On = slices.Clone(q.Joins[i].On)
	}
	q.Where = cloneFilters(q.Where)
	q.GroupBy = slices.Clone(q.GroupBy)
	q.Having = cloneFilters(q.Having)
	q.OrderBy = slices.Clone(q.OrderBy)
	return q
}

func cloneFilters(filters []FilterClause) []FilterClause {
	result := slices.Clone(filters)
	for i := range result {
		result[i].Values = slices.Clone(result[i].Values)
	}
	return result
}

func (q QuerySpec) AddTables(schema DatabaseSchema, tables []string) QuerySpec {
	q = q.Clone()
	return q.addTables(schema, tables)
}

func (q QuerySpec) addTables(schema DatabaseSchema, tables []string) QuerySpec {
	for _, name := range tables {
		if !validIdentifier(name) {
			continue
		}
		if table, ok := schema.Table(name); ok {
			name = table.Name
		}
		if q.From == "" {
			q.From = name
			continue
		}
		active := q.ActiveTables()
		if slices.ContainsFunc(active, func(table string) bool { return IdentifierKey(table) == IdentifierKey(name) }) ||
			q.hasQualifier(name) {
			continue
		}
		join := JoinClause{Kind: JoinCross, Table: name}
		if hints := schema.SuggestedJoins(active, name); len(hints) != 0 {
			hint := hints[0]
			join.Kind = JoinLeft
			join.On = []JoinCondition{{Left: hint.Left, Op: "=", Right: hint.Right}}
		}
		q.Joins = append(q.Joins, join)
	}
	return q
}

func (q QuerySpec) AddSelectColumns(schema DatabaseSchema, cols []ColumnRef, aggregate string) QuerySpec {
	q = q.Clone()
	aggregate = strings.ToUpper(strings.TrimSpace(aggregate))
	for _, column := range cols {
		if !column.Valid() && !(column == (ColumnRef{}) && aggregate == "COUNT") {
			continue
		}
		q = q.addTables(schema, []string{column.Table})
		if !slices.ContainsFunc(q.Select, func(expr SelectExpr) bool {
			return expr.Column.same(column) && expr.Aggregate == aggregate && expr.Alias == ""
		}) {
			q.Select = append(q.Select, SelectExpr{Column: column, Aggregate: aggregate})
		}
	}
	return q
}

func (q QuerySpec) AddJoin(join JoinClause) QuerySpec {
	q = q.Clone()
	if !validIdentifier(join.Table) || q.hasQualifier(join.qualifier()) {
		return q
	}
	join.On = slices.Clone(join.On)
	join.Kind = JoinKind(strings.ToUpper(strings.TrimSpace(string(join.Kind))))
	q.Joins = append(q.Joins, join)
	return q
}

func (q QuerySpec) AddFilter(schema DatabaseSchema, clause FilterClause, having bool) QuerySpec {
	q = q.Clone()
	if !clause.Column.Valid() {
		return q
	}
	q = q.addTables(schema, []string{clause.Column.Table})
	clause.Combinator = filterCombinator(clause.Combinator)
	clause.Op = FilterOp(strings.ToUpper(strings.TrimSpace(string(clause.Op))))
	clauses := &q.Where
	if having {
		clauses = &q.Having
	}
	if !slices.ContainsFunc(*clauses, func(existing FilterClause) bool {
		return existing.Column.same(clause.Column) && existing.Op == clause.Op &&
			filterCombinator(existing.Combinator) == clause.Combinator && slices.Equal(existing.Values, clause.Values)
	}) {
		clause.Values = slices.Clone(clause.Values)
		*clauses = append(*clauses, clause)
	}
	return q
}

func (q QuerySpec) AddGroupBy(schema DatabaseSchema, cols []ColumnRef) QuerySpec {
	q = q.Clone()
	for _, column := range cols {
		if column.Valid() {
			q = q.addTables(schema, []string{column.Table})
			if !slices.ContainsFunc(q.GroupBy, column.same) {
				q.GroupBy = append(q.GroupBy, column)
			}
		}
	}
	return q
}

// AddOrderBy appends new sort columns and updates the direction of existing ones.
func (q QuerySpec) AddOrderBy(schema DatabaseSchema, cols []ColumnRef, desc bool) QuerySpec {
	q = q.Clone()
	for _, column := range cols {
		if !column.Valid() {
			continue
		}
		q = q.addTables(schema, []string{column.Table})
		order := OrderClause{Column: column, Desc: desc}
		index := slices.IndexFunc(q.OrderBy, func(existing OrderClause) bool { return existing.Column.same(column) })
		if index < 0 {
			q.OrderBy = append(q.OrderBy, order)
		} else {
			q.OrderBy[index] = order
		}
	}
	return q
}

func (q QuerySpec) WithDistinct(distinct bool) QuerySpec {
	q = q.Clone()
	q.Distinct = distinct
	return q
}

func (q QuerySpec) WithLimit(limit int) QuerySpec {
	q = q.Clone()
	q.Limit = limit
	return q
}

func (q QuerySpec) WithOffset(offset int) QuerySpec {
	q = q.Clone()
	q.Offset = offset
	return q
}

func (q QuerySpec) WithRawSQL(sql string) QuerySpec {
	q = q.Clone()
	q.RawSQL = sql
	return q
}

func (q QuerySpec) Clear() QuerySpec {
	return QuerySpec{}
}

// ActiveTables lists schema names once, in source order. Join aliases remain
// available on Joins as SQL qualifiers.
func (q QuerySpec) ActiveTables() []string {
	var tables []string
	if q.From != "" {
		tables = append(tables, q.From)
	}
	seen := map[string]bool{IdentifierKey(q.From): true}
	for _, join := range q.Joins {
		key := IdentifierKey(join.Table)
		if !seen[key] {
			tables = append(tables, join.Table)
			seen[key] = true
		}
	}
	return tables
}

func (q QuerySpec) hasQualifier(name string) bool {
	key := IdentifierKey(name)
	return IdentifierKey(q.From) == key || slices.ContainsFunc(q.Joins, func(join JoinClause) bool {
		return IdentifierKey(join.qualifier()) == key
	})
}

// qualifier resolves a physical table name to its alias when it has one
// occurrence. The caller can use explicit alias qualifiers for self joins.
func (q QuerySpec) qualifier(name string) string {
	if q.hasQualifier(name) {
		return name
	}
	var alias string
	for _, join := range q.Joins {
		if IdentifierKey(join.Table) == IdentifierKey(name) {
			if alias != "" {
				return name
			}
			alias = join.Alias
		}
	}
	if alias != "" {
		return alias
	}
	return name
}

func validIdentifier(name string) bool {
	return name != "" && !strings.ContainsRune(name, 0)
}
