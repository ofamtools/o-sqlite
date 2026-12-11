package presentation

import (
	"strconv"
	"strings"

	"ofam.dev/o-sqlite/subsystems/values"
	"ofam.dev/ochazuke/traits"
	"ofam.dev/ochazuke/ui"
)

// SchemaItem identifies a visible schema row. Table and Column are the
// original SQLite identifiers, including when the labels use display escapes.
type SchemaItem struct {
	ID         string
	Kind       string
	Table      string
	Column     string
	Expandable bool
	Expanded   bool
}

type schemaBranch struct {
	item     SchemaItem
	node     ui.TreeNode
	children []schemaBranch
}

// SchemaItems gives the same preorder used by the tree's cursor.
func SchemaItems(state ViewState) []SchemaItem {
	_, items := schemaTree(state)
	return items
}

func projectSchema(node ui.ViewNode, state ViewState) ui.ViewNode {
	tree, items := schemaTree(state)
	cursor := boundedCursor(state.SchemaCursor, len(items))
	node.Scope = SchemaID
	addTraits(&node, traits.TraitFold)
	if node.Filter == nil {
		node.Filter = &ui.FilterSpec{Prefix: "schema"}
	}
	node.Props["nodes"] = tree
	node.Props["selected"] = cursor
	node.Props["scrollKey"] = state.Schema.Path + " " + state.SchemaFilter
	node.Facts = collectionFacts(cursor, len(items), state.SchemaFilter)
	if len(items) != 0 {
		node.Facts["expandable"] = items[cursor].Expandable
		node.Facts["expanded"] = items[cursor].Expanded
		node.Facts["kind"] = items[cursor].Kind
	}
	return node
}

func schemaTree(state ViewState) ([]ui.TreeNode, []SchemaItem) {
	schema := state.Schema
	foreignKeys := make(map[values.ColumnRef][]string)
	for _, foreignKey := range schema.ForeignKeys {
		ref := columnKey(foreignKey.FromTable, foreignKey.FromColumn)
		foreignKeys[ref] = append(foreignKeys[ref], foreignKey.ToTable+"."+foreignKey.ToColumn)
	}
	groups := []schemaBranch{
		schemaGroup("tables", "Tables", tableBranches(schema.Tables, "table", "▦", foreignKeys)),
		schemaGroup("views", "Views", tableBranches(schema.Views, "view", "◫", foreignKeys)),
		schemaGroup("indexes", "Indexes", indexBranches(schema.Indexes)),
	}
	matcher, _ := traits.CompileFilter(state.SchemaFilter, traits.MatchSubstring, traits.FilterConfig{})
	tree, items := visibleBranches(groups, state.SchemaExpanded, matcher, state.SchemaFilter != "", false)
	return tree, items
}

func columnKey(table, column string) values.ColumnRef {
	return values.ColumnRef{Table: values.IdentifierKey(table), Column: values.IdentifierKey(column)}
}

func schemaGroup(id, label string, children []schemaBranch) schemaBranch {
	return schemaBranch{
		item: SchemaItem{ID: id, Kind: "group"},
		node: ui.TreeNode{
			Label: label, Tone: "title", Badge: strconv.Itoa(len(children)),
		},
		children: children,
	}
}

