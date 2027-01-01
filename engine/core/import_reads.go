package mywant

import (
	"maps"
	"sync"
	"sync/atomic"
)

// What a want has taken of the values it imports — the board's box on a road
// shows it: a value waiting, or one the want it goes to has read.
//
// Every global state key counts its changes (globalKeySeq, bumped where a
// change is announced: emitGlobalStateChange). A want reading an imported key
// through its own getters — GetState and the rest, or a script handed its
// parameters — notes which change it read (noteImportRead). The value is
// taken once the want has read the change the key is at now. An API reading
// the want's state to show it reads nothing for it.
//
// Only numbers are compared, and one is written only when it moves: a read
// costs two map look-ups.

var globalKeySeq sync.Map // global key → *atomic.Uint64

func bumpGlobalKeySeq(key string) {
	v, _ := globalKeySeq.LoadOrStore(key, new(atomic.Uint64))
	v.(*atomic.Uint64).Add(1)
}

// GlobalKeySeq is how many times the key's value has changed since the server
// started; 0 for one unchanged since.
func GlobalKeySeq(key string) uint64 {
	if v, ok := globalKeySeq.Load(key); ok {
		return v.(*atomic.Uint64).Load()
	}
	return 0
}

// noteImportRead records that the want has read globalKey as it is now.
func (n *Want) noteImportRead(globalKey string) {
	seq := GlobalKeySeq(globalKey)
	if prev, ok := n.importsRead.Load(globalKey); ok && prev.(uint64) == seq {
		return
	}
	n.importsRead.Store(globalKey, seq)
}

// noteImportReads records every imported key as read: a script is handed them
// all with its parameters.
func (n *Want) noteImportReads() {
	if n.getParentWant() != nil {
		return // a child's imports are its parent's state, not global keys
	}
	n.metadataMutex.RLock()
	keys := make([]string, 0, len(n.Spec.Imports))
	for k := range n.Spec.Imports {
		keys = append(keys, k)
	}
	n.metadataMutex.RUnlock()
	for _, k := range keys {
		n.noteImportRead(k)
	}
}

// ImportsRead says, for each global key the want imports, whether it has read
// the value the key holds now. A value unchanged since the server started
// counts as read: it is from before, when it was handed over.
func (n *Want) ImportsRead() map[string]bool {
	if n.getParentWant() != nil {
		return nil
	}
	n.metadataMutex.RLock()
	imports := make(map[string]string, len(n.Spec.Imports))
	maps.Copy(imports, n.Spec.Imports)
	n.metadataMutex.RUnlock()
	if len(imports) == 0 {
		return nil
	}
	out := make(map[string]bool, len(imports))
	for k := range imports {
		var read uint64
		if v, ok := n.importsRead.Load(k); ok {
			read = v.(uint64)
		}
		out[k] = read == GlobalKeySeq(k)
	}
	return out
}
