package mywant

import (
	"bufio"
	"crypto/md5"
	"fmt"
	"io"
	"maps"
	"mywant/engine/safefile"
	"os"
	"path/filepath"
	"time"

	"gopkg.in/yaml.v3"
)

// copyConfigToMemory copies the current config to memory file for watching
func (cb *ChainBuilder) copyConfigToMemory() error {
	if cb.memoryPath == "" {
		return nil
	}
	if cb.memDB != nil {
		// Only the rows of wants gone (a delete) need to go now; the next
		// write of the stats brings every row up to date. Called with
		// reconcileMutex held, so cb.config is read as it is.
		keep := make(map[string]bool, len(cb.config))
		for _, w := range cb.config {
			keep[w.Metadata.ID] = true
		}
		cb.wantsMu.RLock()
		for id := range cb.wants {
			keep[id] = true
		}
		cb.wantsMu.RUnlock()
		return cb.memDB.wants().Keep(keep)
	}

	// Ensure memory directory exists
	memoryDir := filepath.Dir(cb.memoryPath)
	if err := os.MkdirAll(memoryDir, 0755); err != nil {
		return fmt.Errorf("failed to create memory directory: %w", err)
	}

	// Marshal config (YAML, or JSON for a .json memory file — memory_format.go)
	data, err := marshalMemory(cb.config, memoryIsJSON(cb.memoryPath))
	if err != nil {
		return fmt.Errorf("failed to marshal config: %w", err)
	}

	// Write to memory file
	err = safefile.Write(cb.memoryPath, data, 0644)
	if err != nil {
		return fmt.Errorf("failed to write memory file: %w", err)
	}

	return nil
}

// calculateFileHash calculates MD5 hash of a file
func (cb *ChainBuilder) calculateFileHash(filename string) (string, error) {
	file, err := os.Open(filename)
	if err != nil {
		return "", err
	}
	defer file.Close()

	hash := md5.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", err
	}

	return fmt.Sprintf("%x", hash.Sum(nil)), nil
}

// hasConfigFileChanged checks if config file has changed Used in batch mode to detect updates to the original config file
func (cb *ChainBuilder) hasConfigFileChanged() bool {
	if cb.configPath == "" {
		return false
	}

	currentHash, err := cb.calculateFileHash(cb.configPath)
	if err != nil {
		return false
	}

	// Use a separate hash field for config file to avoid collision with memory file hash
	return currentHash != cb.lastConfigFileHash
}

// statsForceWriteInterval bounds how long a change can go unwritten if some
// mutation path forgets to bumpStateEpoch. The epoch guard below is an
// optimisation, not a correctness mechanism, and this is its safety net.
const statsForceWriteInterval = 30 * time.Second

