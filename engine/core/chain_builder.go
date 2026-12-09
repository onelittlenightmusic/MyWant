package mywant

import (
	"fmt"
	"log"
	"mywant/engine/core/chain"
	"mywant/engine/core/pubsub"
	"mywant/engine/labels"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gopkg.in/yaml.v3"
)

// Global ChainBuilder instance for accessing retrigger functions
var globalChainBuilder *ChainBuilder

// OnWantAchieved is an optional callback invoked whenever a want transitions to
// an achieved status.  It is called synchronously inside SetStatus so it must
// not block.  Set once at server startup; nil means no-op.
var OnWantAchieved func(w *Want)

type ChangeEventType string

const (
	ChangeEventAdd    ChangeEventType = "ADD"
	ChangeEventUpdate ChangeEventType = "UPDATE"
	ChangeEventDelete ChangeEventType = "DELETE"

	// GlobalExecutionInterval defines the sleep interval between want progression loop cycles.
	// This throttles how often Progress() is called per want goroutine.
	// ThinkAgent/MonitorAgent/PollAgent have their own internal timers and are unaffected.
	//
	// It was 20ms, which is fifty cycles a second for every want that has not
	// finished. A board of eighty live wants therefore ran four thousand
	// progress cycles a second, and a CPU profile of an idle server spent
	// roughly six samples in ten inside pthread_cond_wait, kevent and usleep —
	// waking goroutines up and putting them back to sleep, rather than in any
	// want's own work. At 100ms that traffic is a fifth of what it was.
	//
	// The wants this paces are not waiting on it for their own timing: an MRS
	// monitor polls on skill_poll_interval_ms (seconds, typically), and
	// ThinkAgent/MonitorAgent/PollAgent keep their own timers. What the loop
	// does between those is bookkeeping, and it does not need to happen fifty
	// times a second.
	GlobalExecutionInterval = 100 * time.Millisecond

	// GlobalReconcileInterval defines the frequency of reconcile loop operations (file change detection, config reloading, etc.)
	GlobalReconcileInterval = 100 * time.Millisecond
	// GlobalStatsInterval defines the frequency of stats writing to memory file (YAML serialization and file I/O).
	//
	// This is the only thing the constant drives: one ticker, one call to
	// writeStatsToMemory. Nothing reads it to decide anything else.
	//
	// It caps how often the memory file can be rewritten, and that cap is worth
	// having independently of the epoch guard in writeStatsToMemory. A single
	// want storing a wall-clock heartbeat changes state every second, and every
	// such change rewrites the whole file — so without a cap, one careless field
	// anywhere sets the cost for all of them. Five seconds bounds that at a fifth
	// of the price.
	//
	// The trade is durability: an unclean crash loses up to this much
	// want-runtime state. API-driven changes are unaffected — they persist
	// through TriggerSave/debouncedSaveLoop, which has its own 3s debounce.
	GlobalStatsInterval = 5 * time.Second

)

// ChangeEvent represents a configuration change
type ChangeEvent struct {
	Type   ChangeEventType
	WantID string
	Want   *Want
}

// APILogEntry represents a log entry for API operations
type APILogEntry struct {
	Timestamp  time.Time `json:"timestamp"`
	Method     string    `json:"method"`     // POST, PUT, DELETE, etc.
	Endpoint   string    `json:"endpoint"`   // /api/v1/wants, /api/v1/recipes, etc.
	Resource   string    `json:"resource"`   // Want/Recipe name or ID
	Status     string    `json:"status"`     // "success" or "error"
	StatusCode int       `json:"statusCode"` // HTTP status code
	ErrorMsg   string    `json:"errorMsg,omitempty"`
	Details    string    `json:"details,omitempty"`
	// The ID a want's config change got (request_id.go): the restart it
	// causes names it.
	RequestID string `json:"requestId,omitempty"`
}

// WantOperation represents a unified operation request (add, delete, suspend, resume, etc.)
type WantOperation struct {
	Type       string         // "add", "delete", "suspend", "resume", "stop", "start", "update", "addLabel", "removeLabel", "setAnnotation", "addUsing", "removeUsing"
	EntityType string         // "want", "recipe", "agent", "capability", "label"
	Wants      []*Want        // For add/update operations
	IDs        []string       // For delete/suspend/resume/stop/start operations (want/recipe IDs)
	Data       map[string]any // Additional operation parameters (labels, dependencies, etc.)
	Callback   chan<- error   // Optional callback channel for completion notification (non-blocking)
}

// ChainBuilder builds and executes chains from declarative configuration with reconcile loop
type ChainBuilder struct {
	configPath           string                          // Path to original config file
	memoryPath           string                          // Path to memory file (watched for changes)
	memCache             memoryCache                     // each want's bytes in the memory file, made again only when it changed (memory_cache.go)
	wants                map[string]*runtimeWant         // Runtime want registry, keyed by ID
	wantNameToID         map[string]string               // Name → ID index for O(1) name lookups (protected by wantsMu)
	registry             map[string]WantFactory          // Want type factories
	connectivityRegistry map[string]ConnectivityMetadata // Want type connectivity metadata from YAML
	wantTypeDefinitions  map[string]*WantTypeDefinition  // Want type definitions (state fields, etc.)
	customRegistry       *CustomTargetTypeRegistry       // Custom target type registry
	agentRegistry        *AgentRegistry                  // Agent registry for agent-enabled wants
	waitGroup            *sync.WaitGroup                 // Execution synchronization
	config               []*Want                         // Current configuration (wants slice)
	ServerConfig         any                             // Global server config passed from server layer
	goalThinkerUseStub   bool                            // Whether goal_thinker should use stub (no LLM)

	// Reconcile loop fields
	reconcileStop      chan bool            // Stop signal for reconcile loop
	reconcileTrigger   chan *TriggerCommand // Unified channel for reconciliation and control triggers
	operationChan      chan *WantOperation  // Unified channel for all want/recipe operations (add, delete, suspend, resume, etc.)
	reconcileMutex     sync.RWMutex         // Protect reconciliation state and config
	wantsMu            sync.RWMutex         // Protect cb.wants map reads/writes (narrower than reconcileMutex)
	inReconciliation   bool                 // Flag to prevent recursive reconciliation
	running            bool                 // Execution state
	lastConfig         []*Want              // Last known config state
	lastConfigHash     string               // Hash of last config for change detection
	lastConfigFileHash string               // Hash of config file for change detection (batch mode)
	lastStatsHash      string               // Hash of last written stats for change detection
	lastStatsEpoch     uint64               // State epoch at the last stats write (see state_epoch.go)
	lastStatsWrite     time.Time            // When stats were last written, for the periodic safety write
	progressWatchers   []func([]*Want)      // Handed the wants that progressed, at each reconcile (OnProgressed)
	lastProgressBatch  time.Time            // When the last reconcile gathered them

	// Path and channel management
	pathMap map[string]Paths // Want path mapping

	// Suspend/Resume control
	suspended atomic.Bool // Current suspension state (atomic, no mutex needed)

	// Connectivity warning tracking (to prevent duplicate logs in reconciliation loop)
	warnedConnectionIssues map[string]bool // Track which wants have already logged connectivity warnings

	// Completed want retrigger detection
	labelToUsers        map[string][]string // label selector key → want IDs that use this label
	wantCompletedFlags  map[string]bool     // want ID → is completed?
	completedFlagsMutex sync.RWMutex        // Protects wantCompletedFlags

	// Server mode flag
	isServerMode bool // True when running as API server (globalBuilder), false for batch/CLI mode

	// Initial load tracking
	hasInitialized bool // True after initial config load phase completes

	// API logging (lock-free ring buffer, fixed capacity)
	apiLogs *ringBuffer[APILogEntry]

	// HTTP client for internal API calls
	httpClient *HTTPClient // HTTP client for agents to call internal APIs

	// PubSub system for label-based packet delivery
	pubsub pubsub.PubSub // PubSub system for asynchronous packet delivery via labels

	// Managed PubSub adapter channels (topic + consumerID -> channel)
	// Always accessed inside reconcileMutex, no separate lock needed.
	pubsubChannels map[string]chain.Chan

	// Global Label Registry
	labelRegistry      map[string]map[string]bool // key -> value -> true
	labelRegistryMutex sync.RWMutex               // Protects labelRegistry

	// Correlation phase: set of Want IDs whose Correlation must be recomputed.
	// Populated by compilePhase, consumed and cleared by correlationPhase.
	// Always accessed inside reconcileMutex, no separate lock needed.
	dirtyWantIDs map[string]struct{}

	// State Access Index: fieldPath (wantID.fieldName) -> list of wantIDs that access it.
	// Used for efficient correlation calculation and dependency tracking.
	// Always accessed inside reconcileMutex, no separate lock needed.
	stateAccessIndex map[string][]string // "wantID.fieldName" -> []wantIDs

	// Bidirectional peer indices derived from stateAccessIndex.
	// fieldConsumerIndex[providerID] = set of wantIDs that consume at least one field from providerID.
	// fieldProviderIndex[consumerID] = set of wantIDs that provide at least one field to consumerID.
	// Both are rebuilt during buildStateAccessIndex and allow O(1) peer lookup in correlationPhase.
	fieldConsumerIndex map[string]map[string]struct{} // providerID → set<consumerID>
	fieldProviderIndex map[string]map[string]struct{} // consumerID → set<providerID>

	// fieldAccessDetails records which specific fields are shared between each provider/consumer pair.
	// fieldAccessDetails[providerID][consumerID] = set of field names the consumer reads from the provider.
	// Rebuilt during buildStateAccessIndex alongside fieldConsumerIndex/fieldProviderIndex.
	fieldAccessDetails map[string]map[string]map[string]struct{} // providerID → consumerID → set<fieldName>

	// Global state (shared across all wants, persisted to disk)
	globalState         sync.Map // key(string) -> value(any), key-level concurrency
	globalStatePath     string   // ~/.mywant/global_state.yaml
	lastGlobalStateHash string   // Hash of last written global state for change detection

	// Debounced save: state/status changes enqueue a save; the goroutine coalesces
	// rapid changes and writes after SaveDebounceDelay. Shutdown flushes immediately.
	saveTrigger chan struct{}
	saveStop    chan struct{}
}

