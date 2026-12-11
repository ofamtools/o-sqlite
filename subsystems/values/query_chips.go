package values

import (
	"slices"
	"strconv"
	"strings"
)

// Chips returns chip IDs for this snapshot, in query order.
func (q QuerySpec) Chips() []ClauseChip {
	var chips []ClauseChip
	appendChip := func(kind string, index int, prefix TriggerPrefix, label string) {
		id := kind
		if index >= 0 {
			id += ":" + strconv.Itoa(index)
		}
		chips = append(chips, ClauseChip{ID: id, Kind: kind, Prefix: string(prefix), Label: label})
	}

	if q.From != "" {
		appendChip("from", -1, PrefixTable, q.From)
	}
	for i, join := range q.Joins {
		label := strings.TrimSpace(string(join.Kind) + " " + join.Table)
		if join.Alias != "" {
			label += " AS " + join.Alias
		}
		if len(join.On) > 0 {
			conditions := make([]string, 0, len(join.On))
			for _, condition := range join.On {
				op := condition.Op
				if op == "" {
					op = "="
				}
				conditions = append(conditions, condition.Left.String()+" "+op+" "+condition.Right.String())
			}
			label += " ON " + strings.Join(conditions, " AND ")
		}
		appendChip("join", i, PrefixKeyword, label)
	}
	for i, expr := range q.Select {
		label := expr.Column.String()
		if expr.Aggregate != "" {
			if expr.Column == (ColumnRef{}) {
				label = "*"
			}
			label = expr.Aggregate + "(" + label + ")"
		}
		if expr.Alias != "" {
			label += " AS " + expr.Alias
		}
		appendChip("select", i, PrefixColumn, label)
	}
	if q.Distinct {
		appendChip("distinct", -1, PrefixKeyword, "DISTINCT")
	}
	for i, filter := range q.Where {
		appendChip("where", i, PrefixKeyword, filterLabel("WHERE", i, filter))
	}
	for i, group := range q.GroupBy {
		appendChip("groupBy", i, PrefixKeyword, "GROUP BY "+group.String())
	}
	for i, filter := range q.Having {
		appendChip("having", i, PrefixKeyword, filterLabel("HAVING", i, filter))
	}
	for i, order := range q.OrderBy {
		direction := " ASC"
		if order.Desc {
			direction = " DESC"
		}
		appendChip("orderBy", i, PrefixKeyword, "ORDER BY "+order.Column.String()+direction)
	}
	if q.Limit != 0 {
		appendChip("limit", -1, PrefixKeyword, "LIMIT "+strconv.Itoa(q.Limit))
	}
	if q.Offset != 0 {
		appendChip("offset", -1, PrefixKeyword, "OFFSET "+strconv.Itoa(q.Offset))
	}
	if q.RawSQL != "" {
		appendChip("rawSQL", -1, PrefixKeyword, q.RawSQL)
	}
	return chips
}

func filterLabel(keyword string, index int, filter FilterClause) string {
	if index > 0 {
		keyword = filterCombinator(filter.Combinator)
	}
	label := keyword + " " + filter.Column.String() + " " + string(filter.Op)
	literals := make([]string, 0, len(filter.Values))
	for _, value := range filter.Values {
		literals = append(literals, strconv.Quote(value))
	}
	if filter.Op == OpIn {
		return label + " (" + strings.Join(literals, ", ") + ")"
	}
	if len(literals) != 0 {
		label += " " + strings.Join(literals, ", ")
	}
	return label
}

