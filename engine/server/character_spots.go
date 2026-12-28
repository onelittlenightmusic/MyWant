package server

import (
	"encoding/json"
	"log"
	"maps"
	"os"
	"sync"

	mywant "mywant/engine/core"
	"mywant/engine/safefile"
)

// Where everybody stands, kept over a restart.
//
// It is in the gui_state want, whose state starts anew with the server: after
// one — a deploy — nobody stood anywhere until a board was opened again, and
// a character with something to tell had nobody to go to (character_theme.go).
//
// Kept in ~/.mywant/character-spots.json, by character: written now and then
// when somebody has moved, and as the server stops; put back into gui_state as
// it starts. A world keeps its own as well, for coming back to it
// (world_gui_state.go).

type characterSpot struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

var spots struct {
	sync.Mutex
	kept map[string]characterSpot // as in the file; nil: not read yet
}

func characterSpotsFile() string { return initiativeHomeFile("character-spots.json") }

// loadSpots reads what is kept, once. With spots locked.
func loadSpots() {
	if spots.kept != nil {
		return
	}
	spots.kept = map[string]characterSpot{}
	b, err := os.ReadFile(characterSpotsFile())
	if err != nil {
		return
	}
	kept := map[string]characterSpot{}
	if err := json.Unmarshal(b, &kept); err != nil {
		log.Printf("[SPOTS] not read: %v", err)
		return
	}
	spots.kept = kept
}

// spotIn is where a gui_state has a character, when it has them anywhere.
func spotIn(state map[string]any, id string) (characterSpot, bool) {
	x, okX := cursorCoord(state[cursorStateXPrefix+id])
	y, okY := cursorCoord(state[cursorStateYPrefix+id])
	return characterSpot{x, y}, okX && okY
}

// restoreSpots puts everybody gui_state does not have back where they stood.
func (s *Server) restoreSpots() {
	gui := s.findWantByIDInAll(guiStateWantID)
	if gui == nil {
		return
	}
	spots.Lock()
	defer spots.Unlock()
	loadSpots()
	s.applyGUIState(spotsBack(mywant.ListCharacters(), gui.GetAllState(), spots.kept))
}

// spotsBack is what gui_state is to be told: those of the cast it has nowhere.
func spotsBack(cast []mywant.Character, state map[string]any, kept map[string]characterSpot) map[string]any {
	back := map[string]any{}
	for _, c := range cast {
		at, ok := kept[c.ID]
		if _, here := spotIn(state, c.ID); !ok || here {
			continue
		}
		back[cursorStateXPrefix+c.ID], back[cursorStateYPrefix+c.ID] = at.X, at.Y
	}
	return back
}

// spotsNow is where the cast stands: one off the board where they last stood,
// one who is gone not at all.
func spotsNow(cast []mywant.Character, state map[string]any, kept map[string]characterSpot) map[string]characterSpot {
	now := map[string]characterSpot{}
	for _, c := range cast {
		if at, ok := spotIn(state, c.ID); ok {
			now[c.ID] = at
		} else if at, ok := kept[c.ID]; ok {
			now[c.ID] = at
		}
	}
	return now
}

// keepSpots writes where everybody stands, if anybody has moved.
func (s *Server) keepSpots() {
	gui := s.findWantByIDInAll(guiStateWantID)
	cast := mywant.ListCharacters()
	if gui == nil || len(cast) == 0 {
		return
	}
	spots.Lock()
	defer spots.Unlock()
	loadSpots()
	now := spotsNow(cast, gui.GetAllState(), spots.kept)
	if maps.Equal(now, spots.kept) {
		return
	}
	if err := safefile.WriteJSON(characterSpotsFile(), now); err != nil {
		log.Printf("[SPOTS] not kept: %v", err)
		return
	}
	spots.kept = now
}
