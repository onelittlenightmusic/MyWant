package server

import (
	"testing"
	"time"
)

// A quiet run whose device has gone goes back for another device; one whose
// device is still about, or that is not quiet, stays where it is.
func TestBrowserRunOfGoneDeviceGoesBack(t *testing.T) {
	now := time.Now()
	took := now.Add(-2 * browserRunTakerGone)
	browserRunPendingMu.Lock()
	for _, id := range []string{"gone-quiet", "here-quiet", "gone-loud"} {
		browserRunPending[id] = make(chan browserRunResult, 1)
	}
	browserRunTaken["gone-quiet"] = takenBrowserRun{claim: browserRunClaim{RequestID: "gone-quiet", Quiet: true}, device: "mac", at: took}
	browserRunTaken["here-quiet"] = takenBrowserRun{claim: browserRunClaim{RequestID: "here-quiet", Quiet: true}, device: "chrome", at: took}
	browserRunTaken["gone-loud"] = takenBrowserRun{claim: browserRunClaim{RequestID: "gone-loud"}, device: "mac", at: took}
	browserRunPendingMu.Unlock()
	t.Cleanup(func() {
		browserRunPendingMu.Lock()
		for _, id := range []string{"gone-quiet", "here-quiet", "gone-loud"} {
			delete(browserRunPending, id)
			delete(browserRunTaken, id)
		}
		browserRunPendingMu.Unlock()
		for {
			if _, ok := browserRunQueue.dequeue(); !ok {
				break
			}
		}
	})

	// chrome beat its presence a moment ago; mac not since long before.
	seen := map[string]time.Time{"chrome": now.Add(-10 * time.Second), "mac": now.Add(-10 * time.Minute)}
	if n := requeueBrowserRunsOfGone(now, seen); n != 1 {
		t.Fatalf("%d runs went back, want 1", n)
	}
	claim, ok := browserRunQueue.dequeue()
	if !ok || claim.RequestID != "gone-quiet" {
		t.Fatalf("queue head = %+v, want gone-quiet", claim)
	}
	// The next device to ask takes it, and it is in that one's hands now.
	browserRunQueue.requeue(claim)
	got := nextPendingAction("chrome", true)
	if got.BrowserRun == nil || got.BrowserRun.RequestID != "gone-quiet" {
		t.Fatalf("chrome was handed %+v, want gone-quiet", got)
	}
	browserRunPendingMu.Lock()
	taker := browserRunTaken["gone-quiet"].device
	_, loudStays := browserRunTaken["gone-loud"]
	browserRunPendingMu.Unlock()
	if taker != "chrome" {
		t.Errorf("gone-quiet is with %q, want chrome", taker)
	}
	if !loudStays {
		t.Error("a run that is not quiet went back: it might be done twice")
	}
}
