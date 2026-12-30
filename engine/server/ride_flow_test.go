package server

import (
	"testing"
	"time"

	mywant "mywant/engine/core"

	ws "github.com/onelittlenightmusic/want-spec"
)

func resetRides() {
	rides.Lock()
	rides.byPerson, rides.held = map[string]*rideFlow{}, map[string][]heldOffer{}
	rides.Unlock()
}

// A character uses a capability for a person only where its by lets a
// character, and what it needs holds (they rode).
func TestMayUse(t *testing.T) {
	by := &ws.CapabilityBy{Character: true, Needs: []string{ws.TriggerDoRide}}
	cases := []struct {
		cp   *mywant.WantCapabilityDef
		rode bool
		ok   bool
	}{
		{nil, true, false},
		{&mywant.WantCapabilityDef{Name: "goto"}, true, false},
		{&mywant.WantCapabilityDef{Name: "goto", By: by}, false, false},
		{&mywant.WantCapabilityDef{Name: "goto", By: by}, true, true},
	}
	for i, c := range cases {
		if got := mayUse(c.cp, c.rode) == ""; got != c.ok {
			t.Errorf("%d: %v", i, mayUse(c.cp, c.rode))
		}
	}
}

func TestFillItem(t *testing.T) {
	it := &answerItem{Key: "k1", Fields: map[string]any{"store": "中野新橋店", "time": "13:00"}}
	if got := fillItem("{item}", it); got != "k1" {
		t.Fatal(got)
	}
	if got := fillItem("{item.store}の{item.time}", it); got != "中野新橋店の13:00" {
		t.Fatal(got)
	}
	if got := itemField(it, "item.store"); got != "中野新橋店" {
		t.Fatal(got)
	}
}

// While a person is taken somewhere, other offers are held — once each —
// and none are when they are not.
func TestHoldOffer(t *testing.T) {
	resetRides()
	t.Cleanup(resetRides)
	if holdOffer("me", "robot", "robot", "x", "") {
		t.Fatal("held while not riding")
	}
	rides.Lock()
	rides.byPerson["me"] = &rideFlow{ID: "r", Person: "me"}
	rides.Unlock()
	if !holdOffer("me", "visitor-offer", "w1", "空いてる", "w1") || !holdOffer("me", "visitor-offer", "w1", "空いてる", "w1") {
		t.Fatal("not held")
	}
	holdOffer("me", "robot", "robot", "見に行く？", "w2")
	rides.Lock()
	n := len(rides.held["me"])
	rides.Unlock()
	if n != 2 {
		t.Fatalf("held %d", n)
	}
	if !riding("me") || riding("other") {
		t.Fatal("riding")
	}
}

// Asked to ride and declined: nothing more is done, and the person is free.
func TestRideDeclinedStops(t *testing.T) {
	resetRides()
	t.Cleanup(resetRides)
	s := &Server{}
	f := &rideFlow{ID: "ride-1", Character: "caddie", Person: "me", Vehicle: ws.RideVehicleGolfCart,
		actions: []ws.TriggerAction{{Do: ws.TriggerDoRide}, {Do: ws.TriggerDoTakeTo, Arg: "want"}}, answer: make(chan string, 1)}
	rides.Lock()
	rides.byPerson["me"] = f
	rides.Unlock()
	done := make(chan struct{})
	go func() {
		ok := s.askRideOnly(f)
		if ok {
			t.Error("declined, rode")
		}
		close(done)
	}()
	f.answer <- "decline"
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("not answered")
	}
}