// runtimeWant holds the runtime state of a want
type runtimeWant struct {
	function any
	want     *Want
}

func (rw *runtimeWant) GetSpec() *WantSpec {
	if rw == nil || rw.want == nil {
		return nil
	}
	return rw.want.GetSpec()
}
func (rw *runtimeWant) GetMetadata() Metadata {
	if rw == nil || rw.want == nil {
		return Metadata{}
	}
	return rw.want.GetMetadata()
}

// NewChainBuilder creates a new builder from a slice of wants.
func NewChainBuilder(wants []*Want) *ChainBuilder {
	builder := NewChainBuilderWithPaths("", "")
	builder.config = wants
	return builder
}

// GetConfigWants returns the current wants slice (read-only copy).
func (cb *ChainBuilder) GetConfigWants() []*Want {
	return cb.config
}

// GetWants returns all runtime wants in the chain
func (cb *ChainBuilder) GetWants() []*Want {
	cb.wantsMu.RLock()
	defer cb.wantsMu.RUnlock()

	wants := make([]*Want, 0, len(cb.wants))
	for _, rw := range cb.wants {
		wants = append(wants, rw.want)
	}
	return wants
}

// NewChainBuilderWithPaths creates a new builder with config and memory file paths
func NewChainBuilderWithPaths(configPath, memoryPath string) *ChainBuilder {
	builder := &ChainBuilder{
		configPath:             configPath,
		memoryPath:             memoryPath,
		wants:                  make(map[string]*runtimeWant),
		wantNameToID:           make(map[string]string),
		registry:               make(map[string]WantFactory),
		wantTypeDefinitions:    make(map[string]*WantTypeDefinition),
		customRegistry:         NewCustomTargetTypeRegistry(),
		reconcileStop:          make(chan bool),
		reconcileTrigger:       make(chan *TriggerCommand, 20), // Unified channel for reconciliation and control triggers
		operationChan:          make(chan *WantOperation, 20),  // Unified channel for all operations
		saveTrigger:            make(chan struct{}, 1),         // Buffered: coalesces rapid state-change saves
		saveStop:               make(chan struct{}),
		pathMap:                make(map[string]Paths),
		running:                false,
		warnedConnectionIssues: make(map[string]bool), // Track logged connectivity warnings
		labelToUsers:           make(map[string][]string),
		wantCompletedFlags:     make(map[string]bool),
		waitGroup:              &sync.WaitGroup{},
		apiLogs:                newRingBuffer[APILogEntry](1000),
		pubsubChannels:         make(map[string]chain.Chan),
		labelRegistry:          make(map[string]map[string]bool),
		dirtyWantIDs:           make(map[string]struct{}),
		stateAccessIndex:       make(map[string][]string),
		fieldConsumerIndex:     make(map[string]map[string]struct{}),
		fieldProviderIndex:     make(map[string]map[string]struct{}),
		fieldAccessDetails:     make(map[string]map[string]map[string]struct{}),
	}

	// Derive globalStatePath from memoryPath directory
	if memoryPath != "" {
		dir := filepath.Dir(memoryPath)
		builder.globalStatePath = filepath.Join(dir, "global_state.yaml")
		builder.loadGlobalStateFromFile() // Load persisted global state on startup

		// Load global parameters from <configDir>/parameters.yaml
		paramsPath := filepath.Join(dir, "parameters.yaml")
		if err := LoadGlobalParameters(paramsPath); err != nil {
			log.Printf("[ChainBuilder] Warning: failed to load global parameters from %s: %v", paramsPath, err)
		}
		// Load global parameter definitions from <configDir>/parameter_defs.yaml
		defsPath := filepath.Join(dir, "parameter_defs.yaml")
		if err := LoadGlobalParamDefs(defsPath); err != nil {
			log.Printf("[ChainBuilder] Warning: failed to load global parameter defs from %s: %v", defsPath, err)
		}
	}

	// Register all types that have Go implementations
	builder.RegisterAllKnownImplementations()

	// Note: Recipe scanning is done at server startup (main.go) via ScanAndRegisterCustomTypes() This avoids duplicate scanning logs when multiple ChainBuilder instances are created Recipe registry is passed via the environment during server initialization

	// Initialize PubSub system for label-based packet delivery
	builder.pubsub = pubsub.NewInMemoryPubSub()
	log.Printf("[ChainBuilder] Initialized PubSub system for label-based packet delivery")

	// Auto-register owner want types for target system support
	RegisterOwnerWantTypes(builder)

	// Auto-register scheduler want types
	RegisterSchedulerWantTypes(builder)

	return builder
}

// matchesSelector checks if want labels match the selector criteria
func (cb *ChainBuilder) matchesSelector(wantLabels map[string]string, selector map[string]string) bool {
	return labels.Matches(wantLabels, selector)
}

// generatePathsFromConnections creates paths based on labels and using, eliminating output requirements
// OPTIMIZATION: Reuses existing channels instead of creating new ones on every reconciliation cycle
func (cb *ChainBuilder) generatePathsFromConnections() map[string]Paths {
	pathMap := make(map[string]*Paths)
	for wantName := range cb.wants {
		pathMap[wantName] = &Paths{
			In:  []PathInfo{},
			Out: []PathInfo{},
		}
	}

	// Phase 3: Direct channel path creation removed
	// All connections now established via PubSub subscriptions in addPubSubPaths()
	// Using selectors are matched against provider labels via PubSub topics
	// Add PubSub subscription-backed paths for labeled wants
	cb.addPubSubPaths(pathMap)

	result := make(map[string]Paths)
	for wantName, pathsPtr := range pathMap {
		result[wantName] = *pathsPtr
	}

	return result
}

// addPubSubPaths adds PubSub subscription-backed input paths for wants that use labeled selectors.
// This enables late-arriving wants (e.g., Coordinators added after Providers) to receive packets.
// IMPORTANT: Only adds PubSub paths if a direct path doesn't already exist for the same provider.
// This prevents path duplication in nested recipes.
func (cb *ChainBuilder) addPubSubPaths(pathMap map[string]*Paths) {
	// For each want that has using selectors, subscribe to matching PubSub topics
	for wantID, want := range cb.wants {
		paths := pathMap[wantID]
		wantDisplayName := want.want.Metadata.Name

		for selectorIdx, selector := range want.GetSpec().Using {
			if len(selector.Labels) == 0 {
				continue // Skip empty selectors
			}

			// Find matching provider wants
			matchCount := 0
			for providerID, providerWant := range cb.wants {
				if wantID == providerID {
					continue // Skip self
				}

				// Check if provider's labels match this selector
				if cb.matchesSelector(providerWant.want.Metadata.Labels, selector.ToLabelMap()) {
					matchCount++

					// Subscribe to PubSub topic for this provider's labels
					topic := serializeLabels(providerWant.want.Metadata.Labels)
					adapterKey := fmt.Sprintf("%s:%s", topic, wantID)

					// reconcileMutex is already held by reconcileWants; no separate lock needed.
					adaptedChan, exists := cb.pubsubChannels[adapterKey]
					isSubscribed := cb.pubsub.IsSubscribed(topic, wantID)

					if !exists || !isSubscribed {
						// Create new subscription if it doesn't exist
						sub, err := cb.pubsub.Subscribe(topic, wantID)
						if err != nil {
							log.Printf("[PubSub] Failed to subscribe %s to topic %s: %v",
								wantDisplayName, topic, err)
							continue
						}

						// Create adapter channel that converts PubSub messages to TransportPackets
						adaptedChan = cb.adaptPubSubChannel(sub.Chan())
						cb.pubsubChannels[adapterKey] = adaptedChan
						log.Printf("[PubSub] Created NEW adapter channel for '%s' on topic '%s'", wantDisplayName, topic)
					}

					pubsubPath := PathInfo{
						Channel: adaptedChan,
						Name:    fmt.Sprintf("pubsub_%s_to_%s", topic, wantID),
						Active:  true,
					}

					// Add to input paths if not already present
					isDuplicate := false
					for _, existingPath := range paths.In {
						if existingPath.Name == pubsubPath.Name {
							isDuplicate = true
							break
						}
					}

					if !isDuplicate {
						paths.In = append(paths.In, pubsubPath)
						log.Printf("[PubSub] Want '%s' subscribed to topic '%s' (selector %d), paths.In count: %d",
							wantDisplayName, topic, selectorIdx, len(paths.In))
					}
				}
			}

			if matchCount == 0 && len(want.GetMetadata().Labels) == 0 {
				// No match yet - want might be added later dynamically
				log.Printf("[PubSub] Want '%s' has selector %v but no matching providers yet (will auto-connect on discovery)",
					wantDisplayName, selector)
			}
		}
	}
}

// adaptPubSubChannel converts a PubSub message channel to a TransportPacket channel.
// Runs in a goroutine to bridge the two channel types.
func (cb *ChainBuilder) adaptPubSubChannel(msgChan <-chan *pubsub.Message) chain.Chan {
	adapted := make(chain.Chan, 30) // Same buffer size as PubSub consumer buffer

	go func() {
		for msg := range msgChan {
			tp := TransportPacket{
				Payload: msg.Payload,
				Done:    msg.Done,
			}

			// Blocking send - do not drop messages
			// PubSub already handles backpressure, adapter should preserve all messages
			adapted <- tp
		}
		close(adapted)
	}()

	return adapted
}
func (cb *ChainBuilder) validateConnections(pathMap map[string]Paths) {
	for wantID, want := range cb.wants {
		paths := pathMap[wantID]
		meta := want.want.GetConnectivityMetadata()

		inCount := len(paths.In)
		outCount := len(paths.Out)
		if inCount < meta.RequiredInputs {
		}
		if outCount < meta.RequiredOutputs {
		}
		if meta.MaxInputs >= 0 && inCount > meta.MaxInputs {
		}
		if meta.MaxOutputs >= 0 && outCount > meta.MaxOutputs {
		}
	}
}

