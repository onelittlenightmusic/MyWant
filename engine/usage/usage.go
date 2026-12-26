// Package usage counts how often each way into the server is taken — every
// API route, and the ways a request to the robot is worked out — so that what
// nobody uses can be found and taken out. A name and its counts, nothing of
// who asked or what: a route is its template (/wants/{id}), never the path
// that was asked for.
package usage

import (
	"encoding/json"
	"log"
	"os"
	"sync"
	"time"

	"mywant/engine/safefile"
)

// Count is one name's uses.
type Count struct {
	// Uses from outside, and Internal ones: the server asking itself.
	Uses     int    `json:"uses"`
	Internal int    `json:"internal,omitempty"`
	Last     string `json:"last,omitempty"` // the day of the last one, either kind
}

// Log is what has been counted since a day.
type Log struct {
	Since  string           `json:"since"`
	Counts map[string]Count `json:"counts"`
}

var (
	mu    sync.Mutex
	kept  = Log{Since: today(), Counts: map[string]Count{}}
	dirty bool
)

func today() string { return time.Now().Format(time.DateOnly) }

// Note counts one use of name; internal when the server asked itself.
func Note(name string, internal bool) {
	mu.Lock()
	defer mu.Unlock()
	c := kept.Counts[name]
	if internal {
		c.Internal++
	} else {
		c.Uses++
	}
	c.Last = today()
	kept.Counts[name] = c
	dirty = true
}

// All is a copy of what has been counted.
func All() Log {
	mu.Lock()
	defer mu.Unlock()
	out := Log{Since: kept.Since, Counts: make(map[string]Count, len(kept.Counts))}
	for k, v := range kept.Counts {
		out.Counts[k] = v
	}
	return out
}

// Keep goes on from the counts at path, and writes them there every minute
// they have changed. Until it is called nothing is read or written.
func Keep(path string) {
	open(path)
	go func() {
		for range time.Tick(time.Minute) {
			if err := save(path); err != nil {
				log.Printf("[usage] %v", err)
			}
		}
	}()
}

// open adds the counts at path to those made so far.
func open(path string) {
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var was Log
	if err := json.Unmarshal(data, &was); err != nil {
		log.Printf("[usage] %s does not read (%v); counting from now", path, err)
		return
	}
	mu.Lock()
	defer mu.Unlock()
	if was.Since != "" {
		kept.Since = was.Since
	}
	for name, w := range was.Counts {
		c := kept.Counts[name]
		c.Uses += w.Uses
		c.Internal += w.Internal
		c.Last = max(c.Last, w.Last)
		kept.Counts[name] = c
	}
}

func save(path string) error {
	mu.Lock()
	changed := dirty
	dirty = false
	mu.Unlock()
	if !changed {
		return nil
	}
	return safefile.WriteJSON(path, All())
}
