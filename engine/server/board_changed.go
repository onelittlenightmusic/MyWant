package server

import (
	"encoding/json"
	mywant "mywant/engine/core"

	want_spec "github.com/onelittlenightmusic/want-spec"

	"sort"
	"sync"
	"time"
)

// What changed on the board, said once: one event, `board_changed`, for the
// wants and the things alike.
//
// There used to be two, `want_changed` (ids of wants created, updated,
// deleted) and `thing_changed` (a thing added, labelled, pinned, moved to
// rest), each answered on its own by whoever listened — and a thing a want
// names changes with the want (the board draws who uses it), which neither
// event said: the board re-read every thing whenever any want changed, just
// in case. Now a change says both halves:
//
//	{"wants": [...], "things": [...]}   or   {"all": true}
//
// and a want's change carries the things it names — before and after, so a
// thing it stopped naming is told too. Changes arriving close together are
// one event (boardChangeWindow), so a burst — a cluster dragged, a share of
// ten photos — is read once.
//
// `all` is a change no list can say: a world opened, every thing replaced.

// boardChangeWindow is how long changes gather before they are sent.
const boardChangeWindow = 150 * time.Millisecond

type boardChange struct {
	Wants  []string `json:"wants,omitempty"`
	Things []string `json:"things,omitempty"`
	All    bool     `json:"all,omitempty"`
	// Data is the changed wants themselves, as the board reads one
	// (GET /wants/{id}?history=results — its answers, not every history),
	// each with its hash: a page or an app keeps them as they come, with no
	// read of its own after the event. Not every want: one hidden from the
	// board, one gone, and any past boardChangeDataMax (the rest are read as
	// before, by id).
	Data []wantAPIResponse `json:"data,omitempty"`
	// Hashes is each of Data's wants by the hash the want list's hashes give
	// it (GET /wants/hashes) — what a poll compares — where Data's own hash
	// is its body's (a single want's ETag, its correlations folded in).
	Hashes map[string]string `json:"hashes,omitempty"`
}

// boardChangeDataMax bounds what one event carries of the wants themselves:
// so many wants, so many bytes (roughly — their answers are most of it).
const (
	boardChangeDataMax      = 40
	boardChangeDataMaxBytes = 512 << 10
)

