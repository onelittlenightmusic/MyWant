package server

import (
	"context"
	"net/http"
	"slices"
	"strings"

	"github.com/gorilla/mux"

	"mywant/engine/usage"
)

// How often each route is used (engine/usage), to find those nobody uses:
//
//	GET /api/v1/route-usage            every route there is, the least used first
//	GET /api/v1/route-usage?unused=1   only those never asked for from outside
//
// Kept in ~/.mywant/route-usage.json from the first start with it. Beside the
// routes, ways: which way a request to the robot was worked out, where that is
// not a route of its own ("way: goal loop").

type internalCall struct{}

// asInternalCall marks a request the server makes of itself.
func asInternalCall(r *http.Request) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), internalCall{}, true))
}

// routeUsageMiddleware counts each request under its route's template.
func routeUsageMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if route := mux.CurrentRoute(r); route != nil && r.Method != http.MethodOptions {
			if path, err := route.GetPathTemplate(); err == nil {
				usage.Note(r.Method+" "+path, r.Context().Value(internalCall{}) != nil)
			}
		}
		next.ServeHTTP(w, r)
	})
}

type routeUse struct {
	Name string `json:"name"`
	usage.Count
}

// getRouteUsage tells how often each route has been used, the least used first.
func (s *Server) getRouteUsage(w http.ResponseWriter, r *http.Request) {
	log := usage.All()
	_ = s.router.Walk(func(route *mux.Route, _ *mux.Router, _ []*mux.Route) error {
		path, err := route.GetPathTemplate()
		methods, mErr := route.GetMethods()
		if err != nil || mErr != nil {
			return nil // a prefix, not a route of its own
		}
		for _, m := range methods {
			if _, counted := log.Counts[m+" "+path]; !counted && m != http.MethodOptions {
				log.Counts[m+" "+path] = usage.Count{}
			}
		}
		return nil
	})
	unusedOnly := r.URL.Query().Get("unused") != ""
	uses := []routeUse{}
	for name, c := range log.Counts {
		if !unusedOnly || c.Uses == 0 {
			uses = append(uses, routeUse{name, c})
		}
	}
	slices.SortFunc(uses, func(a, b routeUse) int {
		if a.Uses != b.Uses {
			return a.Uses - b.Uses
		}
		return strings.Compare(a.Name, b.Name)
	})
	s.JSONResponse(w, http.StatusOK, map[string]any{"since": log.Since, "routes": uses})
}
