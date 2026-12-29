package server

import (
	"testing"

	mywant "mywant/engine/core"
)

// The neighborhood tells each coming within hearing and each going out of
// it, once, for wants and for other characters; listeners judge them.
func TestNeighborhoodComesAndGoes(t *testing.T) {
	resetButtonOccupancy()
	cursorsMu.Lock()
	keptCursors, keptLast := cursors, lastCursorPos
	cursors = map[string]cursorEntry{}
	lastCursorPos = map[string]cursorEntry{"other": {X: 30, Y: 30}}
	cursorsMu.Unlock()
	t.Cleanup(func() {
		cursorsMu.Lock()
		cursors, lastCursorPos = keptCursors, keptLast
		cursorsMu.Unlock()
	})
	var got []string
	listeners := nearListeners
	nearListeners = []nearListener{{name: "probe", on: func(_ intersectionContext, ev nearEvent) {
		what := ev.Other
		if ev.Want != nil {
			what = ev.Want.Metadata.ID
		}
		got = append(got, string(ev.Kind)+":"+what)
	}}}
	t.Cleanup(func() { nearListeners = listeners })
	all := []*mywant.Want{wantAt("w", "x", 0, 0)}
	walk := func(x, y float64) {
		got = nil
		applyIntersections(nil, mover{moverCharacter, "me"}, x, y, all, isButtonType)
	}
	walk(20, 20)
	if len(got) != 0 {
		t.Fatalf("far from everything: %v", got)
	}
	walk(3, 4) // 5 cells: within hearing
	if len(got) != 1 || got[0] != "come:w" {
		t.Fatalf("coming near the want: %v", got)
	}
	walk(3, 3)
	if len(got) != 0 {
		t.Fatalf("still near, told again: %v", got)
	}
	walk(27, 27) // away from the want, near the other
	if len(got) != 2 || got[0] != "go:w" || got[1] != "come:other" || !nearNow("other", "me") {
		t.Fatalf("going and coming: %v", got)
	}
	walk(40, 40)
	if len(got) != 1 || got[0] != "go:other" || nearNow("me", "other") || nearNow("other", "me") {
		t.Fatalf("going from the other: %v", got)
	}
}

// A going that ends a want's offers is traced as near.go, and the ended row
// keeps it as caused_by: the row's trace says why it ended.
func TestNeighborhoodGoIsTheOffersCause(t *testing.T) {
	traceTestServer(t)
	resetButtonOccupancy()
	was := wantSuggests
	wantSuggests = &wantSuggester{}
	t.Cleanup(func() { wantSuggests = was })
	_ = noticeStore().tellOffer(offerRecord("g1", "golf", "goto", "空いてる"))
	all := []*mywant.Want{wantAt("golf", "smartgolf", 10, 10)}
	applyIntersections(nil, mover{moverCharacter, "me"}, 10, 10, all, isButtonType)
	applyIntersections(nil, mover{moverCharacter, "me"}, 20, 20, all, isButtonType)
	var cause string
	for _, l := range rowOf("g1").Links {
		if l.Rel == relCausedBy && l.Kind == "near" {
			cause = l.ID
		}
	}
	if cause == "" {
		t.Fatalf("no cause kept: %+v", rowOf("g1").Links)
	}
	flushTraces()
	d, err := mywant.GetTrace(cause)
	if err != nil || len(d.Spans) != 1 || d.Spans[0].Name != "near.go" {
		t.Fatalf("cause trace %+v %v", d, err)
	}
	acted := false
	for _, l := range d.Logs {
		if l.Event == "near.acted" && l.Attrs["near.listener"] == "offer-end" {
			acted = true
		}
	}
	if !acted {
		t.Fatalf("no near.acted: %+v", d.Logs)
	}
}
