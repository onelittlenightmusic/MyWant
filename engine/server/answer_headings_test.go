package server

import (
	"strings"
	"testing"
	"time"

	mywant "mywant/engine/core"
)

// The board is sent a want's past answers whole only while they are small:
// the newest and the current always, the rest headings past answerBodyBudget —
// each still with its id, times and a hash of its result, so a card can tell
// two apart and fetch the one it turns to. The want's own entries stay whole.
func TestAnswerHeadings(t *testing.T) {
	big := strings.Repeat("x", 30<<10)
	at := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	entries := []mywant.ResultHistoryEntry{
		{ID: "a", Timestamp: at, Result: big, Fields: map[string]any{"k": 1}, Current: true},
		{ID: "b", Timestamp: at.Add(time.Hour), Result: big},
		{ID: "c", Timestamp: at.Add(2 * time.Hour), Result: big + "y"},
		{ID: "d", Timestamp: at.Add(3 * time.Hour), Result: "small"},
	}
	out := answerHeadings(entries)
	partial := map[string]bool{}
	for _, e := range out {
		partial[e.ID] = e.Partial
		if e.ResultHash == "" {
			t.Errorf("%s: no resultHash", e.ID)
		}
		if e.Partial && (e.Result != nil || e.Fields != nil) {
			t.Errorf("%s: a heading kept its body", e.ID)
		}
	}
	// d newest (whole), a current (whole), c fits nothing more (30KB > 16KB left), b neither.
	if partial["d"] || partial["a"] || !partial["b"] || !partial["c"] {
		t.Errorf("partial = %v", partial)
	}
	if out[0].ResultHash != out[1].ResultHash || out[1].ResultHash == out[2].ResultHash {
		t.Errorf("hashes: same results must share one, different ones not: %s %s %s", out[0].ResultHash, out[1].ResultHash, out[2].ResultHash)
	}
	if entries[1].Result == nil || entries[1].Partial || entries[1].ResultHash != "" {
		t.Error("the want's own entries were changed")
	}

	small := []mywant.ResultHistoryEntry{{ID: "x", Result: "1"}, {ID: "y", Result: "2"}, {ID: "z", Result: "3"}}
	for _, e := range answerHeadings(small) {
		if e.Partial {
			t.Errorf("small answers come whole: %s was a heading", e.ID)
		}
	}
}
