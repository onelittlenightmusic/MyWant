package server

import (
	"testing"
	"time"
)

func paceOf(c string) int64 {
	cursorsMu.RLock()
	defer cursorsMu.RUnlock()
	return walkPace[c]
}

// The last step keeps its pace until it is over, and a walk begun meanwhile
// keeps its own.
func TestWalkPaceOutlastsTheLastStep(t *testing.T) {
	const c = "chr-pace-test"
	first := walking(c)
	first()
	if paceOf(c) == 0 {
		t.Fatal("the pace went with the last step still on its way")
	}
	second := walking(c)
	time.Sleep(walkStep + 100*time.Millisecond)
	if paceOf(c) == 0 {
		t.Fatal("the ended walk took the pace off the one after it")
	}
	second()
	time.Sleep(walkStep + 100*time.Millisecond)
	if paceOf(c) != 0 {
		t.Fatal("the pace stayed after the walk")
	}
}
