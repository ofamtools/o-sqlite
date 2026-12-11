package presentation

import (
	"fmt"
	"maps"
	"strconv"
	"strings"

	"ofam.dev/o-sqlite/subsystems/values"
	"ofam.dev/ochazuke/layout"
	"ofam.dev/ochazuke/traits"
	"ofam.dev/ochazuke/ui"
)

// OverlayState supplies content to the same modal container used by the
// wizard. Cursor selects an option, help line, or inspector property.
type OverlayState struct {
	ID          string
	Title       string
	Input       string
	Placeholder string
	Hint        string
	Editing     bool
	Multiline   bool
	Cursor      int
	InputCursor int
	Options     []values.OptionItem
	Lines       []string
	// ScrollOffset is a manual vertical offset in rendered lines. A nil
	// offset lets Ochazuke follow the focused row.
	ScrollOffset *int
}

func projectOverlay(state ViewState) (ui.ViewNode, string) {
	modal := workbench.Modal
	modal.Props = maps.Clone(modal.Props)
	modal.Facts = maps.Clone(modal.Facts)
	if state.FixedModal {
		maps.Copy(modal.Props, workbench.FixedModal)
	}
	if step := state.Builder.Step; step != nil {
		return projectWizard(modal, state, *step)
	}

	overlay := state.Overlay
	if overlay.ID == "" {
		return ui.ViewNode{}, ""
	}
	modal.ID, modal.Scope, modal.Title = overlay.ID, overlay.ID, overlay.Title
	focus := modal.ID
	if overlay.ID == "row-detail" {
		modal.Children, focus = inspectorRows(state)
	}
	if overlay.Lines != nil {
		modal.Children, focus = overlayLines(overlay)
	}
	if overlay.Options != nil {
		node := optionsTable("overlay-options", overlay.Options, overlay.Cursor, false, false)
		modal.Children = append(modal.Children, node)
		focus = node.ID
		if len(overlay.Options) == 0 {
			modal.Children = append(modal.Children, textNode("No matching options", "muted"))
		}
	}
	if overlay.Editing {
		// Input stays above choice rows in palettes and expands to the modal's
		// available height in the raw SQL editor.
		node := input("overlay-input", "", overlay.Input, overlay.Placeholder, overlay.InputCursor, overlay.Multiline)
		modal.Children = append([]ui.ViewNode{node}, modal.Children...)
		focus = node.ID
	}
	if overlay.Hint != "" {
		modal.Children = append(modal.Children, textNode(overlay.Hint, "muted"))
	}
	return modal, focus
}

func projectWizard(modal ui.ViewNode, state ViewState, step values.WizardStep) (ui.ViewNode, string) {
	modal.ID, modal.Scope = "wizard", "wizard"
	modal.Title = singleLine(step.Title)
	maps.Copy(modal.Facts, collectionFacts(step.Cursor, len(step.Options), step.Filter))
	modal.Facts["multiSelect"] = step.MultiSelect
	modal.Facts["allowFreeText"] = step.AllowFreeText
	modal.Facts["filtering"] = state.WizardEditing
	if step.MultiSelect {
		modal.Badges = []ui.Badge{{Text: fmt.Sprintf("%d selected", len(step.SelectedIDs)), Tone: "badge.info"}}
	}
	if len(state.Builder.Trail) != 0 {
		trail := string(state.Builder.ActivePrefix) + " " + strings.Join(state.Builder.Trail, " › ")
		crumbs := textNode(trail, "accent")
		crumbs.Box.MaxH = 2
		modal.Children = append(modal.Children, crumbs)
	}
	placeholder := "Type to filter"
	if step.AllowFreeText {
		placeholder = "Type a value or filter the suggestions"
	}
	inputNode := input("wizard-input", "Filter", step.Filter, placeholder, state.InputCursor, false)
	modal.Children = append(modal.Children, inputNode)
	hintKeys := state.HintKeys && !state.WizardEditing && !step.AllowFreeText
	options := optionsTable("wizard-options", step.Options, step.Cursor, step.MultiSelect, hintKeys)
	modal.Children = append(modal.Children, options)
	if len(step.Options) == 0 {
		label := "No matching options"
		if step.AllowFreeText {
			label = "Enter accepts the typed value"
		}
		modal.Children = append(modal.Children, textNode(label, "muted"))
	}
	focus := options.ID
	if state.WizardEditing || (step.AllowFreeText && len(step.Options) == 0) {
		focus = inputNode.ID
	}
	hints := []string{"Enter Commit"}
	if step.MultiSelect {
		key := "Space"
		if step.AllowFreeText {
			key = "Tab"
		}
		hints = append(hints, key+" Toggle")
	}
	hints = append(hints, "Esc Back", "↑/↓ Move")
	if !state.WizardEditing {
		hints = append(hints, "/ Filter")
	}
	if jumpKeys := min(9, len(step.Options)); hintKeys && jumpKeys != 0 {
		keys := "1"
		if jumpKeys > 1 {
			keys += "–" + strconv.Itoa(jumpKeys)
		}
		hints = append(hints, keys+" Jump")
	}
	note := step.Prompt
	if len(step.Options) != 0 {
		option := step.Options[boundedCursor(step.Cursor, len(step.Options))]
		if option.Recommended && option.Detail != "" {
			note = option.Label + " · " + option.Detail
		}
	}
	if note != "" {
		context := textNode(note, "muted")
		context.Box.MaxH = 1
		modal.Children = append(modal.Children, context)
	}
	keys := textNode(strings.Join(hints, "   "), "key")
	keys.Box.MaxH = 2
	modal.Children = append(modal.Children, keys)
	return modal, focus
}

