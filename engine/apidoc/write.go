package apidoc

import (
	"fmt"
	"sort"
	"strings"
)

// Tags are the parts of the API, in order, and the routes in each.
func Tags(routes []Route) ([]string, map[string][]Route) {
	by := map[string][]Route{}
	for _, r := range routes {
		by[r.Tag()] = append(by[r.Tag()], r)
	}
	tags := make([]string, 0, len(by))
	for t := range by {
		tags = append(tags, t)
	}
	sort.Strings(tags)
	return tags, by
}

// resourceKinds are the parts of the API whose documents want-spec defines,
// and the kind each holds.
var resourceKinds = map[string]string{
	"wants": "Want", "want-types": "WantType", "recipes": "Recipe", "things": "Thing",
	"agents": "Agent", "capabilities": "Capability", "constellations": "Constellation",
	"characters": "Character", "character-skills": "CharacterSkill", "plans": "Plan", "acts": "Act",
	"murmurs": "Murmur",
}

// OpenAPI is the routes as an OpenAPI 3 document (YAML).
func OpenAPI(routes []Route, version string) []byte {
	var b strings.Builder
	w := func(indent int, format string, a ...any) {
		b.WriteString(strings.Repeat("  ", indent))
		fmt.Fprintf(&b, format, a...)
		b.WriteByte('\n')
	}
	w(0, "# Generated from engine/server by engine/apidoc (go run ./cmd/apidoc). Do not edit.")
	w(0, "openapi: 3.0.3")
	w(0, "info:")
	w(1, "title: MyWant engine API")
	w(1, "version: %s", q(version))
	w(1, "description: %s", q("Every route the engine serves, read off its source. Documents say what they are (apiVersion mywant.io/v1, kind); ?form=spec (or ?format=yaml) hands a resource as want-spec writes it; every error is a Status document. The resources' own schemas are want-spec's (GET /api/v1/spec)."))
	w(0, "servers:")
	w(1, "- url: http://localhost:8080")
	tags, _ := Tags(routes)
	w(0, "tags:")
	for _, t := range tags {
		w(1, "- name: %s", q(t))
		if k, ok := resourceKinds[t]; ok {
			w(2, "description: %s", q("Documents of kind "+k+" (want-spec)"))
		}
	}
	w(0, "paths:")
	byPath := map[string][]Route{}
	var paths []string
	for _, r := range routes {
		p := openAPIPath(r.Path)
		if _, ok := byPath[p]; !ok {
			paths = append(paths, p)
		}
		byPath[p] = append(byPath[p], r)
	}
	sort.Strings(paths)
	for _, p := range paths {
		w(1, "%s:", q(p))
		if params := pathParams(byPath[p][0].Path); len(params) > 0 {
			w(2, "parameters:")
			for _, name := range params {
				w(3, "- name: %s", q(name))
				w(4, "in: path")
				w(4, "required: true")
				w(4, "schema: {type: string}")
			}
		}
		for _, r := range byPath[p] {
			w(2, "%s:", strings.ToLower(r.Method))
			w(3, "tags: [%s]", q(r.Tag()))
			if r.Handler != "" {
				w(3, "operationId: %s", q(r.Handler+"_"+strings.ToLower(r.Method)))
			}
			if s := r.Summary(); s != "" {
				w(3, "summary: %s", q(s))
			}
			if d := strings.TrimSpace(r.Doc); d != "" {
				w(3, "description: %s", q(d))
			}
			if k, ok := resourceKinds[r.Tag()]; ok && r.Method == "GET" {
				w(3, "parameters:")
				w(4, "- name: form")
				w(5, "in: query")
				w(5, "description: %s", q("spec: the "+k+" as want-spec writes it"))
				w(5, "schema: {type: string, enum: [spec]}")
				w(4, "- name: format")
				w(5, "in: query")
				w(5, "description: %s", q("yaml: the same, in YAML"))
				w(5, "schema: {type: string, enum: [yaml]}")
			}
			w(3, "responses:")
			w(4, "\"2XX\":")
			w(5, "description: %s", q("Done"))
			w(4, "default:")
			w(5, "description: %s", q("An error, as a Status document"))
			w(5, "content:")
			w(6, "application/json:")
			w(7, "schema: {$ref: \"#/components/schemas/Status\"}")
		}
	}
	w(0, "components:")
	w(1, "schemas:")
	w(2, "Status:")
	w(3, "type: object")
	w(3, "description: %s", q("An error: what it is (kind Status), its code, and why, in Kubernetes' words — error and details beside them, as clients have long read it."))
	w(3, "properties:")
	for _, f := range [][2]string{{"apiVersion", "mywant.io/v1"}, {"kind", "Status"}, {"status", "Failure"}, {"reason", "NotFound, BadRequest, Conflict, …"}, {"message", ""}, {"error", "the same as message"}, {"details", ""}} {
		w(4, "%s:", f[0])
		w(5, "type: string")
		if f[1] != "" {
			w(5, "description: %s", q(f[1]))
		}
	}
	w(4, "code:")
	w(5, "type: integer")
	return []byte(b.String())
}

