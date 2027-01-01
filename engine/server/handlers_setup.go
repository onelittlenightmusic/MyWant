package server

import (
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"

	mywant "mywant/engine/core"

	"github.com/google/uuid"
	want_spec "github.com/onelittlenightmusic/want-spec"
	"gopkg.in/yaml.v3"
)

func (s *Server) setupRoutes() {
	s.router.Use(corsMiddleware)
	s.router.Use(routeUsageMiddleware) // route_usage.go
	s.router.Use(traceMiddleware)      // http_trace.go

	api := s.router.PathPrefix("/api/v1").Subrouter()
	// ?token-limit= on any GET, and the ledger of measured sizes it decides
	// by (token_budget.go).
	api.Use(tokenBudgetMiddleware)
	// Apply (apply.go): each kind's PATCH with an apply-patch body, first.
	s.routeApply(api)
	api.HandleFunc("/payload-ledger", s.getPayloadLedger).Methods("GET")
	api.HandleFunc("/route-usage", s.getRouteUsage).Methods("GET")

	// Wants CRUD
	wants := api.PathPrefix("/wants").Subrouter()
	wants.HandleFunc("", s.createWant).Methods("POST", "OPTIONS")
	wants.HandleFunc("", s.listWants).Methods("GET")
	wants.HandleFunc("", s.deleteWants).Methods("DELETE")
	wants.HandleFunc("/hashes", s.listWantHashes).Methods("GET", "OPTIONS")
	wants.HandleFunc("/validate", s.validateWant).Methods("POST", "OPTIONS")
	wants.HandleFunc("/export", s.exportWants).Methods("POST", "OPTIONS")
	wants.HandleFunc("/import", s.importWants).Methods("POST", "OPTIONS")
	// Static sub-paths must be registered before /{id} to avoid being swallowed as id values
	wants.HandleFunc("/field-match-recommendations", s.getFieldMatchRecommendations).Methods("GET", "OPTIONS")
	wants.HandleFunc("/field-match-recommendations/apply", s.applyFieldMatchRecommendation).Methods("POST", "OPTIONS")
	// Home-screen manifest for one want (see handlers_want_homescreen.go).
	// Before "/{id}" so the literal trailing segment isn't read as an id.
	wants.HandleFunc("/{id}/manifest.webmanifest", s.handleWantManifest).Methods("GET")
	// Per-want alerts (see handlers_notifications.go).
	// Asked by another want, by a capability that answers as data (inquiry.go).
	wants.HandleFunc("/{id}/capabilities/{name}", s.inquireWant).Methods("GET", "OPTIONS")
	wants.HandleFunc("/{id}/capabilities/{name}/run", s.runWantCapability).Methods("POST")
	// The server's one Google token, lent to its script for its type's scopes (handlers_oauth_token.go).
	wants.HandleFunc("/{id}/google/token", s.wantGoogleToken).Methods("POST")
	// ... and of any service it signs in to (Spotify), the same way.
	wants.HandleFunc("/{id}/oauth/{provider}/token", s.wantOAuthToken).Methods("POST")
	wants.HandleFunc("/{id}/notify", s.notifyWant).Methods("POST", "OPTIONS")
	wants.HandleFunc("/{id}/hear", s.hearWant).Methods("POST", "OPTIONS")
	wants.HandleFunc("/{id}/hear-candidates", s.hearCandidates).Methods("GET", "OPTIONS")
	wants.HandleFunc("/{id}/hear-outside", s.hearFromOutside).Methods("POST", "OPTIONS")
	wants.HandleFunc("/{id}/reading-prompt", s.readingPrompt).Methods("POST", "OPTIONS")
	wants.HandleFunc("/{id}/murmurs", s.listWantMurmurs).Methods("GET", "OPTIONS")
	// Everything said to it and by it, each line with its kind (chat_store.go).
	wants.HandleFunc("/{id}/conversation", s.wantConversation).Methods("GET", "OPTIONS")
	wants.HandleFunc("/{id}/voice-event", s.wantVoiceEvent).Methods("POST", "OPTIONS")
	wants.HandleFunc("/{id}/tile.png", s.getTileImage).Methods("GET", "HEAD", "OPTIONS")
	wants.HandleFunc("/{id}/tile.png", s.putTileImage).Methods("PUT")
	// Its answers, read and edited by hand (handlers_result_history.go).
	wants.HandleFunc("/{id}/results", s.listResultHistory).Methods("GET", "OPTIONS")
	wants.HandleFunc("/{id}/results", s.addResultHistory).Methods("POST")
	wants.HandleFunc("/{id}/results/{key}", s.getResultHistory).Methods("GET", "OPTIONS")
	wants.HandleFunc("/{id}/results/{key}", s.updateResultHistory).Methods("PUT")
	wants.HandleFunc("/{id}/results/{key}", s.deleteResultHistory).Methods("DELETE")
	wants.HandleFunc("/{id}/notifications", s.getWantNotifications).Methods("GET", "OPTIONS")
	wants.HandleFunc("/{id}/notifications/read", s.markWantNotificationsRead).Methods("POST", "OPTIONS")
	wants.HandleFunc("/{id}", s.getWant).Methods("GET", "OPTIONS")
	wants.HandleFunc("/{id}", s.updateWant).Methods("PUT")
	// An apply (apply.go): the document laid over the want, by id or name.
	wants.HandleFunc("/{id}", s.applyWant).Methods("PATCH").HeadersRegexp("Content-Type", "apply-patch")
	wants.HandleFunc("/{id}", s.patchWant).Methods("PATCH")
	wants.HandleFunc("/{id}", s.deleteWant).Methods("DELETE")
	wants.HandleFunc("/{id}/status", s.getWantStatus).Methods("GET")
	// Stopping the robot mid-thought, and forgetting what it was told. Not
	// "/{id}/stop", which stops the want itself — these two are about the
	// conversation inside it (see handlers_chat_control.go).
	wants.HandleFunc("/{id}/chat/interrupt", s.interruptWantChat).Methods("POST", "OPTIONS")
	wants.HandleFunc("/{id}/chat/session", s.clearWantChatSession).Methods("DELETE", "OPTIONS")
	wants.HandleFunc("/{id}/chat", s.handleWantChat).Methods("GET")
	wants.HandleFunc("/{id}/suspend", s.suspendWant).Methods("POST")
	wants.HandleFunc("/{id}/resume", s.resumeWant).Methods("POST")
	wants.HandleFunc("/{id}/stop", s.stopWant).Methods("POST")
	wants.HandleFunc("/{id}/start", s.startWant).Methods("POST")
	wants.HandleFunc("/{id}/restart", s.restartWant).Methods("POST")
	wants.HandleFunc("/suspend", s.suspendWants).Methods("POST")
	wants.HandleFunc("/resume", s.resumeWants).Methods("POST")
	wants.HandleFunc("/stop", s.stopWants).Methods("POST")
	wants.HandleFunc("/start", s.startWants).Methods("POST")
	wants.HandleFunc("/restart", s.restartWants).Methods("POST")
	wants.HandleFunc("/{id}/recipe-analysis", s.analyzeWantForRecipe).Methods("GET", "OPTIONS")
	wants.HandleFunc("/{id}/voice", s.getWantVoice).Methods("GET")
	wants.HandleFunc("/{id}/context", s.getWantContext).Methods("GET")
	wants.HandleFunc("/{id}/suggestions/{sid}/take", s.takeWantSuggestion).Methods("POST")
	wants.HandleFunc("/{id}/voice/guide", s.getWantGuideVoice).Methods("POST", "OPTIONS")
	wants.HandleFunc("/{id}/labels", s.addLabelToWant).Methods("POST", "OPTIONS")
	wants.HandleFunc("/{id}/labels/{key}", s.removeLabelFromWant).Methods("DELETE", "OPTIONS")
	wants.HandleFunc("/{id}/order", s.updateWantOrder).Methods("PUT", "OPTIONS")
	wants.HandleFunc("/{id}/using", s.addUsingDependency).Methods("POST", "OPTIONS")
	wants.HandleFunc("/{id}/using/{key}", s.removeUsingDependency).Methods("DELETE", "OPTIONS")
	wants.HandleFunc("/{id}/relations", s.addRelation).Methods("POST", "OPTIONS")
	wants.HandleFunc("/{id}/relations", s.removeRelation).Methods("DELETE")
	wants.HandleFunc("/{id}/relations", s.listWantRelations).Methods("GET")
	wants.HandleFunc("/{id}/cluster", s.getWantCluster).Methods("GET", "OPTIONS")

	// Agents CRUD
	agents := api.PathPrefix("/agents").Subrouter()
	agents.HandleFunc("", s.createAgent).Methods("POST")
	agents.HandleFunc("", s.listAgents).Methods("GET")
	agents.HandleFunc("/register-yaml", s.registerAgentYAML).Methods("POST", "OPTIONS")
	agents.HandleFunc("/{name}", s.getAgent).Methods("GET")
	agents.HandleFunc("/{name}", s.deleteAgent).Methods("DELETE")

	// Capabilities CRUD
	capabilities := api.PathPrefix("/capabilities").Subrouter()
	capabilities.HandleFunc("", s.createCapability).Methods("POST")
	capabilities.HandleFunc("", s.listCapabilities).Methods("GET")
	capabilities.HandleFunc("/{name}", s.getCapability).Methods("GET")
	capabilities.HandleFunc("/{name}", s.deleteCapability).Methods("DELETE")
	capabilities.HandleFunc("/{name}/agents", s.findAgentsByCapability).Methods("GET")

	// Recipe CRUD
	recipes := api.PathPrefix("/recipes").Subrouter()
	s.router.HandleFunc("/api/v1/recipes", s.createRecipe).Methods("POST", "OPTIONS")
	s.router.HandleFunc("/api/v1/recipes/from-want", s.saveRecipeFromWant).Methods("POST", "OPTIONS")
	s.router.HandleFunc("/api/v1/recipes", s.listRecipes).Methods("GET", "OPTIONS")
	recipes.HandleFunc("/{id}", s.getRecipe).Methods("GET")
	recipes.HandleFunc("/{id}", s.updateRecipe).Methods("PUT")
	recipes.HandleFunc("/{id}", s.deleteRecipe).Methods("DELETE")
	recipes.HandleFunc("/{id}/examples", s.getRecipeExamples).Methods("GET", "OPTIONS")

	// Worlds — named snapshots of the current want set (~/.mywant/worlds/<name>.yaml)
	worlds := api.PathPrefix("/worlds").Subrouter()
	worlds.HandleFunc("", s.listWorlds).Methods("GET", "OPTIONS")
	worlds.HandleFunc("/{name}/open", s.openWorld).Methods("POST", "OPTIONS")
	worlds.HandleFunc("/{name}/save", s.saveWorld).Methods("POST", "OPTIONS")
	worlds.HandleFunc("/{name}/export", s.exportWorld).Methods("GET", "OPTIONS")
	worlds.HandleFunc("/{name}/import", s.importWorld).Methods("POST", "OPTIONS")
	worlds.HandleFunc("/{name}/thumbnail", s.serveWorldThumbnail).Methods("GET")
	worlds.HandleFunc("/{name}/thumbnail", s.uploadWorldThumbnail).Methods("POST", "OPTIONS")

	// Want Type endpoints
	wantTypes := api.PathPrefix("/want-types").Subrouter()
	wantTypes.HandleFunc("", s.listWantTypes).Methods("GET", "OPTIONS")
	wantTypes.HandleFunc("", s.registerWantType).Methods("POST")
	// /reload must be registered before /{name} to avoid being captured as a name value
	wantTypes.HandleFunc("/reload", s.reloadWantTypes).Methods("POST", "OPTIONS")
	wantTypes.HandleFunc("/{name}", s.getWantType).Methods("GET", "OPTIONS")
	wantTypes.HandleFunc("/{name}", s.updateWantType).Methods("PUT")
	wantTypes.HandleFunc("/{name}", s.deleteWantType).Methods("DELETE")
	wantTypes.HandleFunc("/{name}/examples", s.getWantTypeExamples).Methods("GET", "OPTIONS")

	// Custom (addon) endpoints - install packages onto the server's own filesystem
	customs := api.PathPrefix("/customs").Subrouter()
	customs.HandleFunc("", s.listCustoms).Methods("GET", "OPTIONS")
	customs.HandleFunc("", s.installCustom).Methods("POST")
	customs.HandleFunc("/{name}", s.uninstallCustom).Methods("DELETE", "OPTIONS")

	// Relations endpoints
	relations := api.PathPrefix("/relations").Subrouter()
	relations.HandleFunc("", s.listRelations).Methods("GET", "OPTIONS")
	relations.HandleFunc("/{id}", s.deleteRelationByID).Methods("DELETE", "OPTIONS")

	// Labels endpoints
	labels := api.PathPrefix("/labels").Subrouter()
	labels.HandleFunc("", s.getLabels).Methods("GET", "OPTIONS")
	labels.HandleFunc("", s.addLabel).Methods("POST")

	// Utilities
	errors := api.PathPrefix("/errors").Subrouter()
	errors.HandleFunc("", s.listErrorHistory).Methods("GET")
	errors.HandleFunc("/{id}", s.getErrorHistoryEntry).Methods("GET")
	errors.HandleFunc("/{id}", s.updateErrorHistoryEntry).Methods("PUT")
	errors.HandleFunc("/{id}", s.deleteErrorHistoryEntry).Methods("DELETE")

	logs := api.PathPrefix("/logs").Subrouter()
	logs.HandleFunc("", s.getLogs).Methods("GET", "OPTIONS")
	logs.HandleFunc("", s.clearLogs).Methods("DELETE")

	notifications := api.PathPrefix("/notifications").Subrouter()
	notifications.HandleFunc("/unread-counts", s.getUnreadWantCounts).Methods("GET", "OPTIONS")
	notifications.HandleFunc("", s.recordNotification).Methods("POST", "OPTIONS")
	notifications.HandleFunc("", s.getNotifications).Methods("GET")
	notifications.HandleFunc("", s.clearNotifications).Methods("DELETE")

	// Web Push for per-want alerts (see handlers_push.go).
	push := api.PathPrefix("/push").Subrouter()
	push.HandleFunc("/vapid-public-key", s.getVAPIDPublicKey).Methods("GET", "OPTIONS")
	push.HandleFunc("/subscribe", s.pushSubscribe).Methods("POST", "OPTIONS")
	push.HandleFunc("/unsubscribe", s.pushUnsubscribe).Methods("POST", "OPTIONS")

	robotLogs := api.PathPrefix("/robot/logs").Subrouter()
	robotLogs.HandleFunc("", s.getRobotLogs).Methods("GET", "OPTIONS")
	robotLogs.HandleFunc("", s.clearRobotLogs).Methods("DELETE")
	robotLogs.HandleFunc("/{id}/replay", s.replayRobotLog).Methods("POST", "OPTIONS")

	llm := api.PathPrefix("/llm").Subrouter()
	llm.HandleFunc("/query", s.queryLLM).Methods("POST", "OPTIONS")

	// Interactive want creation endpoints
	interact := api.PathPrefix("/interact").Subrouter()
	// Session management
	interact.HandleFunc("", s.interactCreate).Methods("POST", "OPTIONS")
	// Session operations
	interact.HandleFunc("/{id}", s.interactMessage).Methods("POST", "OPTIONS")
	interact.HandleFunc("/{id}", s.interactDelete).Methods("DELETE")
	// Deployment
	interact.HandleFunc("/{id}/deploy", s.interactDeploy).Methods("POST", "OPTIONS")

	// Planner — recipe achieve/isSatisfied → derived wants
	plannerR := api.PathPrefix("/planner").Subrouter()
	// POST /planner/recipe/{name} — preview derived wants for a registered recipe's achieve section
	plannerR.HandleFunc("/recipe/{name}", s.planFromRecipe).Methods("POST", "OPTIONS")
	// POST /planner/plan — derive from inline WantTypePlan body (ad-hoc testing)
	plannerR.HandleFunc("/plan", s.planFromBody).Methods("POST", "OPTIONS")
	// GET /planner/index — list all exposable fields
	plannerR.HandleFunc("/index", s.getPlannerIndex).Methods("GET", "OPTIONS")

	// Lifecycle webhooks — external push notifications on want creation
	lifecycle := api.PathPrefix("/lifecycle-webhooks").Subrouter()
	lifecycle.HandleFunc("", s.registerLifecycleWebhook).Methods("POST", "OPTIONS")
	lifecycle.HandleFunc("", s.listLifecycleWebhooks).Methods("GET", "OPTIONS")
	lifecycle.HandleFunc("/achievement-cache", s.resetAchievementCache).Methods("DELETE", "OPTIONS")
	// Filtered rules (admission-webhook style) — must come before /{id}
	lifecycle.HandleFunc("/rules", s.registerLifecycleRule).Methods("POST", "OPTIONS")
	lifecycle.HandleFunc("/rules", s.listLifecycleRules).Methods("GET", "OPTIONS")
	lifecycle.HandleFunc("/rules/{id}", s.deleteLifecycleRule).Methods("DELETE", "OPTIONS")
	lifecycle.HandleFunc("/{id}", s.deleteLifecycleWebhook).Methods("DELETE", "OPTIONS")

	// Field types catalog (color + icon per semantic field type)
	api.HandleFunc("/datatypes", s.getDataTypes).Methods("GET", "OPTIONS")
	// Words in a datetime parameter, as they will be read (handlers_datetime_words.go).
	api.HandleFunc("/datatypes/datetime/read", s.readDatetimeWords).Methods("GET", "OPTIONS")

	// OpenAPI Spec
	// The definitions, want-spec's (handlers_spec.go).
	api.HandleFunc("/spec", s.getSpecIndex).Methods("GET")
	api.HandleFunc("/spec/{file:.+}", s.getSpecFile).Methods("GET")

	// System controls
	api.HandleFunc("/system/stop", s.stopServer).Methods("POST", "OPTIONS")
	api.HandleFunc("/system/restart", s.restartServer).Methods("POST", "OPTIONS")
	api.HandleFunc("/system/bus", s.getBusStats).Methods("GET")

	// Config endpoint
	api.HandleFunc("/config", s.getConfig).Methods("GET", "OPTIONS")
	api.HandleFunc("/config", s.updateConfig).Methods("PUT", "OPTIONS")
	api.HandleFunc("/config", s.patchConfig).Methods("PATCH", "OPTIONS")
	// Canvas background image upload/serve/delete
	// Registered before /config/{...} style routes so it is not shadowed.
	api.HandleFunc("/config/reload-env", s.reloadConfigEnv).Methods("POST", "OPTIONS")

	// Global State endpoint
	api.HandleFunc("/global-state", s.getGlobalState).Methods("GET", "OPTIONS")
	api.HandleFunc("/global-state", s.deleteGlobalState).Methods("DELETE", "OPTIONS")
	api.HandleFunc("/global-state/{key}", s.setGlobalStateKey).Methods("PUT", "OPTIONS")
	api.HandleFunc("/global-state/{key}", s.deleteGlobalStateKey).Methods("DELETE", "OPTIONS")

	// State API CRUD (cross-want state access)
	states := api.PathPrefix("/states").Subrouter()
	states.HandleFunc("", s.listStates).Methods("GET", "OPTIONS")
	states.HandleFunc("/search", s.searchStates).Methods("GET", "OPTIONS")
	states.HandleFunc("/{id}", s.getWantState).Methods("GET", "OPTIONS")
	states.HandleFunc("/{id}", s.updateWantState).Methods("PUT")
	states.HandleFunc("/{id}", s.clearWantState).Methods("DELETE")
	states.HandleFunc("/{id}/{key}", s.setWantStateKey).Methods("PUT", "OPTIONS")
	states.HandleFunc("/{id}/{key}", s.deleteWantStateKey).Methods("DELETE")

	// Things API (the values a user has named, per subtype). /memo stays
	// registered as the pre-rename alias so an older client keeps working.
	// The capture target: the tile whose constellation /things/share's
	// `capture` adds to (capture_target.go).
	api.HandleFunc("/capture-target", s.getCaptureTarget).Methods("GET", "OPTIONS")
	api.HandleFunc("/capture-target", s.putCaptureTarget).Methods("PUT")
	// What a capture into a whole want is proposed to join, and the answer.
	api.HandleFunc("/capture/proposals", s.getCaptureProposals).Methods("GET", "OPTIONS")
	api.HandleFunc("/capture/proposals/{thing}", s.answerCaptureProposal).Methods("POST", "OPTIONS")
	api.HandleFunc("/capture/things/{thing}", s.captureExistingThing).Methods("POST", "OPTIONS")
	{
		things := api.PathPrefix("/things").Subrouter()
		things.HandleFunc("", s.getThings).Methods("GET", "OPTIONS")
		things.HandleFunc("", s.putThings).Methods("PUT", "OPTIONS")
		// Identity-bearing operations. A thing's id survives its catalog and
		// its name changing, which is the whole reason it has one.
		things.HandleFunc("", s.createThing).Methods("POST", "OPTIONS")
		things.HandleFunc("", s.deleteThings).Methods("DELETE")
		// As a want's (handlers_things_constellations_crud.go).
		things.HandleFunc("/export", s.exportThings).Methods("POST", "OPTIONS")
		things.HandleFunc("/import", s.importThings).Methods("POST", "OPTIONS")
		things.HandleFunc("/subtypes", s.getThingSubtypes).Methods("GET", "OPTIONS")
		// What another app shared, read as things of the subtype each is
		// (thing_classify.go): classify only says, share makes and pins them.
		things.HandleFunc("/classify", s.classifySharedContent).Methods("POST", "OPTIONS")
		things.HandleFunc("/share", s.shareContent).Methods("POST", "OPTIONS")
		things.HandleFunc("/events", s.getThingEvents).Methods("GET", "OPTIONS")
		// Every name in force, from every character — derived from the ledger.
		things.HandleFunc("/definitions", s.getThingDefinitions).Methods("GET", "OPTIONS")
		// Which live wants are naming which things — derived on read.
		things.HandleFunc("/usage", s.getThingUsage).Methods("GET", "OPTIONS")
		things.HandleFunc("/stats", s.getThingStats).Methods("GET", "OPTIONS")
		things.HandleFunc("/suggestions/{subtype}", s.getThingSuggestions).Methods("GET", "OPTIONS")
		// A thing's first art, still served (thing_art.go); art is art.go's now.
		things.HandleFunc("/art/{id}", s.serveThingArt).Methods("GET")
		// A thing's neighbours: constellation co-members and the wants naming it.
		// Registered before "/{id}" so the literal "/relations" segment is not
		// mistaken for part of a thing id.
		things.HandleFunc("/{id}/relations", s.listThingRelations).Methods("GET", "OPTIONS")
		// Registered last: "{id}" would otherwise swallow "/labels", "/events"
		// and the rest, which are literal paths and not thing ids.
		// A thing's labels (constellations ride on constellation/* keys).
		things.HandleFunc("/{id}/labels", s.addLabelToThing).Methods("POST", "OPTIONS")
		things.HandleFunc("/{id}/labels", s.patchThingLabels).Methods("PATCH")
		things.HandleFunc("/{id}/labels/{key}", s.removeLabelFromThing).Methods("DELETE", "OPTIONS")
		things.HandleFunc("/{id}", s.getThing).Methods("GET")
		things.HandleFunc("/{id}", s.patchThing).Methods("PATCH", "PUT", "OPTIONS")
		things.HandleFunc("/{id}", s.deleteThing).Methods("DELETE", "OPTIONS")
	}

	// Constellations API (label-backed facade: constellation/<name> labels on
	// things and wants).
	{
		sub := api.PathPrefix("/constellations").Subrouter()
		sub.HandleFunc("", s.getConstellations).Methods("GET", "OPTIONS")
		sub.HandleFunc("", s.createConstellation).Methods("POST", "OPTIONS")
		sub.HandleFunc("", s.deleteConstellations).Methods("DELETE")
		// As a want's (handlers_things_constellations_crud.go).
		sub.HandleFunc("/export", s.exportConstellations).Methods("POST", "OPTIONS")
		sub.HandleFunc("/import", s.importConstellations).Methods("POST", "OPTIONS")
		sub.HandleFunc("/{name}", s.getConstellation).Methods("GET")
		sub.HandleFunc("/{name}", s.updateConstellation).Methods("PUT", "PATCH", "OPTIONS")
		sub.HandleFunc("/{name}", s.deleteConstellation).Methods("DELETE", "OPTIONS")
		// Its first art, still served (constellation_art.go); art is art.go's now.
		sub.HandleFunc("/art/{file}", s.serveConstellationArt).Methods("GET")
	}

	// Art: a picture on the board's floor under a thing, a want or a
	// constellation (art.go).
	api.HandleFunc("/art/files/{file}", s.serveArtFile).Methods("GET")
	// Before /art/{kind}/{id} would take it: the words a picture is drawn from.
	api.HandleFunc("/art/describe", s.describeArt).Methods("POST", "OPTIONS")
	api.HandleFunc("/art/{kind}/{id}", s.putArt).Methods("POST", "OPTIONS")
	// The Y skills, which the GUI extension defines and puts when it starts (skills.go).
	api.HandleFunc("/character-skills", s.listSkills).Methods("GET", "OPTIONS")
	api.HandleFunc("/character-skills", s.createSkill).Methods("POST")
	api.HandleFunc("/character-skills/{name}", s.getSkill).Methods("GET")
	api.HandleFunc("/character-skills/{name}", s.putSkill).Methods("PUT", "OPTIONS")
	api.HandleFunc("/character-skills/{name}", s.deleteSkill).Methods("DELETE")
	api.HandleFunc("/art/{kind}/{id}/scale", s.scaleArt).Methods("POST", "OPTIONS")
	api.HandleFunc("/art/{kind}/{id}", s.deleteArt).Methods("DELETE")
	s.setupTranslation(api)
	s.setupMoments(api)

	// Global Parameters endpoint (loaded from ~/.mywant/parameters.yaml)
	api.HandleFunc("/global-parameters", s.getGlobalParameters).Methods("GET", "OPTIONS")
	api.HandleFunc("/global-parameters", s.updateGlobalParameters).Methods("PUT", "OPTIONS")

	// Reactions endpoints
	reactions := api.PathPrefix("/reactions").Subrouter()
	reactions.HandleFunc("/", s.createReactionQueue).Methods("POST", "OPTIONS")
	reactions.HandleFunc("/", s.listReactionQueues).Methods("GET")
	reactions.HandleFunc("/{id}", s.getReactionQueue).Methods("GET", "OPTIONS")
	reactions.HandleFunc("/{id}", s.addReactionToQueue).Methods("PUT")
	reactions.HandleFunc("/{id}", s.deleteReactionQueue).Methods("DELETE")

	// OAuth 2.0 callback — generic Authorization Code redirect endpoint.
	// Providers set redirect_uri=http://localhost:8080/api/v1/oauth/callback and
	// state=<want-name>. The handler stores query params as webhook_payload on that want.
	api.HandleFunc("/oauth/callback", s.receiveOAuthCallback).Methods("GET", "OPTIONS")

	// Webhooks
	webhooks := api.PathPrefix("/webhooks").Subrouter()
	webhooks.HandleFunc("/{id}", s.receiveWebhook).Methods("POST", "OPTIONS")
	webhooks.HandleFunc("", s.listWebhookEndpoints).Methods("GET", "OPTIONS")

	// Screenshots (replay)
	api.HandleFunc("/screenshots/{filename}", s.serveReplayScreenshot).Methods("GET")

	// The board around a character, as a picture (board_shots.go)
	api.HandleFunc("/board-shots/{character}", s.putBoardShot).Methods("PUT")
	api.HandleFunc("/board-shots/{character}", s.getBoardShot).Methods("GET")

	// Achievements CRUD
	achievements := api.PathPrefix("/achievements").Subrouter()
	achievements.HandleFunc("", s.listAchievements).Methods("GET", "OPTIONS")
	achievements.HandleFunc("", s.createAchievement).Methods("POST", "OPTIONS")
	achievements.HandleFunc("/rules", s.listAchievementRules).Methods("GET", "OPTIONS")
	achievements.HandleFunc("/rules", s.createAchievementRule).Methods("POST", "OPTIONS")
	achievements.HandleFunc("/rules/{id}", s.getAchievementRule).Methods("GET", "OPTIONS")
	achievements.HandleFunc("/rules/{id}", s.updateAchievementRule).Methods("PUT", "OPTIONS")
	achievements.HandleFunc("/rules/{id}", s.deleteAchievementRule).Methods("DELETE", "OPTIONS")
	achievements.HandleFunc("/{id}", s.getAchievement).Methods("GET", "OPTIONS")
	achievements.HandleFunc("/{id}", s.updateAchievement).Methods("PUT", "OPTIONS")
	achievements.HandleFunc("/{id}", s.deleteAchievement).Methods("DELETE", "OPTIONS")
	achievements.HandleFunc("/{id}/unlock", s.unlockAchievement).Methods("PATCH", "OPTIONS")
	achievements.HandleFunc("/{id}/lock", s.lockAchievement).Methods("PATCH", "OPTIONS")

	// Kata (型) — read-only: progress is derived from live wants, memo and records.
	kata := api.PathPrefix("/kata").Subrouter()
	kata.HandleFunc("", s.listKata).Methods("GET", "OPTIONS")
	kata.HandleFunc("/records", s.listKataRecords).Methods("GET", "OPTIONS")
	// Before /{id}, or "live" is read as a kata id.
	kata.HandleFunc("/live", s.listLiveKata).Methods("GET", "OPTIONS")
	kata.HandleFunc("/{id}", s.getKata).Methods("GET", "OPTIONS")
	kata.HandleFunc("/{id}/labels", s.setKataLabel).Methods("POST", "OPTIONS")
	kata.HandleFunc("/{id}/labels/{key}", s.removeKataLabel).Methods("DELETE", "OPTIONS")

	// Characters CRUD
	// The connected browsers and apps, and which does what (handlers_devices.go).
	devices := api.PathPrefix("/devices").Subrouter()
	devices.HandleFunc("", s.listDevices).Methods("GET", "OPTIONS")
	devices.HandleFunc("/settings", s.getDeviceSettings).Methods("GET")
	devices.HandleFunc("/settings", s.putDeviceSettings).Methods("PUT", "OPTIONS")
	devices.HandleFunc("/{id}", s.getDevice).Methods("GET")
	devices.HandleFunc("/{id}", s.deleteDevice).Methods("DELETE", "OPTIONS")
	devices.HandleFunc("/{id}/rename", s.renameDevice).Methods("POST", "OPTIONS")

	characters := api.PathPrefix("/characters").Subrouter()
	characters.HandleFunc("", s.listCharacters).Methods("GET", "OPTIONS")
	characters.HandleFunc("", s.createCharacter).Methods("POST", "OPTIONS")
	characters.HandleFunc("", s.deleteCharacters).Methods("DELETE")
	// As a want's (handlers_characters.go).
	characters.HandleFunc("/export", s.exportCharacters).Methods("POST")
	characters.HandleFunc("/import", s.importCharacters).Methods("POST")
	characters.HandleFunc("/prune-devices", s.pruneCharacterDevices).Methods("POST", "OPTIONS")
	characters.HandleFunc("/apply", s.applyCharacter).Methods("POST", "OPTIONS")
	characters.HandleFunc("/{id}", s.getCharacter).Methods("GET", "OPTIONS")
	// Where its person goes at this time of day (character_home.go).
	characters.HandleFunc("/{id}/home", s.getCharacterHome).Methods("GET", "OPTIONS")
	// What it may offer a person, from their story with the wants (character_offer.go).
	characters.HandleFunc("/{id}/offers", s.getCharacterOffers).Methods("GET", "OPTIONS")
	characters.HandleFunc("/{id}/suggestions", s.getCharacterSuggestions).Methods("GET", "OPTIONS")
	characters.HandleFunc("/{id}/suggestions/{sid}", s.takeCharacterSuggestion).Methods("POST", "OPTIONS")
	characters.HandleFunc("/{id}/theme", s.getCharacterTheme).Methods("GET", "OPTIONS")
	characters.HandleFunc("/{id}/theme", s.tellCharacterThemeNow).Methods("POST")
	// Its mind changed: another model answers, its context goes on (handlers_characters.go).
	characters.HandleFunc("/{id}/mind", s.setCharacterMind).Methods("PUT", "OPTIONS")
	characters.HandleFunc("/{id}/mind", s.getCharacterMind).Methods("GET")
	// Its contexts: what it was told and answered, kept by rule; one in use (want_context_contexts.go).
	characters.HandleFunc("/{id}/contexts", s.listCharacterContexts).Methods("GET", "OPTIONS")
	characters.HandleFunc("/{id}/contexts", s.createCharacterContext).Methods("POST")
	characters.HandleFunc("/{id}/contexts/{name}", s.getCharacterContext).Methods("GET", "OPTIONS")
	characters.HandleFunc("/{id}/contexts/{name}", s.deleteCharacterContext).Methods("DELETE")
	characters.HandleFunc("/{id}/contexts/{name}/use", s.useCharacterContext).Methods("POST", "OPTIONS")
	characters.HandleFunc("/{id}/contexts/{name}/entries", s.importCharacterContext).Methods("POST")
	characters.HandleFunc("/{id}", s.updateCharacter).Methods("PUT", "OPTIONS")
	characters.HandleFunc("/{id}", s.deleteCharacter).Methods("DELETE", "OPTIONS")
	// Move a character to a cell — optionally asking first. The one place that
	// answers "somebody should be over there", for the GUI's Call and the CLI's
	// take alike. See handlers_character_summon.go.
	// What the person playing it did on the board (story.go).
	characters.HandleFunc("/{id}/story", s.getCharacterStory).Methods("GET", "OPTIONS")
	// The person's own words, written into it (the keyboard's 記録).
	characters.HandleFunc("/{id}/story", s.addCharacterStoryNote).Methods("POST")
	// Its story in figures: kinds, parts of the day, wants looked at, homes (story_stats.go).
	characters.HandleFunc("/{id}/story/stats", s.getStoryStats).Methods("GET", "OPTIONS")
	characters.HandleFunc("/{id}/digests", s.getCharacterDigests).Methods("GET", "OPTIONS")
	characters.HandleFunc("/{id}/memory", s.getCharacterMemory).Methods("GET", "OPTIONS")
	characters.HandleFunc("/{id}/glance", s.getCharacterGlance).Methods("GET", "OPTIONS")
	characters.HandleFunc("/{id}/seen", s.getCharacterSeen).Methods("GET", "OPTIONS")
	// Kinds of question and how each is best answered (story_ledger.go).
	api.HandleFunc("/patterns", s.getStoryPatterns).Methods("GET", "OPTIONS")
	// A turn keeps how its answer went, once the story has judged it.
	story.onOutcome = func(turn, outcome string) {
		_, _ = s.robotUpdateTurn(turn, func(t *robotTurn) error { t.Outcome = outcome; return nil })
	}
	characters.HandleFunc("/{id}/summon", s.summonCharacter).Methods("POST", "OPTIONS")
	characters.HandleFunc("/{id}/summon/respond", s.respondToSummon).Methods("POST", "OPTIONS")
	characters.HandleFunc("/{id}/devices", s.assignDevicesToCharacter).Methods("PUT", "OPTIONS")
	characters.HandleFunc("/{id}/aura-defaults", s.setCharacterAuraDefault).Methods("PUT", "OPTIONS")
	characters.HandleFunc("/{id}/aura-card", s.setCharacterAuraCardWant).Methods("PUT", "OPTIONS")
	characters.HandleFunc("/{id}/card-aura-name", s.cardAuraName).Methods("PUT", "OPTIONS")
	characters.HandleFunc("/{id}/card-aura-mark", s.getCardAuraMark).Methods("GET", "OPTIONS")
	characters.HandleFunc("/{id}/design", s.setCharacterDesign).Methods("PUT", "OPTIONS")
	characters.HandleFunc("/{id}/display", s.setCharacterDisplay).Methods("PUT", "OPTIONS")
	characters.HandleFunc("/{id}/avatar-image", s.setCharacterAvatarImage).Methods("PUT", "OPTIONS")
	characters.HandleFunc("/{id}/about", s.setCharacterAbout).Methods("PUT", "OPTIONS")
	characters.HandleFunc("/{id}/ride", s.setCharacterRide).Methods("PUT", "OPTIONS")
	characters.HandleFunc("/{id}/labels", s.setCharacterLabel).Methods("POST", "OPTIONS")
	characters.HandleFunc("/{id}/labels/{key}", s.removeCharacterLabel).Methods("DELETE", "OPTIONS")
	// What the character chose from a keyboard's suggestions (mywant-input,
	// the iPhone keyboard) — see handlers_character_picks.go.
	characters.HandleFunc("/{id}/picks", s.listCharacterPicks).Methods("GET", "OPTIONS")
	characters.HandleFunc("/{id}/picks", s.addCharacterPicks).Methods("POST", "OPTIONS")
	characters.HandleFunc("/{id}/picks", s.clearCharacterPicks).Methods("DELETE", "OPTIONS")

	// Web Want endpoints — create and launch custom web want types
	webWants := api.PathPrefix("/web-wants").Subrouter()
	webWants.HandleFunc("/create", s.createWebWant).Methods("POST", "OPTIONS")
	webWants.HandleFunc("/capture", s.captureWebWant).Methods("POST", "OPTIONS")
	webWants.HandleFunc("/suggest-name", s.suggestElementName).Methods("POST", "OPTIONS")
	webWants.HandleFunc("/active-inspection", s.activeInspection).Methods("GET", "OPTIONS")
	webWants.HandleFunc("/pending-action", s.pendingBrowserAction).Methods("GET", "OPTIONS")
	// Open a URL in a new tab via the extension, with no web want behind it.
	webWants.HandleFunc("/open", s.openInBrowser).Methods("POST", "OPTIONS")
	webWants.HandleFunc("/guides", s.keepWebGuide).Methods("POST", "OPTIONS")
	webWants.HandleFunc("/guides/{id}", s.getWebGuide).Methods("GET", "OPTIONS")
	webWants.HandleFunc("/browser-run", s.browserRun).Methods("POST", "OPTIONS")
	webWants.HandleFunc("/browser-run-result", s.browserRunResultHandler).Methods("POST", "OPTIONS")
	// A device's answer to a model job it took (model_jobs.go).
	webWants.HandleFunc("/model-result", s.modelResultHandler).Methods("POST", "OPTIONS")
	webWants.HandleFunc("/ca-cert", s.serveCACert).Methods("GET", "OPTIONS")
	// Whether the page a browser is on is already saved (see lookupWebWant).
	webWants.HandleFunc("/lookup", s.lookupWebWant).Methods("GET", "OPTIONS")
	webWants.HandleFunc("/{name}/launch", s.launchWebWant).Methods("POST", "OPTIONS")
	webWants.HandleFunc("/{name}/nav-callback", s.navCallback).Methods("POST", "OPTIONS")
	webWants.HandleFunc("/{name}/constellations", s.getWebWantConstellations).Methods("GET", "OPTIONS")
	webWants.HandleFunc("/_nav/callback", s.navCallback).Methods("POST", "OPTIONS")
	// Inspect flow: GET preloads an existing type's marks, PUT overwrites them
	// ("上書き保存"). Registered after the literal single-segment routes above
	// (create/capture/…) so those still match first.
	webWants.HandleFunc("/{name}", s.getWebWantElements).Methods("GET", "OPTIONS")
	webWants.HandleFunc("/{name}", s.updateWebWant).Methods("PUT", "OPTIONS")

	// External card plugins — compiled on-the-fly from ~/.mywant/custom-types/*/view/plugin.*
	api.HandleFunc("/plugins", s.listPlugins).Methods("GET", "OPTIONS")
	api.HandleFunc("/plugins/{filename}", s.servePlugin).Methods("GET", "OPTIONS")

	// External design plugins (canvas skins) — compiled on-the-fly from ~/.mywant/design-plugin/*/plugin.*
	api.HandleFunc("/design-plugins", s.listDesignPlugins).Methods("GET", "OPTIONS")
	api.HandleFunc("/design-plugins/{filename}", s.serveDesignPlugin).Methods("GET", "OPTIONS")

	// Form designs (tile surfaces / form shapes / form styles) carried by a want
	// type — compiled on-the-fly from ~/.mywant/custom-types/*/form-design/plugin.*
	api.HandleFunc("/form-designs", s.listFormDesigns).Methods("GET", "OPTIONS")
	api.HandleFunc("/form-designs/{filename}", s.serveFormDesign).Methods("GET", "OPTIONS")

	// What needs a person, and where it is — the control pill's attention button.
	api.HandleFunc("/attention", s.getAttention).Methods("GET", "OPTIONS")

	// Global pause — the emergency stop every tab's control pill can reach.
	api.HandleFunc("/system/pause", s.getSystemPause).Methods("GET", "OPTIONS")
	api.HandleFunc("/system/pause", s.setSystemPause).Methods("PUT", "OPTIONS")

	// GUI state endpoint — backing store is the gui_state want, surfaced here for CLI/frontend
	api.HandleFunc("/gui/state", s.getGUIState).Methods("GET", "OPTIONS")
	api.HandleFunc("/gui/state", s.updateGUIState).Methods("PUT", "OPTIONS")
	api.HandleFunc("/gui/pending-action", s.appendPendingDeviceAction).Methods("POST", "OPTIONS")
	api.HandleFunc("/importance", s.importance).Methods("POST", "OPTIONS") // prototype: Laya's importance of what is in view

	// Riff: propose absurd wirings between named things and effect toys, and
	// deploy one straight from its structure (no LLM round-trip).
	api.HandleFunc("/riff", s.getRiffs).Methods("GET", "OPTIONS")
	api.HandleFunc("/riff/deploy", s.deployRiff).Methods("POST", "OPTIONS")

	// Multi-cursor: per-character canvas cursor positions (in-memory, TTL-based, no locking)
	// The recent conversation, in the order it happened — see speech_log.go.
	api.HandleFunc("/speech", s.listSpeech).Methods("GET", "OPTIONS")
	api.HandleFunc("/speech", s.postSpeech).Methods("POST")

	// The board robot, for two kinds of model:
	//
	//   tools — the robot's tools and how to use them, for a model that works
	//           them itself (Claude, through the MCP server): tools.go.
	//   plans — for a small on-device model (Apple's FoundationModels, on an
	//           iPhone or a Mac): the server helps it decide (brief, params)
	//           and keeps what it decided as a Plan; nothing is done: plans.go,
	//           plan.go.
	//   acts  — a Plan carried out: posted, it is done (the same tool runs as
	//           tools/call), its progress written into it as a Job's: acts.go.
	//
	// turns records a question and what was done for it, for every chat
	// (turns.go).
	api.HandleFunc("/tools", s.handleToolsList).Methods("GET")
	api.HandleFunc("/tools/call", asyncable(s.handleToolsCall)).Methods("POST")
	// Asked with Prefer: respond-async, answered at once and fetched from
	// /jobs/{id} when done (async_jobs.go).
	api.HandleFunc("/jobs/{id}", s.handleJobGet).Methods("GET")
	api.HandleFunc("/plans/brief", asyncable(s.handlePlanBrief)).Methods("POST")
	// A magic sentence said for its result (magic_sentence.go): a keyboard, the CLI.
	api.HandleFunc("/magic", asyncable(s.handleMagic)).Methods("POST")
	api.HandleFunc("/plans/params", asyncable(s.handlePlanParams)).Methods("POST")
	// Teaching Laya to read requests (laya_readings_train.go).
	api.HandleFunc("/laya/train-readings", s.handleLayaTrainReadings).Methods("GET", "POST")
	api.HandleFunc("/laya/test-asks", s.handleLayaTestAsks).Methods("GET", "POST")
	api.HandleFunc("/plans", s.handlePlanCreate).Methods("POST")
	api.HandleFunc("/plans", s.handlePlanList).Methods("GET")
	api.HandleFunc("/plans/{name}", s.handlePlanGet).Methods("GET")
	api.HandleFunc("/plans/{name}", s.handlePlanDelete).Methods("DELETE")
	api.HandleFunc("/acts", s.handleActCreate).Methods("POST")
	api.HandleFunc("/acts", s.handleActList).Methods("GET")
	api.HandleFunc("/acts/{name}", s.handleActGet).Methods("GET")
	api.HandleFunc("/acts/{name}", s.handleActDelete).Methods("DELETE")
	api.HandleFunc("/turns", s.handleTurnPost).Methods("POST")
	api.HandleFunc("/turns", s.handleTurnList).Methods("GET")
	api.HandleFunc("/turns/{id}", s.handleTurnGet).Methods("GET")
	api.HandleFunc("/turns/{id}/answer", s.handleTurnAnswer).Methods("POST")
	api.HandleFunc("/turns/{id}/feedback", s.handleTurnFeedback).Methods("POST")
	api.HandleFunc("/robot/initiative", s.handleRobotInitiative).Methods("POST")
	api.HandleFunc("/robot/initiative", s.handleRobotInitiativeStatus).Methods("GET")
	api.HandleFunc("/robot/initiative/label", s.handleRobotInitiativeLabel).Methods("POST")
	api.HandleFunc("/robot/initiative/retrain", s.handleRobotInitiativeRetrain).Methods("POST")
	api.HandleFunc("/robot/offer/reply", s.handleRobotOfferReply).Methods("POST")
	api.HandleFunc("/robot/suggestions", s.handleRobotSuggestions).Methods("GET")
	// What wants offer whoever stays on them, still open (want_suggest.go).
	api.HandleFunc("/suggestions", s.listWantSuggestions).Methods("GET")
	// The server's backup (handlers_backup.go, core/backup.go).
	api.HandleFunc("/backup", s.getBackup).Methods("GET")
	api.HandleFunc("/backup/manifest", s.getBackupManifest).Methods("GET")
	api.HandleFunc("/backup/thing-art/{path:.+}", s.getBackupThingArt).Methods("GET")
	api.HandleFunc("/backup/restore", s.postBackupRestore).Methods("POST")
	api.HandleFunc("/robot/suggestions/{id}", s.handleRobotSuggestionTake).Methods("POST")
	// The robot's conversation, one record for every client — robot_chat.go.
	api.HandleFunc("/robot/chat", s.handleRobotChat).Methods("GET")
	api.HandleFunc("/turns/{id}/replay", s.handleTurnReplay).Methods("POST")
	// What a device running the robot's model recorded about itself (device_log.go).
	api.HandleFunc("/device-log", s.handleDeviceLogPost).Methods("POST")
	api.HandleFunc("/device-log", s.handleDeviceLogGet).Methods("GET")
	api.HandleFunc("/cursors", s.listCursors).Methods("GET", "OPTIONS")
	api.HandleFunc("/cursors/{characterId}", s.updateCursor).Methods("PUT", "OPTIONS")
	api.HandleFunc("/cursors/{characterId}", s.deleteCursor).Methods("DELETE", "OPTIONS")

	// Server-Sent Events: real-time push for cursors, gui_state, want_changed
	api.HandleFunc("/events", s.sseEvents).Methods("GET")
	// A notice rated 👍 / 👎 (Laya learns from it), and muted (notices.go).
	api.HandleFunc("/notices", s.listNotices).Methods("GET", "OPTIONS")
	api.HandleFunc("/notices/{id}/read", s.readNotice).Methods("POST", "OPTIONS")
	api.HandleFunc("/notices/{id}/rate", s.rateNotice).Methods("POST", "OPTIONS")
	api.HandleFunc("/converse", s.listConverses).Methods("GET", "OPTIONS")
	api.HandleFunc("/hear/outside", s.listOutsideHearers).Methods("GET", "OPTIONS")
	// Who can answer an inquiry put in words (inquiry.go).
	api.HandleFunc("/answerers", s.listAnswerers).Methods("GET", "OPTIONS")
	// What was kept of what happened (handlers_traces.go).
	api.HandleFunc("/traces", s.listTraces).Methods("GET", "OPTIONS")
	api.HandleFunc("/traces/files", s.listTraceFiles).Methods("GET", "OPTIONS")
	api.HandleFunc("/traces/{id}", s.getTrace).Methods("GET", "OPTIONS")
	api.HandleFunc("/murmurs", s.listMurmurs).Methods("GET", "OPTIONS")
	api.HandleFunc("/murmurs", s.postMurmur).Methods("POST")
	// What became of each murmur, and where it was shown (murmur_measures.go).
	api.HandleFunc("/murmurs/measures", s.listMurmurMeasures).Methods("GET", "OPTIONS")
	api.HandleFunc("/notices/shown", s.postNoticesShown).Methods("POST", "OPTIONS")
	// Who has come to tell a person something (character_theme.go).
	api.HandleFunc("/tells", s.listTells).Methods("GET", "OPTIONS")
	api.HandleFunc("/visits", s.listThemeVisits).Methods("GET", "OPTIONS")
	api.HandleFunc("/visits/{id}", s.answerThemeVisit).Methods("POST", "OPTIONS")
	api.HandleFunc("/rides", s.getRide).Methods("GET", "OPTIONS")
	api.HandleFunc("/rides/{id}", s.answerRide).Methods("POST", "OPTIONS")
	api.HandleFunc("/offers/held", s.listHeldOffers).Methods("GET", "OPTIONS")
	api.HandleFunc("/offers/held/{id}", s.dropHeldOffer).Methods("DELETE", "OPTIONS")
	api.HandleFunc("/murmurs/{id}", s.getMurmur).Methods("GET", "OPTIONS")
	api.HandleFunc("/openapi.yaml", s.getOpenAPI).Methods("GET")
	api.HandleFunc("/notices/{id}/mute", s.muteNotice).Methods("POST", "OPTIONS")
	api.HandleFunc("/asks/answer", s.postAskAnswer).Methods("POST", "OPTIONS")

	// Health check
	s.router.HandleFunc("/health", s.healthCheck).Methods("GET")
	// The board's Agent Card (A2A): what its wants open to the outside
	// (agent_card.go).
	s.router.HandleFunc("/.well-known/agent-card.json", s.boardAgentCard).Methods("GET")
	s.router.HandleFunc("/a2a/wants/{name}/agent-card.json", s.wantAgentCard).Methods("GET")
	// Its A2A interface: JSON-RPC (a2a.go).
	s.router.HandleFunc("/a2a", s.handleA2A).Methods("POST")

	// Static files (embedded React GUI)
	if s.config.WebFS != nil {
		s.router.PathPrefix("/").Handler(http.FileServer(s.config.WebFS)).Methods("GET", "HEAD")
	}
}

