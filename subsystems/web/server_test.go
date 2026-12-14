package web

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"ofam.dev/o-sqlite/subsystems/sqlite"
	"ofam.dev/o-sqlite/subsystems/values"
)

func fixture(t *testing.T) *sqlite.Engine {
	t.Helper()
	engine, err := sqlite.Open(filepath.Join(t.TempDir(), "workbench.sqlite"), false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = engine.Close() })
	for _, sql := range []string{
		`CREATE TABLE users (id INTEGER PRIMARY KEY, email TEXT, note TEXT)`,
		`CREATE TABLE orders (id INTEGER PRIMARY KEY, user_id INTEGER REFERENCES users(id), total REAL, status TEXT)`,
		`CREATE VIEW paid_orders AS SELECT * FROM orders WHERE status='paid'`,
		`CREATE INDEX orders_status ON orders(status)`,
		`INSERT INTO users VALUES (1,'ada@example.test','line|one'),(2,'lin@example.test',NULL)`,
		`INSERT INTO orders VALUES (11,1,12.5,'paid'),(12,1,28,'shipped'),(13,2,5,'paid')`,
	} {
		if result := engine.Execute(t.Context(), sql, 0); result.Error != "" {
			t.Fatal(result.Error)
		}
	}
	return engine
}

func request(t *testing.T, handler http.Handler, method, path string, body any, target any) *httptest.ResponseRecorder {
	t.Helper()
	var input io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		input = strings.NewReader(string(data))
	}
	r := httptest.NewRequest(method, path, input)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body.String())
	}
	if target != nil {
		if err := json.Unmarshal(w.Body.Bytes(), target); err != nil {
			t.Fatal(err)
		}
	}
	return w
}

func TestSchemaDistinctAndJoinSuggestions(t *testing.T) {
	engine := fixture(t)
	s := New(engine, Options{ReadOnly: true})
	var schema struct {
		values.DatabaseSchema
		ReadOnly bool `json:"readOnly"`
	}
	request(t, s.Handler(), "GET", "/api/schema", nil, &schema)
	if schema.Path != engine.Path() || schema.ReadOnly || len(schema.Tables) != 2 || len(schema.Views) != 1 || len(schema.Indexes) != 1 || len(schema.ForeignKeys) != 1 {
		t.Fatalf("schema: %#v", schema)
	}
	var matches []string
	request(t, s.Handler(), "GET", "/api/distinct?table=orders&column=status&q=p&limit=50", nil, &matches)
	if !reflect.DeepEqual(matches, []string{"paid"}) {
		t.Fatal(matches)
	}
	var hints []values.JoinHint
	request(t, s.Handler(), "GET", "/api/suggest/joins?tables=users&target=orders", nil, &hints)
	if len(hints) != 1 || !hints[0].FromFK || hints[0].Left.Column != "user_id" {
		t.Fatal(hints)
	}
	reader, err := sqlite.Open(engine.Path(), true)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	request(t, New(reader, Options{}).Handler(), "GET", "/api/schema", nil, &schema)
	if !schema.ReadOnly {
		t.Fatal("schema must report engine mode")
	}
}

