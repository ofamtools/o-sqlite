// Package sqlite is the SQLite I/O adapter for the schema and query value types.
package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"

	_ "modernc.org/sqlite" // Register the pure-Go database/sql driver.
)

// Engine is an open SQLite database. Its query methods accept concurrent calls.
type Engine struct {
	db       *sql.DB
	path     string
	readOnly bool
}

// Open opens path in the requested mode and verifies that its schema is readable.
// The special path :memory: opens a writable, private in-memory database.
func Open(path string, readOnly bool) (*Engine, error) {
	return openEngine(context.Background(), path, readOnly)
}

func openEngine(ctx context.Context, path string, readOnly bool) (*Engine, error) {
	if path == "" {
		return nil, errors.New("open SQLite: path is empty")
	}

	dsn := path
	inMemory := path == ":memory:"
	if inMemory {
		readOnly = false
	} else {
		abs, err := filepath.Abs(path)
		if err != nil {
			return nil, fmt.Errorf("resolve SQLite path %q: %w", path, err)
		}
		uri := url.URL{Path: filepath.ToSlash(abs)}
		dsn = "file:" + uri.EscapedPath()
		if readOnly {
			dsn += "?mode=ro"
		}
	}

	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open SQLite %q: %w", path, err)
	}
	if inMemory {
		// An unadorned :memory: database belongs to one connection.
		db.SetMaxOpenConns(1)
		db.SetMaxIdleConns(1)
	}
	var objects int64
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM main.sqlite_master").Scan(&objects); err != nil {
		db.Close()
		return nil, fmt.Errorf("open SQLite %q: %w", path, err)
	}
	return &Engine{db: db, path: path, readOnly: readOnly}, nil
}

// Close releases the database connections.
func (e *Engine) Close() error { return e.db.Close() }

// Path returns the path supplied to Open.
func (e *Engine) Path() string { return e.path }

// ReadOnly reports whether the main database was opened in read-only mode.
func (e *Engine) ReadOnly() bool { return e.readOnly }