// loadRecipeFilesIntoRegistryWithLoader loads recipe YAML files into the recipe registry using a pre-configured loader
func loadRecipeFilesIntoRegistryWithLoader(loader *mywant.GenericRecipeLoader, recipeDir string, registry *mywant.CustomTargetTypeRegistry) error {
	// List all recipe files
	recipes, err := loader.ListRecipes()
	if err != nil {
		return fmt.Errorf("failed to list recipes: %v", err)
	}

	log.Printf("[SERVER] Loading %d recipe files into registry...\n", len(recipes))

	// Load each recipe file
	loadedCount := 0
	for _, relativePath := range recipes {
		// Use loader.LoadRecipe which now supports fallback to embedded FS
		// For the loader, we need a consistent path.
		if registerRecipeAt(loader, filepath.Join(recipeDir, relativePath), registry) {
			loadedCount++
		}
	}

	log.Printf("[SERVER] Successfully loaded %d/%d recipe files\n", loadedCount, len(recipes))
	return nil
}

// loadKeptRecipes registers the person's own recipes, kept in resources.db
// (core/kept_recipes.go) — as a file of theirs was: its custom type, if it
// names one, and the recipe.
func loadKeptRecipes(registry *mywant.CustomTargetTypeRegistry) {
	keys, err := mywant.KeptRecipeKeys()
	if err != nil {
		log.Printf("[WARN] kept recipes: %v", err)
		return
	}
	loader := mywant.NewGenericRecipeLoader(mywant.UserRecipesDir())
	for _, key := range keys {
		path := mywant.KeptRecipePath(key)
		if md, err := loader.GetRecipeMetadata(path); err == nil && md.CustomType != "" {
			params, _ := loader.GetRecipeParameters(path)
			mywant.RegisterCustomTargetType(registry, md.CustomType, md.Description, path, params)
		}
		registerRecipeAt(loader, path, registry)
	}
}