// isConnectivitySatisfied checks if a want's connectivity requirements are met
// wantKey is the want's ID (used as pathMap key)
func (cb *ChainBuilder) isConnectivitySatisfied(wantKey string, want *runtimeWant, pathMap map[string]Paths) bool {
	paths := pathMap[wantKey]
	meta := want.want.GetConnectivityMetadata()

	inCount := len(paths.In)
	outCount := len(paths.Out)

	// For all wants, enforce normal connectivity requirements If want has required inputs, check if they're satisfied
	if meta.RequiredInputs > 0 && inCount < meta.RequiredInputs {
		return false
	}

	// If want has required outputs, check if they're satisfied
	if meta.RequiredOutputs > 0 && outCount < meta.RequiredOutputs {
		return false
	}

	return true
}

// reconcileLoop main reconcile loop that handles both initial config load and dynamic changes
func (cb *ChainBuilder) reconcileLoop() {
	// Initial configuration load
	cb.reconcileWants()

	// Use GlobalReconcileInterval (100ms) for config file change detection and reconciliation
	// Use GlobalStatsInterval (1 second) for stats writing to reduce I/O overhead
	ticker := time.NewTicker(GlobalReconcileInterval)
	statsTicker := time.NewTicker(GlobalStatsInterval)
	defer ticker.Stop()
	defer statsTicker.Stop()

	for {
		select {
		case <-cb.reconcileStop:
			return
		case trigger := <-cb.reconcileTrigger:
			if trigger == nil {
				continue
			}

			// Only log retrigger types to reduce log spam
			if trigger.Type == "check_completed_retrigger" {
			}

			switch trigger.Type {
			case "control":
				if trigger.ControlCommand != nil {
					cmd := trigger.ControlCommand
					// Control trigger received (logging removed to reduce spam)
					cb.distributeControlCommand(cmd)
				}

			case "check_completed_retrigger":
				cb.checkAndRetriggerCompletedWants()
				// Retrigger check finished

			default:
				cb.reconcileWants()
			}
		case op := <-cb.operationChan:
			// Process unified want/recipe/agent/capability/label operations
			if op != nil {
				cb.processWantOperation(op)
			}
		case <-ticker.C:
			// In batch mode, watch config file for changes In server mode, skip file watching (API is the source of truth)
			if !cb.isServerMode && cb.hasConfigFileChanged() {
				// Load config from original config file (not from memory file) Memory file is only for persistence, not for reloading configuration
				if dtowants, err := loadConfigFromYAML(cb.configPath); err == nil {
					cb.config = WantDTOSliceToRuntime(dtowants)
					// Update the hash after loading
					cb.lastConfigFileHash, _ = cb.calculateFileHash(cb.configPath)
					cb.reconcileWants()
				}
			}
		case <-statsTicker.C:
			cb.writeStatsToMemory()
		}
	}
}

// OnProgressed asks to be handed, at each reconcile (its READ phase), the
// wants whose Progress ran since the last one — each says when it did
// (Want.ProgressedAt). Called inside the reconcile: fn is to be quick (what is
// slow, it does on its own goroutine).
func (cb *ChainBuilder) OnProgressed(fn func(progressed []*Want)) {
	cb.reconcileMutex.Lock()
	defer cb.reconcileMutex.Unlock()
	cb.progressWatchers = append(cb.progressWatchers, fn)
}

// readPhase gathers the wants that progressed since the last reconcile and
// hands them on.
func (cb *ChainBuilder) readPhase() {
	if len(cb.progressWatchers) == 0 {
		return
	}
	since := cb.lastProgressBatch
	cb.lastProgressBatch = time.Now()
	var progressed []*Want
	for _, w := range cb.GetWants() {
		if w.ProgressedAt().After(since) {
			progressed = append(progressed, w)
		}
	}
	if len(progressed) == 0 {
		return
	}
	for _, fn := range cb.progressWatchers {
		fn(progressed)
	}
}

// SaveDebounceDelay is the minimum time after the last state/status change before writing to disk.
const SaveDebounceDelay = 3 * time.Second

// debouncedSaveLoop coalesces rapid state/status changes and writes to disk after
// SaveDebounceDelay has elapsed since the most recent trigger. Stopped by saveStop.
func (cb *ChainBuilder) debouncedSaveLoop() {
	timer := time.NewTimer(SaveDebounceDelay)
	timer.Stop() // start inactive
	pending := false
	for {
		select {
		case <-cb.saveStop:
			// Flush once on shutdown if there is a pending save.
			if pending {
				cb.writeStatsToMemory()
			}
			return
		case <-cb.saveTrigger:
			// (Re)arm the timer — coalesce any rapid changes.
			if !pending || !timer.Stop() {
				// Either first trigger or timer already fired; always reset.
				// Drain the channel if Stop returned false (timer already expired).
				select {
				case <-timer.C:
				default:
				}
			}
			timer.Reset(SaveDebounceDelay)
			pending = true
		case <-timer.C:
			if pending {
				cb.writeStatsToMemory()
				pending = false
			}
		}
	}
}

// TriggerSave signals that state or status has changed and the memory file should be
// persisted. The write is coalesced: multiple triggers within SaveDebounceDelay result
// in a single disk write after the delay expires.
func (cb *ChainBuilder) TriggerSave() {
	select {
	case cb.saveTrigger <- struct{}{}:
	default: // already queued
	}
}

// reconcileWants performs reconciliation when config changes or during initial load Separated into explicit phases: compile -> connect -> start
func (cb *ChainBuilder) reconcileWants() {
	cb.reconcileMutex.Lock()
	defer cb.reconcileMutex.Unlock()
	cb.inReconciliation = true
	defer func() { cb.inReconciliation = false }()

	// Phase 1: COMPILE - Load and validate configuration
	if err := cb.compilePhase(); err != nil {
		return
	}

	// Phase 2: ORPHAN CLEANUP - Remove child wants whose parent no longer exists
	cb.orphanCleanupPhase()

	// Phase 2.5: WIRE - Make the board true to what its wants declared.
	// A want that says where one of its values comes from has said something
	// about the want at the other end too; this puts that in place before
	// anything starts and reads it. See wirePhase.
	cb.wirePhase()

	// Phase 3: CONNECT - Establish want topology
	if err := cb.connectPhase(); err != nil {
		return
	}

	// Phase 3.5: ARCHIVE - Put away archived wants, take out unarchived ones
	cb.archivePhase()

	// Phase 4: START - Launch new/updated wants
	cb.startPhase()

	// Phase 5: ACCESS - Build structural state access index (Dictionary)
	cb.buildStateAccessIndex()

	// Phase 6: CORRELATE - Annotate changed Wants with inter-Want correlation
	cb.correlationPhase()

	// Phase 7: READ - Hand on the wants whose Progress ran since the last
	// reconcile (OnProgressed): what they read is marked here, in a batch, so
	// Progress itself only ever stores a time.
	cb.readPhase()
}

// compilePhase handles configuration loading and want creation/updates
func (cb *ChainBuilder) compilePhase() error {

	// Use current config as source of truth during runtime Memory file is only loaded on initial startup
	newConfig := cb.config
	isInitialLoad := !cb.hasInitialized

	if isInitialLoad {
		// For initial load, treat all wants as new additions
		for _, wantConfig := range newConfig {
			cb.addDynamicWantUnsafe(wantConfig)
		}

		// Run migration to clean up any agent_history from state
		cb.migrateAllWantsAgentHistory()

		// Dump memory after initial load (silent - routine operation)
		if len(newConfig) > 0 {
			cb.dumpWantMemoryToYAML()
		}

		// Mark initial load as complete
		cb.hasInitialized = true

		// All wants are new on initial load — mark all as dirty for correlationPhase.
		// cb.wants is keyed by ID, so store IDs in dirtyWantIDs.
		for wantID := range cb.wants {
			cb.dirtyWantIDs[wantID] = struct{}{}
		}
	} else {
		// Detect changes for ongoing updates
		changes := cb.detectConfigChanges(cb.lastConfig, newConfig)

		// Apply changes if any
		if len(changes) > 0 {
			// Apply changes in reverse dependency order (sink to generator)
			cb.applyWantChanges(changes)

			// Mark changed (added/updated) wants as dirty for correlationPhase.
			// cb.wants is keyed by ID; change.Want.Metadata.ID is the ID.
			// Deleted wants are removed from cb.wants so correlationPhase ignores them.
			for _, change := range changes {
				if change.Type != ChangeEventDelete && change.Want != nil {
					cb.dirtyWantIDs[change.Want.Metadata.ID] = struct{}{}
				}
			}
		}

		// CRITICAL FIX: Ensure all wants in newConfig exist in cb.wants
		// This handles wants added via addWantsChan which are already in cb.config
		// but might have been missed by detectConfigChanges due to timing/aliasing
		for _, wantConfig := range newConfig {
			if _, exists := cb.wants[wantConfig.Metadata.ID]; !exists {
				cb.addWant(wantConfig)
				cb.dirtyWantIDs[wantConfig.Metadata.ID] = struct{}{}
			}
		}
	}

	// Update last config and hash IMPORTANT: Make a deep copy to avoid reference aliasing issues When both lastConfig and config point to the same Want objects, updates to one appear to update both, breaking change detection
	cb.lastConfig = cb.deepCopyWants(newConfig)
	cb.lastConfigHash, _ = cb.calculateFileHash(cb.memoryPath)
	// Also track config file hash for batch mode watching
	cb.lastConfigFileHash, _ = cb.calculateFileHash(cb.configPath)

	return nil
}

// connectPhase handles want topology establishment and validation
func (cb *ChainBuilder) connectPhase() error {
	cb.processAutoConnections()
	cb.processTargets()

	// Generate new paths based on current wants
	cb.pathMap = cb.generatePathsFromConnections()

	// Synchronize generated paths to individual Want structs
	cb.synchronizePathsToWants()

	cb.buildLabelToUsersMapping()
	cb.validateConnections(cb.pathMap)

	return nil
}

