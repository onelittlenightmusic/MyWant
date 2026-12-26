package server

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
)

// A request is counted under its route's template, the server's own apart, and
// a route nobody asked for is listed too.
func TestRouteUsage(t *testing.T) {
	s := setupTestServer()
	ask := func(method, path string, internal bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, nil)
		if internal {
			req = asInternalCall(req)
		}
		w := httptest.NewRecorder()
		s.router.ServeHTTP(w, req)
		return w
	}
	read := func(query string) map[string]routeUse {
		var body struct {
			Since  string     `json:"since"`
			Routes []routeUse `json:"routes"`
		}
		if err := json.Unmarshal(ask("GET", "/api/v1/route-usage"+query, false).Body.Bytes(), &body); err != nil || body.Since == "" {
			t.Fatalf("%v, since %q", err, body.Since)
		}
		out := map[string]routeUse{}
		for _, u := range body.Routes {
			out[u.Name] = u
		}
		return out
	}

	const route = "GET /api/v1/wants/{id}/status"
	before := read("")[route]
	ask("GET", "/api/v1/wants/none-such/status", false)
	ask("GET", "/api/v1/wants/none-such/status", true)
	after := read("")
	if got := after[route]; got.Uses != before.Uses+1 || got.Internal != before.Internal+1 {
		t.Fatalf("%+v after %+v", got, before)
	}
	if _, ok := after["GET /api/v1/wants/none-such/status"]; ok {
		t.Fatal("counted by the path asked for, not the route")
	}
	unused := read("?unused=1")
	if _, ok := unused["POST /api/v1/backup/restore"]; !ok {
		t.Fatal("a route nobody asked for is not listed")
	}
	if _, ok := unused[route]; ok {
		t.Fatal("a used route is among the unused")
	}
}

// Which paths a page of another origin may preflight is decided route by
// route: the server allows any origin and asks for no credentials.
func TestPreflightOnlyWhereARouteSaysSo(t *testing.T) {
	s := setupTestServer()
	for path, open := range map[string]bool{
		"/api/v1/wants":          true,
		"/api/v1/wants/x":        true,
		"/api/v1/wants/x/using":  true,
		"/api/v1/backup/restore": false,
		"/api/v1/agents/x":       false,
		"/api/v1/recipes/x":      false,
	} {
		w := httptest.NewRecorder()
		s.router.ServeHTTP(w, httptest.NewRequest("OPTIONS", path, nil))
		if (w.Code == 200) != open {
			t.Errorf("OPTIONS %s: %d, want allowed %v", path, w.Code, open)
		}
	}
}