func TestBuildUsesSharedAST(t *testing.T) {
	s := New(fixture(t), Options{})
	build := func(spec values.QuerySpec, action buildAction) buildResponse {
		var response buildResponse
		request(t, s.Handler(), "POST", "/api/build", buildRequest{spec, &action}, &response)
		return response
	}
	joined := build(values.QuerySpec{}, buildAction{Type: "addTables", Tables: []string{"users", "orders"}})
	if joined.Spec.From != "users" || len(joined.Spec.Joins) != 1 || joined.Spec.Joins[0].Kind != values.JoinLeft || len(joined.Spec.Joins[0].On) != 1 {
		t.Fatalf("auto join: %#v", joined)
	}
	col := values.ColumnRef{Table: "orders", Column: "status"}
	selected := build(values.QuerySpec{}, buildAction{Type: "addColumns", Columns: []values.ColumnRef{col}})
	if selected.Spec.From != "orders" || len(selected.Spec.Select) != 1 {
		t.Fatalf("backfill: %#v", selected)
	}
	filtered := build(selected.Spec, buildAction{Type: "addFilter", Filter: values.FilterClause{Column: col, Op: values.OpIn, Values: []string{"paid", "shipped"}}})
	if !strings.Contains(filtered.SQL, "WHERE") || !reflect.DeepEqual(filtered.Params, []any{"paid", "shipped"}) || !strings.Contains(filtered.PreviewSQL, "-- params:") {
		t.Fatalf("filter: %#v", filtered)
	}
	removed := build(filtered.Spec, buildAction{Type: "removeChip", ID: "where:0"})
	if len(removed.Spec.Where) != 0 || strings.Contains(removed.SQL, "WHERE") {
		t.Fatalf("remove: %#v", removed)
	}
	for _, action := range []buildAction{
		{Type: "addGroupBy", Columns: []values.ColumnRef{col}},
		{Type: "addOrderBy", Columns: []values.ColumnRef{col}, Desc: true},
		{Type: "toggleDistinct"}, {Type: "setLimit", Limit: 3}, {Type: "setOffset", Offset: 1},
	} {
		removed = build(removed.Spec, action)
	}
	if !removed.Spec.Distinct || removed.Spec.Limit != 3 || removed.Spec.Offset != 1 || !removed.Spec.OrderBy[0].Desc || len(removed.Spec.GroupBy) != 1 {
		t.Fatalf("clauses: %#v", removed)
	}
	raw := build(removed.Spec, buildAction{Type: "setRawSQL", SQL: "SELECT 42"})
	if raw.SQL != "SELECT 42" {
		t.Fatal(raw)
	}
	cleared := build(raw.Spec, buildAction{Type: "clear"})
	if cleared.SQL != "" || len(cleared.Chips) != 0 || len(cleared.ActiveTables) != 0 {
		t.Fatal(cleared)
	}
	manual := build(values.QuerySpec{From: "users"}, buildAction{Type: "addJoin", Join: values.JoinClause{Kind: values.JoinInner, Table: "orders", On: []values.JoinCondition{{Left: values.ColumnRef{Table: "users", Column: "id"}, Op: "=", Right: values.ColumnRef{Table: "orders", Column: "user_id"}}}}})
	if !strings.Contains(manual.SQL, "INNER JOIN") {
		t.Fatal(manual)
	}
}

func TestQueryAndExports(t *testing.T) {
	s := New(fixture(t), Options{MaxRows: 1})
	var result values.QueryResult
	request(t, s.Handler(), "POST", "/api/query", map[string]any{"sql": "SELECT email FROM users WHERE id = ?", "params": []any{2}}, &result)
	if result.Error != "" || len(result.Rows) != 1 || result.Rows[0][0] != "lin@example.test" {
		t.Fatalf("query: %#v", result)
	}
	request(t, s.Handler(), "POST", "/api/query", map[string]any{"sql": "SELECT CAST(? AS TEXT)", "params": []any{int64(9007199254740993)}}, &result)
	if result.Error != "" || result.Rows[0][0] != "9007199254740993" {
		t.Fatalf("integer precision: %#v", result)
	}
	request(t, s.Handler(), "POST", "/api/query", map[string]any{"spec": values.QuerySpec{From: "users"}}, &result)
	if !result.Truncated || len(result.Rows) != 1 {
		t.Fatalf("default cap: %#v", result)
	}
	request(t, s.Handler(), "POST", "/api/query", map[string]any{"spec": values.QuerySpec{From: "users"}, "maxRows": 0}, &result)
	if result.Truncated || len(result.Rows) != 2 {
		t.Fatalf("explicit unlimited: %#v", result)
	}
	for _, format := range []string{"csv", "json", "markdown"} {
		t.Run(format, func(t *testing.T) {
			w := request(t, s.Handler(), "POST", "/api/export?format="+format, map[string]any{"sql": "SELECT id, id, note FROM users WHERE id=?", "params": []any{1}}, nil)
			if !strings.Contains(w.Header().Get("Content-Disposition"), "attachment") {
				t.Fatal(w.Header())
			}
			switch format {
			case "csv":
				rows, err := csv.NewReader(w.Body).ReadAll()
				if err != nil || !reflect.DeepEqual(rows, [][]string{{"id", "id", "note"}, {"1", "1", "line|one"}}) {
					t.Fatalf("csv: %v %v", rows, err)
				}
			case "json":
				var data values.QueryResult
				if err := json.Unmarshal(w.Body.Bytes(), &data); err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(data.Columns, []string{"id", "id", "note"}) || len(data.Rows[0]) != 3 {
					t.Fatal(data)
				}
			case "markdown":
				if !strings.Contains(w.Body.String(), "| id | id | note |") || !strings.Contains(w.Body.String(), "line&#124;one") {
					t.Fatal(w.Body.String())
				}
			}
		})
	}
	request(t, s.Handler(), "POST", "/api/query", map[string]any{"sql": "SELECT missing FROM nowhere"}, &result)
	if result.Error == "" {
		t.Fatal("missing query error")
	}
}

