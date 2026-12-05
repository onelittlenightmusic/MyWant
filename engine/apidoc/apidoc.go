// Package apidoc reads the engine's HTTP API off its own source — every route
// the server registers (engine/server: X.HandleFunc("path", s.handler)
// .Methods(...), under its subrouters' prefixes) and what its handler's doc
// comment says — and writes it down: an OpenAPI document (the server hands
// it at GET /api/v1/openapi.yaml) and the API reference pages of the
// developer docs (cli-docs/docs/api).
//
// Read from the source rather than written by hand, so a route added is a
// route documented. What it writes is not kept in the repository: every
// build makes it first (make apidoc), and so does the docs' CI.
package apidoc

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Route is one method on one path, and the handler that answers it.
type Route struct {
	Method  string
	Path    string
	Handler string // the Server method's name, "" for a function written in place
	Doc     string // the handler's doc comment (or the comment above an in-place one)
	File    string
}

// Tag is the part of the API a route belongs to: the first segment after
// /api/v1 ("wants"), "health" for /health.
func (r Route) Tag() string {
	p := strings.TrimPrefix(r.Path, "/api/v1")
	p = strings.TrimPrefix(p, "/")
	if i := strings.IndexByte(p, '/'); i >= 0 {
		p = p[:i]
	}
	if p == "" {
		return "root"
	}
	return p
}

// Summary is the doc comment's first sentence, without the handler's own
// name and the route it repeats.
func (r Route) Summary() string {
	doc := strings.TrimSpace(r.Doc)
	para := strings.Join(strings.Fields(doc), " ")
	if r.Handler != "" && strings.HasPrefix(para, r.Handler+" ") {
		para = strings.TrimPrefix(para, r.Handler+" ")
	}
	// "handles GET /api/v1/x: …" / "handles GET /api/v1/x — …" says the route again.
	para = leadingRoute.ReplaceAllString(para, "")
	// A sentence that said only the route leaves its full stop: the next one.
	para = strings.TrimSpace(strings.TrimLeft(para, ". "))
	if i := sentenceEnd(para); i > 0 {
		para = para[:i]
	}
	if para == "" {
		// Not described: what its name says.
		return nameSays(r.Handler)
	}
	para = strings.TrimSpace(strings.TrimRight(para, ":;,— "))
	if para != "" {
		para = strings.ToUpper(para[:1]) + para[1:]
	}
	if len([]rune(para)) > 200 {
		para = string([]rune(para)[:199]) + "…"
	}
	return para
}

var leadingRoute = regexp.MustCompile(`^(handles |is |answers |serves )?((GET|POST|PUT|PATCH|DELETE)(/(GET|POST|PUT|PATCH|DELETE))* )?/api/v1/\S*\s*(—|-|:)?\s*`)

func sentenceEnd(s string) int {
	for i := 0; i+1 < len(s); i++ {
		if s[i] == '.' && s[i+1] == ' ' {
			// "1. " numbers a list; it does not end the sentence.
			j := i
			for j > 0 && s[j-1] >= '0' && s[j-1] <= '9' {
				j--
			}
			if j < i && (j == 0 || s[j-1] == ' ') {
				continue
			}
			return i + 1
		}
	}
	if strings.HasSuffix(s, ".") {
		return len(s)
	}
	return -1
}

// Read reads every route the server in dir registers.
func Read(dir string) ([]Route, error) {
	fset := token.NewFileSet()
	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		return nil, err
	}
	docs := map[string]string{} // Server method → doc comment
	type parsed struct {
		name string
		f    *ast.File
	}
	var all []parsed
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, parser.ParseComments)
		if err != nil {
			return nil, err
		}
		all = append(all, parsed{filepath.Base(name), f})
		for _, d := range f.Decls {
			if fd, ok := d.(*ast.FuncDecl); ok && fd.Recv != nil && fd.Doc != nil {
				docs[fd.Name.Name] = fd.Doc.Text()
			}
		}
	}
	var routes []Route
	for _, p := range all {
		cmap := ast.NewCommentMap(fset, p.f, p.f.Comments)
		for _, d := range p.f.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Body == nil {
				continue
			}
			// The prefix each router variable stands for, in this function.
			prefix := map[string]string{"api": "/api/v1"}
			ast.Inspect(fd.Body, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.AssignStmt:
					if len(n.Lhs) == 1 && len(n.Rhs) == 1 {
						if id, ok := n.Lhs[0].(*ast.Ident); ok {
							if pre, ok := subrouterPrefix(n.Rhs[0], prefix); ok {
								prefix[id.Name] = pre
							}
						}
					}
				case *ast.ExprStmt:
					for _, r := range routesOf(n.X, prefix) {
						r.File = p.name
						if r.Handler != "" {
							r.Doc = docs[r.Handler]
						} else if cs := cmap[n]; len(cs) > 0 {
							r.Doc = cs[0].Text()
						}
						routes = append(routes, r)
					}
				}
				return true
			})
		}
	}
	sort.SliceStable(routes, func(i, j int) bool {
		if routes[i].Path != routes[j].Path {
			return routes[i].Path < routes[j].Path
		}
		return methodOrder(routes[i].Method) < methodOrder(routes[j].Method)
	})
	// One per method and path: the same registered twice is one route.
	out := routes[:0]
	seen := map[string]bool{}
	for _, r := range routes {
		k := r.Method + " " + r.Path
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, r)
	}
	return out, nil
}

