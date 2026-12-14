package app

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"ofam.dev/o-sqlite/subsystems/presentation"
	"ofam.dev/o-sqlite/subsystems/values"
	"ofam.dev/ochazuke/core"
)

type actionFunc func(*App, core.State, core.Command) core.StepResult

var hostedActions = map[string]actionFunc{
	"compare.inspect":   (*App).compareInspect,
	"compare.layout":    (*App).compareLayout,
	"compare.kind":      (*App).compareKind,
	"schema.add":        (*App).schemaAdd,
	"schema.fold":       (*App).schemaFold,
	"schema.refresh":    (*App).schemaRefresh,
	"query.trigger":     (*App).queryTrigger,
	"query.run":         (*App).queryRun,
	"query.yank":        (*App).queryYank,
	"query.chip.remove": (*App).queryChipRemove,
	"query.chip.move":   (*App).queryChipMove,
	"query.clear":       (*App).queryClear,
	"query.undo":        (*App).queryUndo,
	"query.redo":        (*App).queryRedo,
	"query.raw":         (*App).queryRaw,
	"filter.start":      (*App).filterStart,
	"filter.accept":     (*App).filterAccept,
	"filter.cancel":     (*App).filterCancel,
	"filter.clear":      (*App).filterClear,
	"wizard.toggle":     (*App).wizardToggle,
	"wizard.commit":     (*App).wizardCommit,
	"wizard.back":       (*App).wizardBack,
	"wizard.filter":     (*App).wizardFilter,
	"wizard.jump":       (*App).wizardJump,
	"result.column":     (*App).resultColumn,
	"result.yank":       (*App).resultYank,
	"result.export":     (*App).resultExport,
	"overlay.open":      (*App).overlayOpen,
	"overlay.close":     (*App).overlayClose,
	"overlay.commit":    (*App).overlayCommit,
	"overlay.filter":    (*App).overlayFilter,
	"theme.set":         (*App).themeSet,
	"input.newline":     (*App).inputNewline,
	"web.open":          (*App).webToggle,
	"web.start":         (*App).webStartServer,
}

func (a *App) fail(s core.State, err error) core.StepResult {
	a.view.Status = err.Error()
	return core.Next(a.focus(s))
}

func (a *App) schemaAdd(s core.State, _ core.Command) core.StepResult {
	item, ok := a.schemaSelection(s)
	if !ok {
		return core.Next(s)
	}
	before := a.builder.Spec()
	switch item.Kind {
	case "table", "view":
		a.builder.QuickAddTable(item.Table)
	case "column":
		a.builder.QuickAddColumn(values.ColumnRef{Table: item.Table, Column: item.Column})
	case "group":
		return a.schemaFold(s, core.Command{Args: map[string]any{"direction": "toggle"}})
	}
	// Enter is an explicit request to run the query after adding the entry.
	if !reflect.DeepEqual(before, a.builder.Spec()) {
		return a.queryRun(s, core.Command{})
	}
	return core.Next(a.focus(s))
}

func (a *App) schemaSelection(s core.State) (presentation.SchemaItem, bool) {
	items := presentation.SchemaItems(a.viewState(s))
	if len(items) == 0 {
		return presentation.SchemaItem{}, false
	}
	return items[min(a.view.SchemaCursor, len(items)-1)], true
}

func (a *App) schemaFold(s core.State, cmd core.Command) core.StepResult {
	direction := cmd.Arg("direction")
	item, ok := a.schemaSelection(s)
	if ok && item.Expandable && (item.Expanded != (direction == "right") || direction == "toggle") {
		a.view.SchemaExpanded[item.ID] = !item.Expanded
		return core.Next(a.focus(s))
	}
	if ok && direction == "left" && item.Kind == "column" {
		items := presentation.SchemaItems(a.viewState(s))
		index := slices.IndexFunc(items, func(parent presentation.SchemaItem) bool {
			return parent.Table == item.Table && parent.Expandable
		})
		if index >= 0 {
			a.view.SchemaCursor = index
			a.view.SchemaExpanded[items[index].ID] = false
			return core.Next(a.focus(s))
		}
	}
	if axisDirection(direction) != 0 {
		return a.dispatch(s, core.Command{ID: "focus." + direction, Count: cmd.Count})
	}
	return core.Next(s)
}

const (
	queryFinished   = "effect.query.finished"
	schemaFinished  = "effect.schema.finished"
	browserFinished = "effect.browser.finished"
)

func (a *App) schemaRefresh(s core.State, _ core.Command) core.StepResult {
	a.view.Status = "Refreshing schema…"
	return core.Next(s, a.async("schema", schemaFinished, func(ctx context.Context) (any, error) {
		return a.db.Introspect(ctx)
	}))
}

func (a *App) schemaFinished(s core.State, cmd core.Command) core.StepResult {
	if err, ok := cmd.Args["error"].(error); ok && err != nil {
		return a.fail(s, err)
	}
	if schema, ok := cmd.Args["value"].(values.DatabaseSchema); ok {
		selected, _ := a.schemaSelection(s)
		a.view.Schema = schema
		a.builder.UpdateSchema(schema)
		items := presentation.SchemaItems(a.viewState(s))
		cursor := slices.IndexFunc(items, func(item presentation.SchemaItem) bool { return selected.ID == item.ID })
		a.view.SchemaCursor = max(0, cursor)
		a.view.Status = "Schema refreshed"
	}
	return core.Next(a.focus(s))
}

