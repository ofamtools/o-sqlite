package app

import (
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"ofam.dev/o-sqlite/subsystems/catalog"
	"ofam.dev/o-sqlite/subsystems/presentation"
	"ofam.dev/ochazuke/config"
	"ofam.dev/ochazuke/core"
	"ofam.dev/ochazuke/traits"
	"ofam.dev/ochazuke/widgets/input"
)

// CheckBindings validates catalog declarations and checks that commands named
// by key bindings are handled by this app or the framework kernel.
func CheckBindings(cfg catalog.Catalog) []config.BindingDiagnostic {
	rows := config.CheckBindings(cfg.Modes, cfg.Bindings, cfg.Verbs...)
	builtins := core.Registry{}
	builtins.Register(core.BuiltinSpecs()...)
	for i, binding := range cfg.Bindings {
		if _, ok := builtins.Lookup(binding.Command); ok || binding.Command == "" {
			continue
		}
		if hostedActions[binding.Command] != nil || slices.Contains(verticalMotions, binding.Command) {
			continue
		}
		rows = append(rows, config.BindingDiagnostic{
			Index: i, Severity: config.SevError, Message: fmt.Sprintf("workbench action %q is not registered", binding.Command),
		})
	}
	return rows
}

var verticalMotions = []string{
	"motion.down", "motion.up", "motion.top", "motion.bottom",
	"motion.half.down", "motion.half.up", "motion.page.down", "motion.page.up",
	"motion.scroll.down", "motion.scroll.up",
}

func (a *App) registerActions() {
	for id, action := range hostedActions {
		a.engine.Handle(id, func(s core.State, cmd core.Command) core.StepResult {
			return action(a, s, cmd)
		})
	}
	for _, id := range verticalMotions {
		a.engine.Handle(id, a.motion)
	}
	a.engine.Handle(queryFinished, a.queryFinished)
	a.engine.Handle(schemaFinished, a.schemaFinished)
	a.engine.Handle(compareFinished, a.compareFinished)
	a.engine.Handle(browserFinished, a.browserFinished)
}

func (a *App) dispatch(s core.State, cmd core.Command) core.StepResult {
	return a.engine.Step(s, nil, core.CommandEvent{Command: cmd})
}

func (a *App) builtin(s core.State, id string, args map[string]any) core.State {
	return a.dispatch(s, core.Command{ID: id, Args: args}).State
}

func (a *App) facts(s core.State) map[string]any {
	facts := map[string]any{
		"hasFilter":  a.filterText(panelOf(s)) != "",
		"exportable": len(a.view.Result.Columns) > 0 && a.view.Result.Error == "",
	}
	if step := a.builder.Snapshot().Step; step != nil {
		facts["filterEmpty"] = step.Filter == ""
		facts["multiSelect"] = step.MultiSelect
		facts["allowFreeText"] = step.AllowFreeText
		facts["optionCount"] = len(step.Options)
	}
	return facts
}

func (a *App) hints(s core.State) []string {
	mode := a.engine.Mode(s)
	if mode != a.page.Mode {
		return nil
	}
	keys := a.page.FooterKeys
	if keys == nil {
		keys = a.catalog.Settings.Strings("ui.footerKeys", nil)
	}
	var out []string
	modes := a.engine.Keymap.ModeChain(mode)
	scope := panelOf(s)
	for _, key := range keys {
		for _, parent := range modes {
			i := slices.IndexFunc(a.catalog.Bindings, func(binding core.Binding) bool {
				return binding.Mode == parent && strings.Join(binding.Keys, " ") == key &&
					(binding.Scope == "" || binding.Scope == scope)
			})
			if i >= 0 {
				out = append(out, key+" "+a.catalog.Bindings[i].Hint)
				break
			}
		}
	}
	return out
}

func newEditor(text string, multiline bool) *input.Model {
	editor := input.New(text, multiline)
	editor.HandleKey("A")
	return editor
}

func (a *App) passToWidget(effect core.PassToWidgetEffect) tea.Cmd {
	if effect.Mouse != nil {
		return nil
	}
	s := a.shell.State
	mode := a.engine.Mode(s)
	editor := a.editor
	if a.dialog != nil {
		editor = a.dialog.editor
	}
	if editor == nil {
		return nil
	}
	before := editor.Value()
	if !editor.HandleInput(effect.Key, effect.Text) {
		return nil
	}
	if editor.Value() != before {
		switch mode {
		case modeWizard, modeWizardFilter:
			s = a.builtin(s, core.CmdModeSet, map[string]any{"mode": modeWizardFilter})
			a.setWizardFilter(editor.Value())
		case modeFilter:
			a.applyFilter(a.filterPanel, editor.Value())
		case modePicker, modeSelectInput:
			s = a.builtin(s, core.CmdModeSet, map[string]any{"mode": modeSelectInput})
			a.dialog.cursor = 0
		}
	}
	a.shell.State = a.focus(s)
	return nil
}

