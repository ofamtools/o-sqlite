package presentation

import (
	"slices"
	"strings"
	"testing"

	"ofam.dev/o-sqlite/subsystems/values"
	"ofam.dev/ochazuke/traits"
	"ofam.dev/ochazuke/ui"
)

func TestProjectPreservesCustomLayout(t *testing.T) {
	template := ui.ViewNode{
		Kind: ui.KindVStack,
		Children: []ui.ViewNode{
			{ID: "custom-picker", Kind: ui.KindPicker, Traits: []string{traits.TraitSearch}},
			{ID: "custom-tree", Kind: ui.KindTree},
			{ID: "custom-table", Kind: ui.KindTable, Focusable: true, Props: map[string]any{
				"source": "results-table", "rowToken": "fixture",
			}},
		},
	}
	projected, focus := Project(ViewState{Layout: &template, FocusID: ResultsID})
	if focus != "custom-table" {
		t.Errorf("focus = %q, want custom-table", focus)
	}
	required := []string{traits.TraitNav, traits.TraitScroll, traits.TraitFilter, traits.TraitSelect}
	for _, node := range projected.Children {
		for _, trait := range required {
			if !slices.Contains(node.Traits, trait) {
				t.Errorf("%s missing %q trait: %v", node.ID, trait, node.Traits)
			}
		}
	}
	if !slices.Contains(projected.Children[0].Traits, traits.TraitSearch) {
		t.Error("projection dropped a configured trait")
	}
	if projected.Children[2].Props["rowToken"] != "fixture" {
		t.Error("projection dropped a configured property")
	}
	if len(template.Children[0].Traits) != 1 || template.Children[2].Props["rows"] != nil {
		t.Error("projection mutated its template")
	}
}

func TestInspectorScrollsWithinOneProperty(t *testing.T) {
	const marker = "end of oversized SQLite value"
	state := ViewState{
		FixedModal: true,
		Result: values.QueryResult{
			Columns: []string{"description"},
			Rows:    [][]any{{strings.Repeat("description line\n", 99) + marker}},
		},
		Overlay: OverlayState{ID: "row-detail", Title: "Row detail"},
	}
	renderer := ui.NewRenderer(128)
	root, focus := Project(state)
	frame, solved := renderer.Render(root, ui.DefaultDarkTheme(), focus, 100, 26)
	if focus != "row-detail:0" || strings.Contains(frame.ANSI, marker) {
		t.Fatalf("initial viewport focused %q or unexpectedly shows end of value", focus)
	}
	offset := solved.Scrolls["row-detail-scroll"].MaxOff
	if offset <= 0 {
		t.Fatal("oversized property did not create a scroll viewport")
	}
	state.Overlay.ScrollOffset = &offset
	root, focus = Project(state)
	frame, solved = renderer.Render(root, ui.DefaultDarkTheme(), focus, 100, 26)
	if focus != "row-detail:0" || !strings.Contains(frame.ANSI, marker) {
		t.Fatalf("manual scroll focused %q or failed to show end of value", focus)
	}
	if got := solved.Scrolls["row-detail-scroll"].Offset; got != offset {
		t.Errorf("rendered offset = %d, want %d", got, offset)
	}
}
