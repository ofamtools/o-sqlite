// Package presentation projects workbench values into Ochazuke ViewNodes.
package presentation

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"ofam.dev/o-sqlite/subsystems/values"
	"ofam.dev/ochazuke/layout"
	"ofam.dev/ochazuke/traits"
	"ofam.dev/ochazuke/ui"
)

const (
	SchemaID  = "schema"
	QueryID   = "query"
	ResultsID = "results"
)

// ViewState is the complete, detached input to the workbench presenter.
// Cursors index the currently visible items for their respective panel.
type ViewState struct {
	Schema         values.DatabaseSchema
	Builder        values.BuilderSnapshot
	Result         values.QueryResult
	FocusID        string
	Theme          string
	WebURL         string
	Status         string
	Hints          []string
	ReadOnly       bool
	Running        bool
	FixedModal     bool
	HintKeys       bool
	SchemaExpanded map[string]bool
	SchemaCursor   int
	ChipCursor     int
	QueryOffset    *int
	ResultCursor   int
	ResultColumn   int
	SchemaFilter   string
	QueryFilter    string
	ResultFilter   string
	FilterActive   bool
	InputCursor    int
	WizardEditing  bool
	Overlay        OverlayState
	Compare        *CompareState

	// Layout uses the same ViewNode data for built-in and supplied surfaces.
	// A nil Layout uses the workbench definition.
	Layout *ui.ViewNode
}

//go:embed layout.json
var layoutData []byte

type layoutTemplates struct {
	Page       ui.ViewNode
	Modal      ui.ViewNode
	FixedModal map[string]any
	Hints      []string
}

var workbench = func() layoutTemplates {
	var templates layoutTemplates
	if err := json.Unmarshal(layoutData, &templates); err != nil {
		panic("presentation layout: " + err.Error())
	}
	return templates
}()

// Project builds the workbench tree and identifies the focus target within it.
func Project(state ViewState) (ui.ViewNode, string) {
	template := workbench.Page
	if state.Layout != nil {
		template = *state.Layout
	}
	root := projectPage(template, state)
	if overlay, target := projectOverlay(state); overlay.ID != "" {
		root.Children = append(root.Children, overlay)
		return root, target
	}
	return root, pageFocus(root, state)
}

func pageFocus(root ui.ViewNode, state ViewState) string {
	nodes := ui.Focusables(root, nil)
	for _, candidate := range nodes {
		if candidate.ID == state.FocusID && !state.FilterActive {
			return candidate.ID
		}
		node := root.ByID(candidate.ID)
		if (node.Facts["filtering"] == true) != state.FilterActive {
			continue
		}
		for _, ancestor := range root.Ancestors(candidate.ID) {
			if ancestor.Scope == state.FocusID {
				return candidate.ID
			}
		}
	}
	if len(nodes) > 0 {
		return nodes[0].ID
	}
	return root.ID
}

// Each source supplies domain content to a configured ViewNode. Node IDs
// identify layout instances and are independent of the source they display.
var sources = map[string]func(ui.ViewNode, ViewState) ui.ViewNode{
	"status": func(node ui.ViewNode, state ViewState) ui.ViewNode {
		node.Props["runs"] = statusRuns(state)
		return node
	},
	"hints": func(node ui.ViewNode, state ViewState) ui.ViewNode {
		hints := state.Hints
		if hints == nil {
			hints = workbench.Hints
		}
		if len(hints) == 0 {
			return ui.ViewNode{}
		}
		node.Props["text"] = singleLine(strings.Join(hints, "   "))
		return node
	},
	"schema-panel": func(node ui.ViewNode, state ViewState) ui.ViewNode {
		return withFilter(node, SchemaID, state.SchemaFilter, state)
	},
	"schema-tree": projectSchema,
	"query-panel": func(node ui.ViewNode, state ViewState) ui.ViewNode {
		return withFilter(node, QueryID, state.QueryFilter, state)
	},
	"query-chips": projectChips,
	"sql-preview": projectSQL,
	"query-hint":  projectQueryHint,
	"results-panel": func(node ui.ViewNode, state ViewState) ui.ViewNode {
		return withFilter(projectResultsPanel(node, state), ResultsID, state.ResultFilter, state)
	},
	"results-table":  projectResults,
	"compare-status": projectCompareStatus,
	"compare-rail":   projectCompareRail,
	"compare-schema": projectCompareSchema,
	"compare-results-panel": func(node ui.ViewNode, state ViewState) ui.ViewNode {
		return withFilter(projectCompareResultsPanel(node, state), ResultsID, state.ResultFilter, state)
	},
	"compare-rows": projectCompareRows,
}

func projectPage(node ui.ViewNode, state ViewState) ui.ViewNode {
	children := make([]ui.ViewNode, 0, len(node.Children))
	for _, child := range node.Children {
		if projected := projectPage(child, state); projected.Kind != "" {
			children = append(children, projected)
		}
	}
	node.Children = children
	node.Props = maps.Clone(node.Props)
	node.Facts = maps.Clone(node.Facts)
	node.Badges = slices.Clone(node.Badges)
	node.Traits = slices.Clone(node.Traits)
	source, _ := node.Props["source"].(string)
	if project := sources[source]; project != nil {
		node = project(node, state)
	}
	if ui.IsCollectionKind(node.Kind) {
		addTraits(&node, collectionTraits()...)
	}
	return node
}

