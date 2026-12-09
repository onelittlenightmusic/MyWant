package server

import (
	"math"
	"strings"
	"sync"
	"time"

	mywant "mywant/engine/core"

	ws "github.com/onelittlenightmusic/want-spec"
)

// What a character says on the board is heard by the wants they come near
// while it is still up — for as long as a bubble stays (sayTTL) — that the
// words are about (core/want_hear.go), as a want hears another's murmur:
// handed the murmur, woken, answering in its own words. `mywant-guiex i say
// "Nakanoの天気を探している"` and walk past Nakano's weather, and it says how
// the sky is. However they move — walked by `i go`, dragged, driven, set —
// it is one more intersection rule (passingRule), entered when a move brings a
// want within passingRadiusCells. `i go nakano --saying …` says it as it sets
// off and again on the way, so it is up the whole walk. The same words said
// again are the same murmur; each want hears it once.
//
// About: a want the words name — its name, or what it or its type is also
// called (天気, weather) — and, when it names a thing (a weather's place, at:
// nakano), only where the words name that thing too: 「Nakanoの天気」 is
// Nakano's weather, not 戸塚's.

const (
	// passingRadiusCells: how near a want hears what is said going by — the
	// distance the board shows a bubble's words at (GUI NEAR_CELLS).
	passingRadiusCells = 5.0
	// walkSpeechSource: the speech source of words said on an `i go` walk.
	walkSpeechSource = "walk"
	// walkStep: how long each cell of an `i go` walk takes.
	walkStep = 300 * time.Millisecond
	// walkSayEvery: every so many cells the words are said again, inside a
	// bubble's time (20 × 0.3s = 6s < sayTTL), so they are up the whole walk.
	walkSayEvery = 20
	// walkMaxCells: a walk is cut to this many cells (≈ 24s) — the rest is
	// a jump to where they were going.
	walkMaxCells = 80
)

// passingRule: a want coming within reach of a character whose words are
// still up hears them, when they are about it.
var passingRule = intersectionRule{
	name:  "passing",
	quiet: true,
	reach: passingRadiusCells,
	applies: func(ctx intersectionContext, w *mywant.Want, m mover) bool {
		return ctx.s != nil && m.kind == moverCharacter && w != nil &&
			!characterWantTypes[w.Metadata.Type] && !w.Metadata.IsSystemWant && passingNow(m.id) != ""
	},
	enter: func(ctx intersectionContext, w *mywant.Want, m mover) {
		// Off the intersection lock: what it is about is read off the things.
		// Counted as under way at once, so whoever waits for it (i go) does.
		hearingStarted(m.id)
		go func() {
			defer hearingDone(m.id)
			ctx.s.hearPassing(m.id, w)
		}()
	},
}

// passingMurmur is what a character said last on the board: when, as one
// murmur (once heard), and the wants that have heard it.
type passingMurmur struct {
	text, id string
	at       time.Time
	heard    map[string]bool
}

var (
	passingMu sync.Mutex
	passing   = map[string]*passingMurmur{} // by character
)

// saidPassing is a character saying something on the board: up for sayTTL.
// The same words again while they are up keep them up, the same murmur; said
// again once they are gone, they are said anew.
func saidPassing(characterID, text string) {
	text = strings.TrimSpace(text)
	passingMu.Lock()
	defer passingMu.Unlock()
	if pm := passing[characterID]; pm != nil && pm.text == text && time.Since(pm.at) < sayTTL {
		pm.at = time.Now()
		return
	}
	passing[characterID] = &passingMurmur{text: text, at: time.Now(), heard: map[string]bool{}}
}

// heardWhereTheyStand: what a character says is heard by the wants already in
// reach too, not only by those a move brings near — their reach entered afresh
// from where they stand. Each want hears the same murmur once all the same.
func (s *Server) heardWhereTheyStand(characterID string) {
	x, y, ok := s.characterCell(characterID)
	if !ok {
		return
	}
	intersectionMu.Lock()
	if byReach := intersectionNear[mover{moverCharacter, characterID}.key()]; byReach != nil {
		delete(byReach, passingRadiusCells)
	}
	intersectionMu.Unlock()
	s.syncButtonOccupancy(characterID, x, y)
}

// passingNow is what the character said that is still up, or "".
func passingNow(characterID string) string {
	passingMu.Lock()
	defer passingMu.Unlock()
	if pm := passing[characterID]; pm != nil && time.Since(pm.at) < sayTTL {
		return pm.text
	}
	return ""
}

