# openapi/

`openapi.yaml` here is the engine's HTTP API as OpenAPI, written from the
server's own source by `engine/apidoc` — `make apidoc` (or
`go run ./cmd/apidoc` in `engine/`). It is not kept in the repository: every
build makes it first (`make build-cli`, the image's Dockerfile, GoReleaser's
`before` hook), and the server hands it at `GET /api/v1/openapi.yaml`. A
binary built without it answers that route with a Status saying so.
