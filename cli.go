package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"ofam.dev/o-sqlite/subsystems/app"
	"ofam.dev/o-sqlite/subsystems/catalog"
	"ofam.dev/o-sqlite/subsystems/formats"
	"ofam.dev/o-sqlite/subsystems/sqlite"
	"ofam.dev/o-sqlite/subsystems/values"
	"ofam.dev/o-sqlite/subsystems/web"
	ochacli "ofam.dev/ochazuke/cli"
	"ofam.dev/ochazuke/config"
	"ofam.dev/oden"
)

const launchUsage = "<db.sqlite> [--compare RIGHT.db] [--rw] [--web] [--port N] [--theme NAME] [--limit N]"
const diffUsage = "<left.db> <right.db> [--json|--md] [--table NAME] [--limit N] [--summary] [--tui]"

var compareSelectionParams = []oden.Parameter{
	{Name: "table", Type: "string", Description: "Compare a single table or view"},
	{Name: "summary", Type: "bool", Description: "Compare schema and row counts without scanning for row differences"},
}

var diffParams = append([]oden.Parameter{
	{Name: "limit", Type: "int", Description: "Maximum samples per table (default 200, 0 for all)"},
	{Name: "md", Type: "bool", Description: "Write Markdown"},
	{Name: "tui", Type: "bool", Description: "Open the interactive comparison workbench"},
}, compareSelectionParams...)

var launchParams = append([]oden.Parameter{
	{Name: "compare", Type: "string", Description: "Compare against a second SQLite database"},
	{Name: "rw", Type: "bool", Description: "Open the database for reading and writing"},
	{Name: "web", Type: "bool", Description: "Start and open the local web workbench"},
	{Name: "port", Type: "int", Description: "Web port (0 chooses a free port)"},
	{Name: "theme", Type: "string", Description: "Workbench theme name"},
	{Name: "limit", Type: "int", Description: "Default query row limit or comparison samples per table"},
}, compareSelectionParams...)

var webParams = append([]oden.Parameter{
	{Name: "compare", Type: "string", Description: "Compare against a second SQLite database"},
	{Name: "limit", Type: "int", Description: "Maximum comparison samples per table (default 200, 0 for all)"},
	{Name: "rw", Type: "bool", Description: "Open the database for reading and writing"},
	{Name: "port", Type: "int", Description: "Web port (0 chooses a free port)"},
	{Name: "addr", Type: "string", Default: "127.0.0.1:0", Description: "Loopback listening address"},
	{Name: "no-open", Type: "bool", Description: "Print the URL without opening a browser"},
}, compareSelectionParams...)

var queryParams = []oden.Parameter{
	{Name: "limit", Type: "int", Description: "Maximum rows to return (default 200, 0 for all)"},
	{Name: "csv", Type: "bool", Description: "Write CSV"},
	{Name: "md", Type: "bool", Description: "Write Markdown"},
}

func newCLI(args []string, opts ...oden.Option) *oden.App {
	opts = append([]oden.Option{oden.WithBuiltins()}, opts...)
	cli := oden.New("o-sqlite", args, opts...)
	cli.HelpText = "o-sqlite " + launchUsage + "  Open the terminal workbench\n" +
		"Load settings.json from $O_SQLITE_CONFIG_DIR, $XDG_CONFIG_HOME/o-sqlite, or ~/.config/o-sqlite."
	cli.Default = func(ctx context.Context, args []string) error {
		if len(args) == 0 {
			cli.Help(cli.Stdout)
			return nil
		}
		p, err := oden.ParseFlags(args, launchParams)
		if err != nil {
			return &oden.ExitError{Code: 2, Err: err}
		}
		if len(p.Positional()) != 1 {
			return &oden.ExitError{Code: 2, Err: fmt.Errorf("usage: o-sqlite %s", launchUsage)}
		}
		return launchTUI(ctx, p, cli.Stdout)
	}
	cli.Add(
		command("tables", "List database tables and views", "<db.sqlite> [--json]", 1, 1, nil, listTables),
		command("schema", "Inspect database schema", "<db.sqlite> [table] [--json]", 1, 2, nil, showSchema),
		command("query", "Run SQL and write the results", "<db.sqlite> \"<sql>\" [--json|--csv|--md] [--limit N]", 2, 2, queryParams, runQuery),
		command("diff", "Compare two SQLite databases", diffUsage, 2, 2, diffParams, runDiff),
		command("web", "Serve the local web workbench", "<db.sqlite> [--compare RIGHT.db] [--table NAME] [--limit N] [--summary] [--port N] [--addr HOST:PORT] [--no-open] [--rw]", 1, 1, webParams, runWeb),
		oden.Command{Name: "binding", Summary: "List and check workbench key bindings", Children: []oden.Command{
			command("list", "List effective bindings", "[--json]", 0, 0, nil, listBindings),
			command("check", "Validate workbench bindings", "[--json]", 0, 0, nil, checkBindings),
		}},
		oden.Command{
			Name: "version", Summary: "Print the version", Aliases: []string{"--version", "-v"},
			Handle: func(c *oden.Ctx) error {
				if len(c.Args) != 0 {
					return c.Usage("")
				}
				return c.Println("o-sqlite", Version)
			},
		},
	)
	return cli
}

func command(name, summary, usage string, minArgs, maxArgs int, params []oden.Parameter, run func(*oden.Ctx, oden.Parsed) error) oden.Command {
	return oden.Command{
		Name: name, Summary: summary, Usage: usage, Parameters: params,
		Handle: func(c *oden.Ctx) error {
			p, err := c.Parse(params)
			if err != nil {
				return &oden.ExitError{Code: 2, Err: err}
			}
			if n := len(p.Positional()); n < minArgs || n > maxArgs {
				return c.Usage(usage)
			}
			return run(c, p)
		},
	}
}

func configDir() string {
	if dir := os.Getenv("O_SQLITE_CONFIG_DIR"); dir != "" {
		return dir
	}
	if dir := os.Getenv("XDG_CONFIG_HOME"); dir != "" {
		return filepath.Join(dir, "o-sqlite")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".config", "o-sqlite")
}

func loadCatalog() (catalog.Catalog, error) {
	cfg, err := catalog.LoadDefaults()
	if err != nil {
		return catalog.Catalog{}, err
	}
	dir := configDir()
	if dir == "" {
		return cfg, nil
	}
	path := filepath.Join(dir, "settings.json")
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return catalog.Catalog{}, err
	}
	cfg.Settings, err = config.LoadSettings(data, cfg.Settings.Merged())
	if err != nil {
		return catalog.Catalog{}, fmt.Errorf("load %s: %w", path, err)
	}
	return cfg, nil
}

func launchTUI(ctx context.Context, p oden.Parsed, out io.Writer) error {
	if p.Has("compare") {
		return launchWorkbench(ctx, p, out, p.String("compare"), true)
	}
	if p.Has("table") || p.Bool("summary") {
		return &oden.ExitError{Code: 2, Err: errors.New("--table and --summary require --compare")}
	}
	return launchWorkbench(ctx, p, out, "", false)
}

func launchWorkbench(ctx context.Context, p oden.Parsed, out io.Writer, right string, compare bool) (err error) {
	cfg, err := loadCatalog()
	if err != nil {
		return err
	}
	settings := cfg.Settings.Merged()
	if p.Has("rw") {
		settings["query.readOnly"] = !p.Bool("rw")
	}
	if p.Has("web") {
		settings["web.enabled"] = p.Bool("web")
	}
	if p.Has("port") {
		settings["web.port"] = p.Int("port")
	}
	if p.Has("limit") && !compare {
		settings["query.defaultLimit"] = p.Int("limit")
	}
	if p.Has("theme") {
		settings["theme"] = p.String("theme")
	}
	cfg.Settings, err = config.LoadSettings(nil, settings)
	if err != nil {
		return err
	}
	if compare {
		opts, err := diffOptions(p, right)
		if err != nil {
			return err
		}
		workbench, err := app.NewCompare(ctx, p.Arg(0, ""), right, opts, cfg, app.Options{Output: out})
		if err != nil {
			return err
		}
		return workbench.Run()
	}
	engine, err := sqlite.Open(p.Arg(0, ""), cfg.Settings.Bool("query.readOnly", true))
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, engine.Close()) }()
	workbench, err := app.New(ctx, engine, cfg, app.Options{Output: out})
	if err != nil {
		return err
	}
	return workbench.Run()
}

