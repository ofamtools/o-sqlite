package app

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"ofam.dev/o-sqlite/subsystems/formats"
	"ofam.dev/ochazuke/core"
)

func (a *App) resultExport(s core.State, cmd core.Command) core.StepResult {
	format := cmd.Arg("format")
	if format == "" {
		format = cmd.Arg("id")
	}
	if format == "" && a.dialog == nil {
		return a.overlayOpen(s, core.Command{Args: map[string]any{"id": "export"}})
	}
	if len(a.view.Result.Columns) == 0 || a.view.Result.Error != "" {
		return a.fail(s, errors.New("run a successful query before exporting"))
	}
	path := cmd.Arg("path")
	if path == "" {
		path = cmd.Arg("text")
	}
	if path == "" {
		if a.dialog != nil {
			return a.fail(s, errors.New("enter a file path or - for standard output"))
		}
		return a.overlayOpen(s, core.Command{Args: map[string]any{"id": "export-path", "format": format}})
	}
	var data bytes.Buffer
	if err := formats.WriteResult(&data, format, a.view.Result); err != nil {
		return a.fail(s, err)
	}
	if path == "-" {
		// Let Bubble Tea leave the alternate screen before writing the export.
		a.stdout = data.Bytes()
		return a.dispatch(s, core.Command{ID: core.CmdAppQuit})
	}
	if err := publishExport(path, &data); err != nil {
		return a.fail(s, fmt.Errorf("export %q: %w", path, err))
	}
	if a.dialog != nil {
		s = a.overlayClose(s, core.Command{}).State
	}
	a.view.Status = "Exported " + path
	return core.Next(a.focus(s))
}

// publishExport publishes complete bytes without replacing an existing file.
func publishExport(path string, data *bytes.Buffer) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".o-sqlite-export-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, writeErr := data.WriteTo(file)
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return err
	}
	return os.Link(file.Name(), path)
}
