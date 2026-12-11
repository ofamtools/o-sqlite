package values

import (
	"encoding/json"
	"strconv"
	"strings"
)

// QuoteIdentifier escapes a single SQLite identifier, without interpreting dots.
func QuoteIdentifier(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

// BuildSQL compiles the AST with bound values. RawSQL takes precedence. The
// result is empty when the AST cannot yet express a complete SELECT.
func (q QuerySpec) BuildSQL() (sql string, params []any) {
	if q.RawSQL != "" {
		return q.RawSQL, nil
	}
	if q.From == "" && (len(q.Select) == 0 || len(q.Joins) != 0) {
		return "", nil
	}
	if q.From != "" && !validIdentifier(q.From) {
		return "", nil
	}

	// Track invalid columns across clauses while formatting each list once.
	valid := true
	column := func(ref ColumnRef) string {
		valid = valid && ref.Valid()
		if ref.Table == "" {
			return QuoteIdentifier(ref.Column)
		}
		qualifier := q.qualifier(ref.Table)
		valid = valid && q.hasQualifier(qualifier)
		return QuoteIdentifier(qualifier) + "." + QuoteIdentifier(ref.Column)
	}

	var selectList []string
	for _, expr := range q.Select {
		aggregate := strings.ToUpper(strings.TrimSpace(expr.Aggregate))
		var item string
		if aggregate == "COUNT" && expr.Column == (ColumnRef{}) {
			item = "COUNT(*)"
		} else {
			item = column(expr.Column)
			switch aggregate {
			case "":
			case "COUNT", "SUM", "AVG", "MIN", "MAX":
				item = aggregate + "(" + item + ")"
			default:
				return "", nil
			}
		}
		if expr.Alias != "" {
			if !validIdentifier(expr.Alias) {
				return "", nil
			}
			item += " AS " + QuoteIdentifier(expr.Alias)
		}
		selectList = append(selectList, item)
	}
	if len(selectList) == 0 {
		selectList = append(selectList, "*")
	}

	selectClause := "SELECT "
	if q.Distinct {
		selectClause += "DISTINCT "
	}
	lines := []string{selectClause + strings.Join(selectList, ", ")}
	if q.From != "" {
		lines = append(lines, "FROM "+QuoteIdentifier(q.From))
	}

	qualifiers := map[string]bool{IdentifierKey(q.From): true}
	for _, join := range q.Joins {
		qualifier := IdentifierKey(join.qualifier())
		if qualifiers[qualifier] {
			return "", nil
		}
		qualifiers[qualifier] = true
		kind := JoinKind(strings.ToUpper(strings.TrimSpace(string(join.Kind))))
		switch kind {
		case "":
			kind = JoinInner
		case JoinInner, JoinLeft, JoinRight, JoinCross:
		default:
			return "", nil
		}
		if !validIdentifier(join.Table) || (join.Alias != "" && !validIdentifier(join.Alias)) {
			return "", nil
		}
		line := string(kind) + " " + QuoteIdentifier(join.Table)
		if join.Alias != "" {
			line += " AS " + QuoteIdentifier(join.Alias)
		}
		if len(join.On) != 0 {
			var conditions []string
			for _, condition := range join.On {
				op := strings.TrimSpace(condition.Op)
				switch op {
				case "":
					op = "="
				case "=", "!=", "<>", "<", "<=", ">", ">=":
				default:
					return "", nil
				}
				conditions = append(conditions, column(condition.Left)+" "+op+" "+column(condition.Right))
			}
			line += " ON " + strings.Join(conditions, " AND ")
		}
		lines = append(lines, line)
	}

	where, whereParams, ok := compileFilters(q.Where, column)
	if !ok {
		return "", nil
	}
	if where != "" {
		lines = append(lines, "WHERE "+where)
		params = append(params, whereParams...)
	}
	if len(q.GroupBy) != 0 {
		columns := make([]string, 0, len(q.GroupBy))
		for _, group := range q.GroupBy {
			columns = append(columns, column(group))
		}
		lines = append(lines, "GROUP BY "+strings.Join(columns, ", "))
	}
	having, havingParams, ok := compileFilters(q.Having, column)
	if !ok {
		return "", nil
	}
	if having != "" {
		lines = append(lines, "HAVING "+having)
		params = append(params, havingParams...)
	}
	if len(q.OrderBy) != 0 {
		columns := make([]string, 0, len(q.OrderBy))
		for _, order := range q.OrderBy {
			direction := " ASC"
			if order.Desc {
				direction = " DESC"
			}
			columns = append(columns, column(order.Column)+direction)
		}
		lines = append(lines, "ORDER BY "+strings.Join(columns, ", "))
	}
	if q.Limit != 0 || q.Offset != 0 {
		limit := q.Limit
		if limit == 0 {
			limit = -1 // SQLite's unlimited LIMIT permits a standalone OFFSET.
		}
		lines = append(lines, "LIMIT "+strconv.Itoa(limit))
	}
	if q.Offset != 0 {
		lines = append(lines, "OFFSET "+strconv.Itoa(q.Offset))
	}
	if !valid {
		return "", nil
	}
	return strings.Join(lines, "\n"), params
}

func compileFilters(filters []FilterClause, column func(ColumnRef) string) (string, []any, bool) {
	var sql strings.Builder
	var params []any
	for i, filter := range filters {
		combinator := filterCombinator(filter.Combinator)
		switch combinator {
		case "AND", "OR":
		default:
			return "", nil, false
		}
		if i != 0 {
			sql.WriteString(" " + combinator + " ")
		}
		op := FilterOp(strings.ToUpper(strings.TrimSpace(string(filter.Op))))
		sql.WriteString(column(filter.Column) + " " + string(op))
		switch op {
		case OpIsNull, OpIsNotNull:
			if len(filter.Values) != 0 {
				return "", nil, false
			}
		case OpIn:
			placeholders := make([]string, 0, len(filter.Values))
			for _, value := range filter.Values {
				placeholders = append(placeholders, "?")
				params = append(params, value)
			}
			sql.WriteString(" (" + strings.Join(placeholders, ", ") + ")")
		case OpEqual, OpNotEqual, OpGreater, OpGreaterEqual, OpLess, OpLessEqual, OpLike, OpNotLike:
			if len(filter.Values) != 1 {
				return "", nil, false
			}
			sql.WriteString(" ?")
			params = append(params, filter.Values[0])
		default:
			return "", nil, false
		}
	}
	return sql.String(), params, true
}

func filterCombinator(value string) string {
	value = strings.ToUpper(strings.TrimSpace(value))
	if value == "" {
		return "AND"
	}
	return value
}

// PreviewSQL leaves placeholders intact and lists their values as a SQL comment.
func (q QuerySpec) PreviewSQL() string {
	sql, params := q.BuildSQL()
	if len(params) == 0 {
		return sql
	}
	values, _ := json.Marshal(params) // BuildSQL supplies only strings.
	return sql + "\n-- params: " + string(values)
}