func (a *App) async(slot, command string, operation func(context.Context) (any, error)) core.AsyncEffect {
	return asyncWithContext(a.ctx, slot, command, operation)
}

func asyncWithContext(lifetime context.Context, slot, command string, operation func(context.Context) (any, error)) core.AsyncEffect {
	return core.AsyncEffect{Slot: slot, Command: command, Run: func(slotCtx context.Context) (any, error) {
		ctx, cancel := context.WithCancel(slotCtx)
		stop := context.AfterFunc(lifetime, cancel)
		defer func() { stop(); cancel() }()
		if err := lifetime.Err(); err != nil {
			return nil, err
		}
		return operation(ctx)
	}}
}

type queryResponse struct {
	id     uint64
	result values.QueryResult
}

func (a *App) invalidateQuery() {
	if a.queryCancel != nil {
		a.queryCancel()
		a.queryCancel = nil
	}
	a.queryID++
	a.view.Running = false
	a.view.Result = values.QueryResult{}
	a.view.ResultCursor, a.view.ResultColumn = 0, 0
}

func (a *App) queryRun(s core.State, _ core.Command) core.StepResult {
	a.invalidateQuery()
	spec := a.builder.Spec()
	sql, args := spec.BuildSQL()
	if strings.TrimSpace(sql) == "" {
		a.view.Status = "Choose a table or enter SQL"
		return core.Next(a.focus(s))
	}
	limit := spec.Limit
	if limit == 0 || spec.RawSQL != "" {
		limit = a.limit
	}
	ctx, cancel := context.WithCancel(a.ctx)
	a.queryCancel = cancel
	id := a.queryID
	a.view.Running, a.view.Status = true, ""
	return core.Next(a.focus(s), asyncWithContext(ctx, "query", queryFinished, func(ctx context.Context) (any, error) {
		return queryResponse{id: id, result: a.db.Execute(ctx, sql, limit, args...)}, nil
	}))
}

func (a *App) queryFinished(s core.State, cmd core.Command) core.StepResult {
	response, ok := cmd.Args["value"].(queryResponse)
	if !ok || response.id != a.queryID {
		return core.Next(s)
	}
	if a.queryCancel != nil {
		a.queryCancel()
		a.queryCancel = nil
	}
	a.view.Running, a.view.Result = false, response.result
	return core.Next(a.focus(s))
}

func (a *App) queryChanged(s core.State, before values.QuerySpec) core.StepResult {
	chips := presentation.ChipItems(a.viewState(s))
	a.view.ChipCursor = min(a.view.ChipCursor, max(0, len(chips)-1))
	if reflect.DeepEqual(a.builder.Spec(), before) {
		return core.Next(a.focus(s))
	}
	a.view.Status = ""
	if a.catalog.Settings.Bool("query.autoRun", true) {
		return a.queryRun(s, core.Command{})
	}
	a.invalidateQuery()
	a.view.Status = "Query changed · r to run"
	return core.Next(a.focus(s))
}

func (a *App) queryTrigger(s core.State, cmd core.Command) core.StepResult {
	a.builder.Trigger(values.TriggerPrefix(cmd.Arg("prefix")))
	if a.builder.Snapshot().Step == nil {
		return a.fail(s, fmt.Errorf("unknown query prefix %q", cmd.Arg("prefix")))
	}
	s = a.builtin(s, core.CmdModalOpen, map[string]any{"id": wizardID, "mode": modeWizard})
	return core.Next(a.resetWizard(s))
}

func (a *App) resetWizard(s core.State) core.State {
	step := a.builder.Snapshot().Step
	a.editor = newEditor(step.Filter, false)
	mode := modeWizard
	if step.AllowFreeText && len(step.Options) == 0 {
		mode = modeWizardFilter
	}
	return a.focus(a.builtin(s, core.CmdModeSet, map[string]any{"mode": mode}))
}

func (a *App) wizardFilter(s core.State, _ core.Command) core.StepResult {
	return core.Next(a.focus(a.builtin(s, core.CmdModeSet, map[string]any{"mode": modeWizardFilter})))
}

func (a *App) setWizardFilter(text string) {
	if err := a.builder.SetFilterContext(a.ctx, text); err != nil {
		a.view.Status = err.Error()
	} else {
		a.view.Status = ""
	}
}

func (a *App) wizardJump(s core.State, cmd core.Command) core.StepResult {
	step := a.builder.Snapshot().Step
	index, err := strconv.Atoi(cmd.Arg("index"))
	if step != nil && err == nil && index > 0 && index <= len(step.Options) {
		a.builder.MoveCursor(index - 1 - step.Cursor)
	}
	return core.Next(a.focus(s))
}

func (a *App) wizardToggle(s core.State, _ core.Command) core.StepResult {
	a.builder.ToggleCurrent()
	return core.Next(a.focus(s))
}

