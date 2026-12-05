package apidoc

import (
	"path/filepath"
	"testing"
)

// The reader still sees how the server registers its routes.
func TestEveryRouteIsRead(t *testing.T) {
	routes, err := Read(filepath.Join("..", "server"))
	if err != nil {
		t.Fatal(err)
	}
	if len(routes) < 200 {
		t.Fatalf("read only %d routes: the reader no longer sees how the server registers them", len(routes))
	}
	for _, r := range routes {
		if r.Summary() == "" {
			t.Errorf("%s %s says nothing of itself", r.Method, r.Path)
		}
	}
}

func TestARouteIsReadWithItsPrefixMethodsAndDoc(t *testing.T) {
	routes, err := Read(filepath.Join("..", "server"))
	if err != nil {
		t.Fatal(err)
	}
	var got *Route
	for i := range routes {
		if routes[i].Method == "POST" && routes[i].Path == "/api/v1/wants/{id}/hear-outside" {
			got = &routes[i]
		}
	}
	if got == nil {
		t.Fatal("POST /api/v1/wants/{id}/hear-outside was not read")
	}
	if got.Handler != "hearFromOutside" || got.Summary() == "" {
		t.Fatalf("read %+v, summary %q", *got, got.Summary())
	}
}
