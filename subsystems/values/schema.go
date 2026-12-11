// Package values defines the shared schema, query, and builder contracts.
package values

import (
	"slices"
	"strings"
)

type ColumnSchema struct {
	Name       string `json:"name"`
	Type       string `json:"type"`
	NotNull    bool   `json:"notNull"`
	PrimaryKey bool   `json:"primaryKey"`
	// DefaultValue is the SQL expression, with an empty string for no default.
	DefaultValue string `json:"defaultValue"`
}

type ForeignKey struct {
	FromTable  string `json:"fromTable"`
	FromColumn string `json:"fromColumn"`
	ToTable    string `json:"toTable"`
	ToColumn   string `json:"toColumn"`
	OnUpdate   string `json:"onUpdate"`
	OnDelete   string `json:"onDelete"`
}

type IndexSchema struct {
	Name    string   `json:"name"`
	Table   string   `json:"table"`
	Unique  bool     `json:"unique"`
	Columns []string `json:"columns"`
}

type TableSchema struct {
	Name     string         `json:"name"`
	Kind     string         `json:"kind"`
	Columns  []ColumnSchema `json:"columns"`
	RowCount int64          `json:"rowCount"`
	SQL      string         `json:"sql"`
}

type JoinHint struct {
	Left   ColumnRef `json:"left"`
	Right  ColumnRef `json:"right"`
	FromFK bool      `json:"fromFK"`
	Reason string    `json:"reason"`
}

type DatabaseSchema struct {
	Path        string        `json:"path"`
	Tables      []TableSchema `json:"tables"`
	Views       []TableSchema `json:"views"`
	Indexes     []IndexSchema `json:"indexes"`
	ForeignKeys []ForeignKey  `json:"foreignKeys"`
}

func (s DatabaseSchema) Table(name string) (TableSchema, bool) {
	for _, tables := range [][]TableSchema{s.Tables, s.Views} {
		for _, table := range tables {
			if IdentifierKey(table.Name) == IdentifierKey(name) {
				table.Columns = slices.Clone(table.Columns)
				return table, true
			}
		}
	}
	return TableSchema{}, false
}

func (s DatabaseSchema) AllTableNames() []string {
	names := make([]string, 0, len(s.Tables)+len(s.Views))
	for _, tables := range [][]TableSchema{s.Tables, s.Views} {
		for _, table := range tables {
			names = append(names, table.Name)
		}
	}
	return names
}

func (s DatabaseSchema) ColumnsFor(tables []string) []ColumnRef {
	if len(tables) == 0 {
		return s.AllColumns()
	}
	seen := make(map[string]bool)
	var columns []ColumnRef
	for _, name := range tables {
		table, ok := s.Table(name)
		if !ok || seen[IdentifierKey(table.Name)] {
			continue
		}
		seen[IdentifierKey(table.Name)] = true
		columns = appendColumns(columns, table)
	}
	return columns
}

func (s DatabaseSchema) AllColumns() []ColumnRef {
	var columns []ColumnRef
	for _, tables := range [][]TableSchema{s.Tables, s.Views} {
		for _, table := range tables {
			columns = appendColumns(columns, table)
		}
	}
	return columns
}

func appendColumns(columns []ColumnRef, table TableSchema) []ColumnRef {
	for _, column := range table.Columns {
		columns = append(columns, ColumnRef{Table: table.Name, Column: column.Name})
	}
	return columns
}

func (s DatabaseSchema) SuggestedJoins(activeTables []string, targetTable string) []JoinHint {
	target, ok := s.Table(targetTable)
	if !ok {
		return nil
	}

	active := make(map[string]TableSchema)
	for _, name := range activeTables {
		if table, ok := s.Table(name); ok && IdentifierKey(table.Name) != IdentifierKey(target.Name) {
			active[IdentifierKey(table.Name)] = table
		}
	}

	var hints []JoinHint
	for _, fk := range s.ForeignKeys {
		from, to := IdentifierKey(fk.FromTable), IdentifierKey(fk.ToTable)
		targetKey := IdentifierKey(target.Name)
		if (from == targetKey && active[to].Name != "") || (to == targetKey && active[from].Name != "") {
			hints = appendHint(hints, JoinHint{
				Left:   ColumnRef{Table: fk.FromTable, Column: fk.FromColumn},
				Right:  ColumnRef{Table: fk.ToTable, Column: fk.ToColumn},
				FromFK: true, Reason: "Foreign key",
			})
		}
	}

	for _, name := range activeTables {
		table, ok := active[IdentifierKey(name)]
		if !ok {
			continue
		}
		for _, pair := range [][2]TableSchema{{table, target}, {target, table}} {
			from, to := pair[0], pair[1]
			if left, right := from.column(singular(to.Name)+"_id"), to.column("id"); left.Valid() && right.Valid() {
				hints = appendHint(hints, JoinHint{Left: left, Right: right, Reason: "Matching column names"})
			}
		}
	}
	return hints
}

func appendHint(hints []JoinHint, hint JoinHint) []JoinHint {
	if !hint.Left.Valid() || !hint.Right.Valid() {
		return hints
	}
	for _, existing := range hints {
		same := hint.Left.same(existing.Left) && hint.Right.same(existing.Right)
		reverse := hint.Left.same(existing.Right) && hint.Right.same(existing.Left)
		if same || reverse {
			return hints
		}
	}
	return append(hints, hint)
}

func (t TableSchema) column(name string) ColumnRef {
	for _, column := range t.Columns {
		if IdentifierKey(name) == IdentifierKey(column.Name) {
			return ColumnRef{Table: t.Name, Column: column.Name}
		}
	}
	return ColumnRef{}
}

func singular(name string) string {
	name = IdentifierKey(name)
	switch {
	case strings.HasSuffix(name, "ies") && len(name) > 3:
		return strings.TrimSuffix(name, "ies") + "y"
	case strings.HasSuffix(name, "ches"), strings.HasSuffix(name, "shes"),
		strings.HasSuffix(name, "xes"), strings.HasSuffix(name, "sses"):
		return strings.TrimSuffix(name, "es")
	case !strings.HasSuffix(name, "ss") && len(name) > 1:
		return strings.TrimSuffix(name, "s")
	default:
		return name
	}
}

// IdentifierKey folds ASCII exactly as SQLite does for identifier lookup.
func IdentifierKey(name string) string {
	for i := 0; i < len(name); i++ {
		if name[i] >= 'A' && name[i] <= 'Z' {
			folded := []byte(name)
			for j := i; j < len(folded); j++ {
				if folded[j] >= 'A' && folded[j] <= 'Z' {
					folded[j] += 'a' - 'A'
				}
			}
			return string(folded)
		}
	}
	return name
}
