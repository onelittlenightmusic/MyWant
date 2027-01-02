package server

// character_timings.go — when what happens to a character is worth telling: spec.timings read off its state
// (mood, where it stands, what it heard, how an errand went) when it hears, returns or steps on a want; a
// timing that holds is kept in its story, murmured, and (notify) sent as a notice. Standard timings unless overridden.

import (
	"fmt"
	"log"
	"sync"
	"time"

	mywant "mywant/engine/core"

	ws "github.com/onelittlenightmusic/want-spec"
)

const storyKindCharacterTiming = "character.timing"

// What each character's watched fields were when last read, by character.
var (
	characterSeenMu sync.Mutex
	characterSeen   = map[string]map[string]any{}
)

// characterState is a character's state now — the fields their timings
// read — with what happened just now laid over it (an errand's verdict).
func (s *Server) characterState(c mywant.Character, now map[string]any) map[string]any {
	m := memories.get(c.ID)
	state := map[string]any{
		ws.CharacterStateMood:            m.Mood,
		ws.CharacterStateIntensity:       m.Intensity,
		ws.CharacterStateMoodUneasy:      m.Mood == "worried" || m.Mood == "sad",
		ws.CharacterStateErrandVerdict:   "",
		ws.CharacterStateErrandDifferent: false,
	}
	if place, near := s.placeOf(c); place != "" && !near {
		state[ws.CharacterStatePlace] = place
	} else {
		state[ws.CharacterStatePlace] = ""
	}
	if len(m.Memories) > 0 {
		state[ws.CharacterStateHeard] = m.Memories[0].Say
	}
	for k, v := range now {
		state[k] = v
	}
	return state
}

// characterAbout is the want a moment is about: one named with it, else the
// one they heard from last.
type characterAbout struct {
	wantID, wantName, wantType string
	// trace: the trace it happened in (an errand's), for its notice's row.
	trace string
	links []rowLink
}

// characterMoment reads a character's timings now that something happened to
// them, and tells of those that hold. now: what just happened (an errand's
// fields); about: the want it was about, when known.
func (s *Server) characterMoment(id string, now map[string]any, about *characterAbout) {
	c, ok := mywant.GetCharacter(id)
	if !ok {
		return
	}
	defs := ws.CharacterTimings(c.Timings)
	state := s.characterState(*c, now)
	characterSeenMu.Lock()
	seen := characterSeen[id]
	if seen == nil {
		seen = map[string]any{}
		characterSeen[id] = seen
	}
	held := mywant.TimingsAt(defs, seen, func(f string) any { return state[f] })
	characterSeenMu.Unlock()
	if len(held) == 0 {
		return
	}
	if about == nil {
		if m := memories.get(id).Memories; len(m) > 0 {
			about = &characterAbout{wantID: m[0].WantID, wantName: m[0].WantName, wantType: m[0].WantType}
		}
	}
	for _, name := range held {
		for _, d := range defs {
			if d.Name == name {
				s.tellCharacterTiming(*c, d, state, about)
				break
			}
		}
	}
}

// tellCharacterTiming tells of one timing that held: in their story, their
// bubble (murmur) and a notice from them (notify).
func (s *Server) tellCharacterTiming(c mywant.Character, d ws.TimingDef, state map[string]any, about *characterAbout) {
	text := characterTimingText(d, state)
	detail := map[string]string{"timing": d.Name, "said": text}
	if d.Notify {
		detail["notify"] = "true"
	}
	ev := ws.StoryEvent{Character: c.ID, Kind: storyKindCharacterTiming, Detail: detail}
	if about != nil && about.wantID != "" {
		ev.To = s.storyWant(about.wantID)
	}
	story.add(ev)
	log.Printf("[character-timing] %s %s: %s", c.Name, d.Name, firstLine(text, 120))
	if d.Murmur {
		if isRobotCharacter(c) {
			_ = s.sayBody(bodyOf(c.ID), text, speechNotice)
		} else {
			recordSpeechAs(c.ID, text, "say", speechNotice)
		}
	}
	if d.Notify {
		s.tellCharacterNotice(c, d, text, about)
	}
}

// characterTimingText is what is said of a timing: an errand's report as it
// was said; else the timing's description with what they heard last.
func characterTimingText(d ws.TimingDef, state map[string]any) string {
	if r, _ := state[ws.CharacterStateErrandReport].(string); r != "" && d.If == ws.CharacterStateErrandDifferent {
		return r
	}
	what := d.Description
	if what == "" {
		what = d.Name
	}
	// A timing about where they are says where: 「別の場所に来た：戸塚の天気」.
	if d.OnChange == ws.CharacterStatePlace || d.If == ws.CharacterStatePlace {
		if place, _ := state[ws.CharacterStatePlace].(string); place != "" {
			return fmt.Sprintf("%s：%s", what, place)
		}
	}
	if heard, _ := state[ws.CharacterStateHeard].(string); heard != "" {
		return fmt.Sprintf("%s：「%s」", what, heard)
	}
	return what
}

// tellCharacterNotice is a notice from a character — kept to be rated, and
// told to every open page (the iPhone shows it as its own notification), as
// a want's is.
func (s *Server) tellCharacterNotice(c mywant.Character, d ws.TimingDef, text string, about *characterAbout) {
	id := "notif-" + time.Now().UTC().Format("20060102T150405.000000000")
	// Their name alone: their face is the notice's picture (their avatar,
	// drawn by the device), not a character in its title.
	title := c.Name
	labels := map[string]string{"reason": "character-timing", "timing": d.Name, "character": c.ID}
	_ = title
	rec := noticeRecord{ID: id, Character: c.ID, Text: text, Moment: d.Description, Timings: []string{d.Name}, Labels: labels}
	if about != nil {
		rec.WantID, rec.Want, rec.WantType = about.wantID, about.wantName, about.wantType
		rec.Trace, rec.Links = about.trace, about.links
	}
	// Kept, and handed on from there: the character's slot rewritten
	// (notice_slots.go).
	noteNotice(rec)
}
