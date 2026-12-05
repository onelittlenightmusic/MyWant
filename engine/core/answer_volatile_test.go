package mywant

import "testing"

// Where things stand this instant (a song's position, when a poll ran) is not
// part of an answer: the same song found again is the same answer.
func TestAnswerFieldsLeaveOutVolatile(t *testing.T) {
	w := &Want{Metadata: Metadata{ID: "w-song", Name: "song"}}
	w.WantTypeDefinition = &WantTypeDefinition{State: []StateDef{
		{Name: "track_name", Label: WantTypeStateLabelCurrent, Persistent: true},
		{Name: "artist_name", Label: WantTypeStateLabelCurrent, Persistent: true},
		{Name: "progress_ms", Label: WantTypeStateLabelCurrent, Persistent: true, Volatile: true},
		{Name: "last_poll_at", Label: WantTypeStateLabelCurrent, Persistent: true},
	}}
	w.StoreState("artist_name", "Skid Row")
	w.StoreState("progress_ms", 1234)
	w.StoreState("last_poll_at", 99)
	got := w.answerFields("track_name")
	if got["artist_name"] != "Skid Row" {
		t.Fatalf("artist_name missing: %v", got)
	}
	if _, ok := got["progress_ms"]; ok {
		t.Fatalf("a volatile field was kept with the answer: %v", got)
	}
	if _, ok := got["last_poll_at"]; ok {
		t.Fatalf("the engine's bookkeeping was kept with the answer: %v", got)
	}
}

// The engine's own bookkeeping is volatile for every type: not a change to the
// want, not in its hash.
func TestSystemVolatileStateLeavesTheHash(t *testing.T) {
	w := &Want{Metadata: Metadata{ID: "w-robot", Name: "robot"}}
	w.WantTypeDefinition = &WantTypeDefinition{State: []StateDef{{Name: "last_poll_at", Label: WantTypeStateLabelCurrent}}}
	w.StoreState("last_poll_at", 1)
	before := CalculateWantHash(w)
	w.StoreState("last_poll_at", 2)
	if CalculateWantHash(w) != before {
		t.Fatal("last_poll_at moved the want's hash")
	}
}
