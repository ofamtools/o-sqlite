// Package app hosts the SQLite workbench in Ochazuke's Bubble Tea shell.
package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"ofam.dev/o-sqlite/subsystems/builder"
	"ofam.dev/o-sqlite/subsystems/catalog"
	"ofam.dev/o-sqlite/subsystems/presentation"
	"ofam.dev/o-sqlite/subsystems/sqlite"
	"ofam.dev/o-sqlite/subsystems/values"
	"ofam.dev/o-sqlite/subsystems/web"
	"ofam.dev/ochazuke/core"
	ocha "ofam.dev/ochazuke/tea"
	"ofam.dev/ochazuke/ui"
	"ofam.dev/ochazuke/widgets/input"
)

const (
	modeNormal       = "normal"
	modeWizard       = "wizard"
	modeWizardFilter = "wizard-filter"
	modeFilter       = "filter"
	modePicker       = "picker"
	modeSelectInput  = "select-input"
	modeEdit         = "edit"
	wizardID         = "wizard"
)

type Options struct {
	Theme   string
	Limit   int
	Web     bool
	Port    int
	OpenURL func(string) error
	Output  io.Writer
}

// App owns the terminal and optional HTTP lifetimes.
type App struct {
	ctx    context.Context
	cancel context.CancelFunc
	db     *sqlite.Engine
	http   *web.Server
	open   func(string) error
	port   int
	output io.Writer
	stdout []byte
	ownDB  bool

	shell    *ocha.Shell
	engine   *core.Engine
	catalog  catalog.Catalog
	builder  *builder.Session
	view     presentation.ViewState
	limit    int
	webStart bool
	page     catalog.Page
	compare  *compareSession

	editor       *input.Model
	filterPanel  string
	filterBefore string
	dialog       *dialog
	queryID      uint64
	queryCancel  context.CancelFunc
}

// New introspects the database and creates the workbench. The caller owns db.
func New(ctx context.Context, db *sqlite.Engine, cfg catalog.Catalog, opts Options) (*App, error) {
	if db == nil || cfg.Settings == nil {
		return nil, errors.New("workbench requires a database and a settings catalog")
	}
	dbSchema, err := db.Introspect(ctx)
	if err != nil {
		return nil, err
	}
	page := cfg.Pages["browse"]
	if page.Mode == "" {
		page.Mode = modeNormal
	}
	return newWorkbench(ctx, db, cfg, opts, dbSchema, page, nil)
}

func newWorkbench(ctx context.Context, db *sqlite.Engine, cfg catalog.Catalog, opts Options, dbSchema values.DatabaseSchema, page catalog.Page, comparison *compareSession) (*App, error) {
	if cfg.Settings == nil {
		return nil, errors.New("workbench requires a settings catalog")
	}
	for _, diagnostic := range CheckBindings(cfg) {
		if diagnostic.Severity == "error" {
			return nil, fmt.Errorf("binding %d: %s", diagnostic.Index, diagnostic.Message)
		}
	}
	themeName := opts.Theme
	if themeName == "" {
		themeName = cfg.Settings.String("theme", "default")
	}
	theme, err := workbenchTheme(cfg, themeName)
	if err != nil {
		return nil, err
	}
	km, err := core.NewKeymap(cfg.Modes, cfg.Bindings, cfg.Verbs...)
	if err != nil {
		return nil, err
	}
	km.Settings = cfg.Settings.Merged
	limit := opts.Limit
	if limit == 0 {
		limit = cfg.Settings.Int("query.defaultLimit", 200)
	}
	port := opts.Port
	if port == 0 {
		port = cfg.Settings.Int("web.port", 0)
	}
	if port < 0 || port > 65535 {
		return nil, fmt.Errorf("invalid web port %d", port)
	}
	open := opts.OpenURL
	if open == nil {
		open = OpenURL
	}
	output := opts.Output
	if output == nil {
		output = os.Stdout
	}
	lifetime, cancel := context.WithCancel(ctx)
	a := &App{
		ctx: lifetime, cancel: cancel, db: db, catalog: cfg, engine: core.NewEngine(km),
		port: port, open: open, output: output, limit: limit, page: page, compare: comparison,
		webStart: opts.Web || cfg.Settings.Bool("web.enabled", false),
		builder:  builder.NewSession(dbSchema, db, limit),
		view: presentation.ViewState{
			Schema: dbSchema, FocusID: presentation.SchemaID, Theme: theme.Name,
			ReadOnly: db.ReadOnly(), FixedModal: cfg.Settings.Bool("modal.fixedSize", true),
			HintKeys: cfg.Settings.Bool("picker.hintKeys", true), SchemaExpanded: make(map[string]bool),
		},
	}
	if page.Layout.Kind != "" {
		a.view.Layout = &page.Layout
	}
	if comparison != nil {
		a.view.Compare = &comparison.view
	}
	pageID := page.Layout.ID
	if pageID == "" {
		pageID = "workbench"
	}
	start := core.NewState(core.Frame{ID: pageID, FocusID: presentation.SchemaID, Mode: page.Mode})
	start = a.focus(start)
	a.shell = ocha.New(a.engine, start, func(s core.State) ui.ViewNode {
		project, _ := presentation.Project(a.viewState(s))
		return project
	}, theme)
	a.shell.Renderer = ui.NewRenderer(128)
	a.shell.W, a.shell.H = 100, 30
	a.shell.MaxFPS = 0
	a.shell.DisableMouse = true
	a.shell.AppFacts = a.facts
	a.shell.OnPassThrough = a.passToWidget
	a.shell.OnCustom = a.customEffect
	a.registerActions()
	// Populate initial focus geometry before the first terminal input or
	// headless use of the model.
	a.shell.View()
	return a, nil
}