// notifyParentOfChanges identifies added or removed owners and notifies them
func (cb *ChainBuilder) notifyParentOfChanges(want *Want, oldRefs, newRefs []OwnerReference) {
	// Map current owners for easy lookup
	oldOwners := make(map[string]bool)
	for _, ref := range oldRefs {
		if ref.Controller && ref.Kind == "Want" {
			oldOwners[ref.Name] = true
		}
	}

	newOwners := make(map[string]bool)
	for _, ref := range newRefs {
		if ref.Controller && ref.Kind == "Want" {
			newOwners[ref.Name] = true
		}
	}

	// 1. Notify removed parents (Disown)
	for name := range oldOwners {
		if !newOwners[name] {
			if parentID, ok := cb.wantNameToID[name]; ok {
				if parentRuntime, exists := cb.wants[parentID]; exists {
					if target, ok := parentRuntime.function.(*Target); ok {
						target.DisownChild(want.Metadata.ID)
					}
				}
			}
		}
	}

	// 2. Notify added parents (Adopt)
	for name := range newOwners {
		if !oldOwners[name] {
			if parentID, ok := cb.wantNameToID[name]; ok {
				if parentRuntime, exists := cb.wants[parentID]; exists {
					if target, ok := parentRuntime.function.(*Target); ok {
						target.AdoptChild(want)
					}
				}
			}
		}
	}
}

// notifyParentOfAdoption identifies the owner target of a want and triggers dynamic adoption (DEPRECATED: used by notifyParentOfChanges)
func (cb *ChainBuilder) notifyParentOfAdoption(want *Want) {
	cb.notifyParentOfChanges(want, nil, want.Metadata.OwnerReferences)
}

// processTargets processes all Target wants and builds their parameter subscriptions
func (cb *ChainBuilder) processTargets() {
	for _, runtimeWant := range cb.wants {
		if target, ok := runtimeWant.function.(*Target); ok {
			if target.RecipePath != "" && target.recipeLoader != nil {
				if err := cb.buildTargetParameterSubscriptions(target); err != nil {
					log.Printf("[ERROR] Failed to build target parameter subscriptions: %v\n", err)
				}
			}
		}
	}
}

// synchronizePathsToWants synchronizes generated paths to individual Want structs
// This ensures child wants can access their output channels when they execute
// NOTE: Caller (reconcileWants) already holds reconcileMutex, so we don't lock here
func (cb *ChainBuilder) synchronizePathsToWants() {
	for wantName, paths := range cb.pathMap {
		if runtimeWant, exists := cb.wants[wantName]; exists {
			// Update the want's paths field with the generated paths
			// This makes output/input channels available to the want during execution
			runtimeWant.want.paths.In = paths.In
			runtimeWant.want.paths.Out = paths.Out
		}
	}
}

func (cb *ChainBuilder) buildTargetParameterSubscriptions(target *Target) error {
	// Read and parse the recipe file
	recipeData, err := os.ReadFile(target.RecipePath)
	if err != nil {
		return fmt.Errorf("failed to read recipe file: %w", err)
	}

	var recipeDoc struct {
		Recipe struct {
			Parameters map[string]any `yaml:"parameters"`
			Wants      []struct {
				Metadata struct {
					Name string `yaml:"name"`
					Type string `yaml:"type"`
				} `yaml:"metadata"`
				Spec struct {
					Params map[string]any `yaml:"params"`
				} `yaml:"spec"`
			} `yaml:"wants"`
		} `yaml:"recipe"`
	}

	if err := yaml.Unmarshal(recipeData, &recipeDoc); err != nil {
		return fmt.Errorf("failed to parse recipe YAML: %w", err)
	}
	target.parameterSubscriptions = make(map[string][]string)
	targetID := target.Metadata.ID
	runtimeChildren := make(map[string]*Want) // Map: want type/name -> runtime want
	for _, childRuntime := range cb.wants {
		for _, ownerRef := range childRuntime.want.Metadata.OwnerReferences {
			if ownerRef.ID == targetID {
				// This is a child of this target
				childType := childRuntime.want.Metadata.Type
				childName := childRuntime.want.Metadata.Name
				runtimeChildren[childType] = childRuntime.want
				runtimeChildren[childName] = childRuntime.want // Also store by name for lookup
				break
			}
		}
	}
	for _, recipeWant := range recipeDoc.Recipe.Wants {
		childType := recipeWant.Metadata.Type
		runtimeChild, exists := runtimeChildren[childType]
		if !exists {
			// Child not yet created, skip
			continue
		}

		actualChildName := runtimeChild.Metadata.Name

		// Iterate through child's params to find which parent params it uses
		for _, childParamValue := range recipeWant.Spec.Params {
			if paramRefStr, ok := childParamValue.(string); ok {
				// If the value matches a parent parameter name, it's a subscription
				if _, exists := target.RecipeParams[paramRefStr]; exists {
					target.parameterSubscriptions[paramRefStr] = append(
						target.parameterSubscriptions[paramRefStr],
						actualChildName,
					)
				}
			}
		}
	}

	return nil
}

// startPhase handles launching new/updated wants
func (cb *ChainBuilder) startPhase() {

	// Start new wants if system is running
	if cb.running {
		startedCount := 0

		// Debug: Log all idle wants found
		for _, want := range cb.wants {
			wantName := want.want.Metadata.Name
			if want.want.GetStatus() == WantStatusIdle && strings.Contains(wantName, "date") {
				if DebugLoggingEnabled {
					log.Printf("[START-PHASE:DEBUG] Found Idle want: '%s'\n", wantName)
				}
			}
		}

		// First pass: start idle wants (only if connectivity requirements are met)
		for wantID, want := range cb.wants {
			if want.want.GetStatus() == WantStatusIdle {
				wantName := want.want.Metadata.Name
				paths := cb.pathMap[wantID]
				meta := want.want.GetConnectivityMetadata()
				inCount := len(paths.In)
				outCount := len(paths.Out)

				// DEBUG: Log nested want startup
				if strings.Contains(wantName, "level 2 approval") || strings.Contains(wantName, "evidence") || strings.Contains(wantName, "description") {
					log.Printf("[RECONCILE:STARTUP] %s - inCount=%d (required=%d), outCount=%d (required=%d)\n",
						wantName, inCount, meta.RequiredInputs, outCount, meta.RequiredOutputs)
				}

				// Skip if required connections are not met
				if inCount < meta.RequiredInputs || outCount < meta.RequiredOutputs {
					// DEBUG: Log why nested wants are skipped
					if strings.Contains(wantName, "level 2 approval") || strings.Contains(wantName, "evidence") || strings.Contains(wantName, "description") {
						log.Printf("[RECONCILE:STARTUP] %s - SKIPPED (inCount < required or outCount < required)\n", wantName)
					}
					continue
				}

				if strings.Contains(wantName, "date") {
					if DebugLoggingEnabled {
						log.Printf("[START-PHASE:DEBUG] About to call startWant for '%s'\n", wantName)
					}
				}
				cb.startWant(wantID, want)
				startedCount++
			}
		}

		// NOTE: Second pass removed - no longer needed
		// All packet transmission goes through SendPacketMulti() which calls RetriggerReceiverWant()
		// RetriggerReceiverWant() uses tryRetriggerWithUnusedPackets(100) to detect packets within 100ms
		// This covers all normal retrigger scenarios - no need for periodic reconcile-based retrigger

		// Third pass: start any idle wants that now have required connections available This allows wants with inputs from just-completed upstream wants to execute
		additionalStarted := 0
		for wantID, want := range cb.wants {
			if want.want.GetStatus() == WantStatusIdle {
				paths := cb.pathMap[wantID]
				meta := want.want.GetConnectivityMetadata()
				inCount := len(paths.In)
				outCount := len(paths.Out)

				// Start if required connections are now available
				if inCount >= meta.RequiredInputs && outCount >= meta.RequiredOutputs {
					cb.startWant(wantID, want)
					additionalStarted++
				}
			}
		}

	} else {
	}
}

// detectConfigChanges compares two want slices and returns change events
func (cb *ChainBuilder) detectConfigChanges(oldConfig, newConfig []*Want) []ChangeEvent {
	var changes []ChangeEvent
	oldWants := make(map[string]*Want)
	for _, want := range oldConfig {
		oldWants[want.Metadata.ID] = want
	}

	newWants := make(map[string]*Want)
	for _, want := range newConfig {
		newWants[want.Metadata.ID] = want
	}
	for id, newWant := range newWants {
		if oldWant, exists := oldWants[id]; exists {
			if !cb.wantsEqual(oldWant, newWant) {
				changes = append(changes, ChangeEvent{
					Type:   ChangeEventUpdate,
					WantID: id,
					Want:   newWant,
				})
			}
		} else {
			// New want
			changes = append(changes, ChangeEvent{
				Type:   ChangeEventAdd,
				WantID: id,
				Want:   newWant,
			})
		}
	}
	for id := range oldWants {
		if _, exists := newWants[id]; !exists {
			changes = append(changes, ChangeEvent{
				Type:   ChangeEventDelete,
				WantID: id,
				Want:   nil,
			})
		}
	}

	return changes
}

