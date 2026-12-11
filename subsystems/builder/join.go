package builder

import (
	"context"
	"slices"
	"strings"

	"ofam.dev/o-sqlite/subsystems/values"
)

func (s *Session) startJoin(kind values.JoinKind) {
	s.push(s.tablePicker("join-tables", string(kind)+" tables", true, func(_ context.Context, picked []choice, _ string) error {
		s.nextJoin(s.spec, kind, choiceIDs(picked))
		return nil
	}))
}

func (s *Session) nextJoin(draft values.QuerySpec, kind values.JoinKind, targets []string) {
	for i, target := range targets {
		if draft.From == "" {
			draft = draft.AddTables(s.schema, []string{target})
			continue
		}
		if slices.ContainsFunc(draft.ActiveTables(), func(table string) bool {
			return values.IdentifierKey(table) == values.IdentifierKey(target)
		}) {
			continue
		}
		join := values.JoinClause{Kind: kind, Table: target}
		if kind == values.JoinCross {
			draft = draft.AddJoin(join)
			continue
		}
		picker := newPicker(values.WizardStep{
			ID: "join-on", Title: "ON conditions for " + target, Prompt: "Choose one or more column pairs", MultiSelect: true,
		}, s.joinOptions(draft.ActiveTables(), target), func(_ context.Context, picked []choice, _ string) error {
			clause := join
			for _, item := range picked {
				clause.On = append(clause.On, item.condition)
			}
			s.nextJoin(draft.AddJoin(clause), kind, targets[i+1:])
			return nil
		})
		picker.optional = true
		s.push(picker)
		return
	}
	s.finish(draft)
}

func (s *Session) joinOptions(active []string, target string) []choice {
	var options []choice
	pairs := make(map[[2]values.ColumnRef]bool)
	ids := make(map[string]bool)
	addPair := func(left, right values.ColumnRef, detail, badge string, recommended bool) {
		l, r := columnKey(left), columnKey(right)
		if pairs[[2]values.ColumnRef{l, r}] || pairs[[2]values.ColumnRef{r, l}] {
			return
		}
		pairs[[2]values.ColumnRef{l, r}] = true
		label := left.String() + " = " + right.String()
		options = append(options, choice{
			OptionItem: values.OptionItem{
				ID: uniqueID(ids, label), Label: label, Detail: detail, Badge: badge, Recommended: recommended,
			},
			condition: values.JoinCondition{Left: left, Op: "=", Right: right},
		})
	}

	for _, hint := range s.schema.SuggestedJoins(active, target) {
		badge := ""
		if hint.FromFK {
			badge = "FK"
		}
		addPair(hint.Left, hint.Right, hint.Reason, badge, true)
	}

	right, ok := s.schema.Table(target)
	if !ok {
		return options
	}
	for _, table := range active {
		left, ok := s.schema.Table(table)
		if !ok {
			continue
		}
		for _, lhs := range left.Columns {
			for _, rhs := range right.Columns {
				if compatibleColumns(lhs, rhs) {
					addPair(values.ColumnRef{Table: left.Name, Column: lhs.Name},
						values.ColumnRef{Table: right.Name, Column: rhs.Name}, "", "", false)
				}
			}
		}
	}
	return options
}

func compatibleColumns(left, right values.ColumnSchema) bool {
	return typeFamily(left.Type) == typeFamily(right.Type) || (idColumn(left) && idColumn(right))
}

func idColumn(column values.ColumnSchema) bool {
	name := values.IdentifierKey(column.Name)
	return column.PrimaryKey || name == "id" || strings.HasSuffix(name, "_id")
}

// typeFamily groups SQLite's numeric affinities, which can be compared directly.
func typeFamily(declaration string) string {
	kind := strings.ToUpper(strings.TrimSpace(declaration))
	switch {
	case strings.Contains(kind, "INT"):
		return "number"
	case strings.Contains(kind, "CHAR"), strings.Contains(kind, "CLOB"), strings.Contains(kind, "TEXT"):
		return "text"
	case strings.Contains(kind, "BLOB"), kind == "":
		return "blob"
	default:
		return "number"
	}
}
