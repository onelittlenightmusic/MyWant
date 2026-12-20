package mywant

import (
	"context"
	"sync"
)

// capability_actions.go — a capability a Go type does itself.
//
// A type's capabilities are written in its YAML (WantCapabilityDef): data to
// read, a prompt, a script (skill). One that changes something the type's own
// code knows how to — Gmail's mail marked read — is that code's: registered
// here by the type, by its type and capability name, and run wherever the
// capability is asked for (the robot's use_capability, a card's button, a
// visitor's offer taken: POST /api/v1/wants/{id}/capabilities/{name}/run).

// CapabilityAction does a capability on a want, asked in words (question:
// what the asker said of it — 「3通目」, empty when nothing more); what it
// did, in words.
type CapabilityAction func(ctx context.Context, w *Want, question string) (string, error)

var (
	capabilityActionsMu sync.RWMutex
	capabilityActions   = map[string]CapabilityAction{}
)

// RegisterCapabilityAction gives a type's capability its doing.
func RegisterCapabilityAction(wantType, capability string, fn CapabilityAction) {
	capabilityActionsMu.Lock()
	defer capabilityActionsMu.Unlock()
	capabilityActions[wantType+"#"+capability] = fn
}

// CapabilityActionFor is a type's capability's doing, if its code has one.
func CapabilityActionFor(wantType, capability string) (CapabilityAction, bool) {
	capabilityActionsMu.RLock()
	defer capabilityActionsMu.RUnlock()
	fn, ok := capabilityActions[wantType+"#"+capability]
	return fn, ok
}
