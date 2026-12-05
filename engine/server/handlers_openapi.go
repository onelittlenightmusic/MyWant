package server

import (
	"embed"
	"net/http"
)

// openAPIFiles holds the engine's HTTP API as OpenAPI (openapi/openapi.yaml),
// written from this package's own source by engine/apidoc before every build
// (make apidoc) — not kept in the repository. Built without it, there is
// only the README beside it.
//
//go:embed openapi
var openAPIFiles embed.FS

// getOpenAPI hands the engine's HTTP API as an OpenAPI 3 document (YAML):
// every route it serves, read off its source, with what each handler's comment
// says. The resources' own schemas are want-spec's (GET /api/v1/spec).
func (s *Server) getOpenAPI(w http.ResponseWriter, r *http.Request) {
	doc, err := openAPIFiles.ReadFile("openapi/openapi.yaml")
	if err != nil {
		s.JSONError(w, r, http.StatusNotFound, "the OpenAPI document was not made for this build", "make apidoc before building (engine/apidoc)")
		return
	}
	w.Header().Set("Content-Type", "application/yaml; charset=utf-8")
	_, _ = w.Write(doc)
}
