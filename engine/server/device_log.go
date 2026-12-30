package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"sort"
	"strconv"
	"sync"
	"time"

	mywant "mywant/engine/core"
)

// What a device running the robot's model recorded about itself.
//
// The turns (turns.go) say what was asked, which tools ran and what was
// answered; they end where the device takes the answer back. What the device
// did after that — the window it showed, the voice it read out, the intent
// returning — and why it stopped, if it stopped, happens where this server
// cannot see. An iPhone app crashing on the action button left a turn here
// that answered fine and nothing at all about the crash a second later.
//
// So the device keeps its own record and sends it here: every step of a
// question as it happens, and — on the next launch, since a crashing process
// sends nothing — what its previous run wrote to stderr, which is where Swift
// puts "Fatal error: …".

type deviceLogEntry struct {
	At     string `json:"at"`
	Device string `json:"device,omitempty"`
	Event  string `json:"event"`
	Detail string `json:"detail,omitempty"`
	// Received: when this server got it — a previous run's lines arrive late.
	Received string `json:"received,omitempty"`
}

var deviceLogMu sync.Mutex

// The entries are kept in state.db, table device_log, a row each — its id
// the time it was received and its place in the post, so they sort as they
// came — and let go after deviceLogKeep (the hourly batch, stats_batch.go).
// Before, fm-device-log.jsonl (5MB, then .1): its last deviceLogKeep taken
// in once and renamed .imported.
const deviceLogKeep = 7 * 24 * time.Hour

// deviceLogMost: whatever their age, no more entries than this are kept
// (about 4MB at their ~200 bytes; before, the file started over past 5MB) —
// a device telling a great deal in a day does not grow state.db past it.
const deviceLogMost = 20000

const deviceLogIDTime = "20060102T150405.000000000"

var deviceLogTaken sync.Once

func deviceLogTable() (*mywant.KeptTable, error) {
	t, err := mywant.StateTableIn(mywant.MyWantHomeDir(), "device_log")
	if err != nil {
		return nil, err
	}
	deviceLogTaken.Do(func() { takeInDeviceLog(t) })
	return t, nil
}

func deviceLogRows(entries []deviceLogEntry, received time.Time) []mywant.KeptRow {
	rows := make([]mywant.KeptRow, 0, len(entries))
	for i, e := range entries {
		data, _ := json.Marshal(e)
		rows = append(rows, mywant.KeptRow{ID: fmt.Sprintf("%s-%04d", received.UTC().Format(deviceLogIDTime), i), Data: data})
	}
	return rows
}

func takeInDeviceLog(t *mywant.KeptTable) {
	path := thingPath("fm-device-log.jsonl")
	since := time.Now().Add(-deviceLogKeep)
	for _, p := range []string{path + ".1", path} {
		if _, err := os.Stat(p); err != nil {
			continue
		}
		var batch []deviceLogEntry
		var at time.Time
		flush := func() {
			if len(batch) > 0 {
				_ = t.PutMany(deviceLogRows(batch, at))
				batch = nil
			}
		}
		readJSONLines(p, func(e deviceLogEntry) {
			got, err := time.Parse(time.RFC3339, e.Received)
			if err != nil || got.Before(since) {
				return
			}
			if !got.Equal(at) {
				flush()
				at = got
			}
			batch = append(batch, e)
		})
		flush()
		_ = os.Rename(p, p+".imported")
	}
}

// trimDeviceLog lets go of the entries received before deviceLogKeep.
func trimDeviceLog(now time.Time) int {
	t, err := deviceLogTable()
	if err != nil {
		return 0
	}
	cut := now.Add(-deviceLogKeep).UTC().Format(deviceLogIDTime)
	ids := t.IDsWithPrefix("")
	sort.Strings(ids)
	var gone []string
	for i, id := range ids {
		if id < cut || len(ids)-i > deviceLogMost {
			gone = append(gone, id)
		}
	}
	if len(gone) > 0 {
		_ = t.Delete(gone...)
	}
	return len(gone)
}

// POST /api/v1/device-log  {"device": "...", "entries": [{at, event, detail}]}
func (s *Server) handleDeviceLogPost(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Device  string           `json:"device"`
		Entries []deviceLogEntry `json:"entries"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpError(w, "bad request: "+err.Error(), http.StatusBadRequest)
		return
	}
	now := time.Now()
	for i := range req.Entries {
		if req.Entries[i].Device == "" {
			req.Entries[i].Device = req.Device
		}
		req.Entries[i].Received = now.Format(time.RFC3339)
	}
	deviceLogMu.Lock()
	defer deviceLogMu.Unlock()
	t, err := deviceLogTable()
	if err == nil {
		err = t.PutMany(deviceLogRows(req.Entries, now))
	}
	// Past the most by a margin: cut back now, not only on the hour.
	if err == nil && t.Len() > deviceLogMost+deviceLogMost/10 {
		go trimDeviceLog(now)
	}
	if err != nil {
		httpError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	robotWriteJSON(w, map[string]any{"stored": len(req.Entries)})
}

// GET /api/v1/device-log?tail=200 — the last entries, oldest first.
func (s *Server) handleDeviceLogGet(w http.ResponseWriter, r *http.Request) {
	tail := 200
	if n, err := strconv.Atoi(r.URL.Query().Get("tail")); err == nil && n > 0 {
		tail = n
	}
	deviceLogMu.Lock()
	defer deviceLogMu.Unlock()
	entries := []deviceLogEntry{}
	if t, err := deviceLogTable(); err == nil {
		ids := t.IDsWithPrefix("")
		sort.Strings(ids)
		if len(ids) > tail {
			ids = ids[len(ids)-tail:]
		}
		for _, id := range ids {
			if data, ok, err := t.Get(id); err == nil && ok {
				var e deviceLogEntry
				if json.Unmarshal(data, &e) == nil {
					entries = append(entries, e)
				}
			}
		}
	}
	robotWriteJSON(w, map[string]any{"entries": entries})
}