// boardChangeData is the changed wants as the board reads them, up to the
// bounds.
func (s *Server) boardChangeData(ids []string) ([]wantAPIResponse, map[string]string) {
	if s == nil || s.globalBuilder == nil {
		return nil, nil
	}
	var out []wantAPIResponse
	hashes := map[string]string{}
	size := 0
	for _, id := range ids {
		if len(out) >= boardChangeDataMax || size >= boardChangeDataMaxBytes {
			break
		}
		want, _, found := s.globalBuilder.FindWantByID(id)
		if !found || shouldHideSystemWant(want, false) {
			continue
		}
		resp := s.buildWantAPIResponse(want, false)
		// A want handed alone, as GET /wants/{id} hands it: its apiVersion
		// and kind said. An app keeps it as that read's answer (NativeStore),
		// and a page reading it without them took it for the old shape — a
		// card with no results ("検索中…") on the Mac app (2026-12-07).
		resp.APIVersion, resp.Kind = want_spec.ResourceAPIVersion, want_spec.WantKind
		resp.keepHistory(historyResults)
		if b, err := json.Marshal(resp); err == nil {
			if size+len(b) > boardChangeDataMaxBytes {
				continue
			}
			size += len(b)
		}
		out = append(out, resp)
		hashes[id] = mywant.CalculateWantHash(want)
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, hashes
}

type boardChangeHub struct {
	mu     sync.Mutex
	server *Server
	wants  map[string]bool
	things map[string]bool
	all    bool
	timer  *time.Timer
	// The things each want named when it was last told, so a want that
	// stops naming a thing tells that thing too.
	named map[string][]string
	// Each want's hash when it was last told (mywant.CalculateWantHash —
	// without its volatile fields, without when an answer was last seen
	// again): a want said to have changed that hashes the same is not told.
	told map[string]string
}

var boardChanges = &boardChangeHub{}

// attachBoardChanges gives the hub the server it reads usage from.
func (s *Server) attachBoardChanges() {
	boardChanges.mu.Lock()
	boardChanges.server = s
	boardChanges.mu.Unlock()
	// A want's answers changed — its cards' pages, its balls: the want changed.
	mywant.OnResultHistoryChanged = func(w *mywant.Want) { boardWantsChanged(w.GetMetadata().ID) }
	// Any want changing — from a handler or from inside the engine (see
	// mywant.OnWantChanged): the want changed.
	mywant.OnWantChanged = func(id string) { boardWantsChanged(id) }
}

// boardWantsChanged says these wants changed (created, updated, deleted).
func boardWantsChanged(ids ...string) { boardChanges.add(ids, nil, false) }

// boardThingsChanged says these things changed.
func boardThingsChanged(ids ...string) { boardChanges.add(nil, ids, false) }

// boardAllChanged says everything may have changed (a world opened).
func boardAllChanged() { boardChanges.add(nil, nil, true) }

func (h *boardChangeHub) add(wants, things []string, all bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.wants == nil {
		h.wants, h.things = map[string]bool{}, map[string]bool{}
	}
	for _, id := range wants {
		if id != "" {
			h.wants[id] = true
		}
	}
	for _, id := range things {
		if id != "" {
			h.things[id] = true
		}
	}
	h.all = h.all || all
	if h.timer == nil {
		h.timer = time.AfterFunc(boardChangeWindow, h.flush)
	}
}

func (h *boardChangeHub) flush() {
	h.mu.Lock()
	wants, things, all, s := h.wants, h.things, h.all, h.server
	h.wants, h.things, h.all, h.timer = map[string]bool{}, map[string]bool{}, false, nil
	h.mu.Unlock()

	// The things the changed wants name, now and before.
	if len(wants) > 0 && s != nil && !all {
		now := s.thingsNamedByWants(wants)
		h.mu.Lock()
		if h.named == nil {
			h.named = map[string][]string{}
		}
		for w := range wants {
			for _, t := range h.named[w] {
				things[t] = true
			}
			for _, t := range now[w] {
				things[t] = true
			}
			if len(now[w]) > 0 {
				h.named[w] = now[w]
			} else {
				delete(h.named, w)
			}
		}
		h.mu.Unlock()
	}

	// A photo joined to an answer, or given its words, is read into fields
	// (photo_fields.go) — in the background, when this server can.
	if s != nil && (len(things) > 0 || all) {
		s.readPhotoFieldsSoon()
	}

	// Only the wants that changed as a page sees them. A want is said to
	// have changed by every write to it, and most writes on a board left
	// alone change nothing shown: a poll's own timestamp, an answer found
	// again, an agent's bookkeeping. Told anyway, every page read the board's
	// labels and hashes again for each — a phone showing one board ran four
	// pages doing it thirty-six times a minute (2026-12-05).
	if !all && s != nil {
		wants = s.boardWantsReallyChanged(h, wants)
	}

	change := boardChange{Wants: boardSortedIDs(wants), Things: boardSortedIDs(things), All: all}
	if !change.All && len(change.Wants) == 0 && len(change.Things) == 0 {
		return
	}
	if !change.All {
		change.Data, change.Hashes = s.boardChangeData(change.Wants)
	}
	broadcastSSE("board_changed", change)
	if s != nil && (all || len(wants) > 0) {
		s.tellRobotChat(wants, all)
	}
}

// boardWantsReallyChanged is those of `wants` whose hash is not what it was
// when last told (or which are new, or gone), and keeps each one's hash.
func (s *Server) boardWantsReallyChanged(h *boardChangeHub, wants map[string]bool) map[string]bool {
	if s.globalBuilder == nil {
		return wants
	}
	// Each want's hash first, with the hub let go: the builder's lock is
	// taken here, and its reconcile — holding it — adds to the hub (a want's
	// status set), so taking the builder's under the hub's waits for ever
	// (2026-12-06: every want read hung).
	hashes := map[string]string{} // "" — gone
	for id := range wants {
		if want, _, found := s.globalBuilder.FindWantByID(id); found {
			hashes[id] = mywant.CalculateWantHash(want)
		} else {
			hashes[id] = ""
		}
	}
	out := map[string]bool{}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.told == nil {
		h.told = map[string]string{}
	}
	for id, hash := range hashes {
		if hash == "" {
			delete(h.told, id)
			out[id] = true
			continue
		}
		if h.told[id] == hash {
			continue
		}
		h.told[id] = hash
		out[id] = true
	}
	return out
}

// thingsNamedBy is, for each of these wants, the ids of the things it names —
// from the same derivation the board's roads are drawn from (deriveThingUsage).
func (s *Server) thingsNamedByWants(wants map[string]bool) map[string][]string {
	out := map[string][]string{}
	if s.thingStore == nil {
		return out
	}
	idOf := map[string]string{}
	for _, e := range s.thingStore.Entries() {
		idOf[e.Catalog+"::"+e.Value] = e.ID
	}
	for _, u := range s.deriveThingUsage() {
		id := idOf[u.Catalog+"::"+u.Value]
		if id == "" {
			id = u.ID
		}
		for _, w := range u.WantIDs {
			if wants[w] {
				out[w] = append(out[w], id)
			}
		}
	}
	return out
}

func boardSortedIDs(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
