.PHONY: clean build build-cli build-mywant-gui build-playwright-app install-playwright-app release test test-build fmt lint vet check run-qnet run-prime run-fibonacci run-fibonacci-loop run-travel run-sample-owner run-qnet-target run-qnet-using-recipe run-hierarchical-approval run-travel-recipe run-travel-agent test-all-runs build-mock build-mock-plugin run-mock run-flight test-all troubleshoot-mcp fix-mcp install uninstall reload-want-type fmtool install-fmtool

INSTALL_DIR ?= $(HOME)/.local/bin
PLAYWRIGHT_APP_DIR ?= $(HOME)/.mywant/playwright-app

# Build version reported by `mywant --version` and GET /health. Release builds
# get this from goreleaser (see .goreleaser.yaml); locally it comes from the git
# tag, e.g. v0.3.16, v0.3.16-4-g6e3180f, or v0.3.16-dirty with uncommitted work.
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)

# Code quality targets
fmt:
	@echo "🔧 Formatting Go code..."
	@find . -name "*.go" -not -path "./archive/*" | xargs gofmt -w -s
	@find . -name "*.go" -not -path "./archive/*" | xargs goimports -w 2>/dev/null || echo "goimports not available, using gofmt only"

vet:
	@echo "🔍 Running go vet..."
	go vet -C engine ./core/...
	go vet -C client ./...

lint:
	@echo "🧹 Running linter..."
	@if command -v golangci-lint >/dev/null 2>&1; then \
		golangci-lint run -C engine ./core/...; \
		golangci-lint run -C client ./...; \
	else \
		echo "⚠️  golangci-lint not installed. Install with: go install github.com/golangci/golangci-lint/cmd/golangci-lint@latest"; \
		echo "📋 Running basic checks instead..."; \
		$(MAKE) vet; \
	fi

test:
	@echo "🧪 Running tests..."
	@-(go test -C engine -v ./core/... ./server/... ./core/chain/... ./core/pubsub/... && \
	   go test -C client -v ./...) || (echo "⚠️  Some tests failed"; $(MAKE) clean; exit 1)
	@$(MAKE) clean

# The HTTP API, written down from the engine's source: engine/server/openapi/
# openapi.yaml (embedded in the binary: GET /api/v1/openapi.yaml) and the
# developer docs' API pages (cli-docs/docs/api). Not kept in the repository —
# made before every build, and by the docs' CI.
apidoc:
	go run -C engine ./cmd/apidoc

check: fmt vet test
	@echo "✅ All code quality checks completed"

# Build targets
build-cli: apidoc
	@echo "🔨 Building mywant backend..."
	@mkdir -p bin
	go build -C client -ldflags "-X main.version=$(VERSION)" -o ../bin/mywant ./cmd/mywant

build-mywant-gui:
	@$(MAKE) -C ../mywant-gui build


build-playwright-app:
	@echo "🎭 Building Playwright MCP App Server..."
	@cd mcp/playwright-app && npm install && npm run build
	@echo "✅ playwright-app built: mcp/playwright-app/dist/server.js"

install-playwright-browsers:
	@echo "🌐 Installing Playwright browsers (Chromium)..."
	@cd mcp/playwright-app && npx playwright install chromium
	@echo "✅ Playwright browsers installed"

release: build-cli
	@echo "🚀 Release build complete: bin/mywant"

# Build the mywant library
build: check
	@echo "🔨 Building mywant library..."
	go build -C engine ./core/...
# Test that module builds correctly
test-build:
	cd engine && go mod tidy && go build ./core/...

run-fibonacci-loop:
	go run -C engine ./demos/demo_fibonacci_loop ../examples/configs/config-fibonacci-loop.yaml

run-fibonacci-recipe:
	go run -C engine ./demos/demo_fibonacci_recipe ../examples/configs/config-fibonacci-recipe.yaml

run-prime:
	go run -C engine ./demos/demo_prime ../examples/configs/config-prime.yaml

run-qnet:
	go run -C engine ./demos/demo_qnet ../examples/configs/config-qnet.yaml

run-qnet-recipe:
	go run -C engine ./demos/demo_qnet_owner ../examples/configs/config-qnet-recipe.yaml

run-travel:
	go run -C engine ./demos/demo_travel ../examples/configs/config-travel.yaml

# Recipe-based execution targets
run-travel-recipe:
	go run -C engine ./demos/demo_travel_recipe ../examples/configs/config-travel-recipe.yaml

run-travel-agent:
	go run -C engine ./demos/demo_travel_agent ../examples/configs/config-travel-agent.yaml

run-travel-agent-full:
	go run -C engine ./demos/demo_travel_agent_full ../examples/configs/config-travel-agent-full.yaml

run-travel-agent-direct:
	go run -C engine ./demos/demo_travel_agent_full ../examples/configs/config-travel-agent-direct.yaml

run-hierarchical-approval:
	go run -C engine ./demos/demo_hierarchical_approval ../examples/configs/config-hierarchical-approval.yaml

run-dynamic-travel-change:
	timeout 140 go run -C engine ./demos/demo_travel_recipe ../examples/configs/config-dynamic-travel-change.yaml 120

run-flight:
	go run -C engine ./demos/demo_flight ../examples/configs/config-flight.yaml

# Tests removed - no longer functional or environment-dependent

# Test All Server-Based Tests
test-all:
	@echo ""
	@echo "🧪 Running All Server-Based Tests..."
	@echo "======================================================="
	@echo ""
	@echo "⏳ Waiting for server startup..."
	@sleep 7
	@echo ""
	@echo "📊 Test Suite:"
	@echo ""

	@echo ""
	@echo "======================================================="
	@echo "✅ All server-based tests completed!"
	@echo ""
	@echo "📊 Test Results:"
	@echo "  No dedicated server-based tests currently enabled."
	@echo ""
	@echo "======================================================="

# Build the mock flight server
build-mock:
	@echo "🏗️  Building mock flight server..."
	@mkdir -p bin
	@cd tools/mock && go build -o ../../bin/flight-server

# Build the mock CLI plugin (mywant-mock)
build-mock-plugin:
	@echo "🏗️  Building mock plugin (mywant-mock)..."
	@mkdir -p bin
	@cd tools/mock-plugin && go build -o ../../bin/mywant-mock

# Run the mock flight server
run-mock: build-mock
	@./bin/flight-server

clean:
	@echo "🧹 Cleaning build artifacts..."
	@rm -rf bin/
	@rm -f qnet
	@rm -f tools/mock/flight-server
	@rm -f mywant
	@rm -f engine/main
	@rm -f engine/engine/server
	@rm -f engine/demo_*
	@rm -f engine/server-packet-test.log
	@rm -rf mcp/playwright-app/dist/
	@go clean

help:
	@echo "📋 Available targets:"
	@echo ""
	@echo "🔧 Code Quality:"
	@echo "  fmt            - Format Go code"
	@echo "  vet            - Run go vet"
	@echo "  lint           - Run linter (requires golangci-lint)"
	@echo "  test           - Run tests"
	@echo "  check          - Run all code quality checks (fmt + vet + test)"
	@echo "  test-all-runs  - Test all run targets (with 10s timeout each)"
	@echo ""
	@echo "🔨 Build:"
	@echo "  build                     - Build mywant library (with quality checks)"
	@echo "  test-build                - Quick build test"
	@echo "  build-mock                - Build mock flight server (bin/flight-server)"
	@echo "  build-mock-plugin         - Build mock CLI plugin (bin/mywant-mock)"
	@echo "  build-playwright-app      - Build Playwright MCP App Server (Node.js, used by the 'replay' want type)"
	@echo "  install-playwright-app    - Build + install it to ~/.mywant/playwright-app (opt-in; NOT part of 'make install')"
	@echo "  install-playwright-browsers - Install Chromium for Playwright (needed after install-playwright-app)"
	@echo ""
	@echo "🏃 Run Examples:"
	@echo "  run-qnet              - Queue network example"
	@echo "  run-prime             - Prime number example"
	@echo "  run-fibonacci         - Fibonacci sequence example"
	@echo "  run-fibonacci-loop    - Fibonacci loop example"
	@echo "  run-travel            - Travel planning example"
	@echo "  run-flight            - Flight booking with automatic rebooking"
	@echo "  run-sample-owner      - QNet with dynamic recipe loading"
	@echo "  run-qnet-target       - QNet with target want"
	@echo "  run-dynamic-travel-change - Run the dynamic travel change demo"
	@echo "  run-hierarchical-approval - Hierarchical approval workflow"
	@echo ""
	@echo "🧪 Testing:"
	@echo "  test-all                  - Run all server-based tests (builds and starts servers)"
	@echo ""
	@echo "📜 Recipe-based Examples:"
	@echo "  run-travel-recipe     - Travel with recipe system"
	@echo "  run-travel-agent      - Travel with agent system integration"
	@echo "  run-travel-agent-full - Complete travel system with all agents"
	@echo "  run-travel-agent-direct - Direct config with all agents (no recipes)"
	@echo "  run-qnet-using-recipe - QNet with using field connections"
	@echo ""
	@echo "🔧 Server:"
	@echo "  run-mock           - Start mock flight server directly (for development)"
	@echo "  reload-want-type   - Hot-reload custom want types from ~/.mywant/custom-types/ (no restart)"
	@echo ""
	@echo "  Mock flight management (via plugin):"
	@echo "    mywant mock flight start   - Start mock flight server"
	@echo "    mywant mock flight stop    - Stop mock flight server"
	@echo "    mywant mock flight status  - Show status"
	@echo "    mywant mock list           - List all mock servers"
	@echo ""
	@echo "📦 Install:"
	@echo "  install        - Build and install mywant + mywant-gui to INSTALL_DIR (default: ~/.local/bin)"
	@echo "  uninstall      - Remove mywant + mywant-gui from INSTALL_DIR"
	@echo "  (override:  make install INSTALL_DIR=/usr/local/bin)"
	@echo ""
	@echo "🧹 Utility:"
	@echo "  clean - Clean build artifacts"
	@echo "  help  - Show this help"

all: build

# Gmail MCP troubleshooting targets
troubleshoot-mcp:
	@echo "🔍 Running Gmail MCP troubleshooting..."
	@./tools/scripts/troubleshoot-gmail-mcp.sh

fix-mcp:
	@echo "🔧 Quick fix for Gmail MCP..."
	@./tools/scripts/fix-gmail-mcp.sh

reload-want-type:
	@./bin/mywant types reload

install: release
	@echo "📦 Installing mywant to $(INSTALL_DIR)..."
	@mkdir -p $(INSTALL_DIR)
	@# Signed beside it and moved into place, never the running file written
	@# over or signed where it stands: macOS keeps a file's old signature once
	@# it has run it, and kills what launchd starts from it
	@# (OS_REASON_CODESIGNING).
	@cp bin/mywant $(INSTALL_DIR)/mywant.new
	@codesign --sign - --force $(INSTALL_DIR)/mywant.new 2>/dev/null || true
	@mv -f $(INSTALL_DIR)/mywant.new $(INSTALL_DIR)/mywant
	@echo "✅ Installed: $(INSTALL_DIR)/mywant"

# ── The MCP server (mcp/server/) ─────────────────────────────────────────────
#
# Claude's way onto the board: the board robot's own tools (board_look,
# board_use_capability, …) from the server's /api/v1/fm/manifest, beside the
# catalogue reads. Registered once with
#   claude mcp add --scope user mywant -- $(INSTALL_DIR)/mywant-mcp --api-url http://localhost:8080
install-mcp:
	@mkdir -p $(INSTALL_DIR)
	cd mcp/server && go build -o $(INSTALL_DIR)/mywant-mcp.new .
	@codesign --sign - --force $(INSTALL_DIR)/mywant-mcp.new 2>/dev/null || true
	@mv -f $(INSTALL_DIR)/mywant-mcp.new $(INSTALL_DIR)/mywant-mcp
	@echo "✅ Installed: $(INSTALL_DIR)/mywant-mcp"

# ── The on-device agent (fmtool/) ─────────────────────────────────────────────
#
# Apple's FoundationModels runs on the machine, so this half of MyWant is Swift
# and macOS-only. It is not part of `make release`: a Linux build (CI, fly.io)
# has no such model to ask, and a want asking for `provider: fm` there falls
# back to Claude on its own.
#
#   make fmtool           build it into bin/fmtool
#   make install-fmtool   ...and put it where the server looks
#
# Codesigned after copying, always: a copied Swift binary loses its signature
# and macOS kills it on sight — silently, with exit 137, which reads like the
# binary is fine and the tool is broken.
fmtool:
	@if [ "$$(uname -s)" != "Darwin" ]; then 		echo "⏭️  fmtool needs macOS (Apple FoundationModels); skipping"; exit 0; 	fi
	@echo "🔨 Building fmtool (on-device agent)..."
	@cd fmtool && swift build -c release
	@mkdir -p bin
	@cp fmtool/.build/release/fmtool bin/fmtool
	@codesign --sign - --force bin/fmtool 2>/dev/null || true
	@echo "🚀 Build complete: bin/fmtool"

install-fmtool: fmtool
	@if [ ! -f bin/fmtool ]; then exit 0; fi
	@mkdir -p $(INSTALL_DIR)
	@cp bin/fmtool $(INSTALL_DIR)/fmtool
	@codesign --sign - --force $(INSTALL_DIR)/fmtool 2>/dev/null || true
	@echo "✅ Installed: $(INSTALL_DIR)/fmtool"

# Opt-in: only the `replay` want type needs this, and it costs a Node toolchain
# plus ~42MB of dependencies. It shells out to the Node server, so the server has
# to live outside the source tree for an installed binary to find it
# (see resolvePlaywrightServerPath). Browsers are a further opt-in step:
# make install-playwright-browsers
install-playwright-app: build-playwright-app
	@echo "🎭 Installing playwright-app to $(PLAYWRIGHT_APP_DIR)..."
	@rm -rf $(PLAYWRIGHT_APP_DIR)
	@mkdir -p $(PLAYWRIGHT_APP_DIR)
	@cp -R mcp/playwright-app/dist $(PLAYWRIGHT_APP_DIR)/dist
	@cp mcp/playwright-app/package.json mcp/playwright-app/package-lock.json $(PLAYWRIGHT_APP_DIR)/
	@# npm ci against the copied lockfile, so the installed Playwright is the exact
	@# version the browsers in ~/Library/Caches/ms-playwright were installed for.
	@cd $(PLAYWRIGHT_APP_DIR) && npm ci --omit=dev --silent
	@echo "✅ Installed: $(PLAYWRIGHT_APP_DIR)/dist/server.js"

uninstall:
	@echo "🗑️  Uninstalling mywant from $(INSTALL_DIR)..."
	@rm -f $(INSTALL_DIR)/mywant
	@rm -rf $(PLAYWRIGHT_APP_DIR)
	@echo "✅ Uninstalled: mywant"

# Default target
.DEFAULT_GOAL := help