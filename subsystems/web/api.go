package web

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"ofam.dev/o-sqlite/subsystems/values"
)

type buildAction struct {
	Type      string              `json:"type"`
	Tables    []string            `json:"tables"`
	Columns   []values.ColumnRef  `json:"columns"`
	Aggregate string              `json:"aggregate"`
	Join      values.JoinClause   `json:"join"`
	Filter    values.FilterClause `json:"filter"`
	Having    bool                `json:"having"`
	Desc      bool                `json:"desc"`
	Limit     int                 `json:"limit"`
	Offset    int                 `json:"offset"`
	ID        string              `json:"id"`
	SQL       string              `json:"sql"`
}

type buildRequest struct {
	Spec   values.QuerySpec `json:"spec"`
	Action *buildAction     `json:"action"`
}

type buildResponse struct {
	Spec         values.QuerySpec    `json:"spec"`
	SQL          string              `json:"sql"`
	Params       []any               `json:"params"`
	PreviewSQL   string              `json:"previewSql"`
	Chips        []values.ClauseChip `json:"chips"`
	ActiveTables []string            `json:"activeTables"`
}

type queryRequest struct {
	Spec    *values.QuerySpec `json:"spec"`
	SQL     string            `json:"sql"`
	Params  []any             `json:"params"`
	MaxRows *int              `json:"maxRows"`
}

