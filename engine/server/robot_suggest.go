package server

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	mywant "mywant/engine/core"
)

// What the robot would offer now, as pills in its chat when the chat is
// opened — the browser's, the phone's, the Mac's alike:
//
//	GET  /api/v1/robot/suggestions[?fresh=1][&max=6] → {suggestions: [{id, pill, ask, p}], by}
//	POST /api/v1/robot/suggestions/{id}   → {pill}: the pill pressed, noted
//
// A pill pressed is said in the chat as its words, as if typed: the client
// sends them as any question, and the robot's chat does the rest as it does
// for anything asked — the plan, what is done, the answer in its words, the
// wants it is about as cards. Nothing here does it.
//
// The candidates are the offers' own with no news to follow: what the
// person's story with the wants gives (robot_bond_offer.go) and the way to
// where the person goes (offerHomes) — those the wants let the robot do
// (gateOffers) — chosen and worded by its model through the one interface
// every offer has (offer_model.go: trigger chat_open), up to suggestMaxAll.
//
// A pill pressed is a yes to it and a no to the others shown with it, kept as
// the offer's replies are (robot-initiative-labels.jsonl). A pill not pressed
// teaches nothing: the chat may have been opened for something else.

const (
	suggestEvent = "出来事: ロボットとの会話を開いた。"
	suggestMax   = 3 // the chat's pills; asked for more with ?max= (the widget's cards)
	// suggestMaxAll is the most worked out, and shown on any one ask.
	suggestMaxAll = 6
	// suggestFresh is how long the pills worked out stand for the same
	// situation: a chat opened and closed again is not asked of its model twice.
	suggestFresh = 2 * time.Minute
	// suggestKept is how long a pill shown can still be pressed: a widget
	// shows what it fetched a while ago (mywant-ios MyWantWidgets).
	suggestKept = time.Hour
)

type robotSuggestion struct {
	ID   string  `json:"id"`
	Pill string  `json:"pill"`
	Ask  string  `json:"ask"`
	P    float64 `json:"p,omitempty"`
	// The want it is about (none when it makes one) and its type: a client
	// draws the pill as it draws that want, its icon and colour.
	WantID string `json:"wantId,omitempty"`
	Type   string `json:"type,omitempty"`
}

type robotSuggestionsView struct {
	Suggestions []robotSuggestion `json:"suggestions"`
	By          string            `json:"by,omitempty"` // laya | rules
	// Wants: the wants worth a look now, each with its latest answer in a
	// line — beside the pills where there is room (the widget's large size).
	Wants []suggestWant `json:"wants"`
}

// suggestWant is a want worth a look now, and what it last found.
type suggestWant struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Type string `json:"type"`
	Say  string `json:"say"`
	At   string `json:"at,omitempty"` // when it found it (RFC 3339)
}

// suggestWantsMax is how many wants are offered beside the pills.
const suggestWantsMax = 4

type shownSuggestion struct {
	robotSuggestion
	cand  offerCandidate
	batch string // the pills worked out together
	at    time.Time
	// served: shown to someone (within an ask's max) — only those are a no
	// when another of the batch is pressed.
	served bool
}

// suggestCache is one speaker's pills: the robot's, or a character's (its
// chat opened — each character offers in its own chat, worded by its mind).
type suggestCache struct {
	state string // the situation they were worked out for
	at    time.Time
	by    string
	shown []shownSuggestion
	// kept: every pill shown in the last suggestKept, which can still be
	// pressed.
	kept []shownSuggestion
}

// suggests is every speaker's pills, by character id (the robot's too).
var suggests struct {
	sync.Mutex
	by map[string]*suggestCache
}

// suggestsOf is speaker's pills; called with suggests held.
func suggestsOf(speaker string) *suggestCache {
	if suggests.by == nil {
		suggests.by = map[string]*suggestCache{}
	}
	c := suggests.by[speaker]
	if c == nil {
		c = &suggestCache{}
		suggests.by[speaker] = c
	}
	return c
}

// suggestBase is the situation as the speaker's model reads it, before the
// candidate: whose chat was opened, the time, where the person is.
func (s *Server) suggestBase(speaker string, now time.Time) string {
	px, py, ok := 0, 0, false
	if s.globalBuilder != nil {
		px, py, ok = resolveCanvasNear(canvasNearCursor, s.globalBuilder.GetWants())
	}
	tiles, _ := s.robotTiles()
	event := suggestEvent
	if speaker != robotCharacterID {
		name := speaker
		if c, ok := mywant.GetCharacter(speaker); ok && c.Name != "" {
			name = c.Name
		}
		event = fmt.Sprintf("出来事: %sとの会話を開いた。", name)
	}
	return event + offerNow(now) + offerWhere(px, py, ok, tiles)
}

