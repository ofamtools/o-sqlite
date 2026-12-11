package builder

import (
	"context"
	"errors"
	"slices"

	"ofam.dev/o-sqlite/subsystems/values"
)

type choice struct {
	values.OptionItem
	column    values.ColumnRef
	condition values.JoinCondition
}

type pickerAction func(context.Context, []choice, string) error

type picker struct {
	step         values.WizardStep
	options      []choice
	visible      []choice
	selected     []choice
	usedCursor   bool
	optional     bool
	sampleFailed bool
	commit       pickerAction
	sample       func(context.Context, string) ([]choice, error)
}

func newPicker(step values.WizardStep, options []choice, commit pickerAction) *picker {
	return &picker{step: step, options: options, visible: rankOptions(options, ""), commit: commit}
}

func (p *picker) snapshot() values.WizardStep {
	step := p.step
	step.Options = make([]values.OptionItem, 0, len(p.visible))
	step.SelectedIDs = choiceIDs(p.selected)
	for _, item := range p.visible {
		option := item.OptionItem
		option.Selected = p.selectionIndex(option.ID) >= 0
		step.Options = append(step.Options, option)
	}
	return step
}

func (p *picker) setFilter(ctx context.Context, filter string) error {
	if p.step.Filter == filter {
		if p.sampleFailed {
			return p.refreshSamples(ctx)
		}
		return nil
	}
	p.step.Filter = filter
	p.step.Cursor = 0
	p.usedCursor = false
	if !p.step.MultiSelect {
		p.selected = nil
	}
	if p.sample != nil {
		return p.refreshSamples(ctx)
	}
	p.visible = rankOptions(p.options, filter)
	return nil
}

func (p *picker) refreshSamples(ctx context.Context) error {
	options, err := p.sample(ctx, p.step.Filter)
	p.options = options
	p.visible = rankOptions(options, "")
	p.step.Cursor = min(p.step.Cursor, max(0, len(p.visible)-1))
	p.sampleFailed = err != nil
	return err
}

func (p *picker) toggleID(id string) {
	for _, options := range [][]choice{p.options, p.selected} {
		if i := slices.IndexFunc(options, func(item choice) bool { return item.ID == id }); i >= 0 {
			p.toggle(options[i])
			return
		}
	}
}

func (p *picker) toggle(item choice) {
	if i := p.selectionIndex(item.ID); i >= 0 {
		p.selected = slices.Delete(p.selected, i, i+1)
		return
	}
	if !p.step.MultiSelect {
		p.selected = nil
	}
	p.selected = append(p.selected, item)
}

func (p *picker) selectionIndex(id string) int {
	return slices.IndexFunc(p.selected, func(selected choice) bool { return selected.ID == id })
}

func (p *picker) apply(ctx context.Context) error {
	if len(p.selected) != 0 {
		return p.commit(ctx, p.selected, "")
	}
	if (!p.step.AllowFreeText || p.step.Filter == "" || p.usedCursor) && len(p.visible) != 0 {
		return p.commit(ctx, p.visible[p.step.Cursor:p.step.Cursor+1], "")
	}
	if p.step.AllowFreeText {
		return p.commit(ctx, nil, p.step.Filter)
	}
	if p.optional && len(p.options) == 0 {
		return p.commit(ctx, nil, "")
	}
	return errors.New("select an option to continue")
}

func choiceIDs(choices []choice) []string {
	ids := make([]string, 0, len(choices))
	for _, item := range choices {
		ids = append(ids, item.ID)
	}
	return ids
}

func textChoices(items ...string) []choice {
	options := make([]choice, 0, len(items))
	for _, item := range items {
		options = append(options, choice{OptionItem: values.OptionItem{ID: item, Label: item}})
	}
	return options
}