func workbenchTheme(cfg catalog.Catalog, name string) (ui.Theme, error) {
	index := slices.IndexFunc(cfg.Themes, func(item ui.Theme) bool { return item.Name == name })
	if index < 0 {
		return ui.Theme{}, fmt.Errorf("unknown theme %q", name)
	}
	theme := cfg.Themes[index].WithFocusColor(cfg.Settings.String("focus.color", "theme"))
	theme.Tones = maps.Clone(theme.Tones)
	styles, _ := cfg.Settings.Raw("ui.styles")
	styleMap, _ := styles.(map[string]any)
	style, _ := styleMap[cfg.Settings.String("ui.style", "workbench")].(map[string]any)
	if chrome, described := style["panelChrome"].(bool); described && !chrome {
		for name := range theme.Tones {
			if strings.HasPrefix(name, "panel.focus.") {
				delete(theme.Tones, name)
			}
		}
	}
	if !cfg.Settings.Bool("ui.dimUnfocused", true) || style["panelChrome"] == false {
		delete(theme.Tones, "panel.unfocused")
	}
	return theme, nil
}

func (a *App) Init() tea.Cmd {
	var cmds []tea.Cmd
	if a.page.Initial != "" {
		cmds = append(cmds, startCommand(a.page.Initial))
	}
	if a.webStart {
		cmds = append(cmds, startCommand("web.start"))
	}
	return tea.Batch(cmds...)
}

func startCommand(id string) tea.Cmd {
	return func() tea.Msg { return core.CommandEvent{Command: core.Command{ID: id}} }
}

func (a *App) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	_, cmd := a.shell.Update(msg)
	return a, cmd
}

func (a *App) View() tea.View { return a.shell.View() }

func (a *App) Run() (err error) {
	defer func() { err = errors.Join(err, a.Close()) }()
	if _, err = tea.NewProgram(a, tea.WithContext(a.ctx)).Run(); err != nil {
		return err
	}
	if len(a.stdout) > 0 {
		_, err = a.output.Write(a.stdout)
	}
	return err
}

// Close stops the app's activity and releases its HTTP server.
func (a *App) Close() error {
	a.cancel()
	var err error
	if a.http != nil {
		err = a.http.Close()
	}
	if a.ownDB {
		err = errors.Join(err, a.db.Close())
	}
	return err
}

func (a *App) viewState(s core.State) presentation.ViewState {
	state := a.view
	state.Builder = a.builder.Snapshot()
	state.FocusID = panelOf(s)
	state.FilterActive = a.filterPanel != ""
	if a.editor != nil {
		state.InputCursor = a.editor.Cursor()
	}
	state.WizardEditing = a.engine.Mode(s) == modeWizardFilter
	if a.dialog != nil {
		state.Overlay = a.dialog.view(a.engine.Mode(s))
	}
	if a.catalog.Settings.Bool("ui.hints", true) {
		state.Hints = a.hints(s)
	} else {
		state.Hints = []string{}
	}
	return state
}

func (a *App) focus(s core.State) core.State {
	_, id := presentation.Project(a.viewState(s))
	f := s.ActiveFrame()
	f.FocusID = id
	return s.WithActiveFrame(f)
}

func panelOf(s core.State) string {
	id := s.Pages[s.ActivePage].FocusID
	// Focus IDs of a panel's descendants use its ID and a suffix.
	for _, panel := range []string{presentation.SchemaID, presentation.QueryID, presentation.ResultsID} {
		if id == panel || strings.HasPrefix(id, panel+"-") {
			return panel
		}
	}
	return presentation.SchemaID
}
