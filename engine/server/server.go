package server

import (
	"context"
	"fmt"
	"log"
	"mywant/engine/labels"
	"mywant/engine/safefile"
	"mywant/engine/usage"
	"net/http"
	"net/http/pprof"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"mywant/engine/bundled"
	mywant "mywant/engine/core"
	types "mywant/engine/types"

	"github.com/gorilla/mux"
	"gopkg.in/yaml.v3"
)

var GlobalDebugEnabled bool

// pprofListenAddr decides where (if anywhere) the pprof server should listen.
// Debug mode enables it on the default port; MYWANT_PPROF enables it without
// debug mode ("1"/"true" for the default port, or an explicit port number).
func pprofListenAddr(debug bool) string {
	const defaultPort = 6060
	env := os.Getenv("MYWANT_PPROF")
	switch env {
	case "":
		if debug {
			return fmt.Sprintf("localhost:%d", defaultPort)
		}
		return ""
	case "0", "false":
		return ""
	case "1", "true":
		return fmt.Sprintf("localhost:%d", defaultPort)
	}
	if port, err := strconv.Atoi(env); err == nil && port > 0 && port < 65536 {
		return fmt.Sprintf("localhost:%d", port)
	}
	log.Printf("⚠️  ignoring invalid MYWANT_PPROF=%q\n", env)
	if debug {
		return fmt.Sprintf("localhost:%d", defaultPort)
	}
	return ""
}

// Server represents the MyWant server
type Server struct {
	config               Config
	wants                map[string]*WantExecution        // Store active want executions
	wantsMu              sync.RWMutex                     // Protects wants map
	globalBuilder        *mywant.ChainBuilder             // Global builder with running reconcile loop for server mode
	agentRegistry        *mywant.AgentRegistry            // Agent and capability registry
	recipeRegistry       *mywant.CustomTargetTypeRegistry // Recipe registry
	wantTypeLoader       *mywant.WantTypeLoader           // Want type definitions loader
	errorHistory         []ErrorHistoryEntry              // Store error history
	errorMu              sync.Mutex                       // Protects errorHistory slice
	robotLog             []RobotLogEntry                  // Store robot command log
	robotLogMu           sync.Mutex                       // Protects robotLog slice
	router               *mux.Router
	reactionQueueManager *types.ReactionQueueManager     // Reaction queue manager for reminder wants
	interactionManager   *mywant.InteractionManager      // Interactive want creation manager
	httpServer           *http.Server                    // HTTP server instance
	otelShutdown         func(context.Context) error     // OpenTelemetry shutdown hook
	wantCreationHooks    []WantCreationHook              // Hooks called on POST /api/v1/wants
	thingStore           *ThingStore                     // Persists user-entered values to ~/.mywant/memo.yaml
	thingEvents          *ThingEventStore                // Provenance timeline for named values (~/.mywant/memo-events.yaml)
	thingReads           *ThingReadStore                 // When each thing was last read by a want, and as what (thing_reads.go)
	notifications        *NotificationStore              // Notices the GUI spoke through the robot bubble (~/.mywant/notifications.yaml)
	initiative           *robotInitiative                // The robot acting on its own (robot_initiative.go); nil when off
	pushStore            *PushStore                      // Web Push subscriptions for per-want alerts (~/.mywant/push-subscriptions.yaml)
	vapid                vapidKeys                       // Web Push signing keypair (~/.mywant/vapid.json or MYWANT_VAPID_*)
	kataLabels           *labels.FileStore               // Labels set on kata at runtime (~/.mywant/kata-labels.yaml); see kata_labels.go
	thingLabels          *ThingLabelStore                // Per-memo-value labels (~/.mywant/memo-labels.yaml); groups ride on group/* keys
	exposableFieldsCache map[string][]ExposableFieldInfo // type name → exposable state fields (built once at startup)
	// The mirror: slots a want type is asking to have filled. Built the same
	// way and in the same pass, so the two can never describe different sets of
	// want types.
	importableFieldsCache map[string][]ImportableFieldInfo
}

// WantExecutionTyped overrides the one in types.go to use proper mywant types if possible
// Go doesn't support struct overriding in same package easily, so we update the one in types.go or use this one internally.
// Let's reuse the one in types.go but cast Builder/Config when needed, OR import types.go into server.go properly.
// Since they are in same package 'server', they share types.
// We should update pkg/server/types.go to import mywant/engine/core and use proper types.

