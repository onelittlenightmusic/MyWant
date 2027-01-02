# MyWant backend — the server, as a container (Fly.io, or Docker anywhere).
# Serves the API (engine/server) only; the GUI (mywant-gui) runs in its own
# container. Built for linux/amd64 and linux/arm64. See docs/DEPLOY_FLY.md and
# docker-compose.yml.

# ---- Build stage ----------------------------------------------------------
# Cross-compiled on the build platform (CGO off), so arm64 needs no emulation.
FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS builder
ARG TARGETOS
ARG TARGETARCH

WORKDIR /src

# Download modules first for better layer caching. The client module uses a
# local `replace mywant/engine => ../engine`, so engine's go.mod/go.sum must be
# present before `go mod download` runs in client.
COPY engine/go.mod engine/go.sum ./engine/
COPY client/go.mod client/go.sum ./client/
RUN cd client && go mod download

# Copy sources and build the static CLI binary (same invocation as `make build-cli`).
COPY engine/ ./engine/
COPY client/ ./client/
# Go's compile cache is a mount the builds share: only changed packages are
# compiled, and it stays out of the layers, which each source change makes anew.
# The HTTP API as OpenAPI, written from the engine's source and embedded in the
# binary (engine/apidoc; not kept in the repository).
RUN --mount=type=cache,target=/root/.cache/go-build \
    cd engine && go run ./cmd/apidoc
RUN --mount=type=cache,target=/root/.cache/go-build \
    cd client && CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build \
        -trimpath -ldflags="-s -w" \
        -o /out/mywant ./cmd/mywant

# ---- Runtime stage --------------------------------------------------------
FROM alpine:3.20

# ca-certificates: outbound HTTPS (agents/APIs). su-exec: drop root in entrypoint.
# tzdata: correct time handling for time-based wants (reminders).
# git: POST /api/v1/customs clones the requested package onto this filesystem.
# python3: script-backed agents shipped by customs run as "main.py".
# bash, jq: what inline `runtime: shell` scripts are run with and read state by.
RUN apk add --no-cache bash ca-certificates git jq python3 su-exec tzdata \
    && adduser -D -u 10001 app

COPY --from=builder /out/mywant /usr/local/bin/mywant
COPY docker-entrypoint.sh /usr/local/bin/docker-entrypoint.sh
RUN chmod +x /usr/local/bin/docker-entrypoint.sh

# State (~/.mywant) lives under HOME, which we point at the mounted volume so it
# survives restarts and redeploys.
ENV HOME=/data
EXPOSE 8080
VOLUME ["/data"]

ENTRYPOINT ["docker-entrypoint.sh"]
CMD ["mywant", "start", "--host", "0.0.0.0", "--port", "8080"]
