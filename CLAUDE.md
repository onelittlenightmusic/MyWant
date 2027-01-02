# CLAUDE.md - Quick Reference

## Project Overview

**Declarative chain programming system** - express "what you want" via YAML. Autonomous agents (Do/Monitor) collaborate to solve Wants based on Capabilities.

**Features:** YAML workflows • Agent ecosystem • CLI lifecycle mgmt • Real-time dashboard • Persistent state

## Documentation

[Want System](docs/want-system.md) • [Agent System](docs/agent-system.md) • [Execution Modes](docs/AgentExecutionModes.md) • [Developer Guide](docs/WantDeveloperGuide.md) • [Want Card Plugin System](docs/WantCardPluginSystem.md) • [Robot Request Pipeline](docs/robot-request-pipeline.md) • [Agent Catalog](AGENTS.md) • [CLI Usage](docs/MYWANT_CLI_USAGE.md) • [CLI Reference](cli-docs/) (generated: `cd cli-docs && npm run docs:dev`) • [Auth / Remote Backends](docs/auth.md) • [Examples](docs/agent-examples.md) • [Webhook (Teams/Slack)](docs/TEAMS_WEBHOOK_SPEC.md) • [通知の枠・Slack](docs/notice-slots.md) • [トレース（SQLite と OpenTelemetry）](docs/tracing.md) • [Shortcuts](web/SHORTCUTS_AND_MCP_TESTING.md)

## Core Architecture

**Components:** `declarative.go` (types) • `recipe_loader_generic.go` • `*_types.go` (engine/types/) • `chain_builder.go` • `yaml/agents/`

**Types:** `Want` (Metadata/Spec/State/Status) • `WantSpec` (Params/Using/Recipe) • `ChainBuilder` • `Agent` (Capabilities)

**Want Categories:** Independent (parallel) • Dependent (pipeline via `using`) • Coordinator (orchestrates)

**Agent Types:** DoAgent (one-time tasks) • MonitorAgent (continuous polling)

**Execution Modes:** Local (goroutines, default) • Webhook (HTTP services) • RPC (gRPC/JSON-RPC, planned)

## Essential Commands

**Configuration:**
```sh
./bin/mywant config set/get/reset
./bin/mywant --config /path/to/config.yaml config get  # Custom config (~/.mywant/config.yaml default)

# Backend contexts (kubectl-style): switch destination by editing config.yaml
./bin/mywant config set-context fly --server https://x.fly.dev --username mywant --password-env MYWANT_AUTH_PASSWORD
./bin/mywant config get-contexts / use-context <name> / current-context / delete-context <name>

# Env vars applied to the server at startup (custom-type API keys live here)
./bin/mywant config env list [--show] / set NAME <value> [--stdin] / unset NAME
```

**Quick Start:**
```sh
make release                                        # Build CLI only
./bin/mywant start -D [--port 8080]                     # Start server (after manual build)
./bin/mywant start --worker -D                          # Agent service
./bin/mywant start --dev                                # Dev mode
./bin/mywant wants create -f yaml/config/config-travel.yaml
./bin/mywant wants list
./bin/mywant ps
./bin/mywant stop
```

