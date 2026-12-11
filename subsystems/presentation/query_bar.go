package presentation

import (
	"ofam.dev/o-sqlite/subsystems/values"
	"ofam.dev/ochazuke/layout"
	"ofam.dev/ochazuke/traits"
	"ofam.dev/ochazuke/ui"
)

// ChipItems gives the visible chips in query order.
func ChipItems(state ViewState) []values.ClauseChip {
	matcher, _ := traits.CompileFilter(state.QueryFilter, traits.MatchSubstring, traits.FilterConfig{})
	var chips []values.ClauseChip
	for _, chip := range state.Builder.Chips {
		if matcher.MatchAny(chip.Label, chip.Kind, chip.Prefix+" "+chip.Label) {
			chips = append(chips, chip)
		}
	}
	return chips
}

func projectChips(node ui.ViewNode, state ViewState) ui.ViewNode {
	items := ChipItems(state)
	cursor := boundedCursor(state.ChipCursor, len(items))
	node.Scope = QueryID
	addTraits(&node, collectionTraits()...)
	if node.Filter == nil {
		node.Filter = &ui.FilterSpec{Prefix: "query chips"}
	}
	node.Facts = collectionFacts(cursor, len(items), state.QueryFilter)
	node.Focusable = len(items) == 0
	for i, chip := range items {
		active := i == cursor
		row := ui.ViewNode{
			ID: indexedID(node.ID+"-chip", i), Kind: ui.KindHStack, Focusable: active,
			Facts: map[string]any{"active": active, "selected": active, "chipID": chip.ID},
			Box:   layout.Constraints{FixedH: 1},
			Children: []ui.ViewNode{
				{Kind: ui.KindText, Props: map[string]any{"runs": []ui.InlineRun{
					{Kind: "badge", Text: chip.Prefix, Tone: "badge.accent"},
					{Text: "  " + singleLine(chip.Label)},
				}}},
			},
		}
		node.Children = append(node.Children, row)
	}
	if len(items) == 0 {
		label := "No query clauses yet"
		if state.QueryFilter != "" {
			label = "No matching clauses"
		}
		node.Children = append(node.Children, textNode(label, "muted"))
	}
	return node
}

func projectSQL(node ui.ViewNode, state ViewState) ui.ViewNode {
	addTraits(&node, traits.TraitScroll)
	preview, tone := state.Builder.PreviewSQL, "info"
	if preview == "" {
		preview, tone = "SQL preview appears here", "muted"
	}
	node.Children = append(node.Children, textNode(preview, tone))
	return node
}

func projectQueryHint(node ui.ViewNode, state ViewState) ui.ViewNode {
	note := "Add a table, column, or clause  ·  E Raw SQL"
	if state.Builder.Spec.RawSQL != "" {
		note = "Raw SQL  ·  E Edit"
	}
	if state.Builder.Step != nil {
		note = state.Builder.Input
	}
	node.Props["text"] = singleLine(note)
	return node
}
