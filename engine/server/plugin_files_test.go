package server

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gorilla/mux"
)

// Each kind of plugin is listed from its own directory (a linked one too) and
// served compiled; one that is not there, or does not compile, says so.
func TestPluginFiles(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	put := func(rel, src string) {
		path := filepath.Join(home, ".mywant", rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	s := &Server{}
	r := mux.NewRouter()
	r.HandleFunc("/api/v1/plugins", s.listPlugins)
	r.HandleFunc("/api/v1/plugins/{filename}", s.servePlugin)
	r.HandleFunc("/api/v1/design-plugins", s.listDesignPlugins)
	r.HandleFunc("/api/v1/design-plugins/{filename}", s.serveDesignPlugin)
	r.HandleFunc("/api/v1/form-designs", s.listFormDesigns)
	r.HandleFunc("/api/v1/form-designs/{filename}", s.serveFormDesign)
	get := func(path string) (int, string) {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		return w.Code, strings.TrimSpace(w.Body.String())
	}

	if code, body := get("/api/v1/plugins"); code != 200 || body != "[]" {
		t.Fatalf("no directory: %d %s, want an empty list", code, body)
	}

	put("custom-types/card/view/plugin.jsx", "export const a = <b/>")
	put("custom-types/lamp/form-design/plugin.ts", "export const n: number = 1")
	put("design-plugin/skin/plugin.js", "export const s = 1")
	put("design-plugin/bad/plugin.js", "export const = ")
	put("elsewhere/view/plugin.js", "export const l = 1")
	if err := os.Symlink(filepath.Join(home, ".mywant/elsewhere"), filepath.Join(home, ".mywant/custom-types/linked")); err != nil {
		t.Fatal(err)
	}

	for _, c := range []struct {
		path string
		code int
		has  string
	}{
		{"/api/v1/plugins", 200, `["/api/v1/plugins/card.js","/api/v1/plugins/linked.js"]`},
		{"/api/v1/design-plugins", 200, `["/api/v1/design-plugins/bad.js","/api/v1/design-plugins/skin.js"]`},
		{"/api/v1/form-designs", 200, `["/api/v1/form-designs/lamp.js"]`},
		{"/api/v1/plugins/card.js", 200, "window.React.createElement"},
		{"/api/v1/plugins/card.js", 200, "window.React.createElement"}, // from the cache
		{"/api/v1/form-designs/lamp.js", 200, "const n = 1"},
		{"/api/v1/design-plugins/skin.js", 200, "const s = 1"},
		{"/api/v1/design-plugins/bad.js", 400, "compilation error"},
		{"/api/v1/plugins/lamp.js", 404, "plugin not found: lamp"},
		{"/api/v1/form-designs/card.js", 404, "form design not found: card"},
		{"/api/v1/plugins/card.css", 404, "not found"},
	} {
		if code, body := get(c.path); code != c.code || !strings.Contains(body, c.has) {
			t.Errorf("%s: %d %s, want %d with %s", c.path, code, body, c.code, c.has)
		}
	}
}
