package server

import (
	"crypto/md5"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/evanw/esbuild/pkg/api"
	"github.com/gorilla/mux"
)

// Plugin files: the GUI's add-ons, each a plugin.<ext> in a directory of its
// own, scanned for as they are asked for and compiled (esbuild: JSX/TSX → ESM)
// the first time their source is seen. A module registers itself through
// window.__mywant (web/src/main.tsx).
//
// Three kinds, which differ only in where they are kept:
//
//   - card plugins — a want type's card: ~/.mywant/custom-types/<id>/view/
//   - design plugins — swappable canvas skins (tile / aura / background
//     renderers): ~/.mywant/design-plugin/<id>/
//   - form designs — how a want type is drawn on the canvas, the tile surface,
//     its shape on the ground and how that is dressed:
//     ~/.mywant/custom-types/<id>/form-design/. Beside the type's card view,
//     so a look that means something only with its type (a lamp tile reading an
//     "on" field) is installed and uninstalled with it.
type pluginKind struct {
	what string // as an error names it
	path string // the route it is served under
	base string // the directory of plugins, under ~/.mywant
	sub  string // where in a plugin's own directory its file is
}

var (
	cardPlugins   = pluginKind{what: "plugin", path: "/api/v1/plugins/", base: "custom-types", sub: "view"}
	designPlugins = pluginKind{what: "design plugin", path: "/api/v1/design-plugins/", base: "design-plugin"}
	formDesigns   = pluginKind{what: "form design", path: "/api/v1/form-designs/", base: "custom-types", sub: "form-design"}
)

// pluginLoaders are the files a plugin may be, the first there is taken, and
// how each is read.
var pluginLoaders = []struct {
	file   string
	loader api.Loader
}{
	{"plugin.jsx", api.LoaderJSX},
	{"plugin.tsx", api.LoaderTSX},
	{"plugin.js", api.LoaderJS},
	{"plugin.ts", api.LoaderTS},
}

// compiledPlugins is each source compiled, by the source's hash and its loader.
var compiledPlugins sync.Map

type compiledPluginKey struct {
	source [md5.Size]byte
	loader api.Loader
}

func (k pluginKind) dir() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".mywant", k.base)
}

// find is a plugin's file and how it is read.
func (k pluginKind) find(id string) (string, api.Loader, bool) {
	for _, p := range pluginLoaders {
		file := filepath.Join(k.dir(), id, k.sub, p.file)
		if _, err := os.Stat(file); err == nil {
			return file, p.loader, true
		}
	}
	return "", api.LoaderNone, false
}

// list answers with the URL of every plugin of the kind.
func (k pluginKind) list(s *Server, w http.ResponseWriter) {
	entries, err := os.ReadDir(k.dir())
	if err != nil && !os.IsNotExist(err) {
		httpError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	urls := []string{}
	for _, entry := range entries {
		// Stat, not entry.IsDir: `mywant custom install` links customs into place.
		info, err := os.Stat(filepath.Join(k.dir(), entry.Name()))
		if err != nil || !info.IsDir() {
			continue
		}
		if _, _, ok := k.find(entry.Name()); ok {
			urls = append(urls, k.path+entry.Name()+".js")
		}
	}
	s.JSONResponse(w, http.StatusOK, urls)
}

// serve answers with one plugin, compiled.
func (k pluginKind) serve(w http.ResponseWriter, r *http.Request) {
	id, isJS := strings.CutSuffix(mux.Vars(r)["filename"], ".js")
	if !isJS {
		httpError(w, "not found", http.StatusNotFound)
		return
	}
	file, loader, ok := k.find(id)
	if !ok {
		httpError(w, k.what+" not found: "+id, http.StatusNotFound)
		return
	}
	source, err := os.ReadFile(file)
	if err != nil {
		httpError(w, "failed to read "+k.what, http.StatusInternalServerError)
		return
	}
	key := compiledPluginKey{md5.Sum(source), loader}
	code, ok := compiledPlugins.Load(key)
	if !ok {
		result := api.Transform(string(source), api.TransformOptions{
			Loader:      loader,
			Format:      api.FormatESModule,
			JSXFactory:  "window.React.createElement",
			JSXFragment: "window.React.Fragment",
			Target:      api.ES2020,
		})
		if len(result.Errors) > 0 {
			httpError(w, "compilation error: "+result.Errors[0].Text, http.StatusBadRequest)
			return
		}
		code, _ = compiledPlugins.LoadOrStore(key, result.Code)
	}
	w.Header().Set("Content-Type", "application/javascript")
	w.Write(code.([]byte))
}

// listPlugins lists the card plugins' URLs.
func (s *Server) listPlugins(w http.ResponseWriter, r *http.Request) { cardPlugins.list(s, w) }

// servePlugin serves one card plugin, compiled.
func (s *Server) servePlugin(w http.ResponseWriter, r *http.Request) { cardPlugins.serve(w, r) }

// listDesignPlugins lists the design plugins' URLs.
func (s *Server) listDesignPlugins(w http.ResponseWriter, r *http.Request) { designPlugins.list(s, w) }

// serveDesignPlugin serves one design plugin, compiled.
func (s *Server) serveDesignPlugin(w http.ResponseWriter, r *http.Request) { designPlugins.serve(w, r) }

// listFormDesigns lists the form designs' URLs.
func (s *Server) listFormDesigns(w http.ResponseWriter, r *http.Request) { formDesigns.list(s, w) }

// serveFormDesign serves one form design, compiled.
func (s *Server) serveFormDesign(w http.ResponseWriter, r *http.Request) { formDesigns.serve(w, r) }
