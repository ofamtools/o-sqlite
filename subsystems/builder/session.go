// Package builder manages an interactive query and its prefix pickers.
package builder

import (
	"context"
	"reflect"
	"slices"
	"strings"

	"ofam.dev/o-sqlite/subsystems/values"
)

// Session owns the committed query and the navigation stack for the current wizard.
type Session struct {
	schema  values.DatabaseSchema
	sampler ValueSampler
	spec    values.QuerySpec
	undo    []values.QuerySpec
	redo    []values.QuerySpec
	input   string
	pickers []*picker
}

// NewSession starts with the provided default query limit.
func NewSession(schema values.DatabaseSchema, sampler ValueSampler, defaultLimit int) *Session {
	return &Session{
		schema: schema, sampler: availableSampler(sampler),
		spec: (values.QuerySpec{}).WithLimit(defaultLimit),
	}
}

// UpdateSchema refreshes option sources while keeping the current query and history.
func (s *Session) UpdateSchema(schema values.DatabaseSchema) {
	s.schema = schema
}

// Snapshot returns a detached copy of the query and visible wizard state.
func (s *Session) Snapshot() values.BuilderSnapshot {
	result := values.BuilderSnapshot{
		Input: s.input, Spec: s.Spec(), PreviewSQL: s.spec.PreviewSQL(),
		Chips: append([]values.ClauseChip{}, s.spec.Chips()...),
		Trail: make([]string, 0, len(s.pickers)),
	}
	if p := s.current(); p != nil {
		step := p.snapshot()
		result.Step = &step
		result.ActivePrefix = s.pickers[0].step.Prefix
		result.Input = string(step.Prefix) + step.Filter
		for _, p := range s.pickers {
			result.Trail = append(result.Trail, p.step.Title)
		}
	}
	return result
}

func (s *Session) Spec() values.QuerySpec {
	return s.spec.Clone()
}

func (s *Session) SetSpec(spec values.QuerySpec) {
	s.finish(spec.Clone())
}

func (s *Session) RemoveChip(id string) {
	s.finish(s.spec.RemoveChip(id))
}

func (s *Session) Clear() {
	s.finish(s.spec.Clear())
}

func (s *Session) SetRawSQL(sql string) {
	s.finish(s.spec.WithRawSQL(sql))
}

func (s *Session) QuickAddTable(table string) {
	s.finish(s.spec.AddTables(s.schema, []string{table}))
}

func (s *Session) QuickAddColumn(col values.ColumnRef) {
	s.finish(s.spec.AddSelectColumns(s.schema, []values.ColumnRef{col}, ""))
}

func (s *Session) finish(spec values.QuerySpec) {
	if !reflect.DeepEqual(s.spec, spec) {
		s.undo = append(s.undo, s.spec)
		s.spec = spec
		s.redo = nil
	}
	s.input = s.spec.RawSQL
	s.Cancel()
}

func (s *Session) Undo() bool {
	if len(s.undo) == 0 {
		return false
	}
	s.redo = append(s.redo, s.spec)
	s.spec = s.undo[len(s.undo)-1]
	s.undo = slices.Delete(s.undo, len(s.undo)-1, len(s.undo))
	s.input = s.spec.RawSQL
	s.Cancel()
	return true
}

func (s *Session) Redo() bool {
	if len(s.redo) == 0 {
		return false
	}
	s.undo = append(s.undo, s.spec)
	s.spec = s.redo[len(s.redo)-1]
	s.redo = slices.Delete(s.redo, len(s.redo)-1, len(s.redo))
	s.input = s.spec.RawSQL
	s.Cancel()
	return true
}

// Trigger opens a new prefix picker.
func (s *Session) Trigger(prefix values.TriggerPrefix) {
	s.Cancel()
	switch prefix {
	case values.PrefixTable:
		s.push(s.tablePicker("tables", "Tables and views", false, func(_ context.Context, picked []choice, _ string) error {
			s.finish(s.spec.AddTables(s.schema, choiceIDs(picked)))
			return nil
		}))
	case values.PrefixColumn:
		s.push(s.columnPicker("columns", "Columns", false, func(_ context.Context, picked []choice, _ string) error {
			s.finish(s.spec.AddSelectColumns(s.schema, chosenColumns(picked), ""))
			return nil
		}))
	case values.PrefixKeyword:
		s.push(s.keywordPicker())
	}
}

// HandleInput updates the current picker from its full input text. Outside a
// wizard, a leading prefix opens its picker and other text drafts raw SQL.
func (s *Session) HandleInput(input string) error {
	if len(s.pickers) > 1 {
		return s.SetFilter(strings.TrimPrefix(input, string(s.current().step.Prefix)))
	}
	if input != "" {
		prefix := values.TriggerPrefix(input[:1])
		switch prefix {
		case values.PrefixTable, values.PrefixColumn, values.PrefixKeyword:
			if p := s.current(); p == nil || p.step.Prefix != prefix {
				s.Trigger(prefix)
			}
			return s.SetFilter(input[1:])
		}
	}
	s.Cancel()
	s.input = input
	return nil
}

func (s *Session) SetFilter(filter string) error {
	return s.SetFilterContext(context.Background(), filter)
}

// SetFilterContext is SetFilter with a caller-provided context for live sampling.
func (s *Session) SetFilterContext(ctx context.Context, filter string) error {
	if p := s.current(); p != nil {
		return p.setFilter(ctx, filter)
	}
	return nil
}

func (s *Session) MoveCursor(delta int) {
	p := s.current()
	if p != nil && len(p.visible) > 0 && delta != 0 {
		delta = min(len(p.visible), max(-len(p.visible), delta))
		p.step.Cursor = min(len(p.visible)-1, max(0, p.step.Cursor+delta))
		p.usedCursor = true
	}
}

func (s *Session) ToggleCurrent() {
	if p := s.current(); p != nil && len(p.visible) > 0 {
		p.toggle(p.visible[p.step.Cursor])
	}
}

func (s *Session) ToggleID(id string) {
	if p := s.current(); p != nil {
		p.toggleID(id)
	}
}

// Commit advances the wizard or applies its completed query edit.
func (s *Session) Commit(ctx context.Context) error {
	if p := s.current(); p != nil {
		return p.apply(ctx)
	}
	if s.input != s.spec.RawSQL {
		s.SetRawSQL(s.input)
	}
	return nil
}

// BackStep restores the previous picker and its choices. At the root it returns
// false so the caller can decide whether Escape should close the picker.
func (s *Session) BackStep() bool {
	if len(s.pickers) < 2 {
		return false
	}
	s.pickers = slices.Delete(s.pickers, len(s.pickers)-1, len(s.pickers))
	return true
}

// Cancel discards the current wizard, including any unapplied joins or filters.
func (s *Session) Cancel() {
	s.pickers = nil
}

func (s *Session) current() *picker {
	if len(s.pickers) == 0 {
		return nil
	}
	return s.pickers[len(s.pickers)-1]
}

func (s *Session) push(p *picker) {
	s.pickers = append(s.pickers, p)
}
