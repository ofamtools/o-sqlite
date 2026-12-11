package presentation

import (
	"slices"
	"testing"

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
