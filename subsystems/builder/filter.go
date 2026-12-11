package builder

import (
	"context"
	"errors"
	"strings"

	"ofam.dev/o-sqlite/subsystems/values"
)

func (s *Session) startFilter(name string) {
	s.push(s.columnPicker("filter-columns", strings.ToUpper(name)+" columns", false, func(_ context.Context, picked []choice, _ string) error {
		s.push(s.operatorPicker(name, chosenColumns(picked)))
		return nil
	}))
}

func (s *Session) operatorPicker(name string, columns []values.ColumnRef) *picker {
	operators := []values.FilterOp{
		values.OpEqual, values.OpNotEqual, values.OpLike, values.OpNotLike,
		values.OpGreater, values.OpGreaterEqual, values.OpLess, values.OpLessEqual,
		values.OpIn, values.OpIsNull, values.OpIsNotNull,
	}
	options := make([]choice, 0, len(operators))
	for _, op := range operators {
		options = append(options, choice{OptionItem: values.OptionItem{ID: string(op), Label: string(op)}})
	}
	return newPicker(values.WizardStep{
		ID: "filter-operator", Title: "Filter operator", Prompt: "Choose an operator",
	}, options, func(ctx context.Context, picked []choice, _ string) error {
		op := values.FilterOp(picked[0].ID)
		if op == values.OpIsNull || op == values.OpIsNotNull {
			s.applyFilters(name, columns, op, nil)
			return nil
		}
		return s.startValues(ctx, name, columns, op)
	})
}

func (s *Session) startValues(ctx context.Context, name string, columns []values.ColumnRef, op values.FilterOp) error {
	prompt := "Choose a value or type one"
	if op == values.OpIn {
		prompt = "Choose values or type a comma-separated list"
	}
	picker := newPicker(values.WizardStep{
		ID: "filter-values", Title: "Filter values", Prompt: prompt,
		AllowFreeText: true, MultiSelect: op == values.OpIn,
	}, nil, func(_ context.Context, picked []choice, input string) error {
		var operands []string
		switch {
		case len(picked) != 0:
			operands = choiceIDs(picked)
		case op != values.OpIn:
			operands = []string{input}
		case strings.TrimSpace(input) == "":
			return errors.New("choose or enter values for IN")
		default:
			for value := range strings.SplitSeq(input, ",") {
				operands = append(operands, strings.TrimSpace(value))
			}
		}
		s.applyFilters(name, columns, op, operands)
		return nil
	})
	s.push(picker)
	if s.sampler == nil {
		return nil
	}
	picker.sample = func(ctx context.Context, filter string) ([]choice, error) {
		return s.sampleValues(ctx, columns, filter)
	}
	return picker.refreshSamples(ctx)
}

func (s *Session) applyFilters(name string, columns []values.ColumnRef, op values.FilterOp, operands []string) {
	draft := s.spec
	combinator := "AND"
	if name == "or" {
		combinator = "OR"
	}
	for _, column := range columns {
		draft = draft.AddFilter(s.schema, values.FilterClause{
			Column: column, Op: op, Values: operands, Combinator: combinator,
		}, name == "having")
	}
	s.finish(draft)
}