**Management:**
```sh
# Any kind, kubectl-style: the CLI sends each document where its kind lives (GET /api/v1/kinds → PATCH <path>/<name|id>, application/apply-patch+yaml; engine/server/apply*.go). Merge patch: written put, left out kept, null cleared; unchanged → nothing written. Murmur/Act/Plan refused (made once)
./bin/mywant apply -f <file|dir|-> [--dry-run]  /  get <kind> <name-or-id> [-o yaml|json]  /  delete -f <file>

# Wants
./bin/mywant wants get/delete/suspend/resume <ID>
./bin/mywant wants context <ID> [-c <character>]   # the want's bond with each character (state.db table want_bonds; voice.py gets it as "bond" via /voice?character=; the greeting for an occasion — first, stage, Nth visit, back after days, usual time — is made ahead by Apple FM, engine/server/want_greeting.go; a visit is one stay, and what is kept beyond counts — moments, asked again/often, told while away, preferences, the usual next want — is kept by a rule named in wantBondRules, never a model's judgement; stood on 8 s, a want offers its visitor one of its type's capabilities whose suggest holds of its answer — spec.answer.visitor allows it, Apple FM words it, the robot's はい/いいえ answer it — and says no more that visit when not taken up — holding back for days after is off for now: engine/server/want_suggest.go)

# Recipes
./bin/mywant recipes list
./bin/mywant recipes create -f recipe.yaml          # from file
./bin/mywant recipes create --from-want <ID> --name "my-recipe"  # from want
./bin/mywant recipes create -i                      # interactive

# Customs (addons: want types / design plugins / recipes / icon styles)
./bin/mywant custom list
./bin/mywant custom install <git-url | owner/repo | name | ./dir> [--kind ...] [--name ...]
./bin/mywant custom uninstall <name>
./bin/mywant --context fly custom install owner/repo   # installs on the remote server (API)
./bin/mywant --context local custom list               # act on this machine

# Things (the values you have named) / worlds / global state
./bin/mywant things list|get|add|remove|events|stats|labels|label|groups
./bin/mywant world list|open|save|export|import        # named snapshots of all wants
./bin/mywant backup create [-o f.zip] | manifest | restore f.zip [--dry-run]   # the server's backup (GET /api/v1/backup, core/backup.go): what ~/.mywant could not make again, as a zip — secrets emptied, customs listed (customs.txt), thing-art by hash only; put back on the next start. The Google backup want only sends it
./bin/mywant state global get|set|delete|clear         # moved here from `thing`

# Robot plans / acts (want-spec Plan / Act; kept in ~/.mywant/resources.db, tables plans / acts)
./bin/mywant plans list [-l k=v]|get|create -f [--label k=v]|delete
./bin/mywant acts  list [-l k=v]|get|create -f|delete|wait <name>|run -f plan.yaml
# Labels: every object type has them (want-spec) — plans/acts, recipes, agents, capabilities, constellations too

# Murmurs (want-spec Murmur): what is said on the board — timings, answers to what was heard, what came from outside
./bin/mywant murmurs list [--from X|--to X|-t T|--timing t] [-w] [-o yaml]   # -w: each new one as it is said
./bin/mywant murmurs get <id>                        # YAML
./bin/mywant murmurs create --to <want> --text "…"  # or -f murmur.yaml|- (alias say); from Outside (POST /api/v1/murmurs)

# Characters and their minds: what answers what is said to a character — an agent its mouth requires, chosen when it is made
./bin/mywant characters list|get|create|delete
./bin/mywant characters minds                        # capabilities labelled mind, one interface for all (engine/types/mind.go: a turn's words in, its words out): mind_claude_code (Claude Code over ACP — may act with tools), mind_apple_fm (Apple FM), mind_ollama (an Ollama model: --param model=gemma4:12b [host=…]) — these two only answer
./bin/mywant characters create --name X --mind mind_claude_code --param cwd=~/work/repo   # the agent runs with MYWANT_CHARACTER=<its id>
# A mind asking leave waits in its mouth's state (mind_waiting); answer it: mywant state set chat-<id> mind_decision <option id|cancel>
# It changes a want with `mywant-guiex i change <want> k=v` (PATCH /wants/{id}?as=<character>), asking the person first unless:
./bin/mywant characters label Claude ask-before-change=false   # --remove ask-before-change: asks again (default)
./bin/mywant characters get X > x.yaml; ./bin/mywant characters apply -f x.yaml   # one document (kind: Character), as kept in ~/.mywant/characters.yaml
./bin/mywant characters trigger list                # what can set a character off (a capability's tell); trigger add|on|off|remove <who> <want type>#<capability>
./bin/mywant characters watch X --hours 7-22 --per-day 3   # when a character that looks after wants comes to tell
./bin/mywant characters mind gem mind_apple_fm [--param k=v]   # change the model that answers for it — its contexts go on
./bin/mywant characters ride caddie golf_cart   # what it carries a person in (piggyback|sled|car|golf_cart). A trigger's actions (yes: [ride, {takeTo: want}, {use: goto}]) take them there; a capability's by (character: true, needs: [ride]) lets it use it for them, its auto says what is shown (card: maximize, highlight, say, open, guideBy: rider): engine/server/ride_flow.go. Other offers are held while riding (GET /api/v1/offers/held)

# A character's contexts (kubectl-style: one in use): every turn its mind answers is kept, by rule, all of them —
# what it was told, its answer, which mind — and what fits is given back with what is said next; the latest to a
# new mind or a context just put in use. The character's, not the model's (state.db table context_turns, a row a turn)
./bin/mywant contexts list|get [name] [-q words]|create <name> [--from-memory dir]|use <name>|import <name> --from-memory dir|delete <name> --character gem   # no --character: $MYWANT_CHARACTER
./bin/mywant characters offers Claude [--for Hero]   # what it may offer a person, from their bonds (rules: usual_next, asked_often now, reask, what it heard) and only what the wants let it (spec.answer, a capability's suggest). Every offer — chat pills, a character beside a person or hearing a want (the robot is one of them), a want stood on — goes through one interface (engine/server/offer_model.go): trigger + candidates in, "番号: 一言" lines or なし out, worded by the speaker's mind (the robot's too: mind_apple_fm unless the robot character names another; only a want asks Apple FM directly; not Laya), a yes done by the server; not put into a conversation with a mind

# What wants and characters hear of each other (each want's spec.hear, the board's Hear); a character hears
# through its mouth: what a want it hears says is said to it, for its mind to answer
./bin/mywant hear list [--want W | --character C]
./bin/mywant hear create reminder --character Claude [--timings a,b] [--nearest n]   # a type, a want (its type) or any-outside
./bin/mywant hear get|delete reminder --character Claude       # neither --want nor --character: $MYWANT_CHARACTER

# System
./bin/mywant types/agents/capabilities list
./bin/mywant logs
./bin/mywant traces list [--since 2h] [--want ID] [--character ID] | get <trace-id>   # what happened, kept in ~/.mywant/trace/<month>.db; an OTel receiver is only an exit (docs/tracing.md)
```

