package server

// http_trace.go — a request as a span: one that changes what is told — a
// want, a question, a notice, a murmur, a character, a plan, a visit answered
// (tracedRoutes) — or any that came with a traceparent (a caller tracing it). Others are not
// kept: the GUI puts its state, cursors and logs many times a minute (32,
// 31 and 24 in two minutes, measured), and a span each writes rows nothing
// reads. Streams (SSE) are never spans: they last as long as the page.

import (
	"net/http"
	"strings"

	"github.com/gorilla/mux"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"

	mywant "mywant/engine/core"
)

type statusWriter struct {
	http.ResponseWriter
	code int
}

func (w *statusWriter) WriteHeader(code int) {
	w.code = code
	w.ResponseWriter.WriteHeader(code)
}

// Flush passes on, for what streams.
func (w *statusWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// tracedRoutes: what a change to is kept as a span.
var tracedRoutes = []string{"/api/v1/wants", "/api/v1/asks", "/api/v1/notices", "/api/v1/notifications",
	"/api/v1/murmurs", "/api/v1/characters", "/api/v1/hear", "/api/v1/plans", "/api/v1/acts", "/api/v1/robot",
	"/api/v1/customs", "/api/v1/recipes", "/api/v1/visits", "/api/v1/a2a", "/a2a"}

func tracedRoute(path string) bool {
	for _, p := range tracedRoutes {
		if path == p || strings.HasPrefix(path, p+"/") {
			return true
		}
	}
	return false
}

func traceMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !mywant.TracingOn() || r.Method == http.MethodOptions || r.Context().Value(internalCall{}) != nil ||
			strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
			next.ServeHTTP(w, r)
			return
		}
		carried := r.Header.Get("traceparent") != ""
		// A want's tile picture, put by the GUI every few seconds (four
		// wants, 11 s apart, measured): not a change of what is told.
		if !carried && strings.HasSuffix(r.URL.Path, "/tile.png") {
			next.ServeHTTP(w, r)
			return
		}
		if !carried && (r.Method == http.MethodGet || r.Method == http.MethodHead || !tracedRoute(r.URL.Path)) {
			next.ServeHTTP(w, r)
			return
		}
		path := r.URL.Path
		if route := mux.CurrentRoute(r); route != nil {
			if t, err := route.GetPathTemplate(); err == nil {
				path = t
			}
		}
		ctx := mywant.ExtractHTTP(r.Context(), r.Header)
		who := mywant.Ref{Kind: mywant.ActorPerson, ID: r.Header.Get("X-MyWant-Device")}
		if as := r.URL.Query().Get("as"); as != "" {
			who = mywant.Ref{Kind: mywant.ActorCharacter, ID: as}
		}
		target := mywant.Ref{}
		if id := mux.Vars(r)["id"]; id != "" && strings.HasPrefix(path, "/api/v1/wants/") {
			target = mywant.Ref{Kind: mywant.ActorWant, ID: id}
		}
		ctx, sp := mywant.Span(ctx, r.Method+" "+path, who, target,
			attribute.String("http.request.method", r.Method), attribute.String("http.route", path))
		sw := &statusWriter{ResponseWriter: w, code: http.StatusOK}
		next.ServeHTTP(sw, r.WithContext(ctx))
		sp.SetAttributes(attribute.Int("http.response.status_code", sw.code))
		if sw.code >= 500 {
			sp.SetStatus(codes.Error, http.StatusText(sw.code))
		}
		sp.End()
	})
}
