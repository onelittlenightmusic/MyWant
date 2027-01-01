package server

// character_offer.go — a character offering what it can, as the robot does
// (robot_offer.go), in the words of its own model.
//
// What it may offer is the rule's (robot_bond_offer.go): the person's story
// with the wants — what they go on to next, ask often now, asked again — and
// what the character heard and is asked to do; and only what the wants let
// it (gateOffers). Which, and in what words, is its model's, through the one
// interface every offer has (offer_model.go): its mind, whatever model it is
// (an ACP agent such as Claude Code, Apple FM, an Ollama model: types/mind.go).
//
// A person beside the character for characterOfferAfter (trigger beside) is
// offered one, once a meeting — said over it with はい / いいえ in its chat
// (types.MindAsk), and a yes done by the server. Not in a conversation: what
// is said to a mind is answered as a conversation, and offers come only
// through the offer interface's triggers, so there is one way in.
//
//	GET /api/v1/characters/{id}/offers[?for=<person>] → {for, offers: [{key, want, text, ask}]}
//
// What it costs: nothing is asked of a model unless the rules give something
// to offer; a mind's turn is a whole agent turn, so once a meeting, and not
// while it is busy.

import (
	"context"
	"log"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	mywant "mywant/engine/core"
	"mywant/engine/types"

	"github.com/gorilla/mux"
)

const (
	// speaksWithAppleFM: Apple FM (fmtool, or a device's), the model the
	// robot and a want offer with.
	speaksWithAppleFM = "apple-fm"
	// characterOfferAfter: a person beside a character this long is offered
	// something; characterOfferNear, in cells, is beside.
	characterOfferAfter = 8 * time.Second
	characterOfferNear  = 1.5
	// characterMeetingGap: apart this long, the next time beside is a new
	// meeting (one more offer).
	characterMeetingGap = 2 * time.Minute
	// characterOfferTick: how often who is beside whom is looked at — the
	// positions in memory, no I/O.
	characterOfferTick = 2 * time.Second
	// cursorLive: a character not moved for this long is not anybody there.
	cursorLive = 2 * time.Minute
)

// characterSpeaker: whether a character offers of itself — "mind" when it
// has one (any model: types/mind.go), else "". The robot offers through its
// own triggers (robot_offer.go).
func characterSpeaker(c mywant.Character) string {
	if c.ID == robotCharacterID || !types.HasMind(c.ID) {
		return ""
	}
	return "mind"
}

// characterSpeaks: whether a character says things of its own — what it
// heard answered, its chat's pills: one with a mind, or one that looks after
// wants (a watch, a theme: DJ, a caddie) — worded by Apple FM when it has no
// mind (offerModelOf), as the robot's are. Not a person's own character (no
// mind and nothing it looks after: themeListener's person).
func characterSpeaks(c mywant.Character) bool {
	return c.ID != robotCharacterID && (types.HasMind(c.ID) || c.Watch != nil || c.Labels[labelTheme] != "")
}

// getCharacterOffers handles GET /api/v1/characters/{id}/offers.
func (s *Server) getCharacterOffers(w http.ResponseWriter, r *http.Request) {
	id := mux.Vars(r)["id"]
	if _, ok := mywant.GetCharacter(id); !ok {
		s.JSONError(w, r, http.StatusNotFound, "Character not found", id)
		return
	}
	person := strings.TrimSpace(r.URL.Query().Get("for"))
	if person == "" {
		person = newestCursorCharacter()
	}
	offers := []map[string]string{}
	now := time.Now()
	for _, c := range s.gateOffers(s.bondOffers(person, id, "", "", now), mywant.AnswerWant, now) {
		offers = append(offers, map[string]string{"key": c.Key, "want": c.Want, "text": c.Text, "ask": c.Ask})
	}
	s.JSONResponse(w, http.StatusOK, map[string]any{"for": person, "offers": offers})
}

// characterMeeting: a person beside a character.
type characterMeeting struct {
	since, last time.Time
	offered     bool
}

var characterMeetings struct {
	sync.Mutex
	m map[string]*characterMeeting // "<character>|<person>"
}

// watchCharacterOffers looks, every characterOfferTick, at who stands beside
// a character that speaks, and offers once a meeting.
func (s *Server) watchCharacterOffers() {
	t := time.NewTicker(characterOfferTick)
	defer t.Stop()
	for range t.C {
		s.characterOffersStep(time.Now())
	}
}

