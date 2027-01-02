package mywant

// OnWantChanged is told the id of a want that changed (state, labels, status, spec, coming and going),
// wherever it changed — one hook at the source, so the server tells every page (board_changed).
// Volatile state is left out, as from the want's hash.
var OnWantChanged func(id string)

// changed says this want changed (OnWantChanged).
func (n *Want) changed() {
	if OnWantChanged != nil && n != nil && n.Metadata.ID != "" {
		OnWantChanged(n.Metadata.ID)
	}
}

// wantChangedByID says the want with this id changed — for one being deleted,
// which no longer has a want to ask.
func wantChangedByID(id string) {
	if OnWantChanged != nil && id != "" {
		OnWantChanged(id)
	}
}

// savesQuietly: a change to this field does not ask for the memory file to be
// written — a type's volatile state, and the engine's bookkeeping
// (bookkeepingStateFields). Its value is still in the want and goes into the
// file with the next write any other change asks for, or the whole rebuild
// (memoryRebuildEvery): a progress line is no reason to rewrite a large want.
//
// So does a field the type declares `persistent: false` — one the restart sets
// back to its initialValue (Want's reset on restart): written, it would only be
// thrown away. Unless the want keeps all of its state over a restart
// (resetOnRestart: false), and except a goal, which Initialize sets again.
func (n *Want) savesQuietly(key string) bool {
	if n.isVolatileState(key) {
		return true
	}
	for _, k := range bookkeepingStateFields {
		if k == key {
			return true
		}
	}
	return n.resetOnRestart(key)
}

// resetOnRestart: the restart sets this field back to its initialValue.
func (n *Want) resetOnRestart(key string) bool {
	if n.WantTypeDefinition == nil || (n.Spec.ResetOnRestart != nil && !*n.Spec.ResetOnRestart) {
		return false
	}
	for _, sd := range n.WantTypeDefinition.State {
		if sd.Name == key {
			return !sd.Persistent && sd.Label != WantTypeStateLabelGoal
		}
	}
	return false
}

// systemVolatileState are the fields the engine itself writes as a record of
// its own work, whatever the type: when a want was last polled, which agent
// last touched it. Written every few seconds and shown nowhere, they are
// volatile for every type — not a change to the want, not in its hash — or a
// board sat still told every page about the robot's want every five seconds
// (last_poll_at) and a weather want's (action_by_agent), each told page
// reading the board's labels and hashes again for it.
var systemVolatileState = map[string]bool{
	"last_poll_at":          true,
	StateFieldActionByAgent: true,
}

// isVolatileState: the type declares this field volatile (or it is one the
// engine keeps volatile for every type).
func (n *Want) isVolatileState(key string) bool {
	if systemVolatileState[key] {
		return true
	}
	if n.WantTypeDefinition == nil {
		return false
	}
	for _, sd := range n.WantTypeDefinition.State {
		if sd.Name == key {
			return sd.Volatile
		}
	}
	return false
}
