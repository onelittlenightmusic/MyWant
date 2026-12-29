package server

// handlers_traces.go — the traces kept (core/trace_store.go), read here:
//
//	GET /api/v1/traces?since=2h&until=…&want=<id>&character=<id>&limit=50
//	GET /api/v1/traces/{id}
//	GET /api/v1/traces/files
//
// Read from the files whether or not a receiver is set: everything is kept
// here first.

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gorilla/mux"

	mywant "mywant/engine/core"
)

// traceTime is an RFC 3339 time, or a duration back from now (2h, 7d).
func traceTime(v string, now time.Time) (time.Time, bool) {
	v = strings.TrimSpace(v)
	if v == "" {
		return time.Time{}, true
	}
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return t, true
	}
	if strings.HasSuffix(v, "d") {
		if n, err := strconv.Atoi(strings.TrimSuffix(v, "d")); err == nil {
			return now.Add(-time.Duration(n) * 24 * time.Hour), true
		}
	}
	if d, err := time.ParseDuration(v); err == nil {
		return now.Add(-d), true
	}
	return time.Time{}, false
}

func (s *Server) listTraces(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	now := time.Now()
	since, ok1 := traceTime(q.Get("since"), now)
	until, ok2 := traceTime(q.Get("until"), now)
	if !ok1 || !ok2 {
		s.JSONError(w, r, http.StatusBadRequest, "since/until: RFC 3339 or a duration back (2h, 7d)", "")
		return
	}
	if q.Get("since") == "" {
		since = now.Add(-24 * time.Hour)
	}
	limit, _ := strconv.Atoi(q.Get("limit"))
	list, err := mywant.ListTraces(mywant.TraceFilter{Since: since, Until: until, WantID: q.Get("want"), Character: q.Get("character"), Limit: limit})
	if err != nil {
		s.JSONError(w, r, http.StatusInternalServerError, "reading traces", err.Error())
		return
	}
	if list == nil {
		list = []mywant.TraceSummary{}
	}
	s.JSONResponse(w, http.StatusOK, map[string]any{"traces": list, "on": mywant.TracingOn()})
}

func (s *Server) getTrace(w http.ResponseWriter, r *http.Request) {
	id := mux.Vars(r)["id"]
	if sc := mywant.SpanContextOf(id); sc.IsValid() { // a traceparent given
		id = sc.TraceID().String()
	}
	d, err := mywant.GetTrace(id)
	if err != nil {
		s.JSONError(w, r, http.StatusBadRequest, "reading the trace", err.Error())
		return
	}
	if len(d.Spans) == 0 && len(d.Logs) == 0 {
		s.JSONError(w, r, http.StatusNotFound, "no such trace kept", id)
		return
	}
	s.JSONResponse(w, http.StatusOK, d)
}

func (s *Server) listTraceFiles(w http.ResponseWriter, r *http.Request) {
	files := mywant.TraceFiles()
	if files == nil {
		files = []string{}
	}
	s.JSONResponse(w, http.StatusOK, map[string]any{"files": files})
}