// applyWantChanges applies want changes in sink-to-generator order
func (cb *ChainBuilder) applyWantChanges(changes []ChangeEvent) {
	sortedChanges := cb.sortChangesByDependency(changes)

	hasWantChanges := false
	for _, change := range sortedChanges {
		switch change.Type {
		case ChangeEventAdd:
			// Just add to runtime mapping, it's already in cb.config
			cb.addRuntimeWantOnly(change.Want)
			cb.notifyParentOfAdoption(change.Want)
			hasWantChanges = true
		case ChangeEventUpdate:
			// Sync fields from config to runtime
			// Find runtime want by ID
			var runtimeWant *runtimeWant
			for _, rw := range cb.wants {
				if rw.want.Metadata.ID == change.WantID {
					runtimeWant = rw
					break
				}
			}

			if runtimeWant != nil {
				// updatedConfigWant is the one from newConfig (cb.config)
				updatedConfigWant := change.Want
				if updatedConfigWant != nil {
					// Identify changed parents before syncing
					oldOwnerRefs := copyOwnerReferences(runtimeWant.want.Metadata.OwnerReferences)
					newOwnerRefs := updatedConfigWant.Metadata.OwnerReferences

					// Sync ALL fields
					runtimeWant.want.Spec = updatedConfigWant.Spec
					scheduleChanged(runtimeWant.want.Metadata.ID) // its when may have changed
					runtimeWant.want.metadataMutex.Lock()
					runtimeWant.want.Metadata = updatedConfigWant.Metadata
					runtimeWant.want.metadataMutex.Unlock()
					runtimeWant.want.State = sync.Map{}
					updatedConfigWant.State.Range(func(k, v any) bool {
						runtimeWant.want.State.Store(k, v)
						return true
					})
					runtimeWant.want.persistTouched()

					// Re-initialize progressable linkage
					if progressable, ok := runtimeWant.function.(Progressable); ok {
						runtimeWant.want.SetProgressable(progressable)
					}

					// Re-register expose/notification handlers so changes to Spec.Exposes
					// (e.g. new expose entries added via API) take effect immediately.
					// UnregisterWant removes old subscriptions; RegisterWant sets up new ones
					// based on the updated Spec.
					UnregisterWant(runtimeWant.want.Metadata.Name)
					RegisterWant(runtimeWant.want)

					// Notify parents of changes (adoption or disowning)
					cb.notifyParentOfChanges(updatedConfigWant, oldOwnerRefs, newOwnerRefs)

					// Clear config error state if present (allows recovery via config update)
					if runtimeWant.want.Status == WantStatusConfigError {
						runtimeWant.want.ClearConfigError()
					} else {
						// Reset status to Idle so want can be re-executed — naming the
						// request the change came with, if any (request_id.go).
						runtimeWant.want.NewRequest(RequestByParams)
						runtimeWant.want.RestartWantBy(updatedConfigWant.ChangeBy())
						updatedConfigWant.SetChangeBy("") // named once; a later change brings its own
					}
				}
			}
			hasWantChanges = true
		case ChangeEventDelete:
			cb.deleteWantByID(change.WantID)
			hasWantChanges = true
		}
	}

	if hasWantChanges {
		cb.dumpWantMemoryToYAML()
	}
}

// sortChangesByDependency sorts changes by dependency level
func (cb *ChainBuilder) sortChangesByDependency(changes []ChangeEvent) []ChangeEvent {
	// Calculate dependency levels for all wants
	depLevels := cb.calculateDependencyLevels()

	// Sort changes by dependency level (higher level = closer to sink)
	sortedChanges := make([]ChangeEvent, len(changes))
	copy(sortedChanges, changes)

	// Simple sort by dependency level
	for i := 0; i < len(sortedChanges)-1; i++ {
		for j := i + 1; j < len(sortedChanges); j++ {
			levelI := depLevels[sortedChanges[i].WantID]
			levelJ := depLevels[sortedChanges[j].WantID]
			if levelI < levelJ {
				sortedChanges[i], sortedChanges[j] = sortedChanges[j], sortedChanges[i]
			}
		}
	}

	return sortedChanges
}

// calculateDependencyLevels calculates dependency levels based on using connectivity
func (cb *ChainBuilder) calculateDependencyLevels() map[string]int {
	levels := make(map[string]int)
	visited := make(map[string]bool)

	// Calculate dependency levels using topological ordering
	for _, rw := range cb.wants {
		id := rw.want.Metadata.ID
		if !visited[id] {
			cb.calculateDependencyLevel(id, levels, visited, make(map[string]bool))
		}
	}

	return levels
}

// calculateDependencyLevel recursively calculates dependency level for a want
func (cb *ChainBuilder) calculateDependencyLevel(wantID string, levels map[string]int, visited, inProgress map[string]bool) int {
	if inProgress[wantID] {
		return 0 // Break cycles by assigning level 0
	}
	if visited[wantID] {
		return levels[wantID]
	}

	inProgress[wantID] = true
	var wantConfig *Want
	// Find in runtime first
	for _, rw := range cb.wants {
		if rw.want.Metadata.ID == wantID {
			wantConfig = rw.want
			break
		}
	}

	// Then find in config if not in runtime
	if wantConfig == nil {
		for _, configWant := range cb.config {
			if configWant.Metadata.ID == wantID {
				wantConfig = configWant
				break
			}
		}
	}

	if wantConfig == nil {
		// Unknown want, assign level 0
		levels[wantID] = 0
		visited[wantID] = true
		delete(inProgress, wantID)
		return 0
	}

	maxDependencyLevel := 0
	for _, usingSelector := range wantConfig.Spec.Using {
		for _, configWant := range cb.config {
			if cb.matchesSelector(configWant.GetLabels(), usingSelector.ToLabelMap()) {
				depLevel := cb.calculateDependencyLevel(configWant.Metadata.ID, levels, visited, inProgress)
				if depLevel >= maxDependencyLevel {
					maxDependencyLevel = depLevel + 1
				}
			}
		}
	}

	// Assign level based on dependencies
	levels[wantID] = maxDependencyLevel
	visited[wantID] = true
	delete(inProgress, wantID)

	return maxDependencyLevel
}
func (cb *ChainBuilder) addWant(wantConfig *Want) {
	// Check for duplicate name using the name→ID index
	if existingID, nameExists := cb.wantNameToID[wantConfig.Metadata.Name]; nameExists {
		if existingWant, idExists := cb.wants[existingID]; idExists {
			// Duplicate name detected - reject the new want to protect existing one.
			// Also remove from cb.config to prevent ghost accumulation in state.yaml.
			InfoLog("[WARN] Rejecting want '%s' (ID: %s): name already exists (existing ID: %s)\n",
				wantConfig.Metadata.Name, wantConfig.Metadata.ID, existingWant.want.Metadata.ID)
			newWants := make([]*Want, 0, len(cb.config))
			for _, cw := range cb.config {
				if cw.Metadata.ID != wantConfig.Metadata.ID {
					newWants = append(newWants, cw)
				}
			}
			cb.config = newWants
			return
		}
		// Index is stale (ID was removed but name index wasn't cleaned) - clean it up
		delete(cb.wantNameToID, wantConfig.Metadata.Name)
	}

	// A want saved when where it stood was a label (want_annotations.go).
	MoveAnnotations(&wantConfig.Metadata)

	var wantPtr *Want
	var typeDef *WantTypeDefinition

	// Apply want type definition defaults (including Requires) if available
	if cb.wantTypeDefinitions != nil {
		if td, exists := cb.wantTypeDefinitions[wantConfig.Metadata.Type]; exists {
			typeDef = td
			// Merge Requires from want type definition into wantConfig (add missing entries)
			existingReqs := make(map[string]bool, len(wantConfig.Spec.Requires))
			for _, r := range wantConfig.Spec.Requires {
				existingReqs[r] = true
			}
			for _, r := range typeDef.Requires {
				if !existingReqs[r] {
					wantConfig.Spec.Requires = append(wantConfig.Spec.Requires, r)
				}
			}
			// Apply FinalResultField from want type definition if not already set
			if wantConfig.Spec.FinalResultField == "" && typeDef.FinalResultField != "" {
				wantConfig.Spec.FinalResultField = typeDef.FinalResultField
			}
			// Its type's labels are the type's: read there (LabelOrType), not
			// copied onto the want — and those copied once are let go.
			dropTypeLabels(wantConfig, typeDef)
		}
	}

	wantFunction, err := cb.createWantFunction(wantConfig)
	if err != nil {
		// Cloned — see the comment on the wantPtr == nil branch below.
		wantPtr = &Want{
			Metadata: cloneMetadata(wantConfig.Metadata),
			Spec:     cloneSpec(wantConfig.Spec),
			Status:   WantStatusFailed,
			History:  wantConfig.History,
		}
		wantPtr.storeState("error", err.Error())
		wantPtr.InitializeSubscriptionSystem()

		runtimeWant := &runtimeWant{
			function: nil, // No function since creation failed
			want:     wantPtr,
		}
		cb.wantsMu.Lock()
		cb.wants[wantConfig.Metadata.ID] = runtimeWant
		cb.wantNameToID[wantConfig.Metadata.Name] = wantConfig.Metadata.ID
		cb.wantsMu.Unlock()
		return
	}

	// Try to extract Want pointer from the want function (if it has one embedded)
	// First try direct *Want pointer
	if w, ok := wantFunction.(*Want); ok {
		wantPtr = w
	} else {
		// Try to extract embedded Want via reflection
		wantPtr = extractWantViaReflection(wantFunction)
	}

	// If no Want was found in the want function, create a new one (This handles want types that don't embed or return a Want)
	if wantPtr == nil {
		// Copy History field from config
		historyField := wantConfig.History
		if len(historyField.ParameterHistory) == 0 && len(wantConfig.Spec.Params) > 0 {
			entry := StateHistoryEntry{
				WantName:   wantConfig.Metadata.Name,
				StateValue: wantConfig.Spec.Params,
				Timestamp:  time.Now(),
			}
			historyField.ParameterHistory = append(historyField.ParameterHistory, entry)
		}

		// Cloned, not assigned by value: same reasoning as UpdateWant's own
		// clone of wantConfig — wantConfig IS (or shares reference fields
		// with) an entry writeStatsToMemory reads straight off cb.config with
		// no lock. wantPtr isn't published anywhere yet at this point, so no
		// lock is needed for the clone itself, only for what it protects
		// later.
		wantPtr = &Want{
			Metadata: cloneMetadata(wantConfig.Metadata),
			Spec:     cloneSpec(wantConfig.Spec),
			Status:   WantStatusIdle,
			History:  historyField,
		}
	} else {
		// Update the extracted Want with metadata and config info
		// Preserve any labels added by CreateTargetFunc (e.g. recipe-based) that are not in wantConfig
		//
		// Cloned (see the comment on the other branch above) and both fields
		// under the one lock, Spec included — it used to sit outside the
		// critical section entirely, assigned by value same as Metadata was.
		wantPtr.metadataMutex.Lock()
		preservedLabels := wantPtr.Metadata.Labels
		wantPtr.Metadata = cloneMetadata(wantConfig.Metadata)
		if len(preservedLabels) > 0 {
			// Direct map access on purpose: metadataMutex is already held by
			// this function (see the Lock above). The Set/GetLabel helpers take
			// the same non-reentrant RWMutex, so calling them here deadlocks.
			if wantPtr.Metadata.Labels == nil {
				wantPtr.Metadata.Labels = make(map[string]string)
			}
			for k, v := range preservedLabels {
				if _, exists := wantPtr.Metadata.Labels[k]; !exists {
					wantPtr.Metadata.Labels[k] = v
				}
			}
		}
		wantPtr.Spec = cloneSpec(wantConfig.Spec)
		wantPtr.metadataMutex.Unlock()
		wantPtr.SetStatus(WantStatusIdle)

		// Update history
		wantPtr.History = wantConfig.History
		if len(wantPtr.History.ParameterHistory) == 0 && len(wantConfig.Spec.Params) > 0 {
			entry := StateHistoryEntry{
				WantName:   wantConfig.Metadata.Name,
				StateValue: wantConfig.Spec.Params,
				Timestamp:  time.Now(),
			}
			wantPtr.History.ParameterHistory = append(wantPtr.History.ParameterHistory, entry)
		}
	}

	// A want's answers came through state.yaml and belong back in the ring —
	// they are the one history that outlives the process (result_history.go).
	// After both branches, because both of them have just taken History from
	// the config and this is the half of it the rings do not get for free.
	wantPtr.RestoreResultHistory(wantConfig.ResultHistory)

	// Initialize labels from definition
	if typeDef != nil {
		wantPtr.SetStateLabels(typeDef)
	}

	// Merge state data if provided.
	// Use getRawState() (not GetAllState()) to avoid acquiring reconcileMutex inside
	// a context that already holds it — GetAllState overlays imports via getParentWant()
	// which calls FindWantByID() → reconcileMutex.RLock(), causing a deadlock.
	stateUpdates := wantConfig.getRawState()
	if len(stateUpdates) > 0 {
		wantPtr.storeStateMulti(stateUpdates)
	}

	wantPtr.InitializeSubscriptionSystem()

	// Inject agent registry if available
	if cb.agentRegistry != nil {
		wantPtr.SetAgentRegistry(cb.agentRegistry)
	}

	// CRITICAL FIX: Load ConnectivityMetadata from registry
	// This ensures require field from YAML is properly applied
	// Special handling for custom target types: they manage their own children and should have no connectivity requirements
	if cb.customRegistry != nil && cb.customRegistry.IsCustomType(wantConfig.Metadata.Type) {
		// Custom target types (prime sieve, level 1 approval, etc.) don't need connectivity requirements
		wantPtr.ConnectivityMetadata = ConnectivityMetadata{
			RequiredInputs:  0,
			MaxInputs:       -1,
			RequiredOutputs: 0,
			MaxOutputs:      -1,
			WantType:        wantConfig.Metadata.Type,
			Description:     "Custom target (manages child wants)",
		}
		log.Printf("[ADD-WANT] Want '%s' (type: %s): Custom target - ConnectivityMetadata RequiredInputs=0, RequiredOutputs=0",
			wantConfig.Metadata.Name, wantConfig.Metadata.Type)
	} else if meta, exists := cb.connectivityRegistry[wantConfig.Metadata.Type]; exists {
		wantPtr.ConnectivityMetadata = meta
		log.Printf("[ADD-WANT] Want '%s' (type: %s): Applied ConnectivityMetadata RequiredInputs=%d, RequiredOutputs=%d",
			wantConfig.Metadata.Name, wantConfig.Metadata.Type, meta.RequiredInputs, meta.RequiredOutputs)
	} else {
		// No connectivity metadata found - use defaults (no requirements)
		wantPtr.ConnectivityMetadata = ConnectivityMetadata{
			RequiredInputs:  0,
			MaxInputs:       -1,
			RequiredOutputs: 0,
			MaxOutputs:      -1,
			WantType:        wantConfig.Metadata.Type,
			Description:     "No connectivity requirements",
		}
	}

	// Auto-assign Series and Version if not already set.
	// Series is a stable lineage UUID; Version starts at 1 and is incremented by the
	// caller (e.g. itinerary dispatch) when creating a replacement for a cancelled want.
	if wantPtr.Metadata.Series == "" {
		wantPtr.Metadata.Series = newSeriesID()
	}
	if wantPtr.Metadata.Version == 0 {
		wantPtr.Metadata.Version = 1
	}

	runtimeWant := &runtimeWant{
		function: wantFunction,
		want:     wantPtr,
	}

	// Persistent background agents (Monitor/Poll/Think) are started by StartProgressionLoop.
	// DoAgents must NOT run here — Initialize() has not been called yet.

	// Add to wants map keyed by ID, and maintain the name→ID index.
	cb.wantsMu.Lock()
	cb.wants[wantConfig.Metadata.ID] = runtimeWant
	cb.wantNameToID[wantConfig.Metadata.Name] = wantConfig.Metadata.ID
	cb.wantsMu.Unlock()
	scheduleChanged(wantConfig.Metadata.ID) // its schedule, if any, to the scheduler

	// Register want for notification system
	cb.registerWantForNotifications(wantConfig, wantFunction, wantPtr)

	// Automatically register labels in the global registry
	cb.registerLabelsFromWant(wantConfig)
}