func (a *App) wizardCommit(s core.State, _ core.Command) core.StepResult {
	if a.builder.Snapshot().Step == nil {
		return core.Next(s)
	}
	before := a.builder.Spec()
	if err := a.builder.Commit(a.ctx); err != nil {
		return a.fail(s, err)
	}
	a.view.Status = ""
	if a.builder.Snapshot().Step != nil {
		return core.Next(a.resetWizard(s))
	}
	a.editor = nil
	s = a.builtin(s, core.CmdModalClose, nil)
	return a.queryChanged(s, before)
}

func (a *App) wizardBack(s core.State, _ core.Command) core.StepResult {
	if a.builder.BackStep() {
		return core.Next(a.resetWizard(s))
	}
	a.builder.Cancel()
	a.editor = nil
	a.view.Status = ""
	return core.Next(a.focus(a.builtin(s, core.CmdModalClose, nil)))
}

func (a *App) queryChipRemove(s core.State, cmd core.Command) core.StepResult {
	id := cmd.Arg("id")
	if id == "" {
		chips := presentation.ChipItems(a.viewState(s))
		if len(chips) == 0 {
			return core.Next(s)
		}
		id = chips[min(a.view.ChipCursor, len(chips)-1)].ID
	}
	before := a.builder.Spec()
	a.builder.RemoveChip(id)
	return a.queryChanged(s, before)
}

func (a *App) queryChipMove(s core.State, cmd core.Command) core.StepResult {
	direction := cmd.Arg("direction")
	cursor := a.view.ChipCursor
	delta := axisDirection(direction) * cmd.Times()
	count := len(presentation.ChipItems(a.viewState(s)))
	a.view.ChipCursor = min(max(cursor+delta, 0), max(count-1, 0))
	if a.view.ChipCursor == cursor {
		return a.dispatch(s, core.Command{ID: "focus." + direction, Count: cmd.Count})
	}
	return core.Next(a.focus(s))
}

func axisDirection(direction string) int {
	switch direction {
	case "left":
		return -1
	case "right":
		return 1
	default:
		return 0
	}
}

func (a *App) queryClear(s core.State, _ core.Command) core.StepResult {
	before := a.builder.Spec()
	a.builder.Clear()
	return a.queryChanged(s, before)
}

func (a *App) queryUndo(s core.State, _ core.Command) core.StepResult {
	before := a.builder.Spec()
	a.builder.Undo()
	return a.queryChanged(s, before)
}

func (a *App) queryRedo(s core.State, _ core.Command) core.StepResult {
	before := a.builder.Spec()
	a.builder.Redo()
	return a.queryChanged(s, before)
}

func (a *App) queryRaw(s core.State, cmd core.Command) core.StepResult {
	before := a.builder.Spec()
	text := cmd.Arg("text")
	sql, params := before.BuildSQL()
	if text == sql && len(params) == 0 {
		return core.Next(a.focus(s))
	}
	a.builder.SetRawSQL(text)
	return a.queryChanged(s, before)
}

func (a *App) resultColumn(s core.State, cmd core.Command) core.StepResult {
	dir := cmd.Arg("direction")
	column := a.view.ResultColumn
	a.view.ResultColumn = min(max(column+axisDirection(dir)*cmd.Times(), 0), max(0, presentation.ResultColumnCount(a.view)-1))
	if a.view.ResultColumn == column {
		return a.dispatch(s, core.Command{ID: "focus." + dir, Count: cmd.Count})
	}
	return core.Next(a.focus(s))
}

func (a *App) queryYank(s core.State, _ core.Command) core.StepResult {
	sql := a.builder.Snapshot().PreviewSQL
	if strings.TrimSpace(sql) == "" {
		return core.Next(s)
	}
	a.view.Status = "SQL copied"
	return core.Next(s, core.CustomEffect{Kind: "clipboard", Data: sql})
}

func (a *App) resultYank(s core.State, _ core.Command) core.StepResult {
	rows := presentation.ResultRows(a.viewState(s))
	if len(rows) == 0 {
		return core.Next(s)
	}
	row := a.view.Result.Rows[rows[min(a.view.ResultCursor, len(rows)-1)]]
	// JSON arrays preserve the order of cells and duplicate column names.
	data, err := json.Marshal(row)
	if err != nil {
		return a.fail(s, err)
	}
	a.view.Status = "Row copied"
	return core.Next(s, core.CustomEffect{Kind: "clipboard", Data: string(data)})
}

func (a *App) customEffect(effect core.CustomEffect) tea.Cmd {
	if text, ok := effect.Data.(string); ok && effect.Kind == "clipboard" {
		return tea.SetClipboard(text)
	}
	return nil
}

func (a *App) themeSet(s core.State, cmd core.Command) core.StepResult {
	theme, err := workbenchTheme(a.catalog, cmd.Arg("id"))
	if err != nil {
		return a.fail(s, err)
	}
	a.shell.Theme = theme
	a.view.Theme = theme.Name
	a.view.Status = "Theme · " + theme.Name
	return core.Next(a.focus(s))
}
