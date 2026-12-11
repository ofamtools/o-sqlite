package builder

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"ofam.dev/o-sqlite/subsystems/values"
)

type keywordFlow int

const (
	joinFlow keywordFlow = iota
	filterFlow
	groupFlow
	orderFlow
	aggregateFlow
	limitFlow
	offsetFlow
	distinctFlow
	clearFlow
)

type keyword struct {
	name  string
	group string
	flow  keywordFlow
	join  values.JoinKind
}

var keywords = []keyword{
	{name: "join", group: "Joins", flow: joinFlow, join: values.JoinLeft},
	{name: "left join", group: "Joins", flow: joinFlow, join: values.JoinLeft},
	{name: "inner join", group: "Joins", flow: joinFlow, join: values.JoinInner},
	{name: "right join", group: "Joins", flow: joinFlow, join: values.JoinRight},
	{name: "cross join", group: "Joins", flow: joinFlow, join: values.JoinCross},
	{name: "where", group: "Filters", flow: filterFlow},
	{name: "and", group: "Filters", flow: filterFlow},
	{name: "or", group: "Filters", flow: filterFlow},
	{name: "having", group: "Filters", flow: filterFlow},
	{name: "group by", group: "Ordering & Grouping", flow: groupFlow},
	{name: "order by", group: "Ordering & Grouping", flow: orderFlow},
	{name: "count", group: "Aggregates", flow: aggregateFlow},
	{name: "sum", group: "Aggregates", flow: aggregateFlow},
	{name: "avg", group: "Aggregates", flow: aggregateFlow},
	{name: "min", group: "Aggregates", flow: aggregateFlow},
	{name: "max", group: "Aggregates", flow: aggregateFlow},
	{name: "distinct", group: "Modifiers", flow: distinctFlow},
	{name: "limit", group: "Modifiers", flow: limitFlow},
	{name: "offset", group: "Modifiers", flow: offsetFlow},
	{name: "clear", group: "Modifiers", flow: clearFlow},
}

func (s *Session) keywordPicker() *picker {
	options := make([]choice, 0, len(keywords))
	byName := make(map[string]keyword, len(keywords))
	for _, entry := range keywords {
		options = append(options, choice{OptionItem: values.OptionItem{
			ID: entry.name, Label: entry.name, Group: entry.group, Detail: string(entry.join),
		}})
		byName[entry.name] = entry
	}
	return newPicker(values.WizardStep{
		ID: "keywords", Title: "SQL keywords", Prompt: "Choose a clause", Prefix: values.PrefixKeyword,
	}, options, func(_ context.Context, picked []choice, _ string) error {
		s.startKeyword(byName[picked[0].ID])
		return nil
	})
}

func (s *Session) startKeyword(entry keyword) {
	switch entry.flow {
	case joinFlow:
		s.startJoin(entry.join)
	case filterFlow:
		s.startFilter(entry.name)
	case groupFlow:
		s.push(s.columnPicker("group-columns", "GROUP BY columns", false, func(_ context.Context, picked []choice, _ string) error {
			s.finish(s.spec.AddGroupBy(s.schema, chosenColumns(picked)))
			return nil
		}))
	case orderFlow:
		s.startOrder()
	case aggregateFlow:
		agg := strings.ToUpper(entry.name)
		s.push(s.columnPicker("aggregate-columns", agg+" columns", agg == "COUNT", func(_ context.Context, picked []choice, _ string) error {
			s.finish(s.spec.AddSelectColumns(s.schema, chosenColumns(picked), agg))
			return nil
		}))
	case limitFlow:
		s.startNumber(entry.name, values.QuerySpec.WithLimit)
	case offsetFlow:
		s.startNumber(entry.name, values.QuerySpec.WithOffset)
	case distinctFlow:
		s.finish(s.spec.WithDistinct(!s.spec.Distinct))
	case clearFlow:
		s.Clear()
	}
}

func (s *Session) startOrder() {
	s.push(s.columnPicker("order-columns", "ORDER BY columns", false, func(_ context.Context, picked []choice, _ string) error {
		columns := chosenColumns(picked)
		s.push(newPicker(values.WizardStep{
			ID: "order-direction", Title: "Sort direction", Prompt: "Choose ASC or DESC",
		}, textChoices("ASC", "DESC"), func(_ context.Context, picked []choice, _ string) error {
			s.finish(s.spec.AddOrderBy(s.schema, columns, picked[0].ID == "DESC"))
			return nil
		}))
		return nil
	}))
}

func (s *Session) startNumber(name string, update func(values.QuerySpec, int) values.QuerySpec) {
	s.push(newPicker(values.WizardStep{
		ID: name, Title: strings.ToUpper(name), Prompt: "Choose or type an integer", AllowFreeText: true,
	}, textChoices("25", "50", "100", "200", "500", "1000"), func(_ context.Context, picked []choice, input string) error {
		if len(picked) != 0 {
			input = picked[0].ID
		}
		count, err := strconv.Atoi(strings.TrimSpace(input))
		if err != nil {
			return fmt.Errorf("%s requires an integer: %w", name, err)
		}
		s.finish(update(s.spec, count))
		return nil
	}))
}

func chosenColumns(picked []choice) []values.ColumnRef {
	columns := make([]values.ColumnRef, 0, len(picked))
	for _, item := range picked {
		columns = append(columns, item.column)
	}
	return columns
}