// New creates a new MyWant server
func New(config Config) *Server {
	// A backup put back (POST /api/v1/backup/restore) is taken in before
	// anything reads ~/.mywant.
	if n, err := mywant.ApplyPendingRestore(mywant.MyWantHomeDir()); err != nil {
		log.Printf("[backup] putting the backup back stopped: %v", err)
	} else if n > 0 {
		log.Printf("[backup] put back %d files from a backup (what they replaced: *.before-restore)", n)
	}
	openImportanceStore() // importance.go
	log.Printf("[SERVER] public URL: %s", mywant.SetPublicURL(config.PublicURL, config.Port))
	SetNearCells(config.NearCells)
	// Initialise OpenTelemetry (best-effort; non-fatal on failure)
	otelShutdown, err := mywant.InitOTEL(context.Background(), config.OTELEndpoint)
	if err != nil {
		log.Printf("[SERVER] Warning: OTEL init failed: %v\n", err)
		otelShutdown = func(context.Context) error { return nil }
	}
	_ = otelShutdown // stored below after Server is constructed

	// Run all type/agent registrations queued by init() in engine/types FIRST,
	// so that doActionRegistry/monitorActionRegistry are populated before LoadAgents()
	// calls setAgentAction(), which links YAML agents to their Go implementations.
	mywant.RunDeferredRegistrations()

	agentRegistry := mywant.NewAgentRegistry()

	// Load capabilities: filesystem if present, otherwise embedded FS
	if _, err := os.Stat(mywant.CapabilitiesDir); os.IsNotExist(err) {
		if err := agentRegistry.LoadCapabilitiesFromFS(bundled.BuiltinFS, "capabilities"); err != nil {
			log.Printf("[SERVER] Warning: Failed to load embedded capabilities: %v\n", err)
		}
	} else {
		if err := agentRegistry.LoadCapabilities(mywant.CapabilitiesDir + "/"); err != nil {
			log.Printf("[SERVER] Warning: Failed to load capabilities: %v\n", err)
		}
	}

	// Load agents: filesystem if present, otherwise embedded FS
	if _, err := os.Stat(mywant.AgentsDir); os.IsNotExist(err) {
		if err := agentRegistry.LoadAgentsFromFS(bundled.BuiltinFS, "agents"); err != nil {
			log.Printf("[SERVER] Warning: Failed to load embedded agents: %v\n", err)
		}
	} else {
		if err := agentRegistry.LoadAgents(mywant.AgentsDir + "/"); err != nil {
			log.Printf("[SERVER] Warning: Failed to load agents: %v\n", err)
		}
	}

	// Load MRS plugin agents from ~/.mywant/custom-types/ (best-effort)
	if err := agentRegistry.LoadUserCustomAgents(mywant.UserCustomTypesDir()); err != nil {
		log.Printf("[SERVER] Warning: Failed to load user custom agents: %v\n", err)
	}
	// The person's own, made through the API: over what came with the
	// server or a custom (kept_agents.go).
	loadKeptAgents(agentRegistry)

	recipeRegistry := mywant.NewCustomTargetTypeRegistry()

	// Load built-in recipes: use filesystem if available, otherwise fall back to embedded FS
	if _, err := os.Stat(mywant.RecipesDir); os.IsNotExist(err) {
		_ = mywant.ScanAndRegisterCustomTypesFromFS(bundled.BuiltinFS, "recipes", recipeRegistry)
		_ = loadRecipeFilesIntoRegistryFromFS(bundled.BuiltinFS, "recipes", recipeRegistry)
	} else {
		_ = mywant.ScanAndRegisterCustomTypes(mywant.RecipesDir, recipeRegistry)
		loader := mywant.NewGenericRecipeLoader(mywant.RecipesDir).WithFallbackFS(bundled.BuiltinFS)
		_ = loadRecipeFilesIntoRegistryWithLoader(loader, mywant.RecipesDir, recipeRegistry)
	}

	// The person's own: plain files in ~/.mywant/recipes taken into
	// resources.db first (core/kept_recipes.go); what stays there are a
	// custom's links, read as files.
	userRecipesDir := mywant.UserRecipesDir()
	if _, err := mywant.TakeInUserRecipes(userRecipesDir); err != nil {
		log.Printf("[WARN] taking in recipes from %s: %v", userRecipesDir, err)
	}
	_ = mywant.ScanAndRegisterCustomTypes(userRecipesDir, recipeRegistry)
	_ = loadRecipeFilesIntoRegistry(userRecipesDir, recipeRegistry)
	loadKeptRecipes(recipeRegistry)

	// Load want type definitions
	wantTypesDir := mywant.WantTypesDir
	if config.WantTypesDir != "" {
		wantTypesDir = config.WantTypesDir
	}
	wantTypeLoader := mywant.NewWantTypeLoader(wantTypesDir).WithFallbackFS(bundled.BuiltinFS)
	if err := wantTypeLoader.LoadAllWantTypes(); err != nil {
		log.Printf("[WARN] Failed to load want types: %v", err)
	}
	// Those sent through the API, kept in resources.db.
	loadKeptWantTypes(wantTypeLoader)

	// Seed achievements: filesystem if present, otherwise embedded FS
	if _, err := os.Stat(mywant.AchievementsDir); os.IsNotExist(err) {
		if err := mywant.LoadAchievementConfigsFromFS(bundled.BuiltinFS, "achievements"); err != nil {
			log.Printf("[WARN] Failed to load embedded achievement configs: %v", err)
		}
	} else {
		if err := mywant.LoadAchievementConfigs(mywant.AchievementsDir); err != nil {
			log.Printf("[WARN] Failed to load achievement configs: %v", err)
		}
	}

	// Load kata definitions: filesystem if present, otherwise embedded FS.
	// Definitions are always read fresh from YAML; only practice records persist.
	if _, err := os.Stat(mywant.KataDir); os.IsNotExist(err) {
		if err := mywant.LoadKataConfigsFromFS(bundled.BuiltinFS, "kata"); err != nil {
			log.Printf("[WARN] Failed to load embedded kata configs: %v", err)
		}
	} else {
		if err := mywant.LoadKataConfigs(mywant.KataDir); err != nil {
			log.Printf("[WARN] Failed to load kata configs: %v", err)
		}
	}

	// Load data type definitions: filesystem if present, otherwise embedded FS
	dataTypeLoader := mywant.NewDataTypeLoader()
	if _, err := os.Stat(mywant.DataTypesDir); os.IsNotExist(err) {
		if err := dataTypeLoader.LoadFromFS(bundled.BuiltinFS, "data"); err != nil {
			log.Printf("[WARN] Failed to load embedded data types: %v", err)
		}
	} else {
		if err := dataTypeLoader.LoadFromDir(mywant.DataTypesDir); err != nil {
			log.Printf("[WARN] Failed to load data types: %v", err)
		}
	}
	mywant.SetGlobalDataTypeLoader(dataTypeLoader)

	globalBuilder := mywant.NewChainBuilderWithPaths(config.ConfigPath, config.MemoryPath)
	mywant.SetGlobalServerConfig(config)

	// Load initial configuration from memory file if it exists (persistence).
	// Use LoadWantsFromMemoryFile (core *Want) instead of LoadConfigFromYAML
	// (want_spec.Want) so that persisted state (plan_status, etc.) is restored.
	initialWants := []*mywant.Want{}
	if config.MemoryPath != "" {
		if _, err := os.Stat(config.MemoryPath); err == nil {
			if loaded, err := mywant.LoadWantsFromMemoryFile(config.MemoryPath); err == nil {
				initialWants = loaded
				log.Printf("[SERVER] Restored %d wants (with state) from %s\n", len(initialWants), config.MemoryPath)
			} else {
				log.Printf("[WARN] Failed to load memory file %s: %v", config.MemoryPath, err)
			}
		}
	}

	// The open world's wants are kept in its database, <worlds>/<world>.db
	// (core/world_wants.go); state.db the system's. Non-system wants still in
	// state.db are the open world's as they last were (kept there before, or
	// by an older build since): they stand, and move at the first write.
	if strings.HasSuffix(config.MemoryPath, ".db") {
		world := config.CurrentWorld
		if world == "" {
			world = defaultWorldName
		}
		worldDB := mywant.WorldDBPath(filepath.Join(filepath.Dir(config.ConfigPath), "worlds"), world)
		inState := false
		for _, w := range initialWants {
			if !w.Metadata.IsSystemWant {
				inState = true
				break
			}
		}
		if !inState {
			if kept, err := mywant.LoadWorldWants(worldDB); err == nil {
				initialWants = append(initialWants, kept...)
				log.Printf("[SERVER] Restored %d wants of world %q from %s\n", len(kept), world, worldDB)
			} else {
				log.Printf("[WARN] world %q: %v", world, err)
			}
		}
		if err := globalBuilder.UseWorldWants(worldDB); err != nil {
			log.Printf("[WARN] world %q: its wants are kept in state.db: %v", world, err)
		}
	}

	// Remove any stale system wants (they should not persist across restarts)
	// and inject fresh ones from yaml/system_wants.yaml.
	var systemWants []*mywant.Want
	if _, statErr := os.Stat(mywant.SystemWantsFile); os.IsNotExist(statErr) {
		systemWants, err = mywant.LoadSystemWantConfigsFromFS(bundled.BuiltinFS, "system_wants.yaml")
	} else {
		systemWants, err = mywant.LoadSystemWantConfigs(mywant.SystemWantsFile)
	}
	if err != nil {
		log.Printf("[WARN] Failed to load system wants: %v", err)
	}
	systemTypes := mywant.SystemWantTypes(systemWants)
	// Most system wants (gui_state, capability_manager, scheduler) are pure
	// control-plane and always start fresh from system_wants.yaml. "robot" is
	// the one exception: it must resume its own chat thread and its
	// canvas position across restarts, so its persisted instance (if any) is
	// kept instead of being replaced by the fresh yaml definition.
	statefulSystemTypes := map[string]bool{"robot": true}
	filtered := initialWants[:0]
	restoredStateful := map[string]bool{}
	for _, w := range initialWants {
		if !systemTypes[w.Metadata.Type] {
			filtered = append(filtered, w)
			continue
		}
		if statefulSystemTypes[w.Metadata.Type] {
			w.Metadata.IsSystemWant = true
			filtered = append(filtered, w)
			// By id, not type: a character acting as a robot has a robot
			// want of its own (robot_body.go), and its being restored is
			// no reason to leave the robot out.
			restoredStateful[w.Metadata.ID] = true
		}
	}
	for _, sw := range systemWants {
		if restoredStateful[sw.Metadata.ID] {
			continue
		}
		filtered = append(filtered, sw)
	}
	initialWants = filtered

	// Rename any server-generated global key still joined with an underscore
	// before anything reads the specs. Both sides move together, so an expose
	// and the import that reads it never disagree about the key.
	migrateGlobalKeysAndState(initialWants, globalBuilder)

	globalBuilder.SetConfigInternal(initialWants)
	globalBuilder.SetServerMode(true)
	globalBuilder.SetAgentRegistry(agentRegistry)
	globalBuilder.SetCustomTargetRegistry(recipeRegistry) // Set custom types from recipes

	// Register the global ChainBuilder so wants can access it for the retrigger mechanism
	mywant.SetGlobalChainBuilder(globalBuilder)
	mywant.SetGlobalGoalThinkerUseStub(config.GoalThinker.UseStub)

	mywant.RegisterAllKnownAgentImplementations(agentRegistry)

	// Derive MonitorCapabilities cache for all want type definitions by
	// cross-referencing their requires list against the now-populated agent registry
	if wantTypeLoader != nil {
		wantTypeLoader.EnrichMonitorCapabilities(agentRegistry)
	}

	// Register core system want types
	mywant.RegisterMonitorWantTypes(globalBuilder)
	mywant.RegisterOwnerWantTypes(globalBuilder)
	mywant.RegisterSchedulerWantTypes(globalBuilder)

	// Transfer loaded want type definitions to global builder for state initialization.
	// This must happen in New() (not just Start()) so tests that call setupRoutes()
	// directly also have StateLabels populated before ExecuteWithMode runs.
	exposableFieldsCache := make(map[string][]ExposableFieldInfo)
	importableFieldsCache := make(map[string][]ImportableFieldInfo)
	if wantTypeLoader != nil {
		allDefs := wantTypeLoader.GetAll()
		for _, def := range allDefs {
			globalBuilder.StoreWantTypeDefinition(def)
			var fields []ExposableFieldInfo
			var wanted []ImportableFieldInfo
			for _, sd := range def.State {
				if mywant.StateDefExposed(sd) {
					fields = append(fields, ExposableFieldInfo{Name: sd.Name, Type: sd.Type, SubType: sd.SubType, Result: sd.Result})
				}
				if sd.Importable {
					wanted = append(wanted, ImportableFieldInfo{Name: sd.Name, Type: sd.Type, SubType: sd.SubType})
				}
			}
			if len(fields) > 0 {
				exposableFieldsCache[def.Metadata.Name] = fields
			}
			if len(wanted) > 0 {
				importableFieldsCache[def.Metadata.Name] = wanted
			}
		}
	}

	// Record want type load warnings into the API log so they are visible via
	// GET /api/v1/logs and `./bin/mywant logs`.
	if wantTypeLoader != nil {
		for _, w := range wantTypeLoader.GetLoadWarnings() {
			globalBuilder.LogAPIOperation("STARTUP", "/want-types/load", "", "warning", 0, w, "")
		}
	}

	// Create reaction queue manager for reminders (multi-queue system)
	reactionQueueManager := types.NewReactionQueueManager()

	// Initialize internal HTTP client for agents
	baseURL := fmt.Sprintf("http://%s:%d", config.Host, config.Port)
	globalBuilder.SetHTTPClient(mywant.NewHTTPClient(baseURL))
	// The Mac's own robot model asks this server for its tools; on this
	// machine, so by loopback whatever address the server binds.
	selfHost := config.Host
	if selfHost == "" || selfHost == "0.0.0.0" || selfHost == "::" {
		selfHost = "localhost"
	}
	types.FMServerURL = fmt.Sprintf("http://%s:%d", selfHost, config.Port)

	// Create interaction manager for interactive want creation
	gooseManager, err := types.GetGooseManager(context.Background())
	if err != nil {
		log.Printf("[WARN] Failed to initialize GooseManager for InteractionManager: %v", err)
		log.Printf("[WARN] Interactive want creation will not be available")
	}
	interactionManager := mywant.NewInteractionManager(wantTypeLoader, recipeRegistry, gooseManager)

	GlobalDebugEnabled = config.Debug
	mywant.DebugLoggingEnabled = config.Debug

	srv := &Server{
		config:                config,
		wants:                 make(map[string]*WantExecution),
		globalBuilder:         globalBuilder,
		agentRegistry:         agentRegistry,
		recipeRegistry:        recipeRegistry,
		wantTypeLoader:        wantTypeLoader,
		errorHistory:          make([]ErrorHistoryEntry, 0),
		robotLog:              make([]RobotLogEntry, 0),
		router:                mux.NewRouter(),
		reactionQueueManager:  reactionQueueManager,
		interactionManager:    interactionManager,
		otelShutdown:          otelShutdown,
		thingStore:            newThingStore(),
		thingEvents:           newThingEventStore(),
		thingReads:            newThingReadStore(),
		notifications:         noticeStore(),
		pushStore:             newPushStore(),
		vapid:                 loadVAPIDKeys(),
		thingLabels:           newThingLabelStore(),
		kataLabels:            newKataLabelStore(),
		exposableFieldsCache:  exposableFieldsCache,
		importableFieldsCache: importableFieldsCache,
		wantCreationHooks: []WantCreationHook{
			&CreatedAtHook{},
			&OrderKeyHook{},
			&WantTypeDefaultsHook{builder: globalBuilder},
			&DatetimeWordsHook{builder: globalBuilder},
			&CanvasTileSizeHook{},
			// Before the coordinate hook: this one only seeds canvas-x/y from
			// "near so-and-so", and the coordinate hook is what honours a seed.
			&CanvasNearHook{},
			&CanvasCoordinateHook{},
		},
	}
	// A want that hears another reads what a murmur is about (when, where):
	// its labels first, else Laya, else the first candidate (hear.go).
	mywant.HearInterpret = srv.interpretHeard
	// A want asking another finds who can answer by the board's names
	// (inquiry.go).
	mywant.FindAnswerersFunc = srv.findAnswerers
	// A character's mouth answers who they are, from the character as it is
	// asked (character_profile.go).
	mywant.BeforeInquireFunc = srv.refreshProfile
	// Every want's conversation in the one store of what is said
	// (chat_store.go): its chat, what is asked of it and what it answers.
	mywant.ChatKeepFunc = srv.keepChat
	mywant.ChatLinesFunc = srv.chatLines
	mywant.ChatAmendLastFunc = srv.amendLastChat
	mywant.ChatResetFunc = srv.resetChat
	mywant.InquiredFunc = srv.noteInquiry
	// What a want cannot go on without is asked of the person by the robot,
	// their one counter (asks.go).
	mywant.AskPersonFunc = srv.askPerson
	mywant.WithdrawAskFunc = srv.withdrawAsk
	return srv
}