// RemoveChip removes a chip from this snapshot. Removing a source also removes
// dependent joins and references. The first surviving join becomes FROM when
// the original FROM is removed.
func (q QuerySpec) RemoveChip(id string) QuerySpec {
	original := q
	q = q.Clone()
	switch id {
	case "from":
		if q.From != "" {
			removed := q.From
			q.From = ""
			var promoted JoinClause
			if len(q.Joins) != 0 {
				promoted = q.Joins[0]
				q.From = promoted.Table
				q.Joins = slices.Delete(q.Joins, 0, 1)
			}
			q.pruneSource(original, removed, promoted)
		}
		return q
	case "distinct":
		q.Distinct = false
		return q
	case "limit":
		q.Limit = 0
		return q
	case "offset":
		q.Offset = 0
		return q
	case "rawSQL":
		q.RawSQL = ""
		return q
	}
	kind, suffix, found := strings.Cut(id, ":")
	index, err := strconv.Atoi(suffix)
	if !found || err != nil || index < 0 {
		return q
	}
	switch kind {
	case "select":
		q.Select = deleteAt(q.Select, index)
	case "where":
		q.Where = deleteAt(q.Where, index)
	case "groupBy":
		q.GroupBy = deleteAt(q.GroupBy, index)
	case "having":
		q.Having = deleteAt(q.Having, index)
	case "orderBy":
		q.OrderBy = deleteAt(q.OrderBy, index)
	case "join":
		if index < len(q.Joins) {
			removed := q.Joins[index].qualifier()
			q.Joins = slices.Delete(q.Joins, index, index+1)
			q.pruneSource(original, removed, JoinClause{})
		}
	}
	return q
}

func deleteAt[T any](items []T, index int) []T {
	if index >= len(items) {
		return items
	}
	return slices.Delete(items, index, index+1)
}

func (q *QuerySpec) pruneSource(original QuerySpec, removed string, promoted JoinClause) {
	removedQualifiers := map[string]bool{IdentifierKey(removed): true}
	referencesRemoved := func(ref ColumnRef) bool {
		return ref.Table != "" && removedQualifiers[IdentifierKey(original.qualifier(ref.Table))]
	}
	// A join may depend on any previously joined source.
	q.Joins = slices.DeleteFunc(q.Joins, func(join JoinClause) bool {
		usesRemovedSource := slices.ContainsFunc(join.On, func(condition JoinCondition) bool {
			return referencesRemoved(condition.Left) || referencesRemoved(condition.Right)
		})
		if usesRemovedSource {
			removedQualifiers[IdentifierKey(join.qualifier())] = true
		}
		return usesRemovedSource
	})
	// FROM has no alias. If its new qualifier is already in use, swap that
	// join to the alias freed by the promoted source.
	qualifierChanges := make(map[string]string)
	if promoted.Alias != "" {
		fromKey := IdentifierKey(promoted.Table)
		qualifierChanges[IdentifierKey(promoted.Alias)] = promoted.Table
		for i := range q.Joins {
			if IdentifierKey(q.Joins[i].qualifier()) == fromKey {
				q.Joins[i].Alias = promoted.Alias
				qualifierChanges[fromKey] = promoted.Alias
				break
			}
		}
	}
	rewriteQualifier := func(ref *ColumnRef) {
		if replacement, ok := qualifierChanges[IdentifierKey(original.qualifier(ref.Table))]; ok {
			ref.Table = replacement
		}
	}
	for i := range q.Joins {
		for j := range q.Joins[i].On {
			rewriteQualifier(&q.Joins[i].On[j].Left)
			rewriteQualifier(&q.Joins[i].On[j].Right)
		}
	}

	q.Select = slices.DeleteFunc(q.Select, func(expr SelectExpr) bool { return referencesRemoved(expr.Column) })
	for i := range q.Select {
		rewriteQualifier(&q.Select[i].Column)
	}
	q.GroupBy = slices.DeleteFunc(q.GroupBy, referencesRemoved)
	for i := range q.GroupBy {
		rewriteQualifier(&q.GroupBy[i])
	}
	q.OrderBy = slices.DeleteFunc(q.OrderBy, func(order OrderClause) bool { return referencesRemoved(order.Column) })
	for i := range q.OrderBy {
		rewriteQualifier(&q.OrderBy[i].Column)
	}
	for _, filters := range []*[]FilterClause{&q.Where, &q.Having} {
		*filters = slices.DeleteFunc(*filters, func(filter FilterClause) bool { return referencesRemoved(filter.Column) })
		for i := range *filters {
			rewriteQualifier(&(*filters)[i].Column)
		}
	}
}
