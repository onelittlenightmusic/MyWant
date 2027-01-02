package types

import (
	"context"
	"strings"
	"sync"
	"time"

	. "mywant/engine/core"
)

// MindOption is one answer a mind's ask offers: its id (what mind_decision is
// set to), the words on its button, and its kind (allow_once, allow_always,
// reject_once, …, as ACP names them).
type MindOption struct {
	ID, Name, Kind string
}

// mindAsking: one ask at a time in a mouth. mind_waiting holds one, and a
// mind asks from more than one place — its agent asking leave for a tool
// (several at once, tools called in parallel), the board asking leave for a
// change it makes to a want — so asked together, each wrote over the last and
// those answered by nobody waited unseen.
var mindAsking sync.Map // mouth want id → *sync.Mutex

// mindAskEnd: how to end the ask waiting in a mouth (MindAskEnd).
var mindAskEnd sync.Map // mouth want id → context.CancelFunc

// MindAskEnd ends what is waiting in a mouth, as unanswered: a question that
// matters more is asked in its place.
func MindAskEnd(mouthID string) {
	if end, ok := mindAskEnd.Load(mouthID); ok {
		end.(context.CancelFunc)()
	}
}

// MindAskMore is what an ask carries beyond its options: Fields put in
// mind_waiting beside them (a want's question for its picker, tiles to choose
// between), and Free — any words are an answer, not only an option's id.
type MindAskMore struct {
	Fields map[string]any
	Free   bool
}

// MindAsk asks the person, in a mind's mouth, and waits for their answer: the
// ask in mind_waiting (the chat's buttons, counted as needing them in
// attention), the answer in mind_decision. It returns the option chosen, or
// false when they said cancel, the wait ran out, or ctx ended.
func MindAsk(ctx context.Context, mouth *Want, title string, opts []MindOption) (string, bool) {
	return MindAskWith(ctx, mouth, title, opts, MindAskMore{})
}

// MindAskWith is MindAsk carrying more (MindAskMore).
func MindAskWith(ctx context.Context, mouth *Want, title string, opts []MindOption, more MindAskMore) (string, bool) {
	if len(opts) == 0 {
		return "", false
	}
	lock, _ := mindAsking.LoadOrStore(mouth.Metadata.ID, &sync.Mutex{})
	lock.(*sync.Mutex).Lock()
	defer lock.(*sync.Mutex).Unlock()
	ctx, end := context.WithCancel(ctx)
	defer end()
	mindAskEnd.Store(mouth.Metadata.ID, end)
	defer mindAskEnd.Delete(mouth.Metadata.ID)

	options := make([]any, 0, len(opts))
	for _, o := range opts {
		options = append(options, map[string]any{"id": o.ID, "name": o.Name, "kind": o.Kind})
	}
	waiting := map[string]any{"title": title, "options": options, "at": time.Now().Format(time.RFC3339)}
	for k, v := range more.Fields {
		waiting[k] = v
	}
	StoreStateMulti(mouth, map[string]any{"mind_status": ws_waiting, "mind_waiting": waiting, "mind_decision": ""})
	RecordCCActivity(mouth, "waiting", title)
	done := func() {
		StoreStateMulti(mouth, map[string]any{"mind_status": ws_thinking, "mind_waiting": nil, "mind_decision": ""})
	}

	deadline := time.Now().Add(acpWaitMax)
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			done()
			return "", false
		case <-time.After(time.Second):
		}
		decision := strings.TrimSpace(GetCurrent(mouth, "mind_decision", ""))
		if decision == "" {
			continue
		}
		if decision == "cancel" {
			done()
			return "", false
		}
		for _, o := range opts {
			if o.ID == decision {
				done()
				return o.ID, true
			}
		}
		if more.Free {
			done()
			return decision, true
		}
		// Not one of its choices: asked again.
		StoreStateMulti(mouth, map[string]any{"mind_waiting": waiting, "mind_decision": ""})
	}
	done()
	return "", false
}