// writeStatsToMemory writes current stats to memory file
func (cb *ChainBuilder) writeStatsToMemory() {
	if cb.memoryPath == "" {
		return
	}

	// Nothing has changed since the last write, so rebuilding every want and
	// marshalling them to YAML would only produce bytes we already wrote. The
	// md5 comparison further down catches this too, but only after paying the
	// full cost — which on a mostly-static world is nearly every tick.
	epoch := currentStateEpoch()
	if epoch == cb.lastStatsEpoch && time.Since(cb.lastStatsWrite) < statsForceWriteInterval {
		return
	}

	// Snapshotted rather than ranged over live: cb.wants is a plain map, mutated
	// under wantsMu by want creation/deletion elsewhere while this runs on its
	// own ticker with no lock of its own — reading it directly here (both the
	// lookup below and the second loop's range) is exactly the shape of
	// "concurrent map read and map write". Held only long enough to copy the
	// map header out; none of the heavier calls below (GetSpec, BuildHistory,
	// GetAllStateDeep) run while it's held, so there's no reentrancy risk with
	// whatever locking those already do internally.
	cb.wantsMu.RLock()
	wantsSnapshot := make(map[string]*runtimeWant, len(cb.wants))
	maps.Copy(wantsSnapshot, cb.wants)
	cb.wantsMu.RUnlock()

	// Same reasoning, for cb.config: UpdateWant replaces a slot (cb.config[i]
	// = wantConfig) under reconcileMutex.Lock() while this reads the slice on
	// its own ticker with no lock — ranging cb.config directly races that
	// replacement. reconcileMutex, not a narrower lock: every other cb.config
	// writer already serializes through it, so this is the one that actually
	// excludes them.
	//
	// Held only long enough to copy the slice header — deliberately not
	// wrapping the loop below, which calls GetAllStateDeep → getParentWant →
	// FindWantByID, and FindWantByID takes reconcileMutex.RLock() itself. Two
	// RLocks on the same goroutine are safe by themselves, but not once a
	// Lock() is queued in between (see sync.RWMutex's own docs, and the
	// warning on FindWantByID above) — held any longer than this copy, that's
	// a deadlock waiting to happen rather than a race.
	cb.reconcileMutex.RLock()
	configSnapshot := append([]*Want(nil), cb.config...)
	cb.reconcileMutex.RUnlock()

	// Written one want at a time: each want's deep copy is built, marshalled
	// and let go before the next, instead of every want's copy held at once
	// for one yaml.Marshal of the list. Each want is a one-item sequence, so
	// the pieces end to end are the same text as the whole list marshalled —
	// state.yaml reads back as before. (The burst that took fly's backend
	// down on 2026-11-01 was mostly yaml.v3's emitter keeping every event of
	// the document; that is fixed in the patched copy, engine/third_party/
	// yaml.v3.) Into a file beside it, renamed over it when the text has
	// changed: whoever reads state.yaml never sees half of one.
	// Into the database (memory_db.go): each want's bytes are its row.
	asDB := cb.memDB != nil
	var entries []KeptRow
	var f *os.File
	var w *bufio.Writer
	tmpPath := cb.memoryPath + ".tmp"
	hash := md5.New()
	if !asDB {
		var err error
		f, err = os.Create(tmpPath)
		if err != nil {
			return
		}
		w = bufio.NewWriter(io.MultiWriter(f, hash))
	}
	written := 0
	// YAML: one-item sequences end to end. JSON: the objects of one array.
	asJSON := asDB || memoryIsJSON(cb.memoryPath)
	put := func(id string, data []byte) {
		if asDB {
			entries = append(entries, KeptRow{ID: id, Data: data})
			written++
			return
		}
		if asJSON {
			if written == 0 {
				w.WriteString("[\n")
			} else {
				w.WriteString(",\n")
			}
		}
		w.Write(data)
		written++
	}
	// Each want's bytes as the last write made them, when nothing they were
	// made from has moved since (memory_cache.go).
	useCache, kept := cb.memCache.begin(time.Now())
	cached := func(id string, key memoryCacheKey) bool {
		if !useCache {
			return false
		}
		data, ok := cb.memCache.get(id, key)
		if ok {
			put(id, data)
			kept[id] = memoryCacheEntry{key: key, data: data}
		}
		return ok
	}
	encode := func(id string, key memoryCacheKey, want *Want) bool {
		data, err := encodeMemoryWant(want, asJSON)
		if err != nil {
			return false
		}
		put(id, data)
		kept[id] = memoryCacheEntry{key: key, data: data}
		return true
	}
	abandon := func() {
		if f != nil {
			f.Close()
			os.Remove(tmpPath)
		}
	}

	// First, add all wants from config and update with current stats
	// Deduplicate by ID to prevent state.yaml bloat from accumulated duplicates
	seenIDs := make(map[string]bool)
	configWantMap := make(map[string]bool)
	for _, want := range configSnapshot {
		if seenIDs[want.Metadata.ID] {
			continue // Skip duplicate entries
		}
		seenIDs[want.Metadata.ID] = true
		configWantMap[want.Metadata.Name] = true
		runtimeWant, exists := wantsSnapshot[want.Metadata.ID]
		var running *Want
		if exists {
			running = runtimeWant.want
		}
		key := memoryKeyOf(want, running, asJSON)
		if cached(want.Metadata.ID, key) {
			continue
		}
		if exists {
			// Update with runtime data including spec using
			want.Spec = *runtimeWant.want.GetSpec() // Preserve using from runtime spec
			// Stats field removed - data now in State
			want.Status = runtimeWant.want.Status
			// GetMetadata(), not a raw field read: UpdateWant replaces the whole
			// Metadata struct under metadataMutex, and an unlocked read racing
			// that write is the same class of bug GetSpec() above already avoids.
			want.Metadata.OrderKey = runtimeWant.want.GetMetadata().OrderKey // Sync order key
			// And its labels: a label added or removed through the queue
			// (QueueWantAddLabel — a want's art, a constellation's colour) is
			// applied to the live want only, and without this the configured
			// copy written here kept the old ones, so a restart undid it.
			// GetLabels copies under the metadata lock.
			want.Metadata.Labels = runtimeWant.want.GetLabels()

			// Deep copy: this snapshot is about to be marshalled, and a
			// shallow one shares its nested maps with the live want — see
			// GetAllStateDeep.
			stateCopy := runtimeWant.want.GetAllStateDeep()
			want.storeStateMulti(stateCopy)
			want.History = runtimeWant.want.BuildHistory()  // Include history in stats writes
			want.ResultHistory = want.History.ResultHistory // ...and persist the answers (result_history.go)
		}
		if !encode(want.Metadata.ID, key, want) {
			abandon()
			return
		}
	}

	// Then, add any runtime wants that might not be in config (e.g., dynamically created and completed)
	for _, runtimeWant := range wantsSnapshot {
		wantName := runtimeWant.want.GetMetadata().Name // see the OrderKey comment above
		if !configWantMap[wantName] {
			// This want exists in runtime but not in config - include it
			id := runtimeWant.want.Metadata.ID
			key := memoryKeyOf(nil, runtimeWant.want, asJSON)
			if cached(id, key) {
				continue
			}

			// Deep copy — same reason as above.
			stateCopy := runtimeWant.want.GetAllStateDeep()

			wantConfig := &Want{
				Metadata: runtimeWant.GetMetadata(),
				Spec:     *runtimeWant.GetSpec(),
				// Stats field removed - data now in State
				Status:  runtimeWant.want.Status,
				History: runtimeWant.want.BuildHistory(), // Include history in stats writes
			}
			wantConfig.ResultHistory = wantConfig.History.ResultHistory // see above
			wantConfig.storeStateMulti(stateCopy)
			if !encode(id, key, wantConfig) {
				abandon()
				return
			}
		}
	}
	if asDB {
		if err := cb.memDB.wants().Sync(entries); err != nil {
			ErrorLog("[MEMORY-DB] writing the wants: %v", err)
			return // the cache is not taken: everything is made again next time
		}
		cb.memCache.finish(kept)
		cb.lastStatsEpoch = epoch
		cb.lastStatsWrite = time.Now()
		return
	}
	if written == 0 {
		w.WriteString("[]\n") // an empty list, in YAML and JSON alike
	} else if asJSON {
		w.WriteString("\n]\n")
	}
	if err := w.Flush(); err != nil {
		abandon()
		return
	}

	cb.memCache.finish(kept)

	// Calculate hash of stats data for change detection
	statsHash := fmt.Sprintf("%x", hash.Sum(nil))

	// Record the epoch on both paths — a change that produced identical bytes
	// (a value written back to itself) must not make us rebuild next tick too.
	cb.lastStatsEpoch = epoch
	cb.lastStatsWrite = time.Now()

	// Skip write if stats haven't changed
	if statsHash == cb.lastStatsHash {
		abandon()
		return
	}
	if err := f.Close(); err != nil {
		os.Remove(tmpPath)
		return
	}
	if err := os.Rename(tmpPath, cb.memoryPath); err != nil {
		os.Remove(tmpPath)
		return
	}

	// Update stats hash and config hash to prevent stats updates from triggering reconciliation.
	// The file is exactly what was hashed, so its hash is the same.
	cb.lastStatsHash = statsHash
	cb.lastConfigHash = statsHash
}

