package main

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"ofam.dev/o-sqlite/subsystems/presentation"
	"ofam.dev/o-sqlite/subsystems/values"
	"ofam.dev/ochazuke/traits"
	"ofam.dev/ochazuke/ui"
)

func goSources(t *testing.T, includeTests bool) []string {
	t.Helper()
	var files []string
	err := filepath.WalkDir(".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := entry.Name()
		if entry.IsDir() {
			if path != "." && (strings.HasPrefix(name, ".") || name == "vendor") {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(name, ".go") && (includeTests || !strings.HasSuffix(name, "_test.go")) {
			files = append(files, path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func TestNoGodFiles(t *testing.T) {
	for _, path := range goSources(t, false) {
		source, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		lines := bytes.Count(source, []byte("\n"))
		if len(source) != 0 && source[len(source)-1] != '\n' {
			lines++
		}
		if lines >= 1_000 {
			t.Errorf("%s has %d lines; want fewer than 1,000", path, lines)
		}
	}
}

func TestDomainFilenames(t *testing.T) {
	for _, path := range goSources(t, true) {
		base := strings.ToLower(filepath.Base(path))
		for _, prefix := range []string{"wave", "sprint", "phase", "milestone"} {
			if strings.HasPrefix(base, prefix) {
				t.Errorf("%s must be named for its domain", path)
			}
		}
	}
}

func TestNoColourLiterals(t *testing.T) {
	hex := regexp.MustCompile(`(?i)#(?:[0-9a-f]{3,4}|[0-9a-f]{6}|[0-9a-f]{8})\b`)
	sgr := regexp.MustCompile(`(?:\x1b\[|\x{009b})[0-9;:%+.*#dvxs-]*m`)
	for _, path := range goSources(t, true) {
		area := subsystemOf(path)
		if area != "presentation" && area != "app" {
			continue
		}
		positions := token.NewFileSet()
		file, err := parser.ParseFile(positions, path, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(node ast.Node) bool {
			if literal, ok := node.(*ast.BasicLit); ok && literal.Kind == token.STRING {
				value, err := strconv.Unquote(literal.Value)
				if err != nil {
					t.Fatal(err)
				}
				if hex.MatchString(value) || sgr.MatchString(value) {
					t.Errorf("%s contains a colour literal", positions.Position(literal.Pos()))
				}
			}
			return true
		})
	}
}

func TestCollectionWidgetsDeclareTraits(t *testing.T) {
	base := presentation.ViewState{
		Schema: values.DatabaseSchema{Tables: []values.TableSchema{{
			Name: "users", Columns: []values.ColumnSchema{{Name: "id", Type: "INTEGER", PrimaryKey: true}},
		}}},
		Result: values.QueryResult{Columns: []string{"id"}, Rows: [][]any{{1}}},
	}
	base.FocusID = presentation.ResultsID
	base.FixedModal = true
	wizard := base
	wizard.Builder.Step = &values.WizardStep{
		ID: "tables", Title: "Tables", Prefix: values.PrefixTable, MultiSelect: true,
		Options: []values.OptionItem{{ID: "users", Label: "users", Selected: true}},
	}
	overlays := []presentation.OverlayState{
		{ID: "row-detail", Title: "Row inspector"},
		{ID: "raw-sql", Title: "Raw SQL", Editing: true, Multiline: true, Input: "SELECT id FROM users"},
		{ID: "theme", Title: "Theme", Options: []values.OptionItem{{ID: "default", Label: "Default"}}},
		{ID: "help", Title: "Bindings", Lines: []string{"j  Move down", "k  Move up"}},
		{ID: "palette", Title: "Commands", Editing: true, Options: []values.OptionItem{{ID: "query.run", Label: "Run query"}}},
		{ID: "export", Title: "Export format", Options: []values.OptionItem{{ID: "csv", Label: "CSV"}}},
	}
	cases := []struct {
		name  string
		state presentation.ViewState
	}{{"workbench", base}, {"wizard", wizard}}
	for _, overlay := range overlays {
		state := base
		state.Overlay = overlay
		cases = append(cases, struct {
			name  string
			state presentation.ViewState
		}{overlay.ID, state})
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root, focus := presentation.Project(tc.state)
			if target := root.ByID(focus); target == nil || !target.Focusable {
				t.Errorf("focus %q must target a focusable node", focus)
			}
			if tc.name != "workbench" {
				trap := ui.FocusTrap(&root)
				if trap == nil || trap.Kind != ui.KindOverlay || trap.ID != tc.name {
					t.Fatalf("expected %q overlay to trap focus, got %v", tc.name, trap)
				}
				if !ui.InFocusTrap(root, focus) || ui.InFocusTrap(root, presentation.ResultsID) {
					t.Errorf("focus %q must stay in the modal", focus)
				}
				for _, frame := range ui.ContextChain(root, focus, nil) {
					if frame.Scope == presentation.ResultsID {
						t.Errorf("modal inherited background scope %q", frame.Scope)
					}
				}
			}
			seen := map[string]int{}
			var visit func(ui.ViewNode)
			visit = func(node ui.ViewNode) {
				switch node.Kind {
				case ui.KindTree, ui.KindTable, ui.KindPicker:
					seen[node.Kind]++
					for _, trait := range []string{traits.TraitNav, traits.TraitScroll, traits.TraitFilter, traits.TraitSelect} {
						if !slices.Contains(node.Traits, trait) {
							t.Errorf("%s %q lacks %s", node.Kind, node.ID, trait)
						}
					}
				}
				for _, child := range node.Children {
					visit(child)
				}
			}
			visit(root)
			if seen[ui.KindTree] == 0 || seen[ui.KindTable] == 0 {
				t.Error("the workbench must project schema and results collections")
			}
			switch tc.name {
			case "wizard", "theme", "palette", "export":
				if seen[ui.KindPicker] == 0 && seen[ui.KindTable] < 2 {
					t.Error("the overlay must add a picker or table")
				}
			}
		})
	}
}