func (a *App) motion(s core.State, cmd core.Command) core.StepResult {
	state := a.viewState(s)
	mode := a.engine.Mode(s)
	if state.Builder.Step != nil {
		step := state.Builder.Step
		next := cursorStep(s, "wizard-options", len(step.Options), step.Cursor, cmd)
		a.builder.MoveCursor(next - step.Cursor)
		return core.Next(a.focus(s))
	}
	if a.dialog != nil {
		target := "overlay-options"
		total := len(a.dialog.visible())
		switch a.dialog.spec.Source {
		case "bindings":
			target, total = a.dialog.spec.ID+"-scroll", len(a.dialog.lines)
		case "result-row":
			target, total = a.dialog.spec.ID+"-scroll", len(state.Result.Columns)
		}
		if offset, handled := scrollOffset(s, target, cmd); handled {
			a.dialog.offset = &offset
		} else if mode != modeEdit {
			a.dialog.offset = nil
			a.dialog.cursor = cursorStep(s, target, total, a.dialog.cursor, cmd)
		}
		return core.Next(a.focus(s))
	}
	panel := panelOf(s)
	count := presentation.CollectionCount(state, panel)
	switch panel {
	case presentation.SchemaID:
		a.view.SchemaCursor = cursorStep(s, panel, count, state.SchemaCursor, cmd)
		a.view.QueryOffset = nil
	case presentation.QueryID:
		if offset, handled := scrollOffset(s, panel, cmd); handled {
			a.view.QueryOffset = &offset
		} else {
			a.view.QueryOffset = nil
			a.view.ChipCursor = cursorStep(s, panel, count, state.ChipCursor, cmd)
		}
	case presentation.ResultsID:
		a.view.ResultCursor = cursorStep(s, panel, count, state.ResultCursor, cmd)
	}
	return core.Next(a.focus(s))
}

// Scroll motions keep the focused property while moving the reading viewport.
func scrollOffset(s core.State, target string, cmd core.Command) (int, bool) {
	if cmd.ID != "motion.scroll.down" && cmd.ID != "motion.scroll.up" {
		return 0, false
	}
	view, ok := s.Layout.Scrolls[target]
	if !ok {
		return 0, false
	}
	next, _, _ := traits.ScrollStep(traits.ScrollState{
		OffsetY: view.Offset, ContentH: view.ContentH, ViewH: view.ViewH,
	}, traits.ScrollConfig{}, cmd)
	return next.OffsetY, true
}

func cursorStep(s core.State, id string, total, cursor int, cmd core.Command) int {
	height := s.Layout.Rects[id].H
	if viewport, ok := s.Layout.Scrolls[id]; ok {
		height = viewport.ViewH
	}
	if items, ok := s.Layout.Items[id]; ok && len(items.Items) > 0 {
		height = len(items.Items)
	}
	wrap, _ := cmd.Args["wrap"].(bool)
	after, _, _ := traits.ViewportStep(traits.ViewportState{
		Cursor: cursor, Total: total, Height: max(height, 1),
	}, traits.ViewportConfig{Wrap: wrap}, cmd)
	return after.Cursor
}

func (a *App) filterText(panel string) string {
	switch panel {
	case presentation.ResultsID:
		return a.view.ResultFilter
	case presentation.QueryID:
		return a.view.QueryFilter
	default:
		return a.view.SchemaFilter
	}
}

func (a *App) applyFilter(panel, text string) {
	switch panel {
	case presentation.ResultsID:
		a.view.ResultFilter, a.view.ResultCursor = text, 0
	case presentation.QueryID:
		a.view.QueryFilter, a.view.ChipCursor, a.view.QueryOffset = text, 0, nil
	default:
		a.view.SchemaFilter, a.view.SchemaCursor, a.view.QueryOffset = text, 0, nil
	}
}

func (a *App) filterStart(s core.State, _ core.Command) core.StepResult {
	a.filterPanel = panelOf(s)
	a.filterBefore = a.filterText(a.filterPanel)
	a.editor = newEditor(a.filterBefore, false)
	return core.Next(a.focus(a.builtin(s, core.CmdModeSet, map[string]any{"mode": modeFilter})))
}

func (a *App) filterAccept(s core.State, _ core.Command) core.StepResult {
	a.filterPanel, a.filterBefore, a.editor = "", "", nil
	return core.Next(a.focus(a.builtin(s, core.CmdModeSet, map[string]any{"mode": a.page.Mode})))
}

func (a *App) filterCancel(s core.State, cmd core.Command) core.StepResult {
	a.applyFilter(a.filterPanel, a.filterBefore)
	return a.filterAccept(s, cmd)
}

func (a *App) filterClear(s core.State, _ core.Command) core.StepResult {
	a.applyFilter(panelOf(s), "")
	return core.Next(a.focus(s))
}