func diffOptions(p oden.Parsed, right string) (sqlite.DiffOptions, error) {
	opts := sqlite.DiffOptions{Table: p.String("table"), Limit: sqlite.DefaultDiffLimit, Summary: p.Bool("summary")}
	if p.Has("limit") {
		opts.Limit = p.Int("limit")
	}
	var err error
	switch {
	case right == "":
		err = errors.New("the comparison database path is empty")
	case p.Bool("rw"):
		err = errors.New("comparison requires read-only databases")
	case opts.Limit < 0:
		err = errors.New("--limit must be nonnegative")
	}
	if err != nil {
		return sqlite.DiffOptions{}, &oden.ExitError{Code: 2, Err: err}
	}
	return opts, nil
}

func runDiff(c *oden.Ctx, p oden.Parsed) error {
	format := p.Format()
	if p.Bool("md") {
		if format != "table" {
			return &oden.ExitError{Code: 2, Err: errors.New("choose one of --json or --md")}
		}
		format = "md"
	}
	right := p.Arg(1, "")
	if p.Bool("tui") {
		if p.Bool("md") || p.Has("json") && p.Bool("json") || p.Has("format") {
			return &oden.ExitError{Code: 2, Err: errors.New("--tui opens the workbench and cannot be combined with an output format")}
		}
		return launchWorkbench(c, p, c.Stdout, right, true)
	}
	opts, err := diffOptions(p, right)
	if err != nil {
		return err
	}
	report, err := sqlite.Compare(c, p.Arg(0, ""), right, opts)
	if err != nil {
		return err
	}
	return formats.WriteDiff(c.Stdout, format, report)
}

func runWeb(c *oden.Ctx, p oden.Parsed) (err error) {
	if err := c.Err(); err != nil {
		return err
	}
	cfg, err := loadCatalog()
	if err != nil {
		return err
	}
	addr := p.String("addr")
	if p.Has("port") || !p.Has("addr") {
		host, _, err := net.SplitHostPort(addr)
		if err != nil {
			return fmt.Errorf("web address: %w", err)
		}
		port := cfg.Settings.Int("web.port", 0)
		if p.Has("port") {
			port = p.Int("port")
		}
		addr = net.JoinHostPort(host, strconv.Itoa(port))
	}
	readOnly := cfg.Settings.Bool("query.readOnly", true)
	if p.Has("rw") {
		readOnly = !p.Bool("rw")
	}
	var comparison *web.CompareOptions
	if p.Has("compare") {
		right := p.String("compare")
		opts, err := diffOptions(p, right)
		if err != nil {
			return err
		}
		opts.Kind = cfg.Settings.String("compare.kind", "all")
		// Validate both sources before publishing a listener.
		other, err := sqlite.Open(right, true)
		if err != nil {
			return err
		}
		if err := other.Close(); err != nil {
			return err
		}
		comparison = &web.CompareOptions{
			LeftPath: p.Arg(0, ""), RightPath: right, Diff: opts, Layout: cfg.Settings.String("compare.layout", "split"),
		}
		readOnly = true
	} else if p.Has("table") || p.Has("limit") || p.Bool("summary") {
		return &oden.ExitError{Code: 2, Err: errors.New("--table, --limit, and --summary require --compare")}
	}
	engine, err := sqlite.Open(p.Arg(0, ""), readOnly)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, engine.Close()) }()
	server := web.New(engine, web.Options{
		Addr: addr, MaxRows: cfg.Settings.Int("query.defaultLimit", 200), ReadOnly: engine.ReadOnly(), Compare: comparison,
	})

	// The command waits for Shutdown before closing the borrowed SQLite engine.
	url, err := server.Start(context.WithoutCancel(c))
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, server.Close()) }()
	if err := c.Println(url); err != nil {
		return err
	}
	if !p.Bool("no-open") && c.Err() == nil {
		if err := app.OpenURL(url); err != nil {
			fmt.Fprintf(c.Stderr, "open browser: %v\n", err)
		}
	}
	<-c.Done()
	return nil
}

