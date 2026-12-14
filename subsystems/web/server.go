// Package web provides an opt-in, embedded local SQLite workbench.
package web

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"html/template"
	"net"
	"net/http"
	"sync"
	"time"

	"ofam.dev/o-sqlite/subsystems/sqlite"
)

//go:embed static/index.html
var indexHTML []byte

var index = template.Must(template.New("workbench").Parse(string(indexHTML)))

// CompareOptions selects a pair of SQLite files for the comparison workbench.
type CompareOptions struct {
	LeftPath  string
	RightPath string
	Diff      sqlite.DiffOptions
	Layout    string
}

// Options configures the optional HTTP surface. ReadOnly describes the mode
// requested by the caller; the supplied engine owns and reports its actual mode.
type Options struct {
	Addr     string
	MaxRows  int
	ReadOnly bool
	Compare  *CompareOptions
}

// Server borrows its engine; Close stops HTTP without closing the database.
type Server struct {
	engine  *sqlite.Engine
	opts    Options
	handler http.Handler
	mu      sync.Mutex
	http    *http.Server
	url     string
	done    chan struct{}
	closed  bool
}

func New(engine *sqlite.Engine, opts Options) *Server {
	if opts.Addr == "" {
		opts.Addr = "127.0.0.1:0"
	}
	if opts.MaxRows == 0 {
		opts.MaxRows = 200
	}
	s := &Server{engine: engine, opts: opts, done: make(chan struct{})}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/schema", s.schema)
	mux.HandleFunc("POST /api/build", s.build)
	mux.HandleFunc("POST /api/query", s.query)
	mux.HandleFunc("GET /api/distinct", s.distinct)
	mux.HandleFunc("GET /api/suggest/joins", s.joins)
	mux.HandleFunc("POST /api/export", s.export)
	page := struct {
		CompareLayout  string
		CompareKind    string
		CompareSummary bool
	}{}
	if opts.Compare != nil {
		page.CompareLayout = opts.Compare.Layout
		page.CompareKind = opts.Compare.Diff.Kind
		page.CompareSummary = opts.Compare.Diff.Summary
		if page.CompareLayout != "unified" {
			page.CompareLayout = "split"
		}
		mux.HandleFunc("GET /api/diff", s.diff)
	}
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		_ = index.Execute(w, page)
	})
	s.handler = mux
	return s
}

func (s *Server) Handler() http.Handler { return s.handler }

// Start binds IPv4 loopback only and returns the exact listening URL.
func (s *Server) Start(ctx context.Context) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return "", errors.New("web server is closed")
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if s.http != nil {
		return s.url, nil
	}
	host, port, err := net.SplitHostPort(s.opts.Addr)
	if err != nil {
		return "", fmt.Errorf("web address: %w", err)
	}
	if host != "127.0.0.1" {
		return "", errors.New("web address must use 127.0.0.1")
	}
	listener, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", port))
	if err != nil {
		return "", err
	}
	s.http = &http.Server{Handler: s.handler, ReadHeaderTimeout: 5 * time.Second, BaseContext: func(net.Listener) context.Context { return ctx }}
	s.url = "http://" + listener.Addr().String()
	go func() { _ = s.http.Serve(listener) }()
	go func() {
		select {
		case <-ctx.Done():
			_ = s.Close()
		case <-s.done:
		}
	}()
	return s.url, nil
}

func (s *Server) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	close(s.done)
	server := s.http
	s.mu.Unlock()
	if server == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := server.Shutdown(ctx); err != nil {
		_ = server.Close()
		return err
	}
	return nil
}
