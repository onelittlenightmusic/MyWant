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
// Kept on the notice's row (once ~/.mywant/notice-shown.jsonl), and in the
// story of whoever saw it (notice.shown). What the person did next is their
// story's (GET /characters/{id}/story).

import (
	"encoding/json"
	"net/http"
	"os"
	"sort"
	"sync"
	"time"

	ws "github.com/onelittlenightmusic/want-spec"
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

// noteNoticesShown keeps those of the ids not shown there before, on their
// rows (NotificationEntry.Shown), and tells each in the story of whoever saw
// it (notice.shown, counted each hour: stats_batch.go): how many.
func noteNoticesShown(ids []string, where, character string, now time.Time) int {
	takeInShownFile()
	if character == "" {
		character = newestCursorCharacter() // the one at the board
	}
	if character == "" {
		character = storyUnknown
	}
	shown := noticeStore().NoteShown(ids, where, now.Format(time.RFC3339))
	for _, e := range shown {
		n := e.noticeRecord()
		story.add(ws.StoryEvent{At: now.Format(time.RFC3339), Character: character, Kind: storyKindNoticeShown, Ref: e.ID,
			Detail: map[string]string{"where": where, "want": n.WantID, "want_type": n.WantType}})
	}
	return len(shown)
}

const storyKindNoticeShown = "notice.shown"

var shownTakenIn sync.Once

// takeInShownFile puts notice-shown.jsonl, of before, onto the rows, once,
// and renames it .imported.
func takeInShownFile() {
	shownTakenIn.Do(func() {
		file := noticeShownFile()
		if _, err := os.Stat(file); err != nil {
			return
		}
		byPlace := map[string]map[string][]string{} // where → at → ids
		readJSONLines(file, func(x noticeShown) {
			if byPlace[x.Where] == nil {
				byPlace[x.Where] = map[string][]string{}
			}
			byPlace[x.Where][x.At] = append(byPlace[x.Where][x.At], x.ID)
		})
		for where, ats := range byPlace {
			for at, ids := range ats {
				noticeStore().NoteShown(ids, where, at)
			}
		}
		_ = os.Rename(file, file+".imported")
	})
}

// postNoticesShown handles POST /api/v1/notices/shown.
func (s *Server) postNoticesShown(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Character string   `json:"character"`
		Where     string   `json:"where"`
		Wants     []string `json:"wants"`
		IDs       []string `json:"ids"`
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
	s.JSONResponse(w, http.StatusOK, map[string]any{"shown": noteNoticesShown(ids, body.Where, body.Character, time.Now())})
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

	first := func(m *map[string]string, key, at string) {
		if *m == nil {
			*m = map[string]string{}
		}
		if _, had := (*m)[key]; !had {
			(*m)[key] = at
		}
	}
	rows := noticeStore().allRows()
	for _, e := range rows {
		n := e.noticeRecord()
		if e.Notice == nil || n.WantID == "" || n.Character != "" || !recent(n.At) {
			continue
		}
		// An offer to who stands on it is no murmur (want_suggest.go).
		if why := n.Labels["reason"]; why != "" && why != "timing" {
			continue
		}
		x := by[n.ID]
		if x == nil {
			x = &murmurMeasure{ID: n.ID, WantID: n.WantID, WantType: n.WantType, At: n.At, Timings: n.Timings}
			by[n.ID] = x
		}
		x.Pushed = true
	}
	for _, e := range rows {
		x := by[e.ID]
		if x == nil {
			continue
		}
		for way, at := range e.Reads {
			first(&x.Reads, way, at)
		}
		for where, at := range e.Shown {
			first(&x.Shown, where, at)
		}
		if f := e.Notice; f != nil && f.Rating != "none" {
			x.Rating = f.Rating
		}
	}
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
