package server

import (
	"testing"

	mywant "mywant/engine/core"

	ws "github.com/onelittlenightmusic/want-spec"
)

// A character hears near what its hear says: every want when left out; only
// the types, and timings, it names otherwise — and a far one not near.
func TestHearsNearFollowsTheCharacterHear(t *testing.T) {
	m := mywant.GetCharacterManager()
	none := m.Add(mywant.Character{Name: "hear-none-test"})
	picky := m.Add(mywant.Character{Name: "hear-picky-test", Hear: []ws.CharacterHear{
		{Type: "spotify", Timings: []string{"start"}},
		{Type: "gmail", Range: ws.HearRangeAny},
	}})
	defer m.Delete(none.ID)
	defer m.Delete(picky.ID)
	if !hearsNear(none.ID, "weather", nil) {
		t.Error("left out, every want near is heard")
	}
	if !hearsNear(picky.ID, "spotify", []string{"start"}) || hearsNear(picky.ID, "spotify", []string{"stop"}) {
		t.Error("spotify heard at start only")
	}
	if hearsNear(picky.ID, "weather", nil) {
		t.Error("a type it does not name is heard")
	}
	if hearsNear(picky.ID, "gmail", nil) {
		t.Error("a far hear is heard near")
	}
}
