package presentation

import (
	"fmt"
	"strconv"

	"ofam.dev/o-sqlite/subsystems/values"
	"ofam.dev/ochazuke/layout"
	"ofam.dev/ochazuke/traits"
	"ofam.dev/ochazuke/ui"
)

// ResultRows maps visible cursors to the original, unfiltered result rows.
func ResultRows(state ViewState) []int {
	matcher, _ := traits.CompileFilter(state.ResultFilter, traits.MatchSubstring, traits.FilterConfig{})
	var indices []int
	for i, row := range state.Result.Rows {
		if state.ResultFilter == "" {
			indices = append(indices, i)
			continue
		}
		for _, value := range row {
			if matcher.Match(values.CellText(value)) {
				indices = append(indices, i)
				break
			}
		}
	}
	return indices
}

func projectResultsPanel(panel ui.ViewNode, state ViewState) ui.ViewNode {
	result := state.Result
	panel.Badges = append(panel.Badges,
		ui.Badge{Text: resultCount(result), Tone: "badge.info"},
		ui.Badge{Text: elapsed(result), Tone: "muted"},
	)
	if state.ResultColumn > 0 && len(result.Columns) != 0 {
		offset := boundedCursor(state.ResultColumn, len(result.Columns))
		panel.Badges = append(panel.Badges, ui.Badge{
			Text: fmt.Sprintf("Col %d/%d", offset+1, len(result.Columns)), Tone: "badge.info",
		})
	}
	var note ui.ViewNode
	switch {
	case state.Running:
		note = textNode("Running query…", "info")
	case result.Error != "":
		note = textNode(result.Error, "error")
	case len(result.Columns) == 0 && result.SQL == "":
		note = textNode("Run a query to see results", "muted")
	case len(result.Rows) == 0:
		note = textNode("No rows returned", "muted")
	case len(ResultRows(state)) == 0:
		note = textNode("No matching rows", "muted")
	}
	if note.Kind != "" {
		note.Box = layout.Constraints{MaxH: 3}
		panel.Children = append([]ui.ViewNode{note}, panel.Children...)
	}
	return panel
}

func projectResults(node ui.ViewNode, state ViewState) ui.ViewNode {
	result := state.Result
	offset := boundedCursor(state.ResultColumn, len(result.Columns))
	columns := make([]map[string]any, 0, len(result.Columns)-offset)
	for i := offset; i < len(result.Columns); i++ {
		col := map[string]any{"key": strconv.Itoa(i), "title": singleLine(result.Columns[i])}
		if col["title"] == "" {
			col["title"] = fmt.Sprintf("Column %d", i+1)
		}
		columns = append(columns, col)
	}
	indices := ResultRows(state)
	rows := make([]ui.TableRowSpec, 0, len(indices))
	for _, index := range indices {
		row := result.Rows[index]
		cells := make([]any, len(columns))
		tones := make([]string, len(columns))
		for i := range columns {
			if offset+i >= len(row) {
				continue
			}
			value := row[offset+i]
			cells[i] = singleLine(values.CellText(value))
			if value == nil {
				tones[i] = "muted"
			}
		}
		rows = append(rows, ui.TableRowSpec{Cells: cells, CellTones: tones})
	}
	cursor := boundedCursor(state.ResultCursor, len(rows))
	node.Scope = ResultsID
	if node.Filter == nil {
		node.Filter = &ui.FilterSpec{Prefix: "results"}
	}
	node.Facts = collectionFacts(cursor, len(rows), state.ResultFilter)
	node.Facts["atLeft"] = offset == 0
	node.Facts["atRight"] = offset >= len(result.Columns)-1
	node.Props["columns"] = columns
	node.Props["rows"] = rows
	node.Props["selected"] = cursor
	node.Props["scrollKey"] = result.SQL + "\n" + state.ResultFilter
	node.Props["columnOffset"] = offset
	return node
}
