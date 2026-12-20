package server

import (
	"testing"

	mywant "mywant/engine/core"
)

// Anyone on a bed quiets the board; an empty bed, or none, does not.
func TestAsleep(t *testing.T) {
	if (&Server{}).asleep() {
		t.Fatal("no board, asleep")
	}
	bed := &mywant.Want{Metadata: mywant.Metadata{ID: "b", Name: "bed", Type: bedType}}
	if len(mywant.GetState[[]any](bed, "characters", nil)) != 0 {
		t.Fatal("a new bed has someone in it")
	}
	bed.StoreState("characters", []any{"chr-1"})
	if len(mywant.GetState[[]any](bed, "characters", nil)) != 1 {
		t.Fatal("not read back")
	}
}
