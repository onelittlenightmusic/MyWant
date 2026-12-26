package server

// murmur_measures.go — what became of each murmur, to tell whether murmurs
// are of use: said, shown (its "♪" in view on the board, or a device's
// notification), read (when and how), rated. Ids and times only: none of its
// words.
//
//	POST /api/v1/notices/shown {"where": "board" | "device", "wants"?: [id…], "ids"?: [id…]}
//	  → {shown: n}   wants: their unread murmurs; the first of each place is kept
//	GET  /api/v1/murmurs/measures[?since=RFC3339|duration (default 720h)]
//	  → {since, measures: [{id, wantId, wantType, at, timings, pushed, shown, reads, rating}]}, oldest first
//
// Kept in ~/.mywant/notice-shown.jsonl. What the person did next is their
// story's (GET /characters/{id}/story).

import (
	"encoding/json"
	"net/http"
	"sort"
	"sync"
	"time"
)

const (
	shownOnBoard  = "board"
	shownOnDevice = "device"
	// shownMost is how many ids or wants one post may name.
	shownMost = 500
	// measuresSince is how far back the measures go when not said.
	measuresSince = 30 * 24 * time.Hour
)

func noticeShownFile() string { return initiativeHomeFile("notice-shown.jsonl") }

// noticeShown is a murmur first shown somewhere.
type noticeShown struct {
	ID    string `json:"id"`
	At    string `json:"at"`
	Where string `json:"where"`
}

// shownOnce is what is kept already, by the file it is kept in, so that a
// murmur shown on every page and at every look is one line a place.
var shownOnce struct {
	sync.Mutex
	file string
	had  map[string]bool
}

// noteNoticesShown keeps those of the ids not shown there before: how many.
func noteNoticesShown(ids []string, where string, now time.Time) int {
	shownOnce.Lock()
	defer shownOnce.Unlock()
	file := noticeShownFile()
	if shownOnce.file != file {
		shownOnce.file, shownOnce.had = file, map[string]bool{}
		readJSONLines(file, func(x noticeShown) { shownOnce.had[x.Where+" "+x.ID] = true })
	}
	n := 0
	for _, id := range ids {
		key := where + " " + id
		if id == "" || shownOnce.had[key] {
			continue
		}
		if appendJSONLine(file, noticeShown{ID: id, At: now.Format(time.RFC3339), Where: where}) != nil {
			continue
		}
		shownOnce.had[key] = true
		n++
	}
	return n
}

// postNoticesShown handles POST /api/v1/notices/shown.
func (s *Server) postNoticesShown(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Where string   `json:"where"`
		Wants []string `json:"wants"`
		IDs   []string `json:"ids"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil ||
		(body.Where != shownOnBoard && body.Where != shownOnDevice) ||
		len(body.Wants) > shownMost || len(body.IDs) > shownMost {
		httpError(w, `want {"where": "board" | "device", "wants": [id…] or "ids": [id…]}`, http.StatusBadRequest)
		return
	}
	// Only what was said: an id made up is not kept.
	var ids []string
	for _, id := range body.IDs {
		if s.notifications.Has(id) {
			ids = append(ids, id)
		} else if _, ok := findNotice(id); ok {
			ids = append(ids, id)
		}
	}
	if len(body.Wants) > 0 {
		ids = append(ids, s.notifications.UnreadIDs(body.Wants)...)
	}
	s.JSONResponse(w, http.StatusOK, map[string]any{"shown": noteNoticesShown(ids, body.Where, time.Now())})
}

// murmurMeasure is one murmur and what became of it.
type murmurMeasure struct {
	ID       string   `json:"id"`
	WantID   string   `json:"wantId"`
	WantType string   `json:"wantType,omitempty"`
	At       string   `json:"at"`
	Timings  []string `json:"timings,omitempty"`
	// Pushed: told to the devices too.
	Pushed bool `json:"pushed,omitempty"`
	// Heard is how many wants heard it.
	Heard int `json:"heard,omitempty"`
	// Shown is when it was first shown, by where (board | device).
	Shown map[string]string `json:"shown,omitempty"`
	// Reads is when it was first read each way (opened, near, dismissed…).
	Reads  map[string]string `json:"reads,omitempty"`
	Rating string            `json:"rating,omitempty"`
}

// murmurMeasures are the wants' murmurs at their timings, and the notices of
// wants, since then — a murmur and its notice are one, by their id.
func murmurMeasures(since time.Time) []*murmurMeasure {
	by := map[string]*murmurMeasure{}
	recent := func(at string) bool {
		t, err := time.Parse(time.RFC3339, at)
		return err == nil && !t.Before(since)
	}
	murmursMu.Lock()
	loadMurmursLocked()
	for _, m := range murmurs {
		if m.Metadata.Labels["reason"] != "timing" || !recent(m.Metadata.At) {
			continue
		}
		x := &murmurMeasure{ID: m.Metadata.ID, WantID: m.Spec.From.ID, WantType: m.Spec.From.Type,
			At: m.Metadata.At, Timings: m.Spec.Timings}
		if m.Status != nil {
			x.Heard = len(m.Status.HeardBy)
		}
		by[x.ID] = x
	}
	murmursMu.Unlock()

	noticesMu.Lock()
	defer noticesMu.Unlock()
	readJSONLines(noticesFile(), func(n noticeRecord) {
		if n.WantID == "" || n.Character != "" || !recent(n.At) {
			return
		}
		// An offer to who stands on it is no murmur (want_suggest.go).
		if why := n.Labels["reason"]; why != "" && why != "timing" {
			return
		}
		x := by[n.ID]
		if x == nil {
			x = &murmurMeasure{ID: n.ID, WantID: n.WantID, WantType: n.WantType, At: n.At, Timings: n.Timings}
			by[n.ID] = x
		}
		x.Pushed = true
	})
	first := func(m *map[string]string, key, at string) {
		if *m == nil {
			*m = map[string]string{}
		}
		if _, had := (*m)[key]; !had {
			(*m)[key] = at
		}
	}
	readJSONLines(noticeReadsFile(), func(r noticeRead) {
		if x := by[r.ID]; x != nil {
			first(&x.Reads, r.By, r.At)
		}
	})
	readJSONLines(noticeShownFile(), func(v noticeShown) {
		if x := by[v.ID]; x != nil {
			first(&x.Shown, v.Where, v.At)
		}
	})
	readJSONLines(noticeRatingsFile(), func(r noticeRating) {
		if x := by[r.ID]; x != nil {
			x.Rating = r.Rating
			if r.Rating == "none" {
				x.Rating = ""
			}
		}
	})
	out := make([]*murmurMeasure, 0, len(by))
	for _, x := range by {
		out = append(out, x)
	}
	sort.Slice(out, func(i, j int) bool {
		a, _ := time.Parse(time.RFC3339, out[i].At)
		b, _ := time.Parse(time.RFC3339, out[j].At)
		if a.Equal(b) {
			return out[i].ID < out[j].ID
		}
		return a.Before(b)
	})
	return out
}

// listMurmurMeasures handles GET /api/v1/murmurs/measures.
func (s *Server) listMurmurMeasures(w http.ResponseWriter, r *http.Request) {
	now := time.Now()
	since, ok := storyTime(r.URL.Query().Get("since"), now, now.Add(-measuresSince))
	if !ok {
		httpError(w, "since: RFC 3339 or a duration (720h)", http.StatusBadRequest)
		return
	}
	s.JSONResponse(w, http.StatusOK, map[string]any{"since": since.Format(time.RFC3339), "measures": murmurMeasures(since)})
}