// suggestCandidates: what their story with the wants gives (robot_bond_offer.go:
// what comes next after the want they were on, what they ask often now,
// what they asked again, what the robot heard for them), and the way to
// where the person goes — not any want busy lately.
func (s *Server) suggestCandidates(speaker string, now time.Time) []offerCandidate {
	who := newestCursorCharacter()
	return withHomes(s.bondOffers(who, speaker, "", "", now), s.offerHomes(who, now))
}

// robotSuggestionsNow is the robot's pills (GET /api/v1/robot/suggestions):
// suggestionsNow with the robot speaking.
func (s *Server) robotSuggestionsNow(fresh bool, max int) robotSuggestionsView {
	return s.suggestionsNow(robotCharacterID, fresh, max)
}

// suggestionsNow is speaker's pills for now — the robot's or any character's
// with a mind, the same candidates (their bonds with the person, where the
// person goes), worded by the speaker's model — worked out again only when
// the situation has changed or they are stale, or when asked afresh (a ↻).
func (s *Server) suggestionsNow(speaker string, fresh bool, max int) robotSuggestionsView {
	if max <= 0 {
		max = suggestMax
	}
	if max > suggestMaxAll {
		max = suggestMaxAll
	}
	now := time.Now()
	base := s.suggestBase(speaker, now)
	cands := s.suggestCandidates(speaker, now)
	wants := s.suggestWants(cands, now)
	suggests.Lock()
	sc := suggestsOf(speaker)
	if !fresh && sc.state == base && now.Sub(sc.at) < suggestFresh {
		v := suggestView(sc.shown, sc.by, max)
		suggests.Unlock()
		v.Wants = wants
		return v
	}
	suggests.Unlock()

	shown, by := s.pickSuggestions(speaker, base, cands, now)
	suggests.Lock()
	sc = suggestsOf(speaker)
	sc.state, sc.at, sc.by, sc.shown = base, now, by, shown
	kept := sc.kept[:0]
	for _, x := range sc.kept {
		if now.Sub(x.at) < suggestKept {
			kept = append(kept, x)
		}
	}
	sc.kept = append(kept, shown...)
	sc.shown = sc.kept[len(kept):]
	v := suggestView(sc.shown, by, max)
	suggests.Unlock()
	v.Wants = wants
	return v
}

// suggestWants are the wants worth a look now: the one that goes where the
// person goes at this time of day first, then those that find things the
// person looks at most (wantLookedAt: opened, stood on — their stories) —
// each with an answer to show.
func (s *Server) suggestWants(cands []offerCandidate, now time.Time) []suggestWant {
	out := []suggestWant{}
	seen := map[string]bool{}
	add := func(nameOrID string) {
		if len(out) >= suggestWantsMax {
			return
		}
		w := s.findWantByIDOrName(nameOrID)
		if w == nil || seen[w.Metadata.ID] {
			return
		}
		answers := w.ResultHistoryEntries()
		if len(answers) == 0 {
			return
		}
		last := answers[len(answers)-1]
		seen[w.Metadata.ID] = true
		sw := suggestWant{ID: w.Metadata.ID, Name: w.Metadata.Name, Type: w.Metadata.Type, Say: outputMessage(last)}
		if !last.Timestamp.IsZero() {
			sw.At = last.Timestamp.Format(time.RFC3339)
		}
		out = append(out, sw)
	}
	part := "home:" + dayPart(now) + ":"
	for _, c := range cands {
		if strings.HasPrefix(c.Key, part) {
			add(c.Want)
		}
	}
	finders := s.boardFinders("")
	score := wantLookedAt(now)
	sort.SliceStable(finders, func(i, j int) bool {
		return score[finders[i].Metadata.ID] > score[finders[j].Metadata.ID]
	})
	for _, w := range finders {
		if score[w.Metadata.ID] <= 0 {
			break // never looked at: not worth a look for that
		}
		add(w.Metadata.ID)
	}
	// Too few looked at: those that told something lately, as before.
	for _, w := range s.offerFinders("") {
		add(w.Metadata.ID)
	}
	return out
}

