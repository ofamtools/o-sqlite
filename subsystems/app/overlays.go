package app

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"ofam.dev/o-sqlite/subsystems/catalog"
	"ofam.dev/o-sqlite/subsystems/presentation"
	"ofam.dev/o-sqlite/subsystems/values"
	"ofam.dev/ochazuke/core"
	"ofam.dev/ochazuke/widgets/input"
)

type dialog struct {
	spec     catalog.Overlay
	editor   *input.Model
	lines    []string
	options  []values.OptionItem
	commands map[string]core.Command
	args     map[string]any
	cursor   int
	offset   *int
}

func (d *dialog) visible() []values.OptionItem {
	query := ""
	if d.editor != nil {
		query = strings.ToLower(strings.TrimSpace(d.editor.Value()))
	}
	if query == "" {
		return d.options
	}
	items := make([]values.OptionItem, 0, len(d.options))
	for _, option := range d.options {
		line := strings.ToLower(option.Label + " " + option.Detail + " " + option.Badge)
		if strings.Contains(line, query) {
			items = append(items, option)
		}
	}
	return items
}

func (d *dialog) view(mode string) presentation.OverlayState {
	v := presentation.OverlayState{
		ID: d.spec.ID, Title: d.spec.Title, Hint: d.spec.Hint,
		Placeholder: d.spec.Placeholder, Multiline: d.spec.Multiline,
		Editing: mode == modeSelectInput || mode == modeEdit,
		Options: d.visible(), Lines: d.lines, Cursor: d.cursor, ScrollOffset: d.offset,
	}
	if d.editor != nil {
		v.Input, v.InputCursor = d.editor.Value(), d.editor.Cursor()
	}
	return v
}

func (a *App) overlayOpen(s core.State, cmd core.Command) core.StepResult {
	id := cmd.Arg("id")
	index := slices.IndexFunc(a.catalog.Overlays, func(row catalog.Overlay) bool { return row.ID == id })
	if index < 0 {
		return a.fail(s, fmt.Errorf("unknown overlay %q", id))
	}
	d := &dialog{spec: a.catalog.Overlays[index], args: maps.Clone(cmd.Args)}
	d.options = d.spec.Options
	if d.spec.Mode == modePicker || d.spec.Mode == modeSelectInput || d.spec.Mode == modeEdit {
		text := cmd.Arg("text")
		if d.spec.Source == "sql" && text == "" {
			sql, params := a.builder.Spec().BuildSQL()
			if len(params) == 0 {
				text = sql
			} else {
				d.spec.Placeholder = "Enter SQL with literal values for the bound parameters"
			}
		}
		d.editor = newEditor(text, d.spec.Multiline)
	}
	switch d.spec.Source {
	case "bindings":
		d.lines = a.helpLines()
	case "commands":
		d.options, d.commands = a.palette()
	case "themes":
		for _, theme := range a.catalog.Themes {
			d.options = append(d.options, values.OptionItem{ID: theme.Name, Label: theme.Name})
			if theme.Name == a.view.Theme {
				d.cursor = len(d.options) - 1
			}
		}
	}
	if a.dialog != nil {
		s = a.builtin(s, core.CmdModalClose, nil)
	}
	a.dialog = d
	a.view.Status = ""
	return core.Next(a.focus(a.builtin(s, core.CmdModalOpen, map[string]any{"id": id, "mode": d.spec.Mode})))
}

func (a *App) overlayClose(s core.State, _ core.Command) core.StepResult {
	a.dialog = nil
	a.view.Status = ""
	return core.Next(a.focus(a.builtin(s, core.CmdModalClose, nil)))
}

func (a *App) overlayFilter(s core.State, _ core.Command) core.StepResult {
	return core.Next(a.focus(a.builtin(s, core.CmdModeSet, map[string]any{"mode": modeSelectInput})))
}

func (a *App) inputNewline(s core.State, _ core.Command) core.StepResult {
	if a.dialog != nil && a.dialog.editor != nil {
		a.dialog.editor.HandleKey("enter")
	}
	return core.Next(a.focus(s))
}

func (a *App) overlayCommit(s core.State, _ core.Command) core.StepResult {
	d := a.dialog
	if d == nil {
		return core.Next(s)
	}
	cmd := core.Command{ID: d.spec.Submit, Args: map[string]any{}, Source: "overlay"}
	if d.spec.Mode == modeEdit {
		maps.Copy(cmd.Args, d.args)
		cmd.Args["text"] = d.editor.Value()
	} else {
		options := d.visible()
		if len(options) == 0 {
			return core.Next(s)
		}
		selected := options[min(d.cursor, len(options)-1)]
		if choice, ok := d.commands[selected.ID]; ok {
			cmd = choice
		} else {
			cmd.Args["id"] = selected.ID
		}
	}
	if cmd.ID == "" {
		return core.Next(s)
	}
	// A parameterized submit can request that its input remain available
	// after a failure (for instance, when a destination already exists).
	if d.spec.KeepOpen {
		return a.dispatch(s, cmd)
	}
	s = a.overlayClose(s, core.Command{}).State
	return a.dispatch(s, cmd)
}

func (a *App) helpLines() []string {
	lines := make([]string, 0, len(a.catalog.Bindings))
	for _, binding := range a.catalog.Bindings {
		keys := strings.Join(binding.Keys, " ")
		if keys == "" {
			keys = binding.Class
		}
		mode := a.engine.Keymap.ModeLabel(binding.Mode)
		if mode == "" {
			mode = "All modes"
		}
		if binding.Scope != "" {
			mode += " / " + binding.Scope
		}
		label := binding.Hint
		if label == "" {
			if spec, ok := a.engine.Keymap.Commands.Lookup(binding.Command); ok {
				label = spec.Description
			}
		}
		switch {
		case binding.As != "":
			label = "Alias for " + binding.As
		case binding.Unbind:
			label = "Unbound"
		case binding.Layer != nil:
			label = "Enter " + binding.Layer.Name
		}
		lines = append(lines, keys+"   "+label+"   ·   "+mode)
	}
	return lines
}

func (a *App) palette() ([]values.OptionItem, map[string]core.Command) {
	var options []values.OptionItem
	commands := map[string]core.Command{}
	add := func(spec core.CommandSpec, args map[string]any, badge string) {
		for _, p := range spec.Params {
			if _, present := args[p.Name]; p.Required && !present {
				return
			}
		}
		id := spec.ID
		if len(args) > 0 {
			encoded, _ := json.Marshal(args)
			id += " " + string(encoded) // stable identity for distinct argument presets
		}
		if _, added := commands[id]; added {
			return
		}
		options = append(options, values.OptionItem{
			ID: id, Label: spec.ID, Detail: spec.Description, Badge: badge,
		})
		commands[id] = core.Command{ID: spec.ID, Args: args, Source: "palette", Actor: core.Actor{Kind: "user"}}
	}
	activeModes := a.engine.Keymap.ModeChain(a.page.Mode)
	for _, binding := range a.catalog.Bindings {
		if spec, exists := a.engine.Keymap.Commands.Lookup(binding.Command); exists && slices.Contains(activeModes, binding.Mode) {
			add(spec, binding.Args, strings.Join(binding.Keys, " "))
		}
	}
	for _, spec := range a.catalog.Verbs {
		add(spec, nil, "")
	}
	slices.SortStableFunc(options, func(left, right values.OptionItem) int {
		return strings.Compare(left.Label, right.Label)
	})
	return options, commands
}
