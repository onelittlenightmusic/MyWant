// Command apidoc writes the engine's HTTP API down from its source
// (engine/apidoc): engine/server/openapi/openapi.yaml — embedded in the
// binary and served at GET /api/v1/openapi.yaml — and the API reference pages
// of the developer docs, cli-docs/docs/api/ with their sidebar
// (cli-docs/docs/.vitepress/api.json). None of it is kept in the repository:
// each build and the docs' CI make it from the source.
//
//	cd engine && go run ./cmd/apidoc      (or: make apidoc)
//
package main

import (
	"fmt"
	"log"
	"path/filepath"

	"mywant/engine/apidoc"
)

func main() {
	routes, err := apidoc.Read("server")
	if err != nil {
		log.Fatal(err)
	}
	if err := apidoc.WriteFile(filepath.Join("server", "openapi", "openapi.yaml"), apidoc.OpenAPI(routes, apidoc.Version)); err != nil {
		log.Fatal(err)
	}
	pages, sidebar := apidoc.Pages(routes)
	for name, body := range pages {
		if err := apidoc.WriteFile(filepath.Join("..", "cli-docs", "docs", "api", name), body); err != nil {
			log.Fatal(err)
		}
	}
	if err := apidoc.WriteFile(filepath.Join("..", "cli-docs", "docs", ".vitepress", "api.json"), sidebar); err != nil {
		log.Fatal(err)
	}
	fmt.Printf("%d routes written: server/openapi/openapi.yaml, cli-docs/docs/api (%d pages)\n", len(routes), len(pages))
}
