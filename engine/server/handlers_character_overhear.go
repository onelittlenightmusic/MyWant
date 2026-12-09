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

// overhearRule: a want coming within reach of a character is heard saying
// what it last said.
var overhearRule = intersectionRule{
	name:  "overhear",
	quiet: true,
	reach: passingRadiusCells,
	applies: func(ctx intersectionContext, w *mywant.Want, m mover) bool {
		return ctx.s != nil && m.kind == moverCharacter && w != nil &&
			!characterWantTypes[w.Metadata.Type] && !w.Metadata.IsSystemWant
	},
	enter: func(ctx intersectionContext, w *mywant.Want, m mover) {
		go ctx.s.overhear(m.id, w)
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
// they already have.
func (s *Server) overhear(characterID string, w *mywant.Want) {
	say := strings.TrimSpace(mywant.GetCurrent(w, "last_murmur", ""))
	at := mywant.GetCurrent(w, "last_murmur_at", "")
	if say == "" {
		return
	}
	overheardMu.Lock()
	said := overheardSaid[characterID]
	if said == nil {
		said = map[string]string{}
		overheardSaid[characterID] = said
	}
	if said[w.Metadata.ID] == at+"\x00"+say {
		overheardMu.Unlock()
		return
	}
	said[w.Metadata.ID] = at + "\x00" + say
	overheardMu.Unlock()
	mood := mywant.GetCurrent(w, "mood", "")
	s.heardSaying(characterID, w, say, mood)
}

// heardSaying is the character hearing w say `say`: as heardBy weighs it, and
// kept for `i go` to tell.
func (s *Server) heardSaying(characterID string, w *mywant.Want, say, mood string) {
	if mood == "" {
		mood = mywant.MoodOf(say)
	}
	if mood == "" {
		mood = "calm"
	}
	dist := passingRadiusCells
	if cx, cy, ok := s.characterCell(characterID); ok {
		if wx, wy, ok := canvasCell(w); ok {
			dist = math.Max(math.Abs(cx-wx), math.Abs(cy-wy))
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
