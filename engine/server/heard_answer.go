package server

// What a character does with what it heard (hearSaid — a want within the
// neighborhood saying something): it remembers it always (heardBy), and it
// answers only when the want that said it has something to do for the person
// now — a capability whose suggest holds of its answer. None holds: nothing
// is said. What may be answered is the capability's, not the hearing's: the
// hear says only what reaches them.
//
//	hearSaid ─▶ heardBy (remembered)
//	         └▶ heardAnswer ─▶ heardCapabilities (suggest holds) ─▶ gateOffers
//	                        ─▶ characterOfferFrom (its mind picks, はい / いいえ)
//
// A capability that tells (tell) is told by a character that looks after it
// (its watch, character_theme.go), not here. The robot hears as any
// character does, and answers through its news (robot_offer.go: the want
// it heard is within hearing, robot_initiative.go) — the same candidates.

import (
	"fmt"
	"strings"
	"sync"
	"time"

	mywant "mywant/engine/core"
)

// heardCapabilities are what w can do for the person now, as candidates: its
// type's capabilities that say when to offer them (suggest — held or not is
// gateOffers'). One with no suggest is never offered on hearing; nor one a
// character does for the person it carries (by: character — its tell's).
func (s *Server) heardCapabilities(w *mywant.Want) []offerCandidate {
	var out []offerCandidate
	for _, c := range s.boardCapabilities() {
		if c.want.Metadata.ID != w.Metadata.ID || c.def.Suggest == nil {
			continue
		}
		if c.def.By != nil && c.def.By.Character {
			continue
		}
		c := c
		what := strings.TrimSpace(strings.SplitN(c.def.Description, "—", 2)[0])
		out = append(out, offerCandidate{
			Key:  "cap:" + c.ref(),
			Want: c.want.Metadata.Name, WantID: c.want.Metadata.ID, Type: c.want.Metadata.Type,
			Capability: c.def.Name,
			Text:       fmt.Sprintf("「%s」で、%s", c.want.Metadata.Name, firstLine(what, 60)),
			Ask:        fmt.Sprintf("「%s」で、%s。しましょうか？", c.want.Metadata.Name, firstLine(what, 40)),
			run: func(s *Server) (string, error) {
				return s.useCapability(map[string]string{"capability": c.ref()})
			},
		})
	}
	return out
}

// heardAnsweredDay: what each character answered on hearing, by want and
// capability — once a day each, however often the want says it.
var heardAnswered struct {
	sync.Mutex
	m map[string]string // "<character>|<cap key>" → day
}

// heardAnswer is character c answering what it heard w say, if w has
// anything to do for the person now. Not the robot (it answers through its
// news), nor a person's own character (characterSpeaks).
func (s *Server) heardAnswer(c string, w *mywant.Want) {
	if c == robotCharacterID || s.asleep() {
		return
	}
	ch, ok := mywant.GetCharacter(c)
	if !ok || !characterSpeaks(*ch) {
		return
	}
	person := newestCursorCharacter()
	if person == "" || person == c {
		return
	}
	now := time.Now()
	day := now.Format(time.DateOnly)
	var cands []offerCandidate
	heardAnswered.Lock()
	if heardAnswered.m == nil {
		heardAnswered.m = map[string]string{}
	}
	for _, cand := range s.gateOffers(s.heardCapabilities(w), mywant.AnswerWant, now) {
		if heardAnswered.m[c+"|"+cand.Key] != day {
			cands = append(cands, cand)
		}
	}
	heardAnswered.Unlock()
	if len(cands) == 0 {
		return
	}
	situation := fmt.Sprintf("聞いたこと: 「%s」が言った。", w.Metadata.Name) + offerNow(now)
	heardAnswered.Lock()
	for _, cand := range cands {
		heardAnswered.m[c+"|"+cand.Key] = day
	}
	heardAnswered.Unlock()
	s.characterOfferFrom(c, person, triggerHeard, situation, cands)
}
