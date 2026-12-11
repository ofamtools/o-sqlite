// Package catalog loads o-sqlite's declarative settings, keymap, themes and
// command specifications.
package catalog

import (
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"

	"ofam.dev/ochazuke/config"
	"ofam.dev/ochazuke/core"
	"ofam.dev/ochazuke/ui"
)

//go:embed defaults/*.json
var defaults embed.FS

// Catalog contains the definitions used by the TUI, CLI and web surfaces.
type Catalog struct {
	Modes    []core.Mode
	Bindings []core.Binding
	Settings *config.Settings
	Themes   []ui.Theme
	Verbs    []core.CommandSpec
}

// LoadDefaults loads a fresh copy of the packaged definitions.
func LoadDefaults() (Catalog, error) {
	files, err := fs.Sub(defaults, "defaults")
	if err != nil {
		return Catalog{}, err
	}
	return Load(files)
}

// Load reads bindings.json, settings.json, themes.json and verbs.json from
// files. Packaged definitions and supplied catalogs use the same decoder.
func Load(files fs.FS) (Catalog, error) {
	var out Catalog
	bindingData, err := fs.ReadFile(files, "bindings.json")
	if err != nil {
		return Catalog{}, err
	}
	var keymap struct {
		Modes []core.Mode `json:"modes"`
	}
	if err := json.Unmarshal(config.StripJSONC(bindingData), &keymap); err != nil {
		return Catalog{}, fmt.Errorf("bindings.json modes: %w", err)
	}
	out.Modes = keymap.Modes
	out.Bindings, err = config.LoadBindings(bindingData)
	if err != nil {
		return Catalog{}, fmt.Errorf("bindings.json: %w", err)
	}

	settingData, err := fs.ReadFile(files, "settings.json")
	if err != nil {
		return Catalog{}, err
	}
	out.Settings, err = config.LoadSettings(settingData, nil)
	if err != nil {
		return Catalog{}, fmt.Errorf("settings.json: %w", err)
	}

	themeData, err := fs.ReadFile(files, "themes.json")
	if err != nil {
		return Catalog{}, err
	}
	out.Themes, err = loadThemes(themeData)
	if err != nil {
		return Catalog{}, fmt.Errorf("themes.json: %w", err)
	}

	verbData, err := fs.ReadFile(files, "verbs.json")
	if err != nil {
		return Catalog{}, err
	}
	if err := json.Unmarshal(config.StripJSONC(verbData), &out.Verbs); err != nil {
		return Catalog{}, fmt.Errorf("verbs.json: %w", err)
	}
	return out, nil
}

func loadThemes(data []byte) ([]ui.Theme, error) {
	var entries []json.RawMessage
	if err := json.Unmarshal(config.StripJSONC(data), &entries); err != nil {
		return nil, err
	}
	out := make([]ui.Theme, 0, len(entries))
	for i, entry := range entries {
		var header struct {
			Dark bool `json:"dark"`
		}
		if err := json.Unmarshal(entry, &header); err != nil {
			return nil, fmt.Errorf("entry %d: %w", i, err)
		}
		var base ui.Theme
		if header.Dark {
			base = ui.DefaultDarkTheme()
		} else {
			base = ui.DefaultLightTheme()
		}
		theme, err := config.LoadTheme(entry, base)
		if err != nil {
			return nil, fmt.Errorf("entry %d: %w", i, err)
		}
		out = append(out, theme)
	}
	return out, nil
}
