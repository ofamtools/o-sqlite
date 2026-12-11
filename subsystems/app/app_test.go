package app

import (
	"bytes"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"ofam.dev/o-sqlite/subsystems/catalog"
	"ofam.dev/o-sqlite/subsystems/presentation"
	"ofam.dev/o-sqlite/subsystems/sqlite"
	"ofam.dev/o-sqlite/subsystems/values"
	"ofam.dev/ochazuke/config"
	"ofam.dev/ochazuke/core"
	"ofam.dev/ochazuke/ui"
)

func workbench(t *testing.T, overrides string) (*App, *string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "workbench.sqlite")
	write, err := sqlite.Open(path, false)
	if err != nil {
		t.Fatal(err)
	}
	script := []string{
		`CREATE TABLE users (id INTEGER PRIMARY KEY, email TEXT NOT NULL)`,
		`CREATE TABLE orders (id INTEGER PRIMARY KEY, user_id INTEGER REFERENCES users(id), total INTEGER)`,
		`INSERT INTO users VALUES (1, 'one@example.org'), (2, 'two@example.org'), (3, 'three@example.org')`,
		`INSERT INTO orders VALUES (1, 1, 20), (2, 1, 30), (3, 2, 40)`,
	}
	for _, sql := range script {
		if result := write.Execute(t.Context(), sql, 0); result.Error != "" {
			t.Fatalf("%s: %s", sql, result.Error)
		}
	}
	if err := write.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := sqlite.Open(path, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	cfg, err := catalog.LoadDefaults()
	if err != nil {
		t.Fatal(err)
	}
	if overrides != "" {
		cfg.Settings, err = config.LoadSettings([]byte(overrides), cfg.Settings.Merged())
		if err != nil {
			t.Fatal(err)
		}
	}
	var opened string
	model, err := New(t.Context(), db, cfg, Options{OpenURL: func(url string) error {
		opened = url
		return nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := model.Close(); err != nil {
			t.Error(err)
		}
	})
	model.engine.PrefixTimeout = 0
	drive(model, tea.WindowSizeMsg{Width: 110, Height: 32})
	return model, &opened
}

func drive(a *App, msg tea.Msg) {
	if msg == nil {
		return
	}
	if batch, ok := msg.(tea.BatchMsg); ok {
		for _, cmd := range batch {
			if cmd != nil {
				drive(a, cmd())
			}
		}
		return
	}
	_, cmd := a.Update(msg)
	if cmd != nil {
		drive(a, cmd())
	}
}

func keys(a *App, keys ...string) {
	for _, key := range keys {
		drive(a, core.KeyEvent{Key: key, Text: core.KeyText(key)})
	}
}

func write(a *App, text string) {
	for _, r := range text {
		drive(a, tea.KeyPressMsg{Code: r, Text: string(r)})
	}
}

func assertQuery(t *testing.T, a *App, fragment string, rows int) {
	t.Helper()
	result := a.view.Result
	if result.Error != "" || len(result.Rows) != rows || !strings.Contains(result.SQL, fragment) {
		t.Fatalf("query result %+v, want %q and %d rows", result, fragment, rows)
	}
}

func assertOverlay(t *testing.T, a *App, id, contains string) {
	t.Helper()
	view := a.View().Content
	s := a.shell.State
	focus := s.ActiveFrame().FocusID
	if len(s.Modals) != 1 || s.ActiveFrame().ID != id || !s.Layout.Trap.Holds(focus) ||
		s.Layout.Trap.Holds(presentation.SchemaID) || !strings.Contains(view, contains) {
		t.Fatalf("expected %q overlay with %q, frame %+v, focus %q, trap %+v, view:\n%s", id, contains, s.ActiveFrame(), focus, s.Layout.Trap, view)
	}
}

func TestWorkbenchWizardAndVimMotions(t *testing.T) {
	a, _ := workbench(t, "")
	keys(a, "G")
	if a.view.SchemaCursor <= 0 {
		t.Fatal("G did not reach the last schema entry")
	}
	keys(a, "g", "g", "down")
	if a.view.SchemaCursor != 1 {
		t.Fatalf("gg/down cursor = %d", a.view.SchemaCursor)
	}
	keys(a, "up", "j", "k")
	if a.view.SchemaCursor != 0 {
		t.Fatalf("up/j/k cursor = %d", a.view.SchemaCursor)
	}

	keys(a, "@")
	write(a, "users")
	keys(a, "space", "enter")
	assertQuery(t, a, `FROM "users"`, 3)
	if !strings.Contains(a.View().Content, "one@example.org") {
		t.Fatal("first user's row did not render")
	}

	keys(a, "/", "/")
	write(a, "join")
	keys(a, "enter")
	write(a, "orders")
	keys(a, "space", "enter")
	step := a.builder.Snapshot().Step
	if step == nil || len(step.Options) == 0 || !step.Options[0].Recommended {
		t.Fatalf("FK suggestions = %+v", step)
	}
	assertOverlay(t, a, wizardID, "Recommended")
	keys(a, "tab", "enter")
	assertQuery(t, a, `LEFT JOIN "orders"`, 4)

	keys(a, "#")
	write(a, "email")
	keys(a, "space")
	for range len("email") {
		keys(a, "backspace")
	}
	write(a, "total")
	keys(a, "space", "enter")
	assertQuery(t, a, `SELECT "users"."email", "orders"."total"`, 4)
	keys(a, "u")
	assertQuery(t, a, `SELECT *`, 4)
	keys(a, "ctrl+r")
	assertQuery(t, a, `SELECT "users"."email", "orders"."total"`, 4)

	keys(a, "tab")
	if got := panelOf(a.shell.State); got != presentation.QueryID {
		t.Fatalf("tab focus = %q", got)
	}
	keys(a, "tab")
	if got := panelOf(a.shell.State); got != presentation.ResultsID {
		t.Fatalf("tab focus = %q", got)
	}
	keys(a, "l")
	if a.view.ResultColumn != 1 {
		t.Fatalf("horizontal column = %d", a.view.ResultColumn)
	}
	keys(a, "h", "G")
	if a.view.ResultColumn != 0 || a.view.ResultCursor != 3 {
		t.Fatalf("result cursor = %d, column = %d", a.view.ResultCursor, a.view.ResultColumn)
	}
	keys(a, "g", "g", "j", "k", "down", "up")
	if a.view.ResultCursor != 0 {
		t.Fatalf("result motion cursor = %d", a.view.ResultCursor)
	}
	keys(a, "enter")
	assertOverlay(t, a, "row-detail", "one@example.org")
	keys(a, "j", "esc")
	if got := panelOf(a.shell.State); got != presentation.ResultsID {
		t.Fatalf("row inspector restore focus = %q", got)
	}

	keys(a, "g", "C")
	assertOverlay(t, a, "theme", "obsidian-indigo")
	keys(a, "g", "g", "enter")
	if a.view.Theme != "obsidian-indigo" || a.shell.Theme.Name != a.view.Theme {
		t.Fatalf("active theme = %q", a.view.Theme)
	}
	keys(a, "?")
	assertOverlay(t, a, "help", "Move down")
	if len(a.dialog.lines) != len(a.catalog.Bindings) {
		t.Fatalf("help lists %d of %d bindings", len(a.dialog.lines), len(a.catalog.Bindings))
	}
	keys(a, "esc", "F")
	write(a, "two@example")
	keys(a, "enter")
	if got := len(presentation.ResultRows(a.viewState(a.shell.State))); got != 1 {
		t.Fatalf("filtered rows = %d", got)
	}
	keys(a, "/", "esc")
	if a.view.ResultFilter == "" {
		t.Fatal("canceling a keyword wizard cleared the result filter")
	}
	keys(a, "esc")
	if a.view.ResultFilter != "" {
		t.Fatal("Escape did not clear the result filter")
	}
}

func TestWorkbenchWebAndExport(t *testing.T) {
	a, opened := workbench(t, "")
	keys(a, "g", "w")
	url := a.view.WebURL
	if url == "" || *opened != url || !strings.Contains(a.View().Content, url) {
		t.Fatalf("web URL = %q, opened = %q, status = %q", url, *opened, a.view.Status)
	}
	client := http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	_, err = io.Copy(io.Discard, resp.Body)
	if closeErr := resp.Body.Close(); err != nil || closeErr != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("HTTP %s, read = %v, close = %v", resp.Status, err, closeErr)
	}
	keys(a, "g", "w")
	if a.view.WebURL != "" || a.http != nil {
		t.Fatal("Web UI remained active")
	}
	if resp, err := client.Get(url); err == nil {
		resp.Body.Close()
		t.Fatal("web listener still answered after toggle")
	}

	keys(a, "@")
	write(a, "users")
	keys(a, "enter", "e")
	assertOverlay(t, a, "export", "Markdown")
	keys(a, "enter")
	assertOverlay(t, a, "export-path", "File path")
	path := filepath.Join(t.TempDir(), "rows.csv")
	drive(a, tea.PasteMsg{Content: path})
	keys(a, "enter")
	data, err := os.ReadFile(path)
	if err != nil || !bytes.Contains(data, []byte("one@example.org")) {
		t.Fatalf("CSV file %q: %v", data, err)
	}
}

func TestWorkbenchSettingsAndSupersededResult(t *testing.T) {
	a, _ := workbench(t, `{"query.autoRun":false,"keys.aliases":false,"modal.fixedSize":false,"ui.style":"plain","ui.hints":false,"focus.color":"violet"}`)
	if theme := a.shell.Theme; theme.Tones["panel.focus.bg"] != (ui.ToneStyle{}) || theme.Tones["panel.unfocused"] != (ui.ToneStyle{}) {
		t.Fatal("plain style retained workbench panel tones")
	}
	keys(a, "down")
	if a.view.SchemaCursor != 0 {
		t.Fatal("arrow alias fired with keys.aliases disabled")
	}
	node, _ := presentation.Project(a.viewState(a.shell.State))
	if hints := node.ByID("hints"); hints != nil && hints.Props["text"] != "" {
		t.Fatal("footer hints remained with ui.hints disabled")
	}
	keys(a, "@")
	node, _ = presentation.Project(a.viewState(a.shell.State))
	if modal := node.ByID(wizardID); modal == nil || modal.Props["widthPct"] != nil || modal.Props["heightPct"] != nil {
		t.Fatal("fixed modal dimensions applied with modal.fixedSize disabled")
	}
	write(a, "users")
	keys(a, "enter")
	if a.view.Result.SQL != "" || a.view.Running {
		t.Fatal("builder edit ran with query.autoRun disabled")
	}
	keys(a, "r")
	assertQuery(t, a, `FROM "users"`, 3)
	stale := a.queryID
	keys(a, "C")
	drive(a, core.EffectResultEvent{Command: queryFinished, Value: queryResponse{id: stale, result: values.QueryResult{SQL: "stale"}}})
	if a.view.Result.SQL != "" || a.view.Running {
		t.Fatal("superseded query repopulated results")
	}
}