**Make Commands:**
```sh
make test-concurrent-deploy  # Concurrent deployment test
make run-travel-recipe       # Independent wants demo
make run-queue-system-recipe # Pipeline demo
make run-qnet-recipe         # Multi-stream demo
```

## Key Patterns

**Recipe:** Independent (no `using`, parallel) • Dependent (`using` selectors, pipeline) • Params by name only

**State:** `StoreState(key, value)` (batched) • `GetState(key)` (retrieves) • Auto-persists via reconciliation

**Dynamic Wants:**
```go
builder.AddDynamicNode(Want{...}) / AddDynamicNodes([]Want{})  // Auto-connects via selectors
```

## File Organization

`yaml/config/` (configs) • `yaml/recipes/` (templates) • `yaml/agents/` (agent definitions) • `engine/core/` (core library) • `engine/types/` (*_types.go) • `engine/server/` (HTTP API) • `engine/worker/` (agent service) • `engine/demos/` (demo programs) • `client/` (CLI client + HTTP client library) • `client/cmd/mywant/` (CLI entrypoint) • `fmtool/` (on-device agent, Swift/macOS — `make fmtool`) • `docs/` • `web/` (React frontend + embedded assets)

## Coding Rules

1. Max 7s sleep in build/test
2. **Server modifications**: Edit `engine/server/handlers_*.go`
3. **State access goes through the functions, typed**: write with `StoreState(k, v)`; read with the generic `GetState[T](w, key, default)` (`engine/core/want_statelabel.go`; `GetCurrent` / `GetGoal` / `GetPlan` / `GetInternal` for a labelled field) or the typed getters (`GetStateString`, `GetStateInt`, `GetStateBool`, `GetStateTime`). Never touch `want.State` (the sync.Map) directly, and do not read with the untyped `getState` and cast it yourself (`list, _ := w.getState(k); items, _ := list.([]any)` → `GetState[[]any](w, k, nil)`).
4. Initialize StateHistory: `if want.History.StateHistory == nil { want.History.StateHistory = make([]StateHistoryEntry, 0) }`
5. **NEVER call `AddChildWant` from within a Want's `Progress()` or `Initialize()`**. Child Want creation is exclusively the responsibility of the Target (recipe deployment / ChainBuilder). Wants must not self-spawn children.
6. **Comments say what the code is and why, not its history.** No dates, no "until now / it used to / was fixed when …" in code comments: what happened, what was tried and why it failed go in the commit message, and a performance, power or data-inconsistency failure in mywant-rca (skill `rca-record`). A comment keeps only the reason the code is as it is, in the present tense.

## Want Execution Lifecycle

`BeginProgressCycle()` → `Exec()` (channel I/O) → `EndProgressCycle()` (commit state/history)

**Connectivity (`require`):** `none` (default) • `users` (output) • `providers` (input) • `providers_and_users` (both)

## Agent System

**Types:** DoAgent (one-time task → State) • MonitorAgent (continuous polling → Want updates)

**Capabilities:** `flight_api_agency` • `hotel_agency` • `command_execution` • `mcp_gmail` • `reminder_monitoring`