func readSchema(ctx context.Context, path string) (schema values.DatabaseSchema, err error) {
	engine, err := sqlite.Open(path, true)
	if err != nil {
		return values.DatabaseSchema{}, err
	}
	defer func() { err = errors.Join(err, engine.Close()) }()
	return engine.Introspect(ctx)
}

func listTables(c *oden.Ctx, p oden.Parsed) error {
	schema, err := readSchema(c, p.Arg(0, ""))
	if err != nil {
		return err
	}
	tables := append(append([]values.TableSchema{}, schema.Tables...), schema.Views...)
	if p.Format() == "json" {
		return c.WriteJSON(tables)
	}
	rows := make([][]string, 0, len(tables))
	for _, table := range tables {
		rows = append(rows, []string{table.Name, table.Kind, strconv.FormatInt(table.RowCount, 10)})
	}
	return c.WriteTable([]string{"name", "kind", "rows"}, rows)
}

func showSchema(c *oden.Ctx, p oden.Parsed) error {
	schema, err := readSchema(c, p.Arg(0, ""))
	if err != nil {
		return err
	}
	tables := append(append([]values.TableSchema{}, schema.Tables...), schema.Views...)
	indexes := schema.Indexes
	if args := p.Positional(); len(args) == 2 {
		name := args[1]
		table, ok := schema.Table(name)
		if !ok {
			return fmt.Errorf("no table or view matches %q", name)
		}
		key := values.IdentifierKey(table.Name)
		selected := struct {
			values.TableSchema
			Indexes     []values.IndexSchema `json:"indexes"`
			ForeignKeys []values.ForeignKey  `json:"foreignKeys"`
		}{TableSchema: table, Indexes: []values.IndexSchema{}, ForeignKeys: []values.ForeignKey{}}
		for _, index := range schema.Indexes {
			if values.IdentifierKey(index.Table) == key {
				selected.Indexes = append(selected.Indexes, index)
			}
		}
		for _, fk := range schema.ForeignKeys {
			if values.IdentifierKey(fk.FromTable) == key || values.IdentifierKey(fk.ToTable) == key {
				selected.ForeignKeys = append(selected.ForeignKeys, fk)
			}
		}
		if p.Format() == "json" {
			return c.WriteJSON(selected)
		}
		tables, indexes = []values.TableSchema{table}, selected.Indexes
	} else if p.Format() == "json" {
		return c.WriteJSON(schema)
	}
	for _, table := range tables {
		sql := strings.TrimSuffix(strings.TrimSpace(table.SQL), ";")
		if err := c.Printf("%s;\n", sql); err != nil {
			return err
		}
	}
	if len(indexes) == 0 {
		return nil
	}
	rows := make([][]string, 0, len(indexes))
	for _, index := range indexes {
		rows = append(rows, []string{index.Name, index.Table, strings.Join(index.Columns, ", "), strconv.FormatBool(index.Unique)})
	}
	return c.WriteTable([]string{"index", "table", "columns", "unique"}, rows)
}

