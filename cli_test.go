package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"ofam.dev/o-sqlite/subsystems/sqlite"
	"ofam.dev/o-sqlite/subsystems/values"
	ochacli "ofam.dev/ochazuke/cli"
	"ofam.dev/ochazuke/core"
	"ofam.dev/oden"
)

func cliDatabase(t *testing.T) string {
	t.Helper()
	t.Setenv("O_SQLITE_CONFIG_DIR", t.TempDir())
	path := filepath.Join(t.TempDir(), "sample database.sqlite")
	engine, err := sqlite.Open(path, false)
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	for _, sql := range []string{
		"CREATE TABLE users (id INTEGER PRIMARY KEY, email TEXT)",
		"CREATE TABLE orders (id INTEGER PRIMARY KEY, user_id INTEGER REFERENCES users(id))",
		"CREATE INDEX orders_by_user ON orders(user_id)",
		"CREATE VIEW people AS SELECT email FROM users",
		"INSERT INTO users VALUES (1, 'first|user'), (2, 'second user')",
		"INSERT INTO orders VALUES (5, 1)",
	} {
		if result := engine.Execute(t.Context(), sql, 0); result.Error != "" {
			t.Fatal(result.Error)
		}
	}
	return path
}

func invokeCLI(t *testing.T, args ...string) string {
	t.Helper()
	var out, stderr bytes.Buffer
	cli := newCLI(args, oden.WithPath(""), oden.WithStdio(strings.NewReader(""), &out, &stderr))
	if err := cli.Run(t.Context()); err != nil {
		t.Fatalf("dispatch %v: %v; stderr=%s; stdout=%s", args, err, &stderr, &out)
	}
	return out.String()
}

func TestCLISchema(t *testing.T) {
	path := cliDatabase(t)
	var tables []values.TableSchema
	if output := invokeCLI(t, "tables", path, "--json"); json.Unmarshal([]byte(output), &tables) != nil {
		t.Fatalf("tables: %s", output)
	}
	if len(tables) != 3 || tables[1].Name != "users" || tables[1].RowCount != 2 || tables[2].Kind != "view" {
		t.Fatalf("tables: %+v", tables)
	}

	var schema values.DatabaseSchema
	if output := invokeCLI(t, "schema", "--json", path); json.Unmarshal([]byte(output), &schema) != nil {
		t.Fatalf("database schema: %s", output)
	}
	if len(schema.Views) != 1 || len(schema.Indexes) != 1 || len(schema.ForeignKeys) != 1 {
		t.Fatalf("database schema: %+v", schema)
	}

	var table struct {
		values.TableSchema
		Indexes     []values.IndexSchema `json:"indexes"`
		ForeignKeys []values.ForeignKey  `json:"foreignKeys"`
	}
	if output := invokeCLI(t, "schema", path, "ORDERS", "--json"); json.Unmarshal([]byte(output), &table) != nil {
		t.Fatalf("orders schema: %s", output)
	}
	if table.Name != "orders" || len(table.Columns) != 2 || len(table.ForeignKeys) != 1 ||
		table.ForeignKeys[0].ToTable != "users" || len(table.Indexes) != 1 || table.Indexes[0].Name != "orders_by_user" {
		t.Fatalf("orders schema: %+v", table)
	}
}

func TestCLIQueryFormats(t *testing.T) {
	path := cliDatabase(t)
	sql := "SELECT id, id, email FROM users ORDER BY id"
	t.Run("JSON", func(t *testing.T) {
		var result values.QueryResult
		output := invokeCLI(t, "query", path, sql, "--limit", "1", "--json")
		if err := json.Unmarshal([]byte(output), &result); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(result.Columns, []string{"id", "id", "email"}) ||
			!reflect.DeepEqual(result.Rows, [][]any{{float64(1), float64(1), "first|user"}}) || !result.Truncated {
			t.Fatalf("query result: %+v", result)
		}
	})
	t.Run("CSV", func(t *testing.T) {
		out := invokeCLI(t, "query", path, sql, "--csv", "--limit=1")
		rows, err := csv.NewReader(strings.NewReader(out)).ReadAll()
		if err != nil || !reflect.DeepEqual(rows, [][]string{{"id", "id", "email"}, {"1", "1", "first|user"}}) {
			t.Fatalf("CSV rows: %v (%v)", rows, err)
		}
	})
	t.Run("Markdown", func(t *testing.T) {
		out := invokeCLI(t, "query", path, sql, "--md")
		for _, line := range []string{"| id | id | email |", "| --- | --- | --- |", "| 1 | 1 | first&#124;user |", "| 2 | 2 | second user |"} {
			if !strings.Contains(out, line) {
				t.Fatalf("Markdown missing %q in %s", line, out)
			}
		}
	})
}

func TestCLIBindingsAndVersion(t *testing.T) {
	t.Setenv("O_SQLITE_CONFIG_DIR", t.TempDir())
	var list []core.Binding
	output := invokeCLI(t, "binding", "list", "--json")
	if err := json.Unmarshal([]byte(output), &list); err != nil || len(list) == 0 {
		t.Fatalf("binding list: %s (%v)", output, err)
	}
	var report ochacli.BindingCheckReport
	output = invokeCLI(t, "binding", "check", "--json")
	if err := json.Unmarshal([]byte(output), &report); err != nil || !report.OK || report.Errors != 0 || report.Checked != len(list) {
		t.Fatalf("binding check: %s (%v)", output, err)
	}
	if version := strings.TrimSpace(invokeCLI(t, "version")); version != "o-sqlite "+Version {
		t.Fatalf("version: %q", version)
	}
}

