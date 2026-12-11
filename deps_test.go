package main

import (
	"go/parser"
	"go/token"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const subsystemImport = "ofam.dev/o-sqlite/subsystems/"

func subsystemOf(path string) string {
	parts := strings.Split(filepath.ToSlash(path), "/")
	if len(parts) >= 3 && parts[0] == "subsystems" {
		return parts[1]
	}
	return ""
}

func TestDependencyBoundaries(t *testing.T) {
	downward := map[string][]string{
		"app":          {"builder", "catalog", "formats", "presentation", "sqlite", "values", "web"},
		"builder":      {"values"},
		"catalog":      {"values"},
		"formats":      {"values"},
		"presentation": {"values"},
		"sqlite":       {"values"},
		"values":       {},
		"web":          {"builder", "formats", "sqlite", "values"},
	}
	for _, path := range goSources(t, false) {
		owner := subsystemOf(path)
		if owner == "" {
			continue
		}
		allowed, declared := downward[owner]
		if !declared {
			t.Errorf("%s has no declared subsystem boundary", path)
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, spec := range file.Imports {
			imported, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				t.Fatal(err)
			}
			if target, internal := strings.CutPrefix(imported, subsystemImport); internal {
				peer, _, _ := strings.Cut(target, "/")
				if peer != owner && !slices.Contains(allowed, peer) {
					t.Errorf("%s cannot import %s", path, imported)
				}
			}

			if owner == "values" || owner == "presentation" {
				first, _, _ := strings.Cut(imported, "/")
				switch first {
				case "C", "database", "net", "os", "syscall", "unsafe":
					t.Errorf("%s cannot import %s", path, imported)
				}
			}
			if owner == "values" {
				first, _, _ := strings.Cut(imported, "/")
				if strings.ContainsRune(first, '.') {
					t.Errorf("%s must only depend on standard library packages, got %s", path, imported)
				}
			}
			if owner == "presentation" && !strings.HasPrefix(imported, subsystemImport) {
				if strings.Contains(imported, "bubbletea") || strings.Contains(imported, "sqlite") {
					t.Errorf("%s cannot import %s", path, imported)
				}
			}
		}
	}
}