// Start starts the HTTP server
func (s *Server) Start() error {
	// What ~/.mywant/datatypes.yaml overrode, said here rather than from the
	// package's init() — which runs in the CLI too, and printed it on every
	// command anybody ran. See thing_store.go's userDataTypes.
	reportUserDataTypes()

	// Before anything reads a thing: give every one of them a stable id and
	// move the labels that refer to them onto it. Once, on the way up, so no
	// request can observe the two files disagreeing.
	migrateThingStore(s.thingStore, s.thingLabels)

	mywant.SetGlobalMemoReader(s.thingStore)

	// The robot's questions about a want's answers' photos (answer_photos.go).
	s.registerAnswerPhotos()
	// A constellation per answer, folded into its want's (constellation_answers.go).
	s.migrateAnswerConstellationsSoon()

	// One event for what changed on the board, wants and things together
	// (board_changed.go).
	s.attachBoardChanges()

	// Register ThingHook here (after New) so it can reference s.thingStore and s.globalBuilder.
	s.wantCreationHooks = append(s.wantCreationHooks, &ThingHook{
		memo:    s.thingStore,
		events:  s.thingEvents,
		builder: s.globalBuilder,
	})
	// What the wants that progressed read, marked at each reconcile (thing_reads.go).
	s.globalBuilder.OnProgressed(s.markThingReads)
	s.setupRoutes()

	// Things with a speed move themselves, on the same board and against the
	// same walls as a character. One ticker for all of them rather than a want
	// each: the blocked-cell snapshot is built once per tick and shared by
	// everything moving through it. See thing_motion.go.
	s.startThingMotion()

	// Register config.yaml field updaters so built-in want types can update and
	// persist server config without an HTTP round-trip to their own server.
	// tunnel_url: captured public URL from a managed_launch want running
	// cloudflared/ngrok (result_field: tunnel_url).
	mywant.RegisterConfigFieldUpdater("tunnel_url", func(url string) error {
		s.config.TunnelURL = url
		s.saveFrontendConfig()
		return nil
	})
	// web_inspector_ca_cert_path / https_path: written by a Caddy reverse-proxy
	// want once it confirms the process is running, so the Web Inspector
	// bookmarklet setup can auto-detect a certificate-confirmed https:// origin.
	mywant.RegisterConfigFieldUpdater("web_inspector_ca_cert_path", func(path string) error {
		s.config.WebInspectorCACertPath = path
		s.saveFrontendConfig()
		return nil
	})
	mywant.RegisterConfigFieldUpdater("https_path", func(url string) error {
		s.config.HTTPSPath = url
		s.saveFrontendConfig()
		return nil
	})

	// Start pprof profiling server in debug mode, or whenever MYWANT_PPROF is set
	// (MYWANT_PPROF=1 for the default port, or MYWANT_PPROF=<port>).
	if pprofAddr := pprofListenAddr(s.config.Debug); pprofAddr != "" {
		go func() {
			log.Printf("📊 pprof profiling server starting on http://%s/debug/pprof/\n", pprofAddr)
			// Dedicated mux: net/http/pprof registers on DefaultServeMux via init().
			mux := http.NewServeMux()
			mux.HandleFunc("/debug/pprof/", pprof.Index)
			mux.HandleFunc("/debug/pprof/cmdline", pprof.Cmdline)
			mux.HandleFunc("/debug/pprof/profile", pprof.Profile)
			mux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
			mux.HandleFunc("/debug/pprof/trace", pprof.Trace)
			if err := http.ListenAndServe(pprofAddr, mux); err != nil {
				log.Printf("⚠️  pprof server error: %v\n", err)
			}
		}()
	}

	// How often each route is used, from the first start with it.
	usage.Keep(filepath.Join(mywant.MyWantHomeDir(), "route-usage.json"))

	// Start global builder's reconcile loop for server mode (runs indefinitely)
	go s.globalBuilder.ExecuteWithMode(true)

	// Give every character a mouth. Deferred a moment because it deploys wants,
	// and the builder above has to be running to take them; a character that
	// predates this gets one on the next start, which is what makes it a
	// migration as well as a default.
	go func() {
		time.Sleep(2 * time.Second)
		// Every want's chat from before into the one store (chat_store.go).
		s.moveChats()
		s.ensureCharacterChatWants()
		// Give every character legs, too: the want that actually moves them
		// (see character_motion_wants.go / CharacterMotionTick below).
		s.ensureCharacterMotionWants()
		// Put everybody back where they were left, so the board has its cast
		// from the moment the server is up rather than from the moment somebody
		// opens a browser. See seedLastKnownPositions.
		s.restoreSpots()
		if gs := s.findWantByIDInAll(guiStateWantID); gs != nil {
			seedLastKnownPositions(gs.GetAllState())
		}
		s.seedBodies()
		// With everyone back in place, the tiles' record of who stands on
		// them is checked against it — and again now and then, as a tile
		// moved under a standing character changes nothing else.
		s.reconcileOccupancy()
		for range time.Tick(20 * time.Second) {
			s.reconcileOccupancy()
			s.keepSpots()
		}
	}()

	// Wire the drive engine's per-character mover into core so each
	// character's own "character_motion" want can call it from its own
	// Progress() (see engine/types/character_motion_types.go) — no more
	// single shared ticker driving every character; see drive_engine.go's
	// driveOneCharacterTick for the actual resolve-and-apply logic.
	mywant.CharacterMotionTick = func(characterID string, motionWant *mywant.Want) (float64, float64, bool) {
		return driveOneCharacterTick(s, characterID, motionWant)
	}

	// Where somebody is standing, for the robot that follows them (see
	// engine/types/robot_types.go's follow) — the same lookup canvas-near uses.
	mywant.LocateCharacter = func(target string) (int, int, bool) {
		return resolveCanvasNear(target, s.globalBuilder.GetWants())
	}
	mywant.PlaceCharacter = func(characterID string, x, y int) {
		s.placeCharacter(characterID, float64(x), float64(y))
	}

	// The robot's story, kept as a character's is: it is moved by the server,
	// not by a device, so where it goes is read off its want (story_robot.go).
	go s.followRobotStory()

	// A murmur kept over a tile, said again when its want's voice says
	// otherwise now (murmur_freshen.go).
	go s.freshenMurmurs()

	// A character offering what it can, in its own model's words, to a person
	// who stays beside it (character_offer.go) — not in a conversation.
	go s.watchCharacterOffers()
	// What happened, counted once an hour into statistics; how offers were
	// taken up read back for the next (stats_batch.go, offer_rates.go).
	s.startStats()
	// A character in charge of a theme coming to tell somebody something
	// (character_theme.go).
	go s.watchThemes()
	// A character's contexts: every turn its mind answers is kept in the one
	// in use, and what fits is given back with what is said
	// (want_context_contexts.go).
	types.MindContext = s.mindContext
	types.MindAnswered = s.keepTurn
	// A mind on Apple FM asks it as everything here does: a device's
	// model, else this Mac's (types/agent_mind_plain.go).
	types.MindGenerate = func(ctx context.Context, prompt string) (string, error) {
		text, _, err := generateText(ctx, prompt, false, 45*time.Second)
		return text, err
	}

	// Wire in-process rule registration so want agents can register without HTTP
	wireRuleGlobals()

	// A want of an effect type triggered (core TriggerWant: a press, a place
	// arrived at, a want that heard another) is seen going off on every board:
	// a moment of kind effect, over the one who set it off or the want itself.
	mywant.OnBoardEffect = func(on, id, effectType string) {
		moments.add(moment{Kind: "effect", On: on, ID: id, Type: effectType, At: time.Now().UnixNano()})
	}

	// ...and let a want record that a character said something, so the robot's
	// answers join the same conversation as everybody else's words.
	mywant.OnCharacterSpeak = recordSpeech

	// Re-address any aura marks still keyed by want instance UUID (pre-target
	// characters.yaml) to their want type, now that the restored wants are
	// available to resolve those IDs against. No-op once migrated.
	mywant.MigrateCharacterAuraDefaults(func(wantID string) (string, bool) {
		want, _, found := s.globalBuilder.FindWantByID(wantID)
		if !found || want.Metadata.Type == "" {
			return "", false
		}
		return want.Metadata.Type, true
	})

	// Then move the definition marks off the characters entirely: the ledger is
	// where a named value belongs. Runs after the re-addressing above so the
	// marks it moves are already in their final shape. No-op once migrated.
	s.migrateAuraDefinitionsToLedger()

	// Register push callback for want_achieved lifecycle webhooks
	s.RegisterAchievementCallback()

	// Every new answer a want arrives at becomes that want's alert.
	s.RegisterOutputCallback()

	// What is kept is handed on to the devices from the log, slot by slot
	// (notice_slots.go)…
	if n := s.notifications.supersedeOffers(); n > 0 {
		log.Printf("[notices] %d offers superseded by a newer one of the same origin", n)
	}
	deviceName = func(id string) string {
		for _, d := range s.deviceRoster() {
			if d.ID == id {
				return d.Name
			}
		}
		return ""
	}
	seedRowsSeen()
	s.notifications.OnChange(s.noticeChanged)
	// …and the questions still waiting when it stopped are asked again
	// (ask_rows.go).
	go s.restoreAsks()

	// The wants already answered enter their characters' ask ledgers; from
	// now on each does as it first answers (character_home.go).
	go s.seedCharacterHomes()
	// …and a want's voice script hears its asker's home (character_home.go).
	mywant.WantHomeOf = s.wantHome
	// …and its bond with whoever stands on it (want_context.go), the stories
	// counted into the wants' contexts the first time.
	mywant.WantBondOf = wantBondFor
	if err := wantContexts.fromStories(story.root()); err != nil {
		log.Printf("[SERVER] Warning: want contexts from stories: %v\n", err)
	}
	// …and the word each want greets them with, made ahead (want_greeting.go).
	greeter := newWantGreeter(s, wantContexts)
	wantContexts.mu.Lock()
	wantContexts.onLeave = greeter.enqueue
	wantContexts.mu.Unlock()
	greeter.start()
	// A backup reads the files: what is held in memory written out first.
	mywant.BeforeBackup = func() {
		_ = story.flush()
		_ = wantContexts.flush()
	}
	wantSuggests = newWantSuggester(s, wantContexts)
	if n := wantSuggests.endOffersAway(); n > 0 {
		log.Printf("[notices] %d offers ended: their visitor is out of hearing of the want", n)
	}

	// The robot's decisions are its story's now (robot_decisions.go): the
	// files of before taken in once.
	takeInDecisionFiles(time.Now())
	takeInIrregularFile(time.Now())
	// The robot acting on events, not only when spoken to (off unless asked).
	s.startRobotInitiative()

	// Seed "default" so a fresh install is never worldless. Until now a world
	// file only appeared when you switched worlds (openWorld auto-saves the
	// outgoing set under "default"), so a new deployment showed "No worlds yet"
	// with no way to leave that state from the GUI except importing a YAML.
	// Runs here, after the restored wants are addressable, so the snapshot is
	// the world you are actually in rather than an empty one.
	s.ensureDefaultWorld()

	// Things belong to the world they were entered in. Adopt whatever was
	// collected before that was true into the world open right now — after
	// ensureDefaultWorld, so on a fresh install there is a world to adopt them
	// into — and then read and write them there from here on. See
	// world_things.go.
	{
		world := s.config.CurrentWorld
		if world == "" {
			world = defaultWorldName
		}
		s.adoptLegacyThingsInto(world)
		s.useWorldThings(world)
	}

	// Before a board can ask where its character stands: one told nowhere puts
	// it in the middle, and says so (character_spots.go).
	s.restoreSpots()

	// Device settings belong to this machine, so they now live in devices.yaml
	// (device_store.go). Adopt what an install made before that file existed:
	// the two location fields from their config.yaml duplicates, and the pinned
	// browser out of the gui_state want, which was its only home and therefore
	// the thing worlds kept undoing. Both only fill what is still empty, so
	// this is safe on every startup.
	{
		store := mywant.GetDeviceStore()
		store.AdoptLegacy(s.config.ActiveLocationDevice, s.config.LocationWantId)
		if want := s.findWantByIDInAll(guiStateWantID); want != nil {
			// The RAW state, not GetCurrent: that accessor requires the key to
			// carry the "current" label, labels come from the want type's YAML,
			// and homeBrowserDevice was never declared there — it is one of the
			// keys PUT /gui/state registers on the fly. So GetCurrent returned
			// "" for it no matter what was stored, which is also exactly how
			// pollerIsHomeBrowser silently never honoured a pinned browser.
			if home, _ := want.GetAllState()[mywant.DeviceKeyHome].(string); home != "" {
				store.AdoptHome(home)
			}
		}
	}

	addr := fmt.Sprintf("%s:%d", s.config.Host, s.config.Port)
	// Plugin scripts run beside the server: they reach it on its own port
	// (the Python SDK's current().server — core/mrs_sdk.go).
	mywant.PluginServerURL = fmt.Sprintf("http://127.0.0.1:%d", s.config.Port)
	// A custom Google type's scopes join the one consent (handlers_oauth_token.go).
	types.GoogleDeclaredScopes = s.declaredGoogleScopes

	s.httpServer = &http.Server{
		Addr:    addr,
		Handler: s.router,
	}

	// Handle signals for graceful shutdown
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)

	go func() {
		sig := <-stop
		log.Printf("Received signal: %v. Shutting down server gracefully...\n", sig)

		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		if err := s.Shutdown(ctx); err != nil {
			log.Printf("Error during shutdown: %v\n", err)
		}
	}()

	log.Printf("🚀 MyWant server starting on %s\n", addr)

	if err := s.httpServer.ListenAndServe(); err != http.ErrServerClosed {
		return err
	}

	log.Println("Server stopped")
	return nil
}

