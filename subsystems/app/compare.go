package app

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"ofam.dev/o-sqlite/subsystems/catalog"
	"ofam.dev/o-sqlite/subsystems/presentation"
	"ofam.dev/o-sqlite/subsystems/sqlite"
	"ofam.dev/o-sqlite/subsystems/values"
	"ofam.dev/ochazuke/core"
)

const compareFinished = "effect.compare.finished"

type compareSession struct {
	options sqlite.DiffOptions
	view    presentation.CompareState
}

// NewCompare opens the same workbench with a comparison page. It owns the
// borrowed web/query engine for the left side and releases it on Close.
func NewCompare(ctx context.Context, left, right string, diffOpts sqlite.DiffOptions, cfg catalog.Catalog, opts Options) (*App, error) {
	if cfg.Settings == nil {
		return nil, errors.New("workbench requires a settings catalog")
	}
	page, exists := cfg.Pages["compare"]
	if !exists || page.Layout.Kind == "" || page.Mode == "" {
		return nil, errors.New("catalog is missing a compare page")
	}
	overview := diffOpts
	overview.Summary = true
	report, err := sqlite.Compare(ctx, left, right, overview)
	if err != nil {
		return nil, err
	}
	db, err := sqlite.Open(left, true)
	if err != nil {
		return nil, err
	}
	comparison := &compareSession{options: diffOpts, view: presentation.CompareState{
		Report: report,
		Layout: cfg.Settings.String("compare.layout", "split"),
		Kind:   cfg.Settings.String("compare.kind", "all"),
	}}
	if !presentation.HasComparisonLayout(presentation.ViewState{Layout: &page.Layout}, comparison.view.Layout) {
		return nil, errors.Join(fmt.Errorf("unknown comparison layout %q", comparison.view.Layout), db.Close())
	}
	if diffOpts.Summary {
		page.Initial = ""
	}
	a, err := newWorkbench(ctx, db, cfg, opts, comparisonSchema(report), page, comparison)
	if err != nil {
		return nil, errors.Join(err, db.Close())
	}
	a.ownDB = true
	return a, nil
}

func comparisonSchema(report values.DBDiffReport) values.DatabaseSchema {
	schema := values.DatabaseSchema{Path: report.LeftPath}
	for _, entry := range report.Tables {
		if entry.SchemaDiff.LeftKind == "" {
			continue
		}
		object := values.TableSchema{
			Name: entry.Name, Kind: entry.SchemaDiff.LeftKind, SQL: entry.SchemaDiff.LeftSQL, RowCount: entry.LeftRowCount,
		}
		switch object.Kind {
		case "table":
			schema.Tables = append(schema.Tables, object)
		case "view":
			schema.Views = append(schema.Views, object)
		}
	}
	return schema
}

func (a *App) compareInspect(s core.State, _ core.Command) core.StepResult {
	if a.compare == nil {
		return a.fail(s, errors.New("open two databases to compare rows"))
	}
	table, ok := presentation.SelectedComparison(a.view)
	if !ok || table.ObjectKind == "view" {
		return core.Next(a.focus(s))
	}
	comparison := &a.compare.view
	opts := a.compare.options
	opts.Summary, opts.Kind = false, comparison.Kind
	comparison.Pending, comparison.Error = table.Name, ""
	comparison.Detail = nil
	a.view.ResultCursor, a.view.ResultColumn = 0, 0
	left, right := comparison.Report.LeftPath, comparison.Report.RightPath
	return core.Next(a.focus(s), a.async("compare", compareFinished, func(ctx context.Context) (any, error) {
		detail, err := sqlite.DiffTableRows(ctx, left, right, table.Name, opts)
		return compareResponse{name: table.Name, table: detail, err: err}, nil
	}))
}

type compareResponse struct {
	name  string
	table values.TableDiff
	err   error
}

func (a *App) compareFinished(s core.State, cmd core.Command) core.StepResult {
	response, ok := cmd.Args["value"].(compareResponse)
	if !ok {
		return core.Next(s)
	}
	comparison := &a.compare.view
	comparison.Pending = ""
	if response.err != nil {
		comparison.ErrorName, comparison.Error = response.name, response.err.Error()
	} else {
		comparison.Detail = &response.table
		overview := response.table
		overview.SampleRows = nil
		for i := range comparison.Report.Tables {
			if comparison.Report.Tables[i].Name == response.name {
				comparison.Report.Tables[i] = overview
				break
			}
		}
	}
	return core.Next(a.focus(s))
}

func (a *App) compareLayout(s core.State, cmd core.Command) core.StepResult {
	if a.compare == nil {
		return a.fail(s, errors.New("open two databases to change comparison layout"))
	}
	id := cmd.Arg("id")
	if layouts := a.page.LayoutOrder; id == "" && len(layouts) > 0 {
		current := slices.Index(layouts, a.compare.view.Layout)
		id = layouts[(current+1)%len(layouts)]
	}
	if !presentation.HasComparisonLayout(a.view, id) {
		return a.fail(s, fmt.Errorf("unknown comparison layout %q", id))
	}
	a.compare.view.Layout = id
	a.view.ResultColumn = 0
	return core.Next(a.focus(s))
}

func (a *App) compareKind(s core.State, cmd core.Command) core.StepResult {
	if a.compare == nil {
		return a.fail(s, errors.New("open two databases to filter row differences"))
	}
	a.compare.view.Kind = cmd.Arg("id")
	return a.compareInspect(s, core.Command{})
}