// FindChildWantsByOwnerID returns all runtime wants whose OwnerReferences
// contain a controlling reference with the given owner ID.
// Used by Target.Progress to detect children that survived a server restart.
func (cb *ChainBuilder) FindChildWantsByOwnerID(ownerID string) []*Want {
	cb.wantsMu.RLock()
	defer cb.wantsMu.RUnlock()
	var children []*Want
	for _, rw := range cb.wants {
		for _, ref := range rw.want.Metadata.OwnerReferences {
			if ref.Kind == "Want" && ref.Controller && ref.ID == ownerID {
				children = append(children, rw.want)
				break
			}
		}
	}
	return children
}

func (cb *ChainBuilder) FindWantByID(wantID string) (*Want, string, bool) {
	cb.reconcileMutex.RLock()
	defer cb.reconcileMutex.RUnlock()

	// O(1) lookup in runtime wants (keyed by ID)
	if runtimeWant, exists := cb.wants[wantID]; exists {
		return runtimeWant.want, runtimeWant.want.Metadata.Name, true
	}

	// If not found in runtime, search in config wants This handles newly created wants that haven't been promoted to runtime yet
	for _, configWant := range cb.config {
		if configWant.Metadata.ID == wantID {
			return configWant, configWant.Metadata.Name, true
		}
	}

	return nil, "", false
}

// FindWantFunctionByID returns the concrete registered want implementation
// (e.g. *ChoiceWant) for a runtime want, so other packages can do an
// optional-interface check (e.g. AuraDefaultApplier) the way core itself does
// for OnDeletable/Failable — FindWantByID only exposes the base *Want.
func (cb *ChainBuilder) FindWantFunctionByID(wantID string) (any, bool) {
	cb.reconcileMutex.RLock()
	defer cb.reconcileMutex.RUnlock()
	if rw, exists := cb.wants[wantID]; exists {
		return rw.function, true
	}
	return nil, false
}

// FindWantByName searches for a want by its metadata name
func (cb *ChainBuilder) FindWantByName(wantName string) (*Want, bool) {
	cb.reconcileMutex.RLock()
	defer cb.reconcileMutex.RUnlock()

	// First search in runtime wants via name→ID index
	cb.wantsMu.RLock()
	wantID, idExists := cb.wantNameToID[wantName]
	cb.wantsMu.RUnlock()
	if idExists {
		if runtimeWant, exists := cb.wants[wantID]; exists {
			return runtimeWant.want, true
		}
	}

	// If not found in runtime, search in config wants
	for _, configWant := range cb.config {
		if configWant.Metadata.Name == wantName {
			return configWant, true
		}
	}

	return nil, false
}