// registerRecipeAt puts the recipe at fullPath into the registry, as a
// summary (each want's name and type); whether it did.
func registerRecipeAt(loader *mywant.GenericRecipeLoader, fullPath string, registry *mywant.CustomTargetTypeRegistry) bool {
	{
		relativePath := fullPath
		recipeConfig, err := loader.LoadRecipe(fullPath, nil)
		if err != nil {
			log.Printf("[SERVER] Warning: Failed to load recipe %s: %v\n", relativePath, err)
			return false
		}

		// Generate a dynamic GUID for the recipe ID (non-persistent)
		recipeID := uuid.New().String()
		recipeConfig.Metadata.ID = recipeID

		// Lightweight want summary (type + name) so the GUI can show which want
		// types a recipe contains — recipe cards render their icons. Full want
		// specs are intentionally omitted to keep the list response small; the
		// deploy path still builds concrete wants from the config separately.
		wantSummaries := make([]want_spec.RecipeWant, 0, len(recipeConfig.Wants))
		for _, cw := range recipeConfig.Wants {
			if cw == nil {
				continue
			}
			wantSummaries = append(wantSummaries, want_spec.RecipeWant{
				Metadata: want_spec.Metadata{
					Name: cw.Metadata.Name,
					Type: cw.Metadata.Type,
				},
			})
		}

		// Convert back to GenericRecipe structure
		recipe := mywant.GenericRecipe{
			Recipe: mywant.RecipeContent{
				Metadata:   recipeConfig.Metadata,
				Parameters: recipeConfig.Parameters,
				Wants:      wantSummaries,
			},
		}

		if err := registry.CreateRecipe(recipeID, &recipe); err != nil {
			log.Printf("[SERVER] Warning: Failed to register recipe %s: %v\n", recipeID, err)
			return false
		}
		// The registry keeps a summary; the file is the recipe (apply reads it).
		keepRecipeSource(recipeID, fullPath, func() ([]byte, error) { return loader.ReadFile(fullPath) })

		log.Printf("[SERVER] ✅ Loaded recipe: %s (ID: %s)\n", recipeConfig.Metadata.Name, recipeID)
		return true
	}
}