**YAML Definition:**
```yaml
name: "agent_premium"
type: "do"
capabilities: ["hotel_agency", "premium_services"]
description: "Luxury hotel bookings with automated upgrades."
```

**Patterns:** Monitor & Retrigger (detect change → replan) • Silencer (auto-approval during user wait)

**Commands:** `./bin/mywant agents list` • `./bin/mywant capabilities list` • `./bin/mywant wants get <ID> --history`

## System Directories

Where each kind is kept: bundled ones in the binary, a custom's in its checkout (files), the person's own in SQLite (`engine/core/memory_db.go` KeptTable — a row each, written only when changed). A file from before found where a table now is, is taken in at first use and renamed `.imported`; backups carry each database as a copy (VACUUM INTO) and export still gives YAML.

**`~/.mywant/`** - config.yaml • state.db (system wants — on every board —, notices, the wants' bonds and the characters' contexts, every offer made and its answer (offer_log; a theme character's tells too), what devices told of themselves (device_log — 7 days, 20,000 at most, left out of backups), and what happened counted once an hour — state.db compacted then when 8MB is free — stats_bonds, stats_story, stats_offers, by character, want type, part of the day, month: engine/server/stats_batch.go; how offers were taken up, given to the next offer's model once 10 are answered: offer_rates.go) • stories/<character>/<day>.jsonl (what each did; the robot's decisions, their labels, its pushes and the irregular moments too, decide / label / push / irregular (kinds any character may have); notices shown, notice.shown — Laya learns from the last 7 days, the numbers it reads with a want's news from the statistics as they were then: engine/server/robot_decisions.go, stats_facts.go) • resources.db (what changes seldom, a row each: agents, capabilities, characters, character_skills, the person's own recipes and API want types, plans, acts, thing_events) • worlds/<world>.db (a world: its wants, things, labels, reads — a switch opens another file; core/world_wants.go) • server.pid/log • agent-service.pid/port/log • flight-server.log

**Customs (`mywant custom`):** `customs.yaml` (registry) • `customs/<name>/` (store) → linked into `custom-types/` • `design-plugin/` • `recipes/` • `icons/`
Logic lives in `engine/core/custom_store.go` (shared by CLI and server); API in `engine/server/handlers_customs.go` (`/api/v1/customs`). Remote contexts install onto the server's machine.

**Config (`~/.mywant/config.yaml`):**
```yaml
agent_mode: local              # local/webhook/grpc
current_context: local         # which entry of `contexts` the CLI talks to
contexts:                      # named backends (see docs/MYWANT_CLI_USAGE.md)
  local: {server: "http://localhost:8080"}
  fly:   {server: "https://x.fly.dev", username: mywant, password_env: MYWANT_AUTH_PASSWORD}
server_host: localhost         # start/stop/ps only — NOT the API destination
server_port: 8080
agent_service_host: localhost
agent_service_port: 8081
mock_flight_port: 8090
public_url: https://x.fly.dev  # the server as a browser reaches it — what OAuth sign-ins come back to (MYWANT_PUBLIC_URL overrides; empty: http://127.0.0.1:<server_port>). Services the server signs in to (Google, Spotify) lend their scripts tokens: engine/types/oauth_token.go
```

## Server Implementation

**Server Flow:**
```
./bin/mywant start -D → client/cmd/mywant/commands/start.go → server.New() → engine/server/server.go
```

**When modifying server**:
- ✅ Edit `engine/server/handlers_*.go` (want, agent, recipe handlers)
- ✅ Edit `engine/server/server.go` (server setup)

**Build & Run:**
- `./bin/mywant start -D` - Starts server using `engine/server` implementation

## Pending Improvements

Frontend recipe deploy button • Replace `State` access with `GetState()` • Async rebooking for travel changes

## RAG Database

```bash
python3 tools/codebase_rag.py  # Interactive search

# API: CodebaseRAG('codebase_rag.db').search("ChainBuilder", entity_types=['struct'])
```

Auto-syncs via post-commit hook. See `tools/README_RAG.md` and `QUICKSTART_RAG.md`.

## Completed Tasks

**2026-01-10:** CLAUDE.md update - Agent system docs, CLI commands, patterns (Monitor & Retrigger, Silencer)

**2025-12-13:** LabelSelectorAutocomplete keyboard nav (54e8484) • Coordinator refactoring - unified `type: coordinator` (3db770d)

**Pending:** None