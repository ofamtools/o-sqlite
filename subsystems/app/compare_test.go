package app

import (
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"ofam.dev/o-sqlite/subsystems/catalog"
	"ofam.dev/o-sqlite/subsystems/presentation"
	"ofam.dev/o-sqlite/subsystems/sqlite"
	"ofam.dev/o-sqlite/subsystems/values"
	"ofam.dev/ochazuke/config"
)

func createCompareDB(t *testing.T, name string, statements ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	db, err := sqlite.Open(path, false)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, statement := range statements {
		if result := db.Execute(t.Context(), statement, 0); result.Error != "" {
			t.Fatalf("%s: %s", statement, result.Error)
		}
	}
	return path
}

func TestCompareWorkbenchNavigation(t *testing.T) {
	create := "CREATE TABLE apples (id INTEGER PRIMARY KEY, note TEXT)"
	createSecond := "CREATE TABLE pears (id INTEGER PRIMARY KEY)"
	left := createCompareDB(t, "left.db", create, createSecond, "INSERT INTO apples VALUES (1, 'left'), (2, 'before')")
	right := createCompareDB(t, "right.db", create, createSecond, "INSERT INTO apples VALUES (2, 'after'), (3, 'right')")
	cfg, err := catalog.LoadDefaults()
	if err != nil {
		t.Fatal(err)
	}
	var opened string
	a, err := NewCompare(t.Context(), left, right, sqlite.DiffOptions{Limit: 1}, cfg, Options{
		OpenURL: func(url string) error { opened = url; return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := a.Close(); err != nil {
			t.Error(err)
		}
	})
	a.engine.PrefixTimeout = 0
	drive(a, tea.WindowSizeMsg{Width: 130, Height: 35})
	if cmd := a.Init(); cmd != nil {
		drive(a, cmd())
	}
	comparison := &a.compare.view
	if comparison.Detail == nil || comparison.Detail.Name != "apples" || !comparison.Detail.Truncated {
		t.Fatalf("expected apples comparison with a capped sample: %+v", comparison.Detail)
	}
	if comparison.Detail.RowsOnlyLeft != 1 || comparison.Detail.RowsOnlyRight != 1 || comparison.Detail.RowsChanged != 1 {
		t.Fatalf("expected all diff kinds in totals: %+v", comparison.Detail)
	}
	if len(comparison.Report.Tables[0].SampleRows) != 0 || !comparison.Report.Tables[0].RowsCompared {
		t.Fatalf("expected assessed overview without retained samples: %+v", comparison.Report.Tables[0])
	}

	keys(a, "g", "d")
	assertOverlay(t, a, "compare-kind", "All differences")
	keys(a, "j", "enter")
	if comparison.Kind != values.DiffChanged || len(comparison.Detail.SampleRows) != 1 ||
		comparison.Detail.SampleRows[0].Kind != values.DiffChanged {
		t.Fatalf("expected fresh sample for changed rows, got %+v", comparison)
	}
	keys(a, "g", "l", "tab", "tab")
	if comparison.Layout != "unified" || panelOf(a.shell.State) != presentation.ResultsID {
		t.Fatalf("layout = %q, focus = %s", comparison.Layout, panelOf(a.shell.State))
	}
	for _, text := range []string{"Row diff", "before → after", "left.db", "right.db"} {
		if content := a.View().Content; !strings.Contains(content, text) {
			t.Fatalf("expected %q in comparison workbench: %s", text, content)
		}
	}

	keys(a, "shift+tab", "shift+tab", "/")
	write(a, "pears")
	keys(a, "enter", "enter")
	if comparison.Detail.Name != "pears" || !comparison.Detail.RowsCompared ||
		a.engine.Mode(a.shell.State) != cfg.Pages["compare"].Mode {
		t.Fatalf("table navigation or filter restore failed: %+v", comparison.Detail)
	}
	keys(a, "g", "w")
	if opened == "" {
		t.Fatal("comparison web workbench did not open")
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, opened+"/api/diff", nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("comparison API returned %s", response.Status)
	}
}

func TestCompareWorkbenchUsesLayoutSettingAndSummary(t *testing.T) {
	left := createCompareDB(t, "left.db", "CREATE TABLE t (x)")
	right := createCompareDB(t, "right.db", "CREATE TABLE t (x)", "INSERT INTO t VALUES (1)")
	cfg, err := catalog.LoadDefaults()
	if err != nil {
		t.Fatal(err)
	}
	cfg.Settings, err = config.LoadSettings([]byte(`{"compare.layout":"unified"}`), cfg.Settings.Merged())
	if err != nil {
		t.Fatal(err)
	}
	a, err := NewCompare(t.Context(), left, right, sqlite.DiffOptions{Summary: true}, cfg, Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })
	if a.Init() != nil || a.compare.view.Layout != "unified" || a.compare.view.Detail != nil {
		t.Fatalf("expected unified overview without a startup scan: %+v", a.compare.view)
	}
	keys(a, "enter")
	if detail := a.compare.view.Detail; detail == nil || !detail.RowsCompared || detail.RowsOnlyRight != 1 {
		t.Fatalf("expected explicit row drill-down from summary: %+v", detail)
	}
}

func TestCompareWorkbenchScrollsLongDDL(t *testing.T) {
	left := createCompareDB(t, "left.db", "CREATE TABLE t (note TEXT DEFAULT ('"+strings.Repeat("word ", 180)+"end_marker'))")
	right := createCompareDB(t, "right.db", "CREATE TABLE t (note TEXT)")
	cfg, err := catalog.LoadDefaults()
	if err != nil {
		t.Fatal(err)
	}
	a, err := NewCompare(t.Context(), left, right, sqlite.DiffOptions{Summary: true}, cfg, Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })
	drive(a, tea.WindowSizeMsg{Width: 84, Height: 20})
	keys(a, "tab", "j", "j")
	if panelOf(a.shell.State) != presentation.QueryID || strings.Contains(a.View().Content, "end_marker") {
		t.Fatal("expected a focused schema with the tail outside the viewport")
	}
	viewport := a.shell.State.Layout.Scrolls[presentation.QueryID]
	if viewport.MaxOff == 0 {
		t.Fatal("expected the long DDL to wrap beyond the pane")
	}
	for range viewport.MaxOff {
		keys(a, "ctrl+e")
	}
	if content := a.View().Content; !strings.Contains(content, "end_marker") {
		t.Fatalf("scroll could not reveal the complete DDL: %s", content)
	}
}