// loadRecipeFilesIntoRegistry loads recipe YAML files into the recipe registry for the API
func loadRecipeFilesIntoRegistry(recipeDir string, registry *mywant.CustomTargetTypeRegistry) error {
	if _, err := os.Stat(recipeDir); os.IsNotExist(err) {
		log.Printf("[SERVER] Recipe directory '%s' does not exist, skipping recipe loading\n", recipeDir)
		return nil
	}
	loader := mywant.NewGenericRecipeLoader(recipeDir)
	return loadRecipeFilesIntoRegistryWithLoader(loader, recipeDir, registry)
}

// loadRecipeFilesIntoRegistryFromFS loads recipe files from an embedded fs.FS into the registry.
// fsRoot is the subdirectory within fsys (e.g. "recipes").
func loadRecipeFilesIntoRegistryFromFS(fsys fs.FS, fsRoot string, registry *mywant.CustomTargetTypeRegistry) error {
	loadedCount := 0
	err := fs.WalkDir(fsys, fsRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		ext := filepath.Ext(path)
		if ext != ".yaml" && ext != ".yml" {
			return nil
		}
		data, readErr := fs.ReadFile(fsys, path)
		if readErr != nil {
			log.Printf("[SERVER] Warning: Failed to read embedded recipe %s: %v\n", path, readErr)
			return nil
		}
		var recipe mywant.GenericRecipe
		if yamlErr := yaml.Unmarshal(data, &recipe); yamlErr != nil {
			log.Printf("[SERVER] Warning: Failed to parse embedded recipe %s: %v\n", path, yamlErr)
			return nil
		}
		recipeID := uuid.New().String()
		recipe.Recipe.Metadata.ID = recipeID
		if regErr := registry.CreateRecipe(recipeID, &recipe); regErr != nil {
			log.Printf("[SERVER] Warning: Failed to register embedded recipe %s: %v\n", recipeID, regErr)
			return nil
		}
		keepRecipeSource(recipeID, "embed:"+path, func() ([]byte, error) { return data, nil })
		log.Printf("[SERVER] ✅ Loaded embedded recipe: %s (ID: %s)\n", recipe.Recipe.Metadata.Name, recipeID)
		loadedCount++
		return nil
	})
	if err != nil {
		return fmt.Errorf("failed to walk embedded recipes: %w", err)
	}
	log.Printf("[SERVER] Successfully loaded %d embedded recipe files\n", loadedCount)
	return nil
}
