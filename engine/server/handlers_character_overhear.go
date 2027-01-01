package server

import (
	"math"
	"strings"
	"sync"
	"time"

	mywant "mywant/engine/core"
)

// The other way round from handlers_character_walk.go: a character moving
// hears the wants they come near — what each last said (its last_murmur, the
// words its bubble shows anyone near), once for each thing it said — and the
// answers to what they themselves said going by. Heard as a character hears a
// want (character_memory.go heardBy): remembered when it moves them, in their
// story, their timings read. `i go` tells what was heard on the way, so a
// mind walking somewhere comes back with it.

// overhearListener: a want coming within hearing of a character is heard saying
// what it last said.
var overhearListener = nearListener{
	name: "overhear",
	on: func(ctx intersectionContext, ev nearEvent) {
		if ev.Kind == nearCome && ctx.s != nil && aboutAWant(ev) {
			go ctx.s.overhear(ev.Character, ev.Want, func() { ev.cause("overhear") })
		}
	},
}

// overheardLine is one thing a character heard a want say.
type overheardLine struct {
	Want string `json:"want"`
	Say  string `json:"say"`
}

var (
	overheardMu sync.Mutex
	// overheardSaid: for each character, which of each want's murmurs (by
	// its last_murmur_at) they have heard — each once.
	overheardSaid = map[string]map[string]string{}
	// overheardLines: what each character heard since they last set off
	// (beginOverhearing), for `i go` to tell.
	overheardLines = map[string][]overheardLine{}
	// overhearing: hearings still under way, by character — what is said
	// going by is answered a moment later.
	overhearing = map[string]int{}
)

// overhear is a character coming near w: they hear what it last said, unless
// they already have or it was said more than overhearFresh ago. heard is told
// when they do (the neighborhood's trace).
func (s *Server) overhear(characterID string, w *mywant.Want, heard func()) {
	say := strings.TrimSpace(mywant.GetCurrent(w, "last_murmur", ""))
	at := mywant.GetCurrent(w, "last_murmur_at", "")
	if say == "" {
		return
	}
	// Words said a day ago are not news to one coming by now: by when they
	// were said (last_murmur_at), not when the want was last looked at.
	if t, err := time.Parse(time.RFC3339, at); err != nil || time.Since(t) > overhearFresh {
		return
	}
	if !hearsNear(characterID, w.Metadata.Type, nil) {
		return
	}
	s.hearSaid(characterID, w, say, at, mywant.GetCurrent(w, "mood", ""), heard)
}

// hearsNear says whether a character hears a want of wantType within the
// neighborhood, at timings (nil: whatever it was — a last murmur come upon):
// a hear of theirs that is near (mywant.HearOf: every want, left out).
func hearsNear(characterID, wantType string, timings []string) bool {
	c, ok := mywant.GetCharacter(characterID)
	if !ok {
		return false
	}
	for _, h := range mywant.HearOf(*c) {
		if h.Near() && h.Of(wantType) && (timings == nil || hearsAt(h.Timings, timings)) {
			return true
		}
	}
	return false
}

// hearFar is the characters that hear wants of src's type wherever they are
// (a hear of range any) hearing it say text at timings.
func (s *Server) hearFar(src *mywant.Want, text string, timings []string) {
	at := mywant.GetCurrent(src, "last_murmur_at", "")
	mood := mywant.GetCurrent(src, "mood", "")
	for _, c := range mywant.ListCharacters() {
		for _, h := range c.Hear { // only what is written: the default hears near
			if !h.Near() && h.Of(src.Metadata.Type) && hearsAt(h.Timings, timings) {
				s.hearSaidFrom(c.ID, src, text, at, mood, nil, true)
				break
			}
		}
	}
}

// overhearFresh: the last thing a want said is heard by one coming near it
// only this long after it was said — the bonds' heard keeps as long
// (bondOfferRecent).
const overhearFresh = 24 * time.Hour

// hearSaid is the one way a character hears a want on the board: w said `say`
// (at `at`) within the neighborhood of them — whether it spoke with them near
// (hearMurmurNearby) or they came near after it spoke (overhear). Each murmur
// once, however it came to them. heard is told when they hear it.
func (s *Server) hearSaid(characterID string, w *mywant.Want, say, at, mood string, heard func()) bool {
	return s.hearSaidFrom(characterID, w, say, at, mood, heard, false)
}

// hearSaidFrom is hearSaid, far (range any) or near.
func (s *Server) hearSaidFrom(characterID string, w *mywant.Want, say, at, mood string, heard func(), far bool) bool {
	overheardMu.Lock()
	said := overheardSaid[characterID]
	if said == nil {
		said = map[string]string{}
		overheardSaid[characterID] = said
	}
	if said[w.Metadata.ID] == at+"\x00"+say {
		overheardMu.Unlock()
		return false
	}
	said[w.Metadata.ID] = at + "\x00" + say
	overheardMu.Unlock()
	if heard != nil {
		heard()
	}
	s.heardSayingFrom(characterID, w, say, mood, far)
	// And answered, when the want has something to do for the person now
	// (heard_answer.go).
	go s.heardAnswer(characterID, w)
	return true
}

// heardSaying is the character hearing w say `say`: as heardBy weighs it, and
// kept for `i go` to tell.
func (s *Server) heardSaying(characterID string, w *mywant.Want, say, mood string) {
	s.heardSayingFrom(characterID, w, say, mood, false)
}

// heardSayingFrom is heardSaying, far (a hear of range any: heard wherever the
// want is — weighed as if beside it, since they chose to hear it) or near.
func (s *Server) heardSayingFrom(characterID string, w *mywant.Want, say, mood string, far bool) {
	if mood == "" {
		mood = mywant.MoodOf(say)
	}
	if mood == "" {
		mood = "calm"
	}
	dist := hearingCells
	if far {
		dist = 0
	} else if cx, cy, ok := s.characterCell(characterID); ok {
		if wx, wy, ok := canvasCell(w); ok {
			dist = cellDistance(cx, cy, wx, wy)
		}
	}
	s.heardBy(characterID, w, say, mood, int(math.Round(dist)), memories.now())
	overheardMu.Lock()
	lines := append(overheardLines[characterID], overheardLine{Want: w.Metadata.Name, Say: say})
	if len(lines) > 20 {
		lines = lines[len(lines)-20:]
	}
	overheardLines[characterID] = lines
	overheardMu.Unlock()
}

// beginOverhearing starts what a character hears afresh, as they set off.
func beginOverhearing(characterID string) {
	overheardMu.Lock()
	delete(overheardLines, characterID)
	overheardMu.Unlock()
}

// hearingStarted / hearingDone count a hearing under way for a character.
func hearingStarted(characterID string) {
	overheardMu.Lock()
	overhearing[characterID]++
	overheardMu.Unlock()
}

func hearingDone(characterID string) {
	overheardMu.Lock()
	if overhearing[characterID]--; overhearing[characterID] <= 0 {
		delete(overhearing, characterID)
	}
	overheardMu.Unlock()
}

// overheardSince is what the character heard since they set off — waited for,
// up to `wait`, while what they said going by is still being answered.
func overheardSince(characterID string, wait time.Duration) []overheardLine {
	deadline := time.Now().Add(wait)
	for {
		overheardMu.Lock()
		busy := overhearing[characterID] > 0
		lines := append([]overheardLine(nil), overheardLines[characterID]...)
		overheardMu.Unlock()
		if !busy || time.Now().After(deadline) {
			return lines
		}
		time.Sleep(200 * time.Millisecond)
	}
}