func TestWorkbenchRawPaletteAndLongProperty(t *testing.T) {
	a, _ := workbench(t, "")
	keys(a, "E")
	assertOverlay(t, a, "raw-sql", "SELECT")
	drive(a, tea.PasteMsg{Content: "SELECT '" + strings.Repeat("line\n", 30) + "value tail' AS body"})
	keys(a, "ctrl+enter")
	assertQuery(t, a, "AS body", 1)
	keys(a, "tab", "tab", "g", "i")
	assertOverlay(t, a, "row-detail", "body")
	viewport := a.shell.State.Layout.Scrolls["row-detail-scroll"]
	if viewport.ContentH <= viewport.ViewH {
		t.Fatalf("long property did not reach scrolling viewport: %+v", viewport)
	}
	start := viewport.Offset
	for range 30 {
		keys(a, "ctrl+e")
	}
	if got := a.shell.State.Layout.Scrolls["row-detail-scroll"].Offset; got <= start {
		t.Fatalf("read viewport did not scroll: %d", got)
	}
	if !strings.Contains(a.View().Content, "value tail") {
		t.Fatal("scrolling did not reveal the end of the property")
	}
	keys(a, "ctrl+y", "esc", ":")
	assertOverlay(t, a, "palette", "Command palette")
	write(a, "query.clear")
	keys(a, "enter")
	if a.view.Result.SQL != "" {
		t.Fatal("palette did not dispatch clear")
	}
}