// Pages are the API reference's Markdown pages, by path under docs/api, and
// the sidebar's entries (JSON).
func Pages(routes []Route) (map[string][]byte, []byte) {
	tags, by := Tags(routes)
	pages := map[string][]byte{}
	esc := func(s string) string {
		s = strings.ReplaceAll(s, "&", "&amp;")
		s = strings.ReplaceAll(s, "<", "&lt;")
		s = strings.ReplaceAll(s, ">", "&gt;")
		// Every brace, not only Vue's {{: markdown-it-attrs reads a {…} that ends a
		// line as attributes ({"how": "ride" | …} failed the build as a duplicate).
		s = strings.ReplaceAll(s, "{", "&#123;")
		s = strings.ReplaceAll(s, "}", "&#125;")
		return s
	}
	cell := func(s string) string { return strings.ReplaceAll(esc(s), "|", "\\|") }
	anchor := func(r Route) string {
		a := strings.ToLower(r.Method + "-" + strings.Trim(paramRE.ReplaceAllString(r.Path, "$1"), "/"))
		return strings.NewReplacer("/", "-", ".", "-", "_", "-").Replace(a)
	}

	var idx strings.Builder
	idx.WriteString("<!-- Generated by engine/apidoc (go run ./cmd/apidoc in engine). Do not edit. -->\n")
	idx.WriteString("# HTTP API\n\n")
	idx.WriteString("Every route the engine serves, read off its source (`engine/server`): the method, the path, and what the handler's own comment says. The same, as OpenAPI, is at `GET /api/v1/openapi.yaml`.\n\n")
	idx.WriteString("- **Documents say what they are.** A resource handed alone carries `apiVersion: mywant.io/v1` and its `kind` (`Want`, `WantType`, `Recipe`, `Thing`, `Constellation`, `Character`, `Agent`, `Capability`, …); a list carries `kind: WantList` (…).\n")
	idx.WriteString("- **As want-spec writes it.** `?form=spec` hands a resource as want-spec's document — a want as `{apiVersion, kind, metadata, spec, status}` — and a list as `{apiVersion, kind: <Kind>List, items}`; `?format=yaml` (or `Accept: application/yaml`) is the same in YAML.\n")
	idx.WriteString("- **A document of another kind is refused.** `apiVersion` and `kind` may be left out of what is sent; a different one is a 400.\n")
	idx.WriteString("- **Every error is a Status.** `{apiVersion, kind: Status, status: Failure, code, reason, message}`, with `error` and `details` beside them.\n\n")
	fmt.Fprintf(&idx, "%d routes, in %d parts:\n\n| Part | Routes |\n|---|---|\n", len(routes), len(tags))
	var sidebar []string
	for _, t := range tags {
		fmt.Fprintf(&idx, "| [%s](./%s) | %d |\n", t, t, len(by[t]))
		sidebar = append(sidebar, fmt.Sprintf(`{"text":%s,"link":%s}`, q(t), q("/api/"+t)))

		var p strings.Builder
		p.WriteString("<!-- Generated by engine/apidoc (go run ./cmd/apidoc in engine). Do not edit. -->\n")
		fmt.Fprintf(&p, "# %s\n\n", t)
		if k, ok := resourceKinds[t]; ok {
			fmt.Fprintf(&p, "Documents of kind `%s` (want-spec). `GET` takes `?form=spec` and `?format=yaml`.\n\n", k)
		}
		p.WriteString("| Method | Path | What it does |\n|---|---|---|\n")
		for _, r := range by[t] {
			fmt.Fprintf(&p, "| `%s` | [`%s`](#%s) | %s |\n", r.Method, cell(r.Path), anchor(r), cell(r.Summary()))
		}
		p.WriteString("\n")
		for _, r := range by[t] {
			fmt.Fprintf(&p, "## %s %s {#%s}\n\n", r.Method, esc(r.Path), anchor(r))
			if d := strings.TrimSpace(r.Doc); d != "" {
				p.WriteString("::: v-pre\n")
				p.WriteString(esc(d))
				p.WriteString("\n:::\n\n")
			} else {
				p.WriteString("*Not described in its source yet.*\n\n")
			}
			if r.Handler != "" {
				fmt.Fprintf(&p, "Handler: `%s` (`engine/server/%s`)\n\n", r.Handler, r.File)
			} else {
				fmt.Fprintf(&p, "Handler: written in place (`engine/server/%s`)\n\n", r.File)
			}
		}
		pages[t+".md"] = []byte(p.String())
	}
	pages["index.md"] = []byte(idx.String())
	return pages, []byte("[" + strings.Join(sidebar, ",") + "]\n")
}