// GetAllWantStates returns a map of all current want objects across all executions.
// Uses wantsMu (not reconcileMutex) so Progress() goroutines are not blocked for
// the entire duration of reconcileWants().
func (cb *ChainBuilder) GetAllWantStates() map[string]*Want {
	cb.wantsMu.RLock()
	defer cb.wantsMu.RUnlock()

	// Returns map keyed by want ID (same key as cb.wants)
	states := make(map[string]*Want)
	for wantID, want := range cb.wants {
		states[wantID] = want.want
	}
	return states
}

// dumpWantMemoryToYAML is disabled — memory-*.yaml dumps are no longer written.
func (cb *ChainBuilder) dumpWantMemoryToYAML() error {
	return nil
}

func (cb *ChainBuilder) dumpWantMemoryToYAML_disabled() error {
	timestamp := time.Now().Format("20060102-150405")

	// Use memory directory if available
	var filename string
	if cb.memoryPath != "" {
		memoryDir := filepath.Dir(cb.memoryPath)
		filename = filepath.Join(memoryDir, fmt.Sprintf("memory-%s.yaml", timestamp))
	} else {
		// Fallback to current directory with memory subdirectory Try to find the memory directory - check both "memory" and "../memory"
		memoryDir := "memory"
		if _, err := os.Stat(memoryDir); os.IsNotExist(err) {
			memoryDir = "../memory"
		}
		if err := os.MkdirAll(memoryDir, 0755); err != nil {
			return fmt.Errorf("failed to create memory directory: %w", err)
		}
		filename = filepath.Join(memoryDir, fmt.Sprintf("memory-%s.yaml", timestamp))
	}

	// Note: Caller must hold reconcileMutex lock for safe concurrent access Convert want map to slice to match config format, preserving runtime spec
	wants := make([]*Want, 0, len(cb.wants))
	for _, runtimeWant := range cb.wants {
		// Use GetAllState() which safely handles mutex locking internally
		stateCopy := runtimeWant.want.GetAllState()

		// Use runtime spec to preserve using, but want state for stats/status
		want := &Want{
			Metadata: runtimeWant.GetMetadata(),
			Spec:     *runtimeWant.GetSpec(), // This preserves using
			// Stats field removed - data now in State
			Status:  runtimeWant.want.Status,
			History: runtimeWant.want.BuildHistory(), // Include history in memory dump
		}
		want.storeStateMulti(stateCopy)

		wants = append(wants, want)
	}

	// Prepare memory dump structure
	memoryDump := WantMemoryDump{
		Timestamp:   time.Now().Format(time.RFC3339),
		ExecutionID: fmt.Sprintf("exec-%s", timestamp),
		Wants:       wants,
	}

	// Marshal to YAML
	data, err := yaml.Marshal(memoryDump)
	if err != nil {
		return fmt.Errorf("failed to marshal want memory to YAML: %w", err)
	}

	// Write to file with explicit sync
	err = os.WriteFile(filename, data, 0644)
	if err != nil {
		return fmt.Errorf("failed to write memory dump to file %s: %w", filename, err)
	}

	// Ensure file is written to disk by opening and syncing
	file, err := os.OpenFile(filename, os.O_WRONLY, 0644)
	if err == nil {
		file.Sync()
		file.Close()
	}

	// Also create a copy as memory-0000-latest.yaml for easy access
	var latestFilename string
	if cb.memoryPath != "" {
		memoryDir := filepath.Dir(cb.memoryPath)
		latestFilename = filepath.Join(memoryDir, "memory-0000-latest.yaml")
	} else {
		// Use the same memoryDir logic as above
		memoryDir := "memory"
		if _, err := os.Stat(memoryDir); os.IsNotExist(err) {
			memoryDir = "../memory"
		}
		latestFilename = filepath.Join(memoryDir, "memory-0000-latest.yaml")
	}

	// Copy the data to the latest file
	err = os.WriteFile(latestFilename, data, 0644)
	if err == nil {
		// Sync the latest file too
		latestFile, err := os.OpenFile(latestFilename, os.O_WRONLY, 0644)
		if err == nil {
			latestFile.Sync()
			latestFile.Close()
		}
	}

	return nil
}
