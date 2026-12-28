package server

import (
	"maps"
	"testing"

	mywant "mywant/engine/core"
)

// Where everybody stands is kept over a restart: who moved, who stepped off
// the board, who is gone — and a board that already says where somebody is
// is not told otherwise.
func TestSpotsKeptOverARestart(t *testing.T) {
	cast := []mywant.Character{{ID: "caddie"}, {ID: "me"}, {ID: "off"}, {ID: "never"}}
	at := func(id string, x, y any) map[string]any {
		return map[string]any{cursorStateXPrefix + id: x, cursorStateYPrefix + id: y}
	}
	state := at("caddie", 4.0, -4.0)
	maps.Copy(state, at("me", 5, 12)) // int, as from a YAML
	maps.Copy(state, at("off", nil, nil))
	kept := spotsNow(cast, state, map[string]characterSpot{"off": {1, 2}, "gone": {3, 3}, "me": {0, 0}})
	want := map[string]characterSpot{"caddie": {4, -4}, "me": {5, 12}, "off": {1, 2}}
	if !maps.Equal(kept, want) {
		t.Fatalf("kept %v, want %v", kept, want)
	}

	// Started anew: me on the board already, somewhere else.
	back := spotsBack(cast, at("me", 7.0, 7.0), kept)
	wantBack := at("caddie", 4.0, -4.0)
	maps.Copy(wantBack, at("off", 1.0, 2.0))
	if !maps.Equal(back, wantBack) {
		t.Errorf("back %v, want %v", back, wantBack)
	}
}