// UpdateWant updates an existing want's configuration (params, labels, using fields, etc.) Automatically triggers reconciliation to process topology changes Works in both backend API and batch modes
func (cb *ChainBuilder) UpdateWant(wantConfig *Want) {
	defer wantChangedByID(wantConfig.Metadata.ID)
	cb.reconcileMutex.Lock()
	defer cb.reconcileMutex.Unlock()

	if DebugLoggingEnabled {
		log.Printf("[UPDATE-WANT] Updating want ID: %s (name: %s)\n", wantConfig.Metadata.ID, wantConfig.Metadata.Name)
	}

	// Search in config wants and update
	foundInConfig := false
	for i, cfgWant := range cb.config {
		if cfgWant.Metadata.ID == wantConfig.Metadata.ID {
			cb.config[i] = wantConfig
			foundInConfig = true
			break
		}
	}

	if !foundInConfig {
		if DebugLoggingEnabled {
			log.Printf("[UPDATE-WANT] Not found in config, adding as new dynamic want\n")
		}
		cb.addDynamicWantUnsafe(wantConfig)
		return
	}

	// A want sent back whole (a page's PUT) carries what it was given: its
	// type's labels, once copied onto it, are let go again.
	if td, ok := cb.wantTypeDefinitions[wantConfig.Metadata.Type]; ok {
		dropTypeLabels(wantConfig, td)
	}

	// Update label registry
	cb.registerLabelsFromWant(wantConfig)

	// Directly update the live want's metadata AND spec so the changes are reflected
	// immediately in writeStatsToMemory (which reads runtimeWant.want.GetSpec()).
	// Without updating Spec here, writeStatsToMemory would overwrite the newly saved
	// config want's Spec with the stale runtime spec, losing fields like Imports.
	//
	// Cloned (cloneMetadata/cloneSpec — the same helpers GetMetadata/GetSpec use)
	// rather than assigned by value: wantConfig IS cb.config[i] as of the slice
	// write above, so `rw.want.Metadata = wantConfig.Metadata` would only copy
	// the struct header — Labels, OwnerReferences, Correlation, Params, Imports,
	// and every other slice/map field either struct carries are reference types,
	// and the copy would still point at the exact map/slice cb.config[i] holds.
	// rw.want's own metadataMutex then protects a later SetLabel/param write
	// against nothing at all: writeStatsToMemory reads cb.config[i]'s fields
	// straight off the slice, by design (see its own comment), taking no lock —
	// a raw yaml.Marshal reflecting over that same live, aliased map or slice
	// while SetLabel/UpdateWant writes it is exactly a concurrent read/write,
	// and is what actually crashed the server. Giving rw.want its own copies
	// here is cheaper than making every reader of cb.config defensively
	// re-lock storage it has no reason to think is shared.
	cb.wantsMu.RLock()
	if rw, exists := cb.wants[wantConfig.Metadata.ID]; exists {
		rw.want.metadataMutex.Lock()
		rw.want.Metadata = cloneMetadata(wantConfig.Metadata)
		rw.want.Spec = cloneSpec(wantConfig.Spec)
		rw.want.metadataMutex.Unlock()
		scheduleChanged(wantConfig.Metadata.ID) // its when may have changed

		// Recompute GUI-authored derived fields synchronously so a saved definition's
		// key appears in state immediately, rather than waiting for the want's own
		// progression loop to cycle again (it may never cycle again if the want has
		// already reached a terminal/achieved status).
		rw.want.evaluateDerivedFields()
	}
	cb.wantsMu.RUnlock()

	// Trigger immediate reconciliation via channel
	if !cb.inReconciliation {
		select {
		case cb.reconcileTrigger <- &TriggerCommand{Type: "reconcile"}:
			// Trigger sent successfully
		default:
			// Channel already has a pending trigger, skip
		}
	}
}

// orphanCleanupPhase removes child wants whose parent want no longer exists in runtime.
// A want is considered an orphan if it has a controlling OwnerReference (Kind="Want",
// Controller=true) pointing to a parent ID that is no longer present in cb.wants.
func (cb *ChainBuilder) orphanCleanupPhase() {
	// Build a set of all currently existing want IDs for O(1) lookup
	existingIDs := make(map[string]struct{}, len(cb.wants))
	for _, rw := range cb.wants {
		existingIDs[rw.want.Metadata.ID] = struct{}{}
	}

	// Collect orphan IDs (separate pass to avoid mutating map during iteration)
	var orphanIDs []string
	for _, rw := range cb.wants {
		for _, ownerRef := range rw.want.Metadata.OwnerReferences {
			if ownerRef.Kind == "Want" && ownerRef.Controller {
				if _, parentExists := existingIDs[ownerRef.ID]; !parentExists {
					log.Printf("[ORPHAN-CLEANUP] Orphan want '%s' (id=%s) detected: parent '%s' (id=%s) no longer exists. Scheduling deletion.\n",
						rw.want.Metadata.Name, rw.want.Metadata.ID,
						ownerRef.Name, ownerRef.ID)
					orphanIDs = append(orphanIDs, rw.want.Metadata.ID)
					break // one controlling owner is enough to mark as orphan
				}
			}
		}
	}

	// Delete orphans
	for _, orphanID := range orphanIDs {
		cb.deleteWantByID(orphanID)
		log.Printf("[ORPHAN-CLEANUP] Deleted orphan want id=%s\n", orphanID)
	}
}

// deleteWantByID removes a want from runtime and signals its goroutines to stop.
// Cascade-deletes child wants that have an OwnerReference pointing to this want.
func (cb *ChainBuilder) deleteWantByID(wantID string) {
	defer wantChangedByID(wantID)
	// O(1) lookup since cb.wants is keyed by ID
	if rw, exists := cb.wants[wantID]; exists {
		// Call OnDelete() if the want implements OnDeletable interface
		if deletable, ok := rw.function.(OnDeletable); ok {
			deletable.OnDelete()
		}

		// Stop background agents before closing the stop channel
		rw.want.noteStop("deleted")
		if err := rw.want.StopAllBackgroundAgents(); err != nil {
			log.Printf("[DELETE-WANT] Failed to stop background agents for '%s': %v\n", rw.want.Metadata.Name, err)
		}
		if rw.want.stopChannel == nil {
			rw.want.stopChannel = make(chan struct{})
		}
		close(rw.want.stopChannel)

		wantName := rw.want.Metadata.Name
		cb.wantsMu.Lock()
		delete(cb.wants, wantID)
		delete(cb.wantNameToID, wantName)
		cb.wantsMu.Unlock()
		scheduleChanged(wantID) // its schedule goes with it
	}

	// Cascade: collect child want IDs owned by this want
	var childIDs []string
	for _, rw := range cb.wants {
		for _, ownerRef := range rw.want.Metadata.OwnerReferences {
			if ownerRef.ID == wantID && ownerRef.BlockOwnerDeletion {
				childIDs = append(childIDs, rw.want.Metadata.ID)
				break
			}
		}
	}
	for _, childID := range childIDs {
		cb.deleteWantByID(childID)
	}
}

// registerWantForNotifications registers a want with the notification system
func (cb *ChainBuilder) registerWantForNotifications(wantConfig *Want, wantFunction any, wantPtr *Want) {
	// Register want in global registry for lookup
	RegisterWant(wantPtr)
}

// startWant starts a single want.
// wantKey is the want's ID (used as the pathMap key).
func (cb *ChainBuilder) startWant(wantKey string, want *runtimeWant) {
	displayName := want.want.Metadata.Name
	// Check if already in a terminal state
	status := want.want.GetStatus()
	// Archived (by its own label or an owner's): kept, never run.
	if want.want.archiveHeldNow() || status == WantStatusArchived {
		want.want.putAway(status)
		return
	}
	if IsAchievedStatus(status) || status == WantStatusFailed {
		log.Printf("[START-WANT] '%s' already in terminal state (%s), skipping\n", displayName, status)
		return
	}

	// Check if already running (reaching or reaching_with_warning)
	if IsReachingStatus(status) {
		return
	}

	// DEBUG: Log nested wants status
	if strings.Contains(displayName, "level 2 approval") || strings.Contains(displayName, "evidence") || strings.Contains(displayName, "description") {
		log.Printf("[START-WANT-DEBUG] %s: Checking connectivity requirements (RequiredInputs=%d, RequiredOutputs=%d)\n",
			displayName,
			want.want.GetConnectivityMetadata().RequiredInputs,
			want.want.GetConnectivityMetadata().RequiredOutputs)
	}

	// Check connectivity satisfaction
	if !cb.isConnectivitySatisfied(wantKey, want, cb.pathMap) {
		if strings.Contains(displayName, "date") {
			if DebugLoggingEnabled {
				log.Printf("[START-WANT:SKIP] '%s' - connectivity not satisfied\n", displayName)
			}
		}
		want.want.RestartWant()
		return
	}

	// Check paths existence for wants with using selectors
	hasUsingSelectors := len(want.want.Spec.Using) > 0
	paths, pathsExist := cb.pathMap[wantKey]
	if hasUsingSelectors && (!pathsExist || len(paths.In) == 0) {
		if strings.Contains(displayName, "date") {
			if DebugLoggingEnabled {
				log.Printf("[START-WANT:SKIP] '%s' - using selectors but no paths\n", displayName)
			}
		}
		return
	}

	// Double-check connectivity and trigger reconciliation if needed
	if !cb.isConnectivitySatisfied(wantKey, want, cb.pathMap) {
		if strings.Contains(displayName, "date") {
			if DebugLoggingEnabled {
				log.Printf("[START-WANT:SKIP] '%s' - double-check connectivity failed\n", displayName)
			}
		}
		want.want.RestartWant()
		if err := cb.TriggerReconcile(); err != nil {
			// Log error but continue
		}
		return
	}

	// Ensure paths exist in pathMap
	// Thread-safe: Lock protects concurrent pathMap write from want goroutines reading via getActivePaths()
	if !pathsExist {
		cb.reconcileMutex.Lock()
		cb.pathMap[wantKey] = Paths{In: []PathInfo{}, Out: []PathInfo{}}
		cb.reconcileMutex.Unlock()
	}

	// Start execution if want is Progressable
	if progressable, ok := want.function.(Progressable); ok {
		want.want.SetStatus(WantStatusReaching)
		if DebugLoggingEnabled {
			log.Printf("[START-WANT] '%s' transitioned to Reaching status\n", displayName)
		}
		want.want.InitializeControlChannel()

		// Set the concrete progressable implementation on the want
		want.want.SetProgressable(progressable)

		// Create closure that captures wantKey and returns latest paths
		// This allows want to track topology changes during execution
		getPathsFunc := func() Paths {
			return cb.getActivePaths(wantKey)
		}

		// Mark goroutine as active BEFORE starting it
		// Want owns the goroutine state via SetGoroutineActive()
		want.want.SetGoroutineActive(true)
		if DebugLoggingEnabled {
			log.Printf("[START-WANT] '%s' goroutine marked as active, starting progression loop\n", displayName)
		}

		// Manage goroutine lifecycle with waitGroup
		cb.waitGroup.Add(1)
		want.want.StartProgressionLoop(
			getPathsFunc,
			func() {
				// Mark goroutine as inactive when it finishes
				want.want.SetGoroutineActive(false)

				cb.waitGroup.Done() // Signal completion
			},
		)
	}
}

// getActivePaths returns the active input and output paths for a given want.
// wantKey is the want's ID (used as the pathMap key).
func (cb *ChainBuilder) getActivePaths(wantKey string) Paths {
	// Deadlock-resilient: Uses TryRLock to avoid hanging if called recursively during reconciliation
	if cb.reconcileMutex.TryRLock() {
		defer cb.reconcileMutex.RUnlock()
		return cb.getActivePathsLocked(wantKey)
	}

	// If we couldn't get the RLock, we are likely in the middle of a reconciliation
	// that holds the Write Lock. In this case, we proceed WITHOUT locking to avoid deadlock.
	return cb.getActivePathsLocked(wantKey)
}

