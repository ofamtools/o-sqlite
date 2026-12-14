package web

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"ofam.dev/o-sqlite/subsystems/sqlite"
	"ofam.dev/o-sqlite/subsystems/values"
)

func (s *Server) diff(w http.ResponseWriter, r *http.Request) {
	comparison := s.opts.Compare
	opts, err := diffQuery(r, comparison.Diff)
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	report, err := sqlite.Compare(r.Context(), comparison.LeftPath, comparison.RightPath, opts)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, sqlite.ErrDiffObjectNotFound) {
			status = http.StatusNotFound
		}
		fail(w, status, err)
		return
	}
	respond(w, http.StatusOK, report)
}

func diffQuery(r *http.Request, opts sqlite.DiffOptions) (sqlite.DiffOptions, error) {
	query := r.URL.Query()
	if query.Has("table") {
		opts.Table = query.Get("table")
	}
	if query.Has("limit") {
		limit, err := strconv.Atoi(query.Get("limit"))
		if err != nil || limit < 0 {
			return opts, errors.New("limit must be a nonnegative integer")
		}
		opts.Limit = limit
	}
	if query.Has("summary") {
		summary, err := strconv.ParseBool(query.Get("summary"))
		if err != nil {
			return opts, errors.New("summary must be a boolean")
		}
		opts.Summary = summary
	}
	if query.Has("kind") {
		switch kind := query.Get("kind"); kind {
		case "all", values.DiffChanged, values.DiffOnlyLeft, values.DiffOnlyRight:
			opts.Kind = kind
		default:
			return opts, fmt.Errorf("unknown diff kind %q", kind)
		}
	}
	return opts, nil
}
