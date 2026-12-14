package mywant

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type topicRecorder struct {
	name, src, key string
	mu             sync.Mutex
	got            []any
	block          chan struct{} // the first call waits on it, when set
}

func (r *topicRecorder) GetSubscriberName() string { return r.name }
func (r *topicRecorder) Topic() (string, string)   { return r.src, r.key }
func (r *topicRecorder) OnEvent(_ context.Context, e WantEvent) EventResponse {
	r.mu.Lock()
	first := len(r.got) == 0
	if sce, ok := e.(*StateChangeEvent); ok {
		r.got = append(r.got, sce.StateValue)
	} else {
		r.got = append(r.got, e.GetSourceName())
	}
	r.mu.Unlock()
	if first && r.block != nil {
		<-r.block
	}
	return EventResponse{Handled: true}
}
func (r *topicRecorder) values() []any {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]any(nil), r.got...)
}

type anyRecorder struct{ topicRecorder }

func (r *anyRecorder) Topic() {} // hides topicRecorder.Topic: names no topic

func stateEvent(src, key string, v any) *StateChangeEvent {
	return &StateChangeEvent{BaseEvent: BaseEvent{EventType: EventTypeStateChange, SourceName: src, Timestamp: time.Now()}, StateKey: key, StateValue: v}
}

func busWait(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for i := 0; i < 200; i++ {
		if ok() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// An event reaches the subscriptions of its topic, of its source with any
// key, and those that name no topic — not the rest.
func TestBusTopicRouting(t *testing.T) {
	uss := NewUnifiedSubscriptionSystem()
	exact := &topicRecorder{name: "exact", src: "血管", key: "output"}
	anyKey := &topicRecorder{name: "anykey", src: "血管", key: AnyTopic}
	otherKey := &topicRecorder{name: "otherkey", src: "血管", key: "phase"}
	otherSrc := &topicRecorder{name: "othersrc", src: "胃", key: "output"}
	legacy := &anyRecorder{topicRecorder{name: "legacy"}}
	for _, s := range []EventSubscription{exact, anyKey, otherKey, otherSrc, legacy} {
		uss.Subscribe(EventTypeStateChange, s)
	}
	uss.Emit(context.Background(), stateEvent("血管", "output", 7.9))
	busWait(t, "deliveries", func() bool {
		return len(exact.values()) == 1 && len(anyKey.values()) == 1 && len(legacy.values()) == 1
	})
	time.Sleep(30 * time.Millisecond)
	if n := len(otherKey.values()) + len(otherSrc.values()); n != 0 {
		t.Errorf("%d events reached subscriptions of another topic", n)
	}
	if st := uss.BusStats()[EventTypeStateChange]; st.Calls != 3 {
		t.Errorf("calls = %d, want 3", st.Calls)
	}
}

// A value changed again before its handler ran is handed over once, newest;
// a handler is never run twice at once, and nothing waits once it is done.
func TestBusMailboxKeepsNewest(t *testing.T) {
	uss := NewUnifiedSubscriptionSystem()
	r := &topicRecorder{name: "r", src: "口", key: "output", block: make(chan struct{})}
	uss.Subscribe(EventTypeStateChange, r)
	uss.Emit(context.Background(), stateEvent("口", "output", 1))
	busWait(t, "the first", func() bool { return len(r.values()) == 1 })
	uss.Emit(context.Background(), stateEvent("口", "output", 2))
	uss.Emit(context.Background(), stateEvent("口", "output", 3))
	close(r.block)
	busWait(t, "the newest", func() bool { return len(r.values()) == 2 })
	time.Sleep(30 * time.Millisecond)
	if got := r.values(); len(got) != 2 || got[0] != 1 || got[1] != 3 {
		t.Errorf("handled %v, want [1 3]", got)
	}
	if g := uss.BusStats()[EventTypeStateChange].Goroutines; g != 1 {
		t.Errorf("goroutines = %d, want 1 (the one busy with the first drains the rest)", g)
	}
}

// A want registered twice is subscribed once, and unregistered, not at all.
func TestRegisterWantTwiceSubscribesOnce(t *testing.T) {
	w := &Want{Metadata: Metadata{Name: "bus-twice"}, Spec: WantSpec{
		Exposes: []ExposeEntry{{CurrentState: "output", As: "want:bus-twice/output"}},
		Imports: map[string]string{"want:bus-src/output": "input"},
	}}
	uss := GetGlobalSubscriptionSystem()
	owned := func() int {
		n := 0
		uss.mutex.RLock()
		defer uss.mutex.RUnlock()
		for _, subs := range uss.subscriptions {
			for _, s := range subs {
				if o, ok := s.(OwnedSubscription); ok && o.SubscriptionOwner() == "bus-twice" {
					n++
				}
			}
		}
		return n
	}
	RegisterWant(w)
	once := owned()
	RegisterWant(w)
	if twice := owned(); twice != once || once != 2 {
		t.Errorf("subscriptions: %d after one registration, %d after two; want 2 and 2", once, twice)
	}
	UnregisterWant("bus-twice")
	if n := owned(); n != 0 {
		t.Errorf("%d subscriptions left after unregistering", n)
	}
}

// A top-level want importing a global state key has its monitor run at once
// when the key changes; one importing another key is not woken.
func TestImportWakesOnGlobalStateChange(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	polls := map[string]*atomic.Int32{}
	for _, c := range []struct{ name, imp string }{{"wake-reader", "want:wake-src/output"}, {"wake-other", "want:elsewhere/output"}} {
		w := &Want{Metadata: Metadata{Name: c.name}, Spec: WantSpec{Imports: map[string]string{c.imp: "input"}}}
		n := &atomic.Int32{}
		polls[c.name] = n
		pa := NewPollingAgent("wake-test-"+c.name, time.Hour, "wake-test", "monitor",
			func(context.Context, *Want) (bool, error) { n.Add(1); return false, nil })
		if err := pa.Start(ctx, w); err != nil {
			t.Fatal(err)
		}
		defer pa.Stop()
		RegisterWant(w)
		defer UnregisterWant(c.name)
	}
	time.Sleep(100 * time.Millisecond)
	before := map[string]int32{"wake-reader": polls["wake-reader"].Load(), "wake-other": polls["wake-other"].Load()}

	emitGlobalStateChange("want:wake-src/output", 7.9, nil)

	busWait(t, "the reader's monitor", func() bool { return polls["wake-reader"].Load() > before["wake-reader"] })
	time.Sleep(100 * time.Millisecond)
	if polls["wake-other"].Load() != before["wake-other"] {
		t.Error("a want importing another key was woken")
	}
}