// suggestView is the first max of the pills, marked served. Called with
// suggests held: shown is the speaker's own.
func suggestView(shown []shownSuggestion, by string, max int) robotSuggestionsView {
	v := robotSuggestionsView{Suggestions: []robotSuggestion{}, By: by, Wants: []suggestWant{}}
	for i := range shown {
		if i >= max {
			break
		}
		shown[i].served = true
		v.Suggestions = append(v.Suggestions, shown[i].robotSuggestion)
	}
	return v
}

// pickSuggestions asks Laya about each candidate and keeps the likeliest
// it would take up; by the rules when there is no Laya to ask.
func (s *Server) pickSuggestions(speaker, base string, cands []offerCandidate, now time.Time) ([]shownSuggestion, string) {
	// What the wants let the robot do, and whose time it is (gateOffers);
	// then chosen and worded through the one interface (offer_model.go).
	cands = s.gateOffers(cands, mywant.AnswerWant, now)
	if len(cands) == 0 {
		return nil, ""
	}
	// Only the robot's decisions teach Laya (robot_initiative_learn.go).
	ri := s.initiative
	if speaker != robotCharacterID {
		ri = nil
	}
	by := s.offerModelOf(speaker)
	req := offerRequest{Trigger: triggerChatOpen, Speaker: speaker,
		Person: newestCursorCharacter(), Situation: base, Cands: cands, Max: suggestMaxAll}
	picks := s.decideOffer(req)
	var shown []shownSuggestion
	batch := fmt.Sprintf("suggest-%d", now.UnixNano())
	for i, pk := range picks {
		c := pk.Cand
		c.Ask = pk.Words
		pill := c.Pill
		if pill == "" {
			pill = strings.TrimSuffix(c.Ask, "？")
		}
		rec := initiativeRecord{
			ID: fmt.Sprintf("%s-%d", batch, i), At: now.Format(time.RFC3339),
			Event: "suggest", Want: c.Want, State: base, By: by, Did: c.Key, Result: pill,
		}
		if ri != nil {
			ri.keep(rec)
		}
		s.offerMade(rec.ID, req, c, now)
		shown = append(shown, shownSuggestion{
			robotSuggestion: robotSuggestion{ID: rec.ID, Pill: pill, Ask: c.Ask, WantID: c.WantID, Type: c.Type},
			cand:            c, batch: batch, at: now,
		})
	}
	return shown, by
}

// takeSuggestion notes the pill pressed — a yes to it and a no to the rest
// shown beside it — and hands its words back for the client to say in the
// chat as the person's. It does nothing itself: the chat does what is said.
func (s *Server) takeSuggestion(id string) (string, bool) {
	suggests.Lock()
	// The pill's speaker: whichever's pills hold it (ids are unique).
	var sc *suggestCache
	var taken *shownSuggestion
	for _, c := range suggests.by {
		for i, x := range c.kept {
			if x.ID == id && time.Since(x.at) < suggestKept {
				sc, taken = c, &c.kept[i]
				break
			}
		}
		if taken != nil {
			break
		}
	}
	if taken == nil {
		suggests.Unlock()
		return "", false
	}
	t := *taken
	taken = &t
	// Each batch is answered once: its pills go, and the next look works
	// them out afresh.
	var others []shownSuggestion
	kept := sc.kept[:0]
	for _, x := range sc.kept {
		switch {
		case x.batch != taken.batch:
			kept = append(kept, x)
		case x.ID != taken.ID && x.served:
			others = append(others, x)
		}
	}
	sc.kept = kept
	sc.shown, sc.state = nil, ""
	suggests.Unlock()
	offerLog.answered(taken.ID, offerAccepted, time.Now())
	for _, o := range others {
		offerLog.answered(o.ID, offerDeclined, time.Now())
	}
	at := time.Now().Format(time.RFC3339)
	_ = keepLabel(initiativeLabel{ID: taken.ID, At: at, By: "person",
		Gold: map[string]string{offerQuestionID: "accept"}, Reason: "the person pressed the pill: " + taken.Pill})
	for _, o := range others {
		_ = keepLabel(initiativeLabel{ID: o.ID, At: at, By: "person",
			Gold: map[string]string{offerQuestionID: "skip"}, Reason: "another pill was pressed: " + taken.Pill})
	}
	return taken.Pill, true
}