func tableBranches(tables []values.TableSchema, kind, icon string, foreignKeys map[values.ColumnRef][]string) []schemaBranch {
	branches := make([]schemaBranch, 0, len(tables))
	for _, table := range tables {
		branch := schemaBranch{
			item: SchemaItem{ID: kind + ":" + values.QuoteIdentifier(table.Name), Kind: kind, Table: table.Name},
			node: ui.TreeNode{Label: singleLine(table.Name), Icon: icon, IconTone: "accent"},
		}
		if table.RowCount >= 0 {
			branch.node.Badge = strconv.FormatInt(table.RowCount, 10)
		}
		for _, column := range table.Columns {
			child := schemaBranch{
				item: SchemaItem{
					ID:   "column:" + values.QuoteIdentifier(table.Name) + "." + values.QuoteIdentifier(column.Name),
					Kind: "column", Table: table.Name, Column: column.Name,
				},
				node: ui.TreeNode{Label: singleLine(column.Name)},
			}
			child.node.LabelRuns = []ui.InlineRun{{Text: child.node.Label}}
			if column.PrimaryKey {
				child.node.LabelRuns = appendBadge(child.node.LabelRuns, "PK", "badge.warning")
			}
			if references := foreignKeys[columnKey(table.Name, column.Name)]; len(references) != 0 {
				child.node.LabelRuns = appendBadge(child.node.LabelRuns, "FK", "badge.info")
				child.node.Meta = []ui.TreeMeta{{Text: "→ " + singleLine(strings.Join(references, ", ")), Tone: "muted"}}
			}
			if column.Type != "" {
				child.node.LabelRuns = appendBadge(child.node.LabelRuns, singleLine(column.Type), "muted")
			}
			branch.children = append(branch.children, child)
		}
		branches = append(branches, branch)
	}
	return branches
}

func appendBadge(runs []ui.InlineRun, label, tone string) []ui.InlineRun {
	return append(runs, ui.InlineRun{Text: " "}, ui.InlineRun{Kind: "badge", Text: label, Tone: tone})
}

func indexBranches(indexes []values.IndexSchema) []schemaBranch {
	branches := make([]schemaBranch, 0, len(indexes))
	for _, index := range indexes {
		node := ui.TreeNode{Label: singleLine(index.Name), Icon: "≋", IconTone: "info"}
		node.Meta = []ui.TreeMeta{{Text: singleLine(index.Table + " (" + strings.Join(index.Columns, ", ") + ")"), Tone: "muted"}}
		if index.Unique {
			node.Badges = []ui.Badge{{Text: "UNIQUE", Tone: "badge.info"}}
		}
		branches = append(branches, schemaBranch{
			item: SchemaItem{ID: "index:" + values.QuoteIdentifier(index.Name), Kind: "index", Table: index.Table},
			node: node,
		})
	}
	return branches
}

func visibleBranches(branches []schemaBranch, expanded map[string]bool, matcher traits.Matcher, filtering, ancestorMatch bool) ([]ui.TreeNode, []SchemaItem) {
	var nodes []ui.TreeNode
	var items []SchemaItem
	for _, branch := range branches {
		node, item := branch.node, branch.item
		selfMatches := filtering && matchesSchema(branch, matcher)
		show := !filtering || selfMatches || ancestorMatch
		children, descendants := visibleBranches(branch.children, expanded, matcher, filtering, selfMatches || ancestorMatch)
		if !show && len(children) == 0 {
			continue
		}
		open, set := expanded[item.ID]
		if !set {
			open = item.Kind == "group"
		}
		if filtering && len(children) != 0 {
			open = true
		}
		node.Children, node.Expanded = children, &open
		item.Expandable = len(children) != 0
		item.Expanded = item.Expandable && open
		nodes = append(nodes, node)
		items = append(items, item)
		if open {
			items = append(items, descendants...)
		}
	}
	return nodes, items
}

func matchesSchema(branch schemaBranch, matcher traits.Matcher) bool {
	if matcher.MatchAny(branch.node.Label, branch.item.Kind, branch.node.Badge) {
		return true
	}
	if branch.item.Column != "" && matcher.Match(branch.item.Table+"."+branch.item.Column) {
		return true
	}
	for _, run := range branch.node.LabelRuns {
		if matcher.Match(run.Text) {
			return true
		}
	}
	for _, badge := range branch.node.Badges {
		if matcher.Match(badge.Text) {
			return true
		}
	}
	for _, meta := range branch.node.Meta {
		if matcher.Match(meta.Text) {
			return true
		}
	}
	return false
}