func respond(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func fail(w http.ResponseWriter, status int, err error) {
	respond(w, status, map[string]string{"error": err.Error()})
}

func decode(w http.ResponseWriter, r *http.Request, target any) bool {
	decoder := json.NewDecoder(r.Body)
	decoder.UseNumber()
	if err := decoder.Decode(target); err != nil {
		fail(w, http.StatusBadRequest, err)
		return false
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		fail(w, http.StatusBadRequest, errors.New("expected one JSON object"))
		return false
	}
	return true
}

func (s *Server) schema(w http.ResponseWriter, r *http.Request) {
	schema, err := s.engine.Introspect(r.Context())
	if err != nil {
		fail(w, http.StatusInternalServerError, err)
		return
	}
	respond(w, http.StatusOK, struct {
		values.DatabaseSchema
		ReadOnly bool `json:"readOnly"`
	}{schema, s.engine.ReadOnly()})
}

func (s *Server) build(w http.ResponseWriter, r *http.Request) {
	var request buildRequest
	if !decode(w, r, &request) {
		return
	}
	schema, err := s.engine.Introspect(r.Context())
	if err != nil {
		fail(w, http.StatusInternalServerError, err)
		return
	}
	q := request.Spec
	if a := request.Action; a != nil {
		switch a.Type {
		case "addTables":
			q = q.AddTables(schema, a.Tables)
		case "addColumns":
			q = q.AddSelectColumns(schema, a.Columns, a.Aggregate)
		case "addJoin":
			q = q.AddJoin(a.Join)
		case "addFilter":
			q = q.AddFilter(schema, a.Filter, a.Having)
		case "addGroupBy":
			q = q.AddGroupBy(schema, a.Columns)
		case "addOrderBy":
			q = q.AddOrderBy(schema, a.Columns, a.Desc)
		case "toggleDistinct":
			q = q.WithDistinct(!q.Distinct)
		case "setLimit":
			q = q.WithLimit(a.Limit)
		case "setOffset":
			q = q.WithOffset(a.Offset)
		case "removeChip":
			q = q.RemoveChip(a.ID)
		case "clear":
			q = q.Clear()
		case "setRawSQL":
			q = q.WithRawSQL(a.SQL)
		default:
			fail(w, http.StatusBadRequest, fmt.Errorf("unknown action %q", a.Type))
			return
		}
	}
	sql, params := q.BuildSQL()
	respond(w, http.StatusOK, buildResponse{q, sql, params, q.PreviewSQL(), q.Chips(), q.ActiveTables()})
}

func (s *Server) execute(r *http.Request, request queryRequest) values.QueryResult {
	sql, params := request.SQL, request.Params
	if request.Spec != nil {
		sql, params = request.Spec.BuildSQL()
		if request.Spec.RawSQL != "" {
			params = request.Params
		}
	}
	if strings.TrimSpace(sql) == "" {
		return values.QueryResult{Error: "query is empty or incomplete"}
	}
	for i, value := range params {
		if number, ok := value.(json.Number); ok {
			if integer, err := number.Int64(); err == nil {
				params[i] = integer
			} else if decimal, err := number.Float64(); err == nil {
				params[i] = decimal
			} else {
				return values.QueryResult{Error: "invalid numeric parameter: " + number.String()}
			}
		}
	}
	maxRows := s.opts.MaxRows
	if request.MaxRows != nil {
		maxRows = *request.MaxRows
	}
	return s.engine.Execute(r.Context(), sql, maxRows, params...)
}

func (s *Server) query(w http.ResponseWriter, r *http.Request) {
	var request queryRequest
	if !decode(w, r, &request) {
		return
	}
	respond(w, http.StatusOK, s.execute(r, request))
}

func (s *Server) distinct(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit := 50
	if input := q.Get("limit"); input != "" {
		parsed, err := strconv.Atoi(input)
		if err != nil {
			fail(w, http.StatusBadRequest, err)
			return
		}
		limit = parsed
	}
	result, err := s.engine.DistinctValues(r.Context(), q.Get("table"), q.Get("column"), q.Get("q"), limit)
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	respond(w, http.StatusOK, result)
}

func (s *Server) joins(w http.ResponseWriter, r *http.Request) {
	schema, err := s.engine.Introspect(r.Context())
	if err != nil {
		fail(w, http.StatusInternalServerError, err)
		return
	}
	tables := r.URL.Query()["table"]
	if len(tables) == 0 {
		tables = strings.Split(r.URL.Query().Get("tables"), ",")
	}
	hints := schema.SuggestedJoins(tables, r.URL.Query().Get("target"))
	if hints == nil {
		hints = []values.JoinHint{}
	}
	respond(w, http.StatusOK, hints)
}

func (s *Server) export(w http.ResponseWriter, r *http.Request) {
	format := r.URL.Query().Get("format")
	contentTypes := map[string]string{"csv": "text/csv", "json": "application/json", "markdown": "text/markdown"}
	contentType, ok := contentTypes[format]
	if !ok {
		fail(w, http.StatusBadRequest, errors.New("format must be csv, json, or markdown"))
		return
	}
	var request queryRequest
	if !decode(w, r, &request) {
		return
	}
	result := s.execute(r, request)
	if result.Error != "" {
		fail(w, http.StatusBadRequest, errors.New(result.Error))
		return
	}
	var output bytes.Buffer
	switch format {
	case "json":
		// Keep the column vector and row arrays so duplicate column names survive.
		encoder := json.NewEncoder(&output)
		encoder.SetIndent("", "  ")
		if err := encoder.Encode(result); err != nil {
			fail(w, http.StatusInternalServerError, err)
			return
		}
	case "csv":
		writer := csv.NewWriter(&output)
		_ = writer.Write(result.Columns)
		for _, row := range result.Rows {
			cells := make([]string, len(row))
			for i, value := range row {
				cells[i] = values.CellText(value)
			}
			_ = writer.Write(cells)
		}
		writer.Flush()
		if err := writer.Error(); err != nil {
			fail(w, http.StatusInternalServerError, err)
			return
		}
	case "markdown":
		escape := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "\\", "&#92;", "|", "&#124;", "\r\n", "<br>", "\n", "<br>", "\r", "<br>")
		writeRow := func(cells []string) {
			output.WriteString("| ")
			for i, cell := range cells {
				if i > 0 {
					output.WriteString(" | ")
				}
				output.WriteString(escape.Replace(cell))
			}
			output.WriteString(" |\n")
		}
		writeRow(result.Columns)
		separators := make([]string, len(result.Columns))
		for i := range separators {
			separators[i] = "---"
		}
		writeRow(separators)
		for _, row := range result.Rows {
			cells := make([]string, len(row))
			for i, value := range row {
				cells[i] = values.CellText(value)
			}
			writeRow(cells)
		}
	}
	w.Header().Set("Content-Type", contentType+"; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="query.`+format+`"`)
	w.Header().Set("X-Result-Truncated", strconv.FormatBool(result.Truncated))
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(output.Bytes())
}