// getActivePathsLocked returns paths assuming lock is held or safe
func (cb *ChainBuilder) getActivePathsLocked(wantKey string) Paths {
	paths, pathsExist := cb.pathMap[wantKey]
	if !pathsExist {
		return Paths{In: []PathInfo{}, Out: []PathInfo{}}
	}

	var activeInputPaths []PathInfo
	for _, inputPath := range paths.In {
		if inputPath.Active {
			activeInputPaths = append(activeInputPaths, inputPath)
		}
	}

	var activeOutputPaths []PathInfo
	for _, outputPath := range paths.Out {
		if outputPath.Active {
			activeOutputPaths = append(activeOutputPaths, outputPath)
		}
	}

	return Paths{
		In:  activeInputPaths,
		Out: activeOutputPaths,
	}
}

// Execute starts the reconcile loop and initial want execution For server mode, this runs indefinitely. For batch mode, it waits for completion.
func (cb *ChainBuilder) Execute() {
	cb.ExecuteWithMode(false) // Default: batch mode (waits for completion)
}

// ExecuteWithMode starts execution with specified mode serverMode=true: runs indefinitely for server mode serverMode=false: waits for wants to complete (batch mode)
func (cb *ChainBuilder) ExecuteWithMode(serverMode bool) {
	if cb.memoryPath != "" {
		if err := cb.copyConfigToMemory(); err == nil {
			cb.lastConfigHash, _ = cb.calculateFileHash(cb.memoryPath)
		}
	}
	cb.lastConfig = []*Want{}
	cb.reconcileMutex.Lock()
	cb.running = true
	cb.reconcileMutex.Unlock()

	// Start reconcile loop in background - it will handle initial want creation
	go cb.reconcileLoop()

	// Start debounced-save goroutine: coalesces rapid state/status changes and writes after 3s
	go cb.debouncedSaveLoop()

	// Server mode: run indefinitely, never stop reconcile loop
	if serverMode {
		// Keep running forever - reconcile loop handles all want lifecycle
		select {} // Block forever
	}

	// Batch mode: wait for initial wants and completion Wait for initial wants to be created by reconcileLoop
	for {
		cb.reconcileMutex.Lock()
		wantCount := len(cb.wants)
		cb.reconcileMutex.Unlock()

		if wantCount > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Start all initial wants Create a snapshot of wants while holding lock to avoid concurrent map iteration
	cb.reconcileMutex.RLock()
	wantSnapshot := make(map[string]*runtimeWant, len(cb.wants))
	for wantID, want := range cb.wants {
		wantSnapshot[wantID] = want
	}
	cb.reconcileMutex.RUnlock()

	// Iterate over snapshot (no lock needed)
	for wantID, want := range wantSnapshot {
		cb.startWant(wantID, want)
	}

	// Wait for all wants to complete
	cb.waitGroup.Wait()

	// Stop reconcile loop
	cb.reconcileStop <- true
	cb.reconcileMutex.Lock()
	cb.running = false
	cb.reconcileMutex.Unlock()

	// Final memory dump - ensure it completes before returning (silent - routine operation)
	cb.dumpWantMemoryToYAML()
}

// Shutdown stops all wants and the reconcile loop
func (cb *ChainBuilder) Shutdown() {
	cb.reconcileMutex.Lock()
	defer cb.reconcileMutex.Unlock()

	log.Printf("[ChainBuilder] Shutting down: stopping %d wants\n", len(cb.wants))

	for _, rw := range cb.wants {
		// Call OnDelete() if the want implements OnDeletable interface
		if deletable, ok := rw.function.(OnDeletable); ok {
			deletable.OnDelete()
		}

		if rw.want.stopChannel == nil {
			rw.want.stopChannel = make(chan struct{})
		}

		// Use select with default to avoid panicking if already closed
		select {
		case <-rw.want.stopChannel:
			// already closed
		default:
			close(rw.want.stopChannel)
		}
	}

	// Stop reconcile loop
	select {
	case cb.reconcileStop <- true:
	default:
	}

	cb.running = false

	// Stop the debounced-save goroutine (it will flush any pending save before exiting).
	select {
	case cb.saveStop <- struct{}{}:
	default:
	}

	// Final memory dump - ensure it completes before returning (silent - routine operation)
	cb.dumpWantMemoryToYAML()
}

// addRuntimeWantOnly adds a want to the runtime mapping only (doesn't trigger reconcile)
func (cb *ChainBuilder) addRuntimeWantOnly(want *Want) {
	// Skip if want already exists in runtime to prevent double instantiation during config changes
	// Check by ID to be safe
	for _, rw := range cb.wants {
		if rw.want.Metadata.ID == want.Metadata.ID {
			return
		}
	}
	cb.addWant(want)
}

// addDynamicWantUnsafe adds a want to the builder and configuration without triggering reconciliation
func (cb *ChainBuilder) addDynamicWantUnsafe(want *Want) error {
	defer wantChangedByID(want.Metadata.ID)
	// Check runtime wants by ID
	for _, rw := range cb.wants {
		if rw.want.Metadata.ID == want.Metadata.ID {
			return nil
		}
	}
	// Also check cb.config to prevent duplicates accumulating across restarts
	for _, cw := range cb.config {
		if cw.Metadata.ID == want.Metadata.ID {
			cb.addWant(want)
			return nil
		}
	}
	// Reuse the existing ID if a same-name entry already exists in config (e.g. restored from
	// state.yaml). This prevents duplicate same-name entries accumulating across restarts when
	// parent wants recreate children with fresh IDs on each startup.
	for _, cw := range cb.config {
		if cw.Metadata.Name == want.Metadata.Name {
			want.Metadata.ID = cw.Metadata.ID
			cb.addWant(want)
			return nil
		}
	}
	cb.config = append(cb.config, want)
	cb.addWant(want)

	// Trigger reconciliation to process the new want
	if !cb.inReconciliation {
		select {
		case cb.reconcileTrigger <- &TriggerCommand{Type: "reconcile"}:
		default:
			// Channel already has a pending trigger, skip
		}
	}

	return nil
}

// WantMemoryDump represents the complete state of all wants for dumping
type WantMemoryDump struct {
	Timestamp   string  `yaml:"timestamp"`
	ExecutionID string  `yaml:"execution_id"`
	Wants       []*Want `yaml:"wants"`
}

// extractWantFromProgressable extracts the embedded *Want from an Progressable type using reflection
// This handles concrete types like *RestaurantWant that embed Want, including nested embeddings
// (e.g., RestaurantWant -> BaseTravelWant -> Want)
func extractWantFromProgressable(progressable Progressable) (*Want, error) {
	val := reflect.ValueOf(progressable)
	if val.Kind() != reflect.Ptr {
		return nil, fmt.Errorf("progressable must be a pointer type")
	}

	// Get the struct value
	elem := val.Elem()
	if elem.Kind() != reflect.Struct {
		return nil, fmt.Errorf("progressable must point to a struct")
	}

	// Use VisibleFields to find embedded Want field, including nested embeddings
	visibleFields := reflect.VisibleFields(elem.Type())
	for _, fieldType := range visibleFields {
		// Check if this is an embedded Want field
		if fieldType.Anonymous && fieldType.Type.Name() == "Want" {
			// Get the field value by navigating through the struct hierarchy
			fieldVal := elem.FieldByIndex(fieldType.Index)

			// Found the embedded Want field
			if fieldVal.Kind() == reflect.Struct && fieldVal.CanAddr() {
				return fieldVal.Addr().Interface().(*Want), nil
			}
		}
	}

	return nil, fmt.Errorf("could not find embedded Want field in %T", progressable)
}

func SetGlobalChainBuilder(cb *ChainBuilder) {
	globalChainBuilder = cb
}
func GetGlobalChainBuilder() *ChainBuilder {
	return globalChainBuilder
}

// Queue methods for labels

func SetGlobalServerConfig(cfg any) {
	if globalChainBuilder != nil {
		globalChainBuilder.SetServerConfig(cfg)
	}
}

func GetGlobalServerConfig() any {
	if globalChainBuilder != nil {
		return globalChainBuilder.GetServerConfig()
	}
	return nil
}

func (cb *ChainBuilder) SetServerConfig(cfg any) {
	cb.reconcileMutex.Lock()
	defer cb.reconcileMutex.Unlock()
	cb.ServerConfig = cfg
}

func (cb *ChainBuilder) GetServerConfig() any {
	cb.reconcileMutex.RLock()
	defer cb.reconcileMutex.RUnlock()
	return cb.ServerConfig
}

// SetGlobalGoalThinkerUseStub configures whether the goal thinker should use stub mode (skip LLM).
func SetGlobalGoalThinkerUseStub(v bool) {
	if globalChainBuilder != nil {
		globalChainBuilder.reconcileMutex.Lock()
		globalChainBuilder.goalThinkerUseStub = v
		globalChainBuilder.reconcileMutex.Unlock()
	}
}

// GetGlobalGoalThinkerUseStub returns whether the goal thinker stub mode is enabled.
func GetGlobalGoalThinkerUseStub() bool {
	if globalChainBuilder != nil {
		globalChainBuilder.reconcileMutex.RLock()
		defer globalChainBuilder.reconcileMutex.RUnlock()
		return globalChainBuilder.goalThinkerUseStub
	}
	return false
}

// dropTypeLabels lets go of the labels a want carries that are its type's, as
// its type says them: copied onto every want of it once, they are read from
// the type now (Want.LabelOrType). One the want says otherwise stays its own.
func dropTypeLabels(w *Want, typeDef *WantTypeDefinition) {
	if typeDef == nil || len(w.Metadata.Labels) == 0 {
		return
	}
	for k, v := range typeDef.Metadata.Labels {
		if own, ok := w.Metadata.Labels[k]; ok && own == v {
			delete(w.Metadata.Labels, k)
		}
	}
}