func statusRuns(state ViewState) []ui.InlineRun {
	name := state.Schema.Path
	if name != "" {
		name = filepath.Base(name)
	}
	mode, tone := "READ-WRITE", "badge.warning"
	if state.ReadOnly {
		mode, tone = "READ-ONLY", "badge.info"
	}
	runs := []ui.InlineRun{
		{Kind: "badge", Text: "o-sqlite", Tone: "badge.accent"},
		{Text: "  " + singleLine(name) + "  ", Tone: "title"},
		{Kind: "badge", Text: mode, Tone: tone},
		{Text: "  " + singleLine(state.Theme) + "  ", Tone: "muted"},
		{Text: resultCount(state.Result) + "  ·  " + elapsed(state.Result), Tone: "info"},
	}
	if state.WebURL != "" {
		runs = append(runs, ui.InlineRun{Text: "  "}, ui.InlineRun{
			Kind: "link", Text: singleLine(state.WebURL), Href: state.WebURL, Tone: "accent",
		})
	}
	if state.Status != "" {
		runs = append(runs, ui.InlineRun{Text: "  ·  " + singleLine(state.Status), Tone: "accent"})
	}
	return runs
}

func withFilter(node ui.ViewNode, region, query string, state ViewState) ui.ViewNode {
	if state.FilterActive && region == state.FocusID {
		filter := input(filterID(node.ID), "Filter", query, "Type to narrow", state.InputCursor, false)
		filter.Scope = region
		filter.Traits = []string{traits.TraitFilter}
		filter.Facts = map[string]any{"filtering": true, "hasFilter": query != "", "queryEmpty": query == ""}
		node.Children = append([]ui.ViewNode{filter}, node.Children...)
	} else if query != "" {
		node.Badges = append(node.Badges, ui.Badge{Text: "Filter: " + singleLine(query), Tone: "badge.filter"})
	}
	return node
}

func filterID(region string) string { return strings.TrimSuffix(region, "-panel") + "-filter" }

func input(id, title, value, placeholder string, cursor int, multiline bool) ui.ViewNode {
	height := layout.Constraints{FixedH: 1}
	if multiline {
		height = layout.Constraints{Flex: 1, MinH: 3}
	}
	return ui.ViewNode{
		ID: id, Kind: ui.KindInput, Title: title, Focusable: true, Box: height,
		Props: map[string]any{
			"value": displayText(value), "cursor": displayCursor(value, cursor),
			"placeholder": placeholder, "multiline": multiline,
		},
	}
}

func displayCursor(value string, cursor int) int {
	runes := []rune(value)
	prefix := runes[:min(max(cursor, 0), len(runes))]
	return len([]rune(displayText(string(prefix))))
}

func textNode(text, tone string) ui.ViewNode {
	return ui.ViewNode{Kind: ui.KindText, Tone: tone, Props: map[string]any{"text": displayText(text)}}
}

func collectionTraits() []string {
	return []string{traits.TraitNav, traits.TraitScroll, traits.TraitFilter, traits.TraitSelect}
}

func addTraits(node *ui.ViewNode, required ...string) {
	for _, trait := range required {
		if !slices.Contains(node.Traits, trait) {
			node.Traits = append(node.Traits, trait)
		}
	}
}

func collectionFacts(cursor, count int, query string) map[string]any {
	return map[string]any{
		"atTop": cursor <= 0, "atBottom": cursor >= count-1, "empty": count == 0,
		"hasFilter": query != "", "queryEmpty": query == "", "count": count,
	}
}

func boundedCursor(cursor, count int) int {
	return min(max(cursor, 0), max(0, count-1))
}

func indexedID(id string, index int) string {
	return id + ":" + strconv.Itoa(index)
}

func singleLine(s string) string {
	return strings.ReplaceAll(displayText(s), "\n", " ↵ ")
}

// displayText gives control bytes a visible representation while preserving
// line breaks for the SQL preview and the inspector.
func displayText(s string) string {
	var out strings.Builder
	for _, r := range s {
		if unicode.IsControl(r) && r != '\n' {
			quoted := strconv.QuoteRune(r)
			out.WriteString(quoted[1 : len(quoted)-1])
		} else {
			out.WriteRune(r)
		}
	}
	return out.String()
}

func resultCount(result values.QueryResult) string {
	count := max(result.TotalRows, len(result.Rows))
	if result.Truncated {
		return fmt.Sprintf("%d+ rows", count)
	}
	if count == 1 {
		return "1 row"
	}
	return fmt.Sprintf("%d rows", count)
}

func elapsed(result values.QueryResult) string {
	return fmt.Sprintf("%.1f ms", result.ElapsedMs)
}