func TestCLISettingsOverlay(t *testing.T) {
	path := cliDatabase(t)
	settingsFile := filepath.Join(os.Getenv("O_SQLITE_CONFIG_DIR"), "settings.json")
	if err := os.WriteFile(settingsFile, []byte(`{"query.defaultLimit": 1, "query.autoRun": false}`), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := loadCatalog()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Settings.Bool("query.autoRun", true) || !cfg.Settings.Bool("query.readOnly", false) {
		t.Fatal("expected the user's auto-run override and the default read-only setting")
	}
	var result values.QueryResult
	output := invokeCLI(t, "query", path, "SELECT id FROM users ORDER BY id", "--json")
	if err := json.Unmarshal([]byte(output), &result); err != nil || !result.Truncated || len(result.Rows) != 1 {
		t.Fatalf("configured row limit: %s (%v)", output, err)
	}
}

func TestCLIWebStartsAndShutsDown(t *testing.T) {
	path := cliDatabase(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	out, writer := io.Pipe()
	defer out.Close()
	done := make(chan error, 1)
	cli := newCLI([]string{"web", "--no-open", path}, oden.WithPath(""), oden.WithStdio(strings.NewReader(""), writer, io.Discard))
	go func() {
		err := cli.Run(ctx)
		writer.CloseWithError(err)
		done <- err
	}()

	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatalf("web startup: %v", err)
	}
	url := strings.TrimSpace(line)
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil || response.StatusCode != http.StatusOK || !bytes.Contains(body, []byte("Neon Workbench")) {
		t.Fatalf("web response: status %d, read error %v", response.StatusCode, err)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("web command did not stop after cancellation")
	}
	if conn, err := net.DialTimeout("tcp", req.URL.Host, time.Second); err == nil {
		conn.Close()
		t.Fatal("listener remained open after shutdown")
	}
}

func TestCLIDiff(t *testing.T) {
	left, right := cliDatabase(t), cliDatabase(t)
	engine, err := sqlite.Open(right, false)
	if err != nil {
		t.Fatal(err)
	}
	if result := engine.Execute(t.Context(), "UPDATE users SET email = 'updated' WHERE id = 1", 0); result.Error != "" {
		engine.Close()
		t.Fatal(result.Error)
	}
	if result := engine.Execute(t.Context(), "DELETE FROM users WHERE id = 2", 0); result.Error != "" {
		engine.Close()
		t.Fatal(result.Error)
	}
	if err := engine.Close(); err != nil {
		t.Fatal(err)
	}
	t.Run("JSON bounded", func(t *testing.T) {
		var report values.DBDiffReport
		output := invokeCLI(t, "diff", "--json", left, right, "--table", "users", "--limit", "1")
		if err := json.Unmarshal([]byte(output), &report); err != nil {
			t.Fatal(err)
		}
		if report.LeftPath != left || report.RightPath != right || len(report.Tables) != 1 {
			t.Fatalf("diff selection: %s", output)
		}
		table := report.Tables[0]
		if table.Name != "users" || table.Status != values.DiffDataChanged || !table.Truncated ||
			len(table.SampleRows) != 1 || table.RowsOnlyLeft != 1 || table.RowsChanged != 1 {
			t.Fatalf("bounded sample: %+v", table)
		}
	})
	t.Run("Markdown unlimited", func(t *testing.T) {
		out := invokeCLI(t, "diff", left, right, "--limit=0", "--md", "--table=users")
		for _, expected := range []string{
			"# Database comparison", "| Name | Kind | Status | Left rows | Right rows", "## users",
			"| changed |", "| only-left |", "first&#124;user", "updated",
		} {
			if !strings.Contains(out, expected) {
				t.Fatalf("Markdown missing %q in %s", expected, out)
			}
		}
		if strings.Contains(out, "sampled differences") {
			t.Fatalf("unlimited Markdown reported truncation: %s", out)
		}
	})
	t.Run("summary skips row scan", func(t *testing.T) {
		var report values.DBDiffReport
		output := invokeCLI(t, "diff", left, right, "--json", "--summary", "--table", "users")
		if err := json.Unmarshal([]byte(output), &report); err != nil {
			t.Fatal(err)
		}
		if len(report.Tables) != 1 || !report.SummaryOnly || report.Tables[0].RowsCompared ||
			report.Tables[0].LeftRowCount != 2 || report.Tables[0].RightRowCount != 1 || len(report.Tables[0].SampleRows) != 0 {
			t.Fatalf("summary result: %s", output)
		}
	})
	t.Run("table", func(t *testing.T) {
		out := invokeCLI(t, "diff", left, right, "--table", "users")
		for _, expected := range []string{"Database comparison", "Left rows", "Right rows", "users", "data-changed", "updated"} {
			if !strings.Contains(out, expected) {
				t.Fatalf("table missing %q in %s", expected, out)
			}
		}
	})
}

func TestCLIDiffUsage(t *testing.T) {
	for _, test := range []struct {
		name string
		args []string
		want string
	}{
		{"alias", []string{"left.db", "--compare", "right.db", "--limit=-1"}, "--limit must be nonnegative"},
		{"diff", []string{"diff", "left.db", "right.db", "--tui", "--limit=-1"}, "--limit must be nonnegative"},
		{"two formats", []string{"diff", "left.db", "right.db", "--json", "--md"}, "choose one"},
		{"TUI with format", []string{"diff", "left.db", "right.db", "--tui", "--json"}, "cannot be combined"},
	} {
		t.Run(test.name, func(t *testing.T) {
			cli := newCLI(test.args, oden.WithPath(""), oden.WithStdio(strings.NewReader(""), io.Discard, io.Discard))
			err := cli.Run(t.Context())
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("dispatch %v: %v", test.args, err)
			}
		})
	}
}
