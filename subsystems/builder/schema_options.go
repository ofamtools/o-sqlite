package builder

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"ofam.dev/o-sqlite/subsystems/values"
)

func (s *Session) tablePicker(id, title string, recommend bool, commit pickerAction) *picker {
	active := s.spec.ActiveTables()
	activeKeys := make(map[string]bool, len(active))
	for _, table := range active {
		activeKeys[values.IdentifierKey(table)] = true
	}

	var options []choice
	for _, group := range []struct {
		kind   string
		tables []values.TableSchema
	}{{"table", s.schema.Tables}, {"view", s.schema.Views}} {
		for _, table := range group.tables {
			option := values.OptionItem{
				ID: table.Name, Label: table.Name, Badge: group.kind,
				Detail: fmt.Sprintf("%s · %s · %s", group.kind, countLabel(table.RowCount, "row"),
					countLabel(int64(len(table.Columns)), "column")),
			}
			if activeKeys[values.IdentifierKey(table.Name)] {
				option.Detail += " · Already in query"
			}
			if recommend && len(s.schema.SuggestedJoins(active, table.Name)) > 0 {
				option.Recommended = true
				option.Badge = "FK"
			}
			options = append(options, choice{OptionItem: option})
		}
	}
	return newPicker(values.WizardStep{
		ID: id, Title: title, Prompt: "Choose one or more tables or views",
		Prefix: values.PrefixTable, MultiSelect: true,
	}, options, commit)
}

func countLabel(count int64, unit string) string {
	if count != 1 {
		unit += "s"
	}
	return strconv.FormatInt(count, 10) + " " + unit
}

func (s *Session) columnPicker(id, title string, star bool, commit pickerAction) *picker {
	columns := s.schema.ColumnsFor(s.spec.ActiveTables())
	options := make([]choice, 0, len(columns)+1)
	ids := make(map[string]bool, len(columns)+1)
	if star {
		options = append(options, choice{OptionItem: values.OptionItem{ID: "*", Label: "*", Detail: "COUNT(*)"}})
		ids["*"] = true
	}

	foreign := make(map[values.ColumnRef]bool, len(s.schema.ForeignKeys))
	for _, fk := range s.schema.ForeignKeys {
		foreign[columnKey(values.ColumnRef{Table: fk.FromTable, Column: fk.FromColumn})] = true
	}
	tables := make(map[string]values.TableSchema)
	for _, column := range columns {
		table, loaded := tables[column.Table]
		if !loaded {
			table, _ = s.schema.Table(column.Table)
			tables[column.Table] = table
		}
		var badges []string
		if index := slices.IndexFunc(table.Columns, func(schema values.ColumnSchema) bool { return schema.Name == column.Column }); index >= 0 {
			if kind := table.Columns[index].Type; kind != "" {
				badges = append(badges, kind)
			}
			if table.Columns[index].PrimaryKey {
				badges = append(badges, "PK")
			}
		}
		if foreign[columnKey(column)] {
			badges = append(badges, "FK")
		}
		label := column.String()
		options = append(options, choice{
			OptionItem: values.OptionItem{
				ID: uniqueID(ids, label), Label: label, Badge: strings.Join(badges, " · "),
			},
			column: column,
		})
	}
	return newPicker(values.WizardStep{
		ID: id, Title: title, Prompt: "Choose one or more columns",
		Prefix: values.PrefixColumn, MultiSelect: true,
	}, options, commit)
}

func uniqueID(seen map[string]bool, label string) string {
	id := label
	for n := 2; seen[id]; n++ {
		id = label + "#" + strconv.Itoa(n)
	}
	seen[id] = true
	return id
}

func columnKey(column values.ColumnRef) values.ColumnRef {
	return values.ColumnRef{
		Table: values.IdentifierKey(column.Table), Column: values.IdentifierKey(column.Column),
	}
}
