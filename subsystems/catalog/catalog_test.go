package catalog_test

import (
	"bytes"
	"encoding/json"
	"io"
	"slices"
	"strings"
	"testing"

	"ofam.dev/o-sqlite/subsystems/catalog"
	"ofam.dev/ochazuke/cli"
	"ofam.dev/ochazuke/config"
	"ofam.dev/ochazuke/core"
	"ofam.dev/oden"
)

func TestDefaultBindings(t *testing.T) {
	c, err := catalog.LoadDefaults()
	if err != nil {
		t.Fatal(err)
	}

	registry := core.DefaultRegistry()
	for _, verb := range c.Verbs {
		if verb.ID == "" || verb.Description == "" {
			t.Fatalf("incomplete verb: %+v", verb)
		}
		if _, exists := registry.Lookup(verb.ID); exists {
			t.Fatalf("duplicate command %q", verb.ID)
		}
		registry.Register(verb)
	}

	var output bytes.Buffer
	app := cli.NewApp(cli.AppInfo{
		Name:     "o-sqlite",
		Modes:    func() []core.Mode { return c.Modes },
		Bindings: func() []core.Binding { return c.Bindings },
		Specs:    func() []core.CommandSpec { return c.Verbs },
	}, []string{"binding", "check", "--json"}, oden.WithPath(""),
		oden.WithStdio(strings.NewReader(""), &output, io.Discard))
	if err := app.Run(t.Context()); err != nil {
		t.Fatalf("binding check: %v; output: %s", err, &output)
	}
	var report cli.BindingCheckReport
	if err := json.NewDecoder(&output).Decode(&report); err != nil {
		t.Fatal(err)
	}
	if !report.OK || report.Checked != len(c.Bindings) {
		t.Fatalf("binding check: %+v", report)
	}
	// The generic analyzer marks Ctrl+C as terminal-reserved. Here it is
	// deliberately routed to the app's clean quit action.
	if len(report.Issues) != 1 || report.Issues[0].Kind != "reserved" ||
		report.Issues[0].Keys != "ctrl+c" || report.Issues[0].Command != core.CmdAppQuit {
		t.Fatalf("binding check: %+v", report)
	}

	keymap, err := core.NewKeymap(c.Modes, c.Bindings, c.Verbs...)
	if err != nil {
		t.Fatal(err)
	}
	keymap.Settings = c.Settings.Merged
	for _, row := range []struct {
		key   string
		scope string
		want  string
	}{
		{"/", "query", "query.trigger"},
		{"/", "trait.filter", "query.trigger"},
		{"F", "trait.filter", "filter.start"},
		{"n", "trait.filter", "motion.down"},
		{"N", "trait.filter", "motion.up"},
	} {
		query := core.KeyQuery{Mode: "normal", Key: row.key, Chain: []core.ContextFrame{
			{Scope: row.scope, Facts: map[string]any{"hasFilter": true}},
		}}
		if got := keymap.Resolve(query); got.Outcome != core.Matched || got.Command.ID != row.want {
			t.Errorf("%s in %s: %+v, want %s", row.key, row.scope, got, row.want)
		}
	}
	query := core.KeyQuery{Mode: "normal", Key: "pgdown"}
	if got := keymap.Resolve(query); got.Outcome != core.Matched || got.Command.ID != "motion.page.down" {
		t.Fatalf("page-down alias: %+v", got)
	}
	overrides, err := config.LoadSettings([]byte(`{"keys.aliases": false}`), c.Settings.Merged())
	if err != nil {
		t.Fatal(err)
	}
	keymap.Settings = overrides.Merged
	if got := keymap.Resolve(query); got.Outcome == core.Matched {
		t.Fatalf("disabled alias dispatched: %+v", got)
	}
}

func TestDefaultSettingsAndThemes(t *testing.T) {
	c, err := catalog.LoadDefaults()
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]any{
		"query.defaultLimit": float64(200),
		"query.autoRun":      true,
		"query.readOnly":     true,
		"ui.style":           "workbench",
		"ui.dimUnfocused":    true,
		"theme":              "default",
		"focus.color":        "theme",
		"web.enabled":        false,
		"web.port":           float64(0),
		"picker.hintKeys":    true,
		"keys.aliases":       true,
	} {
		if got, ok := c.Settings.Raw(name); !ok || got != want {
			t.Errorf("setting %s = %v (exists: %t), want %v", name, got, ok, want)
		}
	}

	var names []string
	for _, theme := range c.Themes {
		names = append(names, theme.Name)
		if issues := theme.CheckTokens(); len(issues) != 0 {
			t.Errorf("%s: %v", theme.Name, issues)
		}
		for role := range theme.Roles {
			if theme.Color(role) == "" {
				t.Errorf("%s: unresolved color role %s", theme.Name, role)
			}
		}
		if theme.Tone("panel.focus.border").Fg != theme.Color("focus") ||
			theme.Tone("panel.focus.title").Fg != theme.Color("focus") ||
			theme.Tone("panel.focus.bg").Bg != theme.Color("surface.focus") ||
			!theme.Tone("panel.unfocused").Dim {
			t.Errorf("%s: workbench panel tones are missing or inconsistent", theme.Name)
		}
	}
	if want := []string{"obsidian-indigo", "default", "abyssal-teal", "carbon-amber", "paper-ink"}; !slices.Equal(names, want) {
		t.Errorf("theme names = %v, want %v", names, want)
	}
}