// Shutdown performs a graceful shutdown of the server and its components
func (s *Server) Shutdown(ctx context.Context) error {
	log.Println("Shutting down components...")

	// 0. What the characters did, written before the rest goes (story.go).
	if err := story.flush(); err != nil {
		log.Printf("[SERVER] Warning: story flush: %v\n", err)
	}

	// And where they stand (character_spots.go).
	s.keepSpots()

	// 1. Shutdown ChainBuilder (this triggers OnDelete for all wants)
	if s.globalBuilder != nil {
		s.globalBuilder.Shutdown()
	}

	// 2. Kill resident MRS interpreters. They are children of this process, so
	// leaving them behind would strand a python3 per serve-enabled skill.
	mywant.StopAllMRSResidents()

	// 3. Flush and shut down OpenTelemetry exporters
	if s.otelShutdown != nil {
		if err := s.otelShutdown(ctx); err != nil {
			log.Printf("[SERVER] Warning: OTEL shutdown error: %v\n", err)
		}
	}

	// 4. Shutdown HTTP server
	if s.httpServer != nil {
		return s.httpServer.Shutdown(ctx)
	}

	return nil
}

// corsMiddleware adds CORS headers
func corsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS, PATCH")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, X-Requested-With, Accept, Origin, If-None-Match")
		w.Header().Set("Access-Control-Expose-Headers", "ETag")
		if r.Method == "OPTIONS" {
			w.WriteHeader(http.StatusOK)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// saveFrontendConfig saves the UI settings to the CLI config file
func (s *Server) saveFrontendConfig() {
	if s.config.ConfigPath == "" {
		return
	}

	// 1. Read existing config to preserve other settings
	data, err := os.ReadFile(s.config.ConfigPath)
	var fullConfig map[string]any
	if err == nil {
		_ = yaml.Unmarshal(data, &fullConfig)
	}
	if fullConfig == nil {
		fullConfig = make(map[string]any)
	}

	// A background is a character's own now (see SetCharacterCanvasBg). The key
	// is dropped rather than left alone, because a value nothing reads is worse
	// than no value: it stays in the file looking like a setting.
	delete(fullConfig, "canvas_bg_url")

	// 2. Update only the frontend sections
	fullConfig["header_position"] = s.config.HeaderPosition
	fullConfig["color_mode"] = s.config.ColorMode
	fullConfig["card_height"] = s.config.CardHeight
	if s.config.CardOpacity != nil {
		fullConfig["card_opacity"] = *s.config.CardOpacity
	}
	if s.config.SoundEnabled != nil {
		fullConfig["sound_enabled"] = *s.config.SoundEnabled
	}
	if s.config.IconFont != "" {
		fullConfig["icon_font"] = s.config.IconFont
	}
	if s.config.SystemFontSize != "" {
		fullConfig["system_font_size"] = s.config.SystemFontSize
	}
	if s.config.GeocodeCountry != "" {
		fullConfig["geocode_country"] = s.config.GeocodeCountry
	}
	if s.config.TunnelURL != "" {
		fullConfig["tunnel_url"] = s.config.TunnelURL
	}
	if s.config.HTTPSPath != "" {
		fullConfig["https_path"] = s.config.HTTPSPath
	}
	if s.config.CanvasWeatherEffect != "" {
		fullConfig["canvas_weather_effect"] = s.config.CanvasWeatherEffect
	}
	// The canvas's settings live under ext now (ext.canvas.dpad). The flat
	// keys are dropped: canvas_dpad was moved there when the config was read,
	// and canvas_bg_color / canvas_design had not been read by anything since
	// both became a character's own.
	delete(fullConfig, "canvas_dpad")
	delete(fullConfig, "canvas_bg_color")
	delete(fullConfig, "canvas_design")
	if len(s.config.Ext) > 0 {
		fullConfig["ext"] = s.config.Ext
	} else {
		delete(fullConfig, "ext")
	}
	if s.config.CurrentWorld != "" {
		fullConfig["current_world"] = s.config.CurrentWorld
	}
	// Device settings live in devices.yaml now (device_store.go). Still written
	// here so `mywant config` and an old reader keep seeing the current value —
	// a copy that is refreshed from the file, not a second place to set it.
	{
		d := mywant.GetDeviceStore().Settings()
		fullConfig["active_location_device"] = d.ActiveLocationDevice
		fullConfig["location_want_id"] = d.LocationWantID
	}
	fullConfig["web_inspector_lan_host"] = s.config.WebInspectorLANHost
	fullConfig["web_inspector_ca_cert_path"] = s.config.WebInspectorCACertPath
	fullConfig["web_inspector_external_host"] = s.config.WebInspectorExternalHost

	// 3. Save back to file
	newData, err := yaml.Marshal(fullConfig)
	if err != nil {
		log.Printf("[SERVER] Error marshaling config for saving: %v\n", err)
		return
	}

	err = safefile.Write(s.config.ConfigPath, newData, 0644)
	if err != nil {
		log.Printf("[SERVER] Error saving config to %s: %v\n", s.config.ConfigPath, err)
	} else {
		log.Printf("[SERVER] Saved frontend settings to %s\n", s.config.ConfigPath)
	}
}
