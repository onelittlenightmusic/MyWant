package server

import (
	"fmt"
	"testing"

	ws "github.com/onelittlenightmusic/want-spec"
	mywant "mywant/engine/core"
)

func TestHearsAt(t *testing.T) {
	if !hearsAt(nil, []string{"answer"}) || !hearsAt([]string{"booked"}, []string{"answer", "booked"}) || hearsAt([]string{"booked"}, []string{"answer"}) {
		t.Fatal("hearsAt")
	}
}

func TestAmongNearest(t *testing.T) {
	at := func(id, typ, x, y string) *mywant.Want {
		w := &mywant.Want{Metadata: mywant.Metadata{ID: id, Type: typ, Annotations: map[string]string{
			"mywant.io/canvas-x": x, "mywant.io/canvas-y": y}}}
		return w
	}
	hearer := at("h", "weather", "0", "0")
	near := at("g1", "golf", "1", "0")
	far := at("g2", "golf", "3", "4") // 5: the neighborhood's edge
	all := []*mywant.Want{hearer, near, far}
	if !amongNearest(near, hearer, all, "golf", 1) || amongNearest(far, hearer, all, "golf", 1) {
		t.Fatal("nearest 1")
	}
	if !amongNearest(far, hearer, all, "golf", 2) {
		t.Fatal("nearest 2")
	}
	// Beyond the neighborhood (5 cells) it is not heard, even as the only one
	// of its type — what was 10 cells of its own is the neighborhood's now.
	gone := at("g3", "golf", "6", "0")
	alone := []*mywant.Want{hearer, gone}
	if amongNearest(gone, hearer, alone, "golf", 1) {
		t.Fatal("heard a want 6 cells away")
	}
	// The radius set (near_cells): heard as far as that.
	SetNearCells(8)
	defer SetNearCells(defaultNearCells)
	if !amongNearest(gone, hearer, alone, "golf", 1) {
		t.Fatal("did not hear a want 6 cells away with near_cells 8")
	}
}

func TestHearAsksLabelsFirst(t *testing.T) {
	s := &Server{}
	mywant.HearInterpret = s.interpretHeard
	defer func() { mywant.HearInterpret = nil }()
	m := mywant.HeardMurmur{
		Result: map[string]any{"datetime": "2026-11-22 10:00", "store": "北新宿店"},
		Labels: map[string]string{"place": "新宿"},
	}
	got := mywant.Interpret(nil, m, []string{mywant.HearWhen, mywant.HearWhere})
	if got.Meaning["where"].Choice != "新宿" {
		t.Fatalf("label not preferred: %+v", got.Meaning)
	}
	if c := got.Meaning["when"].Choice; c == "" || c[:16] != "2026-11-22T10:00" {
		t.Fatalf("when %+v", got.Meaning)
	}
	m.Labels = nil
	if got := mywant.Interpret(nil, m, []string{mywant.HearWhere}); got.Meaning["where"].Choice != "北新宿店" {
		t.Fatalf("where from result %+v", got.Meaning)
	}
}

// A hearer asked about a murmur of a type it listens for (hearOne, from its
// subscription) hears it when an entry listens at its timings and the
// speaker is among the nearest of the type — and not otherwise.
func TestHearOneHearsTheNearestAtItsTimings(t *testing.T) {
	at := func(id, name, typ, x, y string) *mywant.Want {
		return &mywant.Want{Metadata: mywant.Metadata{ID: id, Name: name, Type: typ, Annotations: map[string]string{
			"mywant.io/canvas-x": x, "mywant.io/canvas-y": y}}}
	}
	hearer := at("hear1-h", "hear1-weather", "weather", "0", "0")
	near := at("hear1-g1", "hear1-golf-near", "golf", "1", "0")
	far := at("hear1-g2", "hear1-golf-far", "golf", "6", "6")
	board := []*mywant.Want{hearer, near, far}
	entries := []mywant.HearSpec{{Type: "golf", Timings: []string{"booked"}}}
	s := &Server{}
	heardBy := func(id string) []string {
		var names []string
		updateMurmur(id, func(m *ws.Murmur) {
			for _, h := range m.Status.HeardBy {
				names = append(names, h.WantName)
			}
		})
		return names
	}
	for i, c := range []struct {
		what    string
		src     *mywant.Want
		timings []string
		heard   bool
	}{
		{"the nearest, at its timing", near, []string{"answer", "booked"}, true},
		{"not at its timing", near, []string{"answer"}, false},
		{"not the nearest", far, []string{"booked"}, false},
		{"itself", hearer, []string{"booked"}, false},
	} {
		id := fmt.Sprintf("hear1-murmur-%d", i)
		out := mywant.ResultHistoryEntry{Timings: c.timings}
		keepMurmur(timingMurmur(c.src, id, "booked", out, nil))
		h := &murmurHearing{s: s, src: c.src, murmurID: id, text: "booked", out: out}
		h.once.Do(func() { h.board = board })
		hearOne(hearer, entries, &mywant.WantOutputEvent{Data: h})
		got := heardBy(id)
		if c.heard != (len(got) == 1 && got[0] == "hear1-weather") {
			t.Errorf("%s: heard by %v", c.what, got)
		}
	}
}