func (s *Server) characterOffersStep(now time.Time) {
	speakers := map[string]string{}
	for _, c := range mywant.ListCharacters() {
		if sp := characterSpeaker(c); sp != "" {
			speakers[c.ID] = sp
		}
	}
	if len(speakers) == 0 {
		return
	}
	type pos struct{ x, y float64 }
	at := map[string]pos{}
	cursorsMu.RLock()
	for id, e := range lastCursorPos {
		if now.UnixMilli()-e.LastSeen <= cursorLive.Milliseconds() {
			at[id] = pos{e.X, e.Y}
		}
	}
	cursorsMu.RUnlock()

	var due [][2]string
	characterMeetings.Lock()
	if characterMeetings.m == nil {
		characterMeetings.m = map[string]*characterMeeting{}
	}
	for c := range speakers {
		cp, ok := at[c]
		if !ok {
			continue
		}
		for p, pp := range at {
			if p == c || p == robotCharacterID || speakers[p] != "" {
				continue
			}
			if math.Abs(cp.x-pp.x) > characterOfferNear || math.Abs(cp.y-pp.y) > characterOfferNear {
				continue
			}
			key := c + "|" + p
			m := characterMeetings.m[key]
			if m == nil || now.Sub(m.last) > characterMeetingGap {
				m = &characterMeeting{since: now}
				characterMeetings.m[key] = m
			}
			m.last = now
			if !m.offered && now.Sub(m.since) >= characterOfferAfter {
				m.offered = true
				due = append(due, [2]string{c, p})
			}
		}
	}
	for k, m := range characterMeetings.m {
		if now.Sub(m.last) > characterMeetingGap {
			delete(characterMeetings.m, k)
		}
	}
	characterMeetings.Unlock()
	for _, d := range due {
		go s.characterOffer(d[0], d[1], speakers[d[0]])
	}
}

// characterOffer: character c offers person p one thing, chosen and worded
// by its model (decideOffer), or nothing; said over it with はい / いいえ in its
// chat, and a yes done by the server — whichever model it speaks with.
func (s *Server) characterOffer(c, p, speaker string) {
	now := time.Now()
	cands := s.gateOffers(s.bondOffers(p, c, "", "", now), mywant.AnswerWant, now)
	s.characterOfferFrom(c, p, triggerBeside, offerNow(now), cands)
}

// characterOfferFrom: character c offers person p one of cands (already
// gated), after trigger — chosen and worded by its model, asked in its chat
// with はい / いいえ, a yes done by the server.
func (s *Server) characterOfferFrom(c, p string, trigger offerTrigger, situation string, cands []offerCandidate) {
	if len(cands) == 0 {
		return
	}
	now := time.Now()
	req := offerRequest{Trigger: trigger, Speaker: c, Person: p,
		Situation: situation, Cands: cands, Max: 1}
	picks := s.decideOffer(req)
	if len(picks) == 0 {
		return
	}
	mouth := s.findWantByIDOrName(characterChatWantName(c))
	if mouth == nil {
		return
	}
	pick := picks[0]
	offerID := s.offerMade("", req, pick.Cand, now)
	recordSpeech(c, pick.Words, "offer")
	s.appendToCharacterChat(c, pick.Words)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	chosen, ok := types.MindAsk(ctx, mouth, pick.Words, []types.MindOption{
		{ID: "yes", Name: "はい", Kind: "allow_once"},
		{ID: "no", Name: "いいえ", Kind: "reject_once"},
	})
	mywant.StoreStateMulti(mouth, map[string]any{"mind_status": "idle"})
	log.Printf("[offer] %s %s → %s: %s (%v)", trigger, c, p, pick.Cand.Key, chosen)
	if ok {
		outcome := offerDeclined
		if chosen == "yes" {
			outcome = offerAccepted
		}
		offerLog.answered(offerID, outcome, time.Now())
	}
	if !ok || chosen != "yes" || pick.Cand.run == nil {
		return
	}
	said := pick.Cand.Done
	if _, err := pick.Cand.run(s); err != nil {
		said = "うまくいかなかった…"
	} else if said == "" {
		said = "わかった、やってみるね"
	}
	recordSpeech(c, said, "offer")
	s.appendToCharacterChat(c, said)
}

// offerChoice reads one line of a model's answer: "番号: 一言".
var offerChoice = regexp.MustCompile(`^\s*(\d+)\s*[:：.．、)]\s*(.+)$`)

// getCharacterSuggestions handles GET /api/v1/characters/{id}/suggestions
// [?fresh=1][&max=n]: the pills its chat shows when opened — as the robot's
// (robot_suggest.go), worded by this character's mind. The robot's id gives
// the robot's. A character with no mind offers none.
func (s *Server) getCharacterSuggestions(w http.ResponseWriter, r *http.Request) {
	id := mux.Vars(r)["id"]
	c, ok := mywant.GetCharacter(id)
	if !ok {
		s.JSONError(w, r, http.StatusNotFound, "Character not found", id)
		return
	}
	if c.ID != robotCharacterID && !characterSpeaks(*c) {
		s.JSONResponse(w, http.StatusOK, robotSuggestionsView{Suggestions: []robotSuggestion{}, Wants: []suggestWant{}})
		return
	}
	max, _ := strconv.Atoi(r.URL.Query().Get("max"))
	s.JSONResponse(w, http.StatusOK, s.suggestionsNow(c.ID, r.URL.Query().Get("fresh") == "1", max))
}

// takeCharacterSuggestion handles POST /api/v1/characters/{id}/suggestions/{sid}:
// the pill pressed, noted; its words handed back for the client to say in
// that character's chat.
func (s *Server) takeCharacterSuggestion(w http.ResponseWriter, r *http.Request) {
	pill, ok := s.takeSuggestion(mux.Vars(r)["sid"])
	if !ok {
		s.JSONError(w, r, http.StatusConflict, "no such pill shown lately", mux.Vars(r)["sid"])
		return
	}
	s.JSONResponse(w, http.StatusOK, map[string]string{"pill": pill})
}