// hearPassing hands what the character said to w, if it is still up, about w,
// and not heard by w yet.
func (s *Server) hearPassing(characterID string, w *mywant.Want) {
	text := passingNow(characterID)
	c, ok := mywant.GetCharacter(characterID)
	if text == "" || !ok || !s.wantIsAbout(w, text) {
		return
	}
	passingMu.Lock()
	pm := passing[characterID]
	if pm == nil || pm.text != text || pm.heard[w.Metadata.ID] {
		passingMu.Unlock()
		return
	}
	pm.heard[w.Metadata.ID] = true
	if pm.id == "" {
		kept := keepMurmur(ws.Murmur{
			Metadata: ws.MurmurMetadata{Labels: map[string]string{ws.MurmurLabelReason: ws.MurmurReasonTiming}},
			Spec:     ws.MurmurSpec{From: ws.MurmurParty{Kind: ws.MurmurPartyCharacter, ID: c.ID, Name: c.Name}, Text: text},
		})
		pm.id = kept.Metadata.ID
	}
	murmurID := pm.id
	passingMu.Unlock()

	from := characterChatWantName(characterID)
	if mouth := s.findWantByIDOrName(from); mouth != nil {
		from = mouth.Metadata.ID
	}
	m := mywant.HeardMurmur{
		MurmurID: murmurID, FromID: from, FromName: c.Name, FromType: characterChatWantType,
		Text: text, At: time.Now(),
	}
	mywant.DeliverHeard(w.Metadata.ID, m)
	murmurHeard(murmurID, ws.MurmurHearing{WantID: w.Metadata.ID, WantName: w.Metadata.Name, At: time.Now().Format(time.RFC3339)})
	s.answerHeard(w.Metadata.ID, m)
	// Its answer is said to them: they hear it (handlers_character_overhear.go).
	if w = s.findWantByIDInAll(w.Metadata.ID); w != nil {
		if replied, _ := w.GetStateString(mywant.SayReplyToState, ""); replied == murmurID {
			if line, _ := w.GetStateString("say", ""); line != "" {
				s.heardSaying(characterID, w, line, mywant.GetCurrent(w, "mood", ""))
			}
		}
	}
}

// passingHeard is the ids of the wants that heard what the character said
// last.
func passingHeard(characterID string) []string {
	passingMu.Lock()
	defer passingMu.Unlock()
	pm := passing[characterID]
	if pm == nil {
		return nil
	}
	out := make([]string, 0, len(pm.heard))
	for id := range pm.heard {
		out = append(out, id)
	}
	return out
}

// wantIsAbout: the words name the want — and, when it names a thing, that
// thing too.
func (s *Server) wantIsAbout(w *mywant.Want, text string) bool {
	said := robotLooseName(text)
	names := append([]string{w.Metadata.Name}, robotWantAliases(w.GetLabels(), w.Metadata.Type, s.robotTypeAliases())...)
	hit := false
	for _, n := range names {
		if n = robotLooseName(n); n != "" && strings.Contains(said, n) {
			hit = true
			break
		}
	}
	if !hit {
		return false
	}
	var things struct {
		Things []struct {
			Value string `json:"value"`
		} `json:"things"`
	}
	_ = s.backend("GET", "/api/v1/things", nil, &things)
	named := map[string]bool{}
	for _, t := range things.Things {
		named[robotLooseName(t.Value)] = true
	}
	aboutThing := false
	if spec := w.GetSpec(); spec != nil {
		for _, v := range spec.Params {
			str, ok := v.(string)
			if !ok || str == "" || !named[robotLooseName(str)] {
				continue
			}
			aboutThing = true
			if strings.Contains(said, robotLooseName(str)) {
				return true
			}
		}
	}
	return !aboutThing
}

// characterCell is where a character stands now, if anywhere.
func (s *Server) characterCell(characterID string) (float64, float64, bool) {
	gui := s.findWantByIDInAll(guiStateWantID)
	if gui == nil {
		return 0, 0, false
	}
	x := mywant.GetState(gui, cursorStateXPrefix+characterID, math.NaN())
	y := mywant.GetState(gui, cursorStateYPrefix+characterID, math.NaN())
	if math.IsNaN(x) || math.IsNaN(y) {
		return 0, 0, false
	}
	return x, y, true
}

// walkTo walks a character to (toX, toY) a cell at a time — each cell a move
// like any other, its intersections (passingRule among them) worked out —
// saying `saying` as they set off and again on the way, when given.
func (s *Server) walkTo(characterID string, toX, toY float64, saying string) {
	say := func() {
		if saying != "" {
			mywant.CharacterSpeaks(characterID, saying, walkSpeechSource)
			s.heardWhereTheyStand(characterID)
		}
	}
	say()
	x, y, ok := s.characterCell(characterID)
	if !ok {
		return
	}
	x, y = math.Round(x), math.Round(y)
	for step := 1; step <= walkMaxCells && (x != toX || y != toY); step++ {
		time.Sleep(walkStep)
		x += float64(sign(int(toX - x)))
		y += float64(sign(int(toY - y)))
		s.placeCharacter(characterID, x, y)
		if step%walkSayEvery == 0 {
			say()
		}
	}
}