func TestEmbeddedPageAndErrors(t *testing.T) {
	s := New(fixture(t), Options{})
	w := request(t, s.Handler(), "GET", "/", nil, nil)
	if !strings.HasPrefix(w.Header().Get("Content-Type"), "text/html") || !strings.Contains(w.Body.String(), "Neon Workbench") || !strings.Contains(w.Body.String(), "/api/build") {
		t.Fatal("embedded app missing")
	}
	for _, tc := range []struct {
		method, path, body string
		status             int
	}{
		{"GET", "/missing", "", 404}, {"POST", "/", "", 405},
		{"POST", "/api/build", `{"action":{"type":"unknown"}}`, 400},
		{"POST", "/api/query", `{} {}`, 400}, {"POST", "/api/query", `broken`, 400},
		{"GET", "/api/distinct?limit=no", "", 400},
		{"POST", "/api/export?format=invalid", `{}`, 400},
	} {
		recorder := httptest.NewRecorder()
		s.Handler().ServeHTTP(recorder, httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body)))
		if recorder.Code != tc.status {
			t.Errorf("%s: status %d, want %d", tc.path, recorder.Code, tc.status)
		}
	}
}

func TestLifecycle(t *testing.T) {
	engine := fixture(t)
	for _, cancelContext := range []bool{false, true} {
		t.Run(fmt.Sprint("cancel=", cancelContext), func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			s := New(engine, Options{})
			url, err := s.Start(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if !strings.HasPrefix(url, "http://127.0.0.1:") {
				t.Fatal(url)
			}
			again, err := s.Start(ctx)
			if err != nil || again != url {
				t.Fatalf("second Start: %s %v", again, err)
			}
			response, err := http.Get(url)
			if err != nil {
				t.Fatal(err)
			}
			response.Body.Close()
			if cancelContext {
				cancel()
			} else {
				var wg sync.WaitGroup
				for range 4 {
					wg.Add(1)
					go func() {
						defer wg.Done()
						if err := s.Close(); err != nil {
							t.Error(err)
						}
					}()
				}
				wg.Wait()
			}
			deadline := time.Now().Add(2 * time.Second)
			for {
				conn, err := net.DialTimeout("tcp", strings.TrimPrefix(url, "http://"), 20*time.Millisecond)
				if err != nil {
					break
				}
				conn.Close()
				if time.Now().After(deadline) {
					t.Fatal("listener remains open")
				}
				time.Sleep(5 * time.Millisecond)
			}
			if result := engine.Execute(t.Context(), "SELECT 1", 1); result.Error != "" {
				t.Fatal("Close closed borrowed engine:", result.Error)
			}
		})
	}
	if _, err := New(engine, Options{Addr: "0.0.0.0:0"}).Start(t.Context()); err == nil {
		t.Fatal("accepted non-loopback address")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := New(engine, Options{}).Start(ctx); err == nil {
		t.Fatal("started with canceled context")
	}
}

// TestWorkbenchPreview is an opt-in local browser fixture; normal suites skip it.
func TestWorkbenchPreview(t *testing.T) {
	duration, err := time.ParseDuration(os.Getenv("O_SQLITE_WEB_PREVIEW"))
	if err != nil || duration <= 0 {
		t.Skip("set O_SQLITE_WEB_PREVIEW to a bounded duration for browser review")
	}
	if duration > 10*time.Minute {
		duration = 10 * time.Minute
	}
	s := New(fixture(t), Options{})
	ctx, cancel := context.WithTimeout(t.Context(), duration)
	defer cancel()
	url, err := s.Start(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	t.Log("Workbench preview:", url)
	<-ctx.Done()
}

func TestCompareRoutes(t *testing.T) {
	left, right := fixture(t), fixture(t)
	if result := right.Execute(t.Context(), "UPDATE users SET email = 'updated' WHERE id = 1", 0); result.Error != "" {
		t.Fatal(result.Error)
	}
	if result := right.Execute(t.Context(), "DELETE FROM users WHERE id = 2", 0); result.Error != "" {
		t.Fatal(result.Error)
	}
	opts := Options{Compare: &CompareOptions{
		LeftPath: left.Path(), RightPath: right.Path(),
		Diff: sqlite.DiffOptions{Summary: true, Limit: 1, Kind: "only-left"}, Layout: "unified",
	}}
	server := New(left, opts)
	html := request(t, server.Handler(), "GET", "/", nil, nil)
	if !strings.Contains(html.Body.String(), `data-compare-layout="unified"`) ||
		!strings.Contains(html.Body.String(), `data-compare-kind="only-left"`) {
		t.Fatal("comparison workbench did not receive the initial layout")
	}

	var summary values.DBDiffReport
	request(t, server.Handler(), "GET", "/api/diff", nil, &summary)
	if summary.LeftPath != left.Path() || summary.RightPath != right.Path() ||
		!summary.SummaryOnly || len(summary.Tables) != 3 {
		t.Fatalf("overview report: %+v", summary)
	}
	var detail values.DBDiffReport
	request(t, server.Handler(), "GET", "/api/diff?table=users&summary=false&kind=changed", nil, &detail)
	desired, err := sqlite.Compare(t.Context(), left.Path(), right.Path(), sqlite.DiffOptions{Table: "users", Limit: 1, Kind: "changed"})
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(desired)
	if err != nil {
		t.Fatal(err)
	}
	// Decode independently to compare the shared JSON shape and numeric representation.
	var want values.DBDiffReport
	if err := json.Unmarshal(data, &want); err != nil {
		t.Fatal(err)
	}
	if len(detail.Tables) != 1 || len(detail.Tables[0].SampleRows) != 1 ||
		detail.Tables[0].SampleRows[0].Kind != "changed" || !reflect.DeepEqual(detail, want) {
		t.Fatalf("web and engine reports differ\n got: %+v\nwant: %+v", detail, want)
	}
	for _, test := range []struct {
		path string
		code int
	}{
		{"/api/diff?limit=-1", http.StatusBadRequest},
		{"/api/diff?kind=equal", http.StatusBadRequest},
		{"/api/diff?table=missing", http.StatusNotFound},
	} {
		response := httptest.NewRecorder()
		server.Handler().ServeHTTP(response, httptest.NewRequest("GET", test.path, nil))
		if response.Code != test.code {
			t.Errorf("GET %s: %d, want %d", test.path, response.Code, test.code)
		}
	}
	response := httptest.NewRecorder()
	New(left, Options{}).Handler().ServeHTTP(response, httptest.NewRequest("GET", "/api/diff", nil))
	if response.Code != http.StatusNotFound {
		t.Fatalf("ordinary workbench exposed the comparison route: %d", response.Code)
	}
}
