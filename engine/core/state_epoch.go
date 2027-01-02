package mywant

// state_epoch.go — one global counter, bumped by StoreState on a real change, so writeStatsToMemory
// can skip the whole rebuild with one atomic load.

import "sync/atomic"

var stateEpoch atomic.Uint64

// bumpStateEpoch records that some want's persisted state changed.
//
// Call this from every mutation that writeStatsToMemory would serialise:
// state values, status, labels, and order keys. Missing a call means a change
// can sit unwritten until the next forced write, so err towards calling it.
func bumpStateEpoch() {
	stateEpoch.Add(1)
}

// currentStateEpoch reads the counter.
func currentStateEpoch() uint64 {
	return stateEpoch.Load()
}
