package app

import (
	"context"
	"fmt"
	"net"
	"os/exec"
	"runtime"
	"strconv"

	"ofam.dev/o-sqlite/subsystems/web"
	"ofam.dev/ochazuke/core"
)

// OpenURL opens a workbench URL in the user's browser.
func OpenURL(url string) error {
	switch runtime.GOOS {
	case "darwin":
		return exec.Command("open", url).Run()
	case "windows":
		return exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Run()
	default:
		return exec.Command("xdg-open", url).Run()
	}
}

func (a *App) webStartServer(s core.State, _ core.Command) core.StepResult {
	if a.http != nil {
		return core.Next(s)
	}
	opts := web.Options{
		Addr:    net.JoinHostPort("127.0.0.1", strconv.Itoa(a.port)),
		MaxRows: a.limit, ReadOnly: a.db.ReadOnly(),
	}
	if a.compare != nil {
		comparison := a.compare.view
		diff := a.compare.options
		diff.Kind = comparison.Kind
		opts.Compare = &web.CompareOptions{
			LeftPath: comparison.Report.LeftPath, RightPath: comparison.Report.RightPath,
			Diff: diff, Layout: comparison.Layout,
		}
	}
	srv := web.New(a.db, opts)
	// The app stops the listener and drains requests before the owner closes
	// the borrowed SQLite engine.
	url, err := srv.Start(context.WithoutCancel(a.ctx))
	if err != nil {
		return a.fail(s, err)
	}
	a.http = srv
	a.view.WebURL, a.view.Status = url, "Web UI · "+url
	return core.Next(s, a.async("browser", browserFinished, func(context.Context) (any, error) {
		return url, a.open(url)
	}))
}

func (a *App) webToggle(s core.State, cmd core.Command) core.StepResult {
	if a.http == nil {
		return a.webStartServer(s, cmd)
	}
	err := a.http.Close()
	a.http = nil
	a.view.WebURL = ""
	if err != nil {
		return a.fail(s, err)
	}
	a.view.Status = "Web UI stopped"
	return core.Next(s)
}

func (a *App) browserFinished(s core.State, cmd core.Command) core.StepResult {
	if err, ok := cmd.Args["error"].(error); ok && err != nil && cmd.Args["value"] == a.view.WebURL {
		return a.fail(s, fmt.Errorf("open browser: %w", err))
	}
	return core.Next(s)
}