func runQuery(c *oden.Ctx, p oden.Parsed) (err error) {
	format := p.Format()
	for _, choice := range []string{"csv", "md"} {
		if p.Bool(choice) {
			if format != "table" {
				return &oden.ExitError{Code: 2, Err: errors.New("choose one of --json, --csv, or --md")}
			}
			format = choice
		}
	}
	sql := p.Arg(1, "")
	if strings.TrimSpace(sql) == "" {
		return &oden.ExitError{Code: 2, Err: errors.New("SQL query is empty")}
	}
	cfg, err := loadCatalog()
	if err != nil {
		return err
	}
	limit := cfg.Settings.Int("query.defaultLimit", 200)
	if p.Has("limit") {
		limit = p.Int("limit")
	}
	engine, err := sqlite.Open(p.Arg(0, ""), true)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, engine.Close()) }()
	result := engine.Execute(c, sql, limit)
	if result.Error != "" {
		return errors.New(result.Error)
	}
	if format != "table" {
		return formats.WriteResult(c.Stdout, format, result)
	}
	rows := make([][]string, len(result.Rows))
	for i, row := range result.Rows {
		rows[i] = make([]string, len(row))
		for j, cell := range row {
			rows[i][j] = values.CellText(cell)
		}
	}
	if err := c.WriteTable(result.Columns, rows); err != nil {
		return err
	}
	if result.Truncated {
		_, err := fmt.Fprintf(c.Stderr, "Limited to %d rows\n", len(result.Rows))
		return err
	}
	return nil
}

func listBindings(c *oden.Ctx, p oden.Parsed) error {
	cfg, err := loadCatalog()
	if err != nil {
		return err
	}
	if p.Format() == "json" {
		return c.WriteJSON(cfg.Bindings)
	}
	rows := make([][]string, 0, len(cfg.Bindings))
	for _, binding := range cfg.Bindings {
		keys := strings.Join(binding.Keys, " ")
		if binding.Class != "" {
			keys = binding.Class
		}
		action := binding.Command
		switch {
		case binding.As != "":
			action = "alias for " + binding.As
		case binding.Layer != nil:
			action = "layer " + binding.Layer.Name
		case binding.Unbind:
			action = "unbind"
		}
		rows = append(rows, []string{binding.Mode, binding.Scope, keys, action, binding.When, binding.Hint})
	}
	return c.WriteTable([]string{"mode", "scope", "keys", "action", "when", "hint"}, rows)
}

func checkBindings(c *oden.Ctx, p oden.Parsed) error {
	cfg, err := loadCatalog()
	if err != nil {
		return err
	}
	report := ochacli.BindingCheckReport{Checked: len(cfg.Bindings), Issues: []ochacli.BindingIssue{}}
	for _, diagnostic := range app.CheckBindings(cfg) {
		issue := ochacli.BindingIssue{
			Severity: diagnostic.Severity, Index: diagnostic.Index, Kind: "validation", Message: diagnostic.Message,
		}
		if i := diagnostic.Index; i >= 0 && i < len(cfg.Bindings) {
			binding := cfg.Bindings[i]
			issue.Mode, issue.Scope = binding.Mode, binding.Scope
			issue.Keys, issue.Command = strings.Join(binding.Keys, " "), binding.Command
		}
		if diagnostic.Severity == config.SevError {
			report.Errors++
		} else {
			report.Warnings++
		}
		report.Issues = append(report.Issues, issue)
	}
	report.OK = report.Errors == 0
	if p.Format() == "json" {
		if err := c.WriteJSON(report); err != nil {
			return err
		}
	} else {
		if err := c.Printf("%d bindings checked, %d errors, %d warnings\n", report.Checked, report.Errors, report.Warnings); err != nil {
			return err
		}
		for _, issue := range report.Issues {
			if err := c.Printf("%s [%d] %s\n", issue.Severity, issue.Index, issue.Message); err != nil {
				return err
			}
		}
	}
	if !report.OK {
		return fmt.Errorf("binding check failed: %d error(s)", report.Errors)
	}
	return nil
}