func optionsTable(id string, items []values.OptionItem, cursor int, multi, hintKeys bool) ui.ViewNode {
	columns := []map[string]any{{"title": "Option"}, {"title": "Badge"}, {"title": "Details"}}
	prefix := make([]map[string]any, 0, 2)
	if hintKeys {
		prefix = append(prefix, map[string]any{"title": "Key", "width": 3})
	}
	if multi {
		prefix = append(prefix, map[string]any{"title": "", "width": 3})
	}
	columns = append(prefix, columns...)

	rows := make([]ui.TableRowSpec, 0, len(items))
	for i, option := range items {
		var row ui.TableRowSpec
		if hintKeys {
			label := ""
			if i < 9 {
				label = strconv.Itoa(i + 1)
			}
			row.Cells = append(row.Cells, label)
			row.CellTones = append(row.CellTones, "hint.label")
		}
		if multi {
			check, tone := "[ ]", "muted"
			if option.Selected {
				check, tone = "[x]", "success"
			}
			row.Cells = append(row.Cells, check)
			row.CellTones = append(row.CellTones, tone)
		}
		badge, tone := option.Badge, "info"
		if option.Recommended {
			badge = "Recommended"
			if option.Badge != "" && option.Badge != "Recommended" {
				badge = option.Badge + " · " + badge
			}
			tone = "badge.success"
		}
		detail := option.Detail
		if option.Group != "" {
			detail = option.Group
			if option.Detail != "" {
				detail += " · " + option.Detail
			}
		}
		row.Cells = append(row.Cells, singleLine(option.Label), singleLine(badge), singleLine(detail))
		row.CellTones = append(row.CellTones, "text", tone, "muted")
		rows = append(rows, row)
	}
	return ui.ViewNode{
		ID: id, Kind: ui.KindTable, Focusable: true, Traits: collectionTraits(),
		Box:   layout.Constraints{Flex: 1, MinH: 3},
		Props: map[string]any{"columns": columns, "rows": rows, "selected": boundedCursor(cursor, len(rows))},
	}
}

func inspectorRows(state ViewState) ([]ui.ViewNode, string) {
	indices := ResultRows(state)
	if len(indices) == 0 {
		return []ui.ViewNode{textNode("No row selected", "muted")}, state.Overlay.ID
	}
	index := indices[boundedCursor(state.ResultCursor, len(indices))]
	cells := state.Result.Rows[index]
	rows := make([]ui.ViewNode, 0, len(state.Result.Columns))
	for i, name := range state.Result.Columns {
		label := textNode(name, "muted")
		label.Box = layout.Constraints{Flex: 1}
		data := ""
		if i < len(cells) {
			data = values.CellText(cells[i])
		}
		value := textNode(data, "text")
		value.Box = layout.Constraints{Flex: 3}
		row := ui.ViewNode{
			ID: indexedID(state.Overlay.ID, i), Kind: ui.KindHStack, Gap: 2, Focusable: true,
			Children: []ui.ViewNode{label, value},
		}
		rows = append(rows, row)
	}
	return overlayScroll(state.Overlay, rows)
}

func overlayLines(state OverlayState) ([]ui.ViewNode, string) {
	rows := make([]ui.ViewNode, 0, len(state.Lines))
	for i, line := range state.Lines {
		rows = append(rows, ui.ViewNode{
			ID: indexedID(state.ID, i), Kind: ui.KindHStack, Focusable: true,
			Children: []ui.ViewNode{textNode(line, "text")},
		})
	}
	return overlayScroll(state, rows)
}

func overlayScroll(state OverlayState, rows []ui.ViewNode) ([]ui.ViewNode, string) {
	if len(rows) == 0 {
		return []ui.ViewNode{textNode("Empty", "muted")}, state.ID
	}
	active := rows[boundedCursor(state.Cursor, len(rows))].ID
	scroll := ui.ViewNode{
		Kind: ui.KindScroll, ID: state.ID + "-scroll", Box: layout.Constraints{Flex: 1, MinH: 1},
		Traits: []string{traits.TraitScroll}, Children: rows,
	}
	if state.ScrollOffset != nil {
		scroll.Props = map[string]any{"offset": *state.ScrollOffset}
	}
	return []ui.ViewNode{scroll}, active
}