func methodOrder(m string) int {
	switch m {
	case "GET":
		return 0
	case "POST":
		return 1
	case "PUT":
		return 2
	case "PATCH":
		return 3
	case "DELETE":
		return 4
	}
	return 5
}

// subrouterPrefix is the prefix `X.PathPrefix("p").Subrouter()` stands for.
func subrouterPrefix(e ast.Expr, prefix map[string]string) (string, bool) {
	call, ok := e.(*ast.CallExpr)
	if !ok {
		return "", false
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "Subrouter" {
		return "", false
	}
	inner, ok := sel.X.(*ast.CallExpr)
	if !ok {
		return "", false
	}
	isel, ok := inner.Fun.(*ast.SelectorExpr)
	if !ok || isel.Sel.Name != "PathPrefix" || len(inner.Args) != 1 {
		return "", false
	}
	p, ok := stringLit(inner.Args[0])
	if !ok {
		return "", false
	}
	return routerPrefix(isel.X, prefix) + p, true
}

// routerPrefix is the prefix of the router an expression is.
func routerPrefix(e ast.Expr, prefix map[string]string) string {
	switch x := e.(type) {
	case *ast.Ident:
		return prefix[x.Name]
	case *ast.SelectorExpr: // s.router
		return ""
	}
	return ""
}

// routesOf is the routes a statement registers: X.HandleFunc("p", h)
// [.Methods(...)].
func routesOf(e ast.Expr, prefix map[string]string) []Route {
	call, ok := e.(*ast.CallExpr)
	if !ok {
		return nil
	}
	var methods []string
	if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Methods" {
		for _, a := range call.Args {
			if m, ok := stringLit(a); ok && m != "OPTIONS" && m != "HEAD" {
				methods = append(methods, m)
			}
		}
		inner, ok := sel.X.(*ast.CallExpr)
		if !ok {
			return nil
		}
		call = inner
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "HandleFunc" || len(call.Args) != 2 {
		return nil
	}
	recv, ok := sel.X.(*ast.Ident)
	if !ok {
		return nil
	}
	pre, known := prefix[recv.Name]
	if !known {
		return nil // a router this package does not serve the API on (pprof's mux)
	}
	p, ok := stringLit(call.Args[0])
	if !ok {
		return nil
	}
	path := pre + p
	if path != "/" {
		path = strings.TrimRight(path, "/")
	}
	handler := handlerName(call.Args[1])
	if handler == "handleOptions" {
		return nil
	}
	if len(methods) == 0 {
		if len(call.Args) == 2 && handler != "" && len(methods) == 0 {
			methods = []string{"GET"}
		}
	}
	var out []Route
	for _, m := range methods {
		out = append(out, Route{Method: m, Path: path, Handler: handler})
	}
	return out
}

// handlerName is the Server method a handler expression names — s.h, or
// wrapped once (asyncable(s.h)); "" for a function written in place.
func handlerName(e ast.Expr) string {
	switch x := e.(type) {
	case *ast.SelectorExpr:
		return x.Sel.Name
	case *ast.CallExpr:
		if len(x.Args) == 1 {
			return handlerName(x.Args[0])
		}
	}
	return ""
}

func stringLit(e ast.Expr) (string, bool) {
	lit, ok := e.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return "", false
	}
	s, err := strconv.Unquote(lit.Value)
	return s, err == nil
}

// pathParams are the {names} in a path; {file:.+} is file.
func pathParams(path string) []string {
	var out []string
	for _, m := range paramRE.FindAllStringSubmatch(path, -1) {
		out = append(out, m[1])
	}
	return out
}

var paramRE = regexp.MustCompile(`\{([A-Za-z0-9_]+)(:[^}]*)?\}`)

// openAPIPath is the path as OpenAPI writes it ({file:.+} → {file}).
func openAPIPath(path string) string {
	return paramRE.ReplaceAllString(path, "{$1}")
}

// WriteFile writes data to path, its directory made if need be.
func WriteFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

// q quotes a string for YAML (a JSON string is a YAML one).
func q(s string) string { return strconv.Quote(s) }

var _ = fmt.Sprintf

// Version is the API's version, as the OpenAPI document says it — the
// documents' apiVersion.
const Version = "mywant.io/v1"

// nameSays is a handler's name as words: getCharacterPicks → "Get character picks".
func nameSays(name string) string {
	if name == "" {
		return ""
	}
	var words []string
	start := 0
	for i := 1; i < len(name); i++ {
		if name[i] >= 'A' && name[i] <= 'Z' && !(name[i-1] >= 'A' && name[i-1] <= 'Z') {
			words = append(words, name[start:i])
			start = i
		}
	}
	words = append(words, name[start:])
	for i, w := range words {
		if !(len(w) > 1 && strings.ToUpper(w) == w) { // keep GUI, SSE as they are
			words[i] = strings.ToLower(w)
		}
	}
	out := strings.Join(words, " ")
	return strings.ToUpper(out[:1]) + out[1:]
}
