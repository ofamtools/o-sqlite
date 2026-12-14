package values

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"math"
	"strconv"
	"unicode/utf8"
)

const (
	DiffOnlyLeft      = "only-left"
	DiffOnlyRight     = "only-right"
	DiffSchemaChanged = "schema-changed"
	DiffDataChanged   = "data-changed"
	DiffEqual         = "equal"
	DiffChanged       = "changed"
)

// DBDiffReport compares the named databases from left to right.
type DBDiffReport struct {
	LeftPath    string      `json:"leftPath"`
	RightPath   string      `json:"rightPath"`
	SummaryOnly bool        `json:"summaryOnly"`
	Summary     DiffSummary `json:"summary"`
	Tables      []TableDiff `json:"tables"`
}

type DiffSummary struct {
	TablesOnlyLeft     int64 `json:"tablesOnlyLeft"`
	TablesOnlyRight    int64 `json:"tablesOnlyRight"`
	TablesChanged      int64 `json:"tablesChanged"`
	TablesEqual        int64 `json:"tablesEqual"`
	TotalRowsOnlyLeft  int64 `json:"totalRowsOnlyLeft"`
	TotalRowsOnlyRight int64 `json:"totalRowsOnlyRight"`
	TotalRowsChanged   int64 `json:"totalRowsChanged"`
}

// TableDiff includes schema-only entries for views. RowsCompared indicates
// whether row differences were assessed beyond matching schema and counts.
type TableDiff struct {
	Name          string     `json:"name"`
	ObjectKind    string     `json:"objectKind"`
	Status        string     `json:"status"`
	SchemaDiff    SchemaDiff `json:"schemaDiff"`
	LeftRowCount  int64      `json:"leftRowCount"`
	RightRowCount int64      `json:"rightRowCount"`
	PrimaryKey    []string   `json:"primaryKey"`
	RowIdentity   string     `json:"rowIdentity"`
	RowsCompared  bool       `json:"rowsCompared"`
	RowsOnlyLeft  int64      `json:"rowsOnlyLeft"`
	RowsOnlyRight int64      `json:"rowsOnlyRight"`
	RowsChanged   int64      `json:"rowsChanged"`
	SampleKind    string     `json:"sampleKind"`
	Truncated     bool       `json:"truncated"`
	SampleRows    []RowDiff  `json:"sampleRows"`
}

type SchemaDiff struct {
	LeftKind       string         `json:"leftKind"`
	RightKind      string         `json:"rightKind"`
	LeftSQL        string         `json:"leftSQL"`
	RightSQL       string         `json:"rightSQL"`
	ColumnsAdded   []string       `json:"columnsAdded"`
	ColumnsRemoved []string       `json:"columnsRemoved"`
	ColumnsChanged []string       `json:"columnsChanged"`
	ColumnChanges  []ColumnChange `json:"columnChanges"`
	IndexesAdded   []string       `json:"indexesAdded"`
	IndexesRemoved []string       `json:"indexesRemoved"`
	IndexesChanged []string       `json:"indexesChanged"`
	IndexChanges   []IndexChange  `json:"indexChanges"`
}

type ColumnChange struct {
	Name  string       `json:"name"`
	Left  ColumnSchema `json:"left"`
	Right ColumnSchema `json:"right"`
}

type IndexChange struct {
	Name     string       `json:"name"`
	LeftSQL  string       `json:"leftSQL"`
	RightSQL string       `json:"rightSQL"`
	Left     *IndexSchema `json:"left"`
	Right    *IndexSchema `json:"right"`
}

// RowDiff contains original column names and values on each available side.
type RowDiff struct {
	Key         []any          `json:"key"`
	Kind        string         `json:"kind"`
	Left        map[string]any `json:"left"`
	Right       map[string]any `json:"right"`
	ChangedCols []string       `json:"changedCols"`
}

// DiffCell preserves SQLite values whose exact representation is not a JSON
// primitive. A tagged object distinguishes them from ordinary text.
func DiffCell(value any) any {
	switch value := value.(type) {
	case []byte:
		return encodedDiffCell{"blob-base64", base64.StdEncoding.EncodeToString(value)}
	case int64:
		const maxExact = (1 << 53) - 1
		if value > maxExact || value < -maxExact {
			return encodedDiffCell{"integer", strconv.FormatInt(value, 10)}
		}
	case float64:
		if math.IsInf(value, 0) {
			return encodedDiffCell{"real", strconv.FormatFloat(value, 'g', -1, 64)}
		}
	case string:
		if !utf8.ValidString(value) {
			return encodedDiffCell{"text-base64", base64.StdEncoding.EncodeToString([]byte(value))}
		}
	}
	return value
}

type encodedDiffCell struct {
	Type  string `json:"sqliteType"`
	Value string `json:"value"`
}

func (v encodedDiffCell) String() string {
	switch v.Type {
	case "blob-base64":
		blob, _ := base64.StdEncoding.DecodeString(v.Value)
		return "X'" + hex.EncodeToString(blob) + "'"
	case "text-base64":
		text, _ := base64.StdEncoding.DecodeString(v.Value)
		return strconv.QuoteToASCII(string(text))
	default:
		return v.Value
	}
}

// MarshalJSON keeps the sample lossless across consumers with different number
// limits and character encodings. Engine and presenter callers still receive
// the native SQLite values.
func (r RowDiff) MarshalJSON() ([]byte, error) {
	type row RowDiff
	copy := row(r)
	if r.Key != nil {
		copy.Key = make([]any, len(r.Key))
		for i, value := range r.Key {
			copy.Key[i] = DiffCell(value)
		}
	}
	copy.Left = encodedDiffRow(r.Left)
	copy.Right = encodedDiffRow(r.Right)
	return json.Marshal(copy)
}

func encodedDiffRow(row map[string]any) map[string]any {
	if row == nil {
		return nil
	}
	result := make(map[string]any, len(row))
	for name, value := range row {
		result[name] = DiffCell(value)
	}
	return result
}
