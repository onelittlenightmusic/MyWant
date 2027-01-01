package mywant

import (
	"context"
	"sync"
	"time"
)

// The bus finds who an event is for by its topic (docs/want-pubsub-design.md):
// its type, the want it came from, and the name it is about — a state key, a
// parameter, an agent. A subscription that names a topic is called only for
// that topic; one that does not is called for every event of its type, as
// every subscription was before (a state written anywhere on the board called
// every expose handler of every want, each to check the event and drop it).

// AnyTopic in a topic's source or key matches every source or key.
const AnyTopic = "*"

// TopicSubscription is a subscription that names its topic.
type TopicSubscription interface {
	EventSubscription
	// Topic is the source want (or "__global__", a parent's name for a
	// parameter) and the key it listens for; AnyTopic for any.
	Topic() (source, key string)
}

// OwnedSubscription is a subscription a want made for itself, from its spec:
// removed all at once when the want is unregistered (UnsubscribeOwner), and
// before it is registered again — so a want registered twice is not
// subscribed twice.
type OwnedSubscription interface {
	EventSubscription
	SubscriptionOwner() string
}

type topicKey struct{ source, key string }

// eventTopic is the topic an event is published on.
func eventTopic(e WantEvent) topicKey {
	switch ev := e.(type) {
	case *StateChangeEvent:
		return topicKey{ev.GetSourceName(), ev.StateKey}
	case *ParameterChangeEvent:
		return topicKey{ev.GetSourceName(), ev.ParamName}
	case *MonitorAgentEvent:
		return topicKey{ev.GetSourceName(), ev.AgentName}
	case *GlobalStateChangeEvent:
		return topicKey{ev.GetSourceName(), ev.Key}
	}
	return topicKey{e.GetSourceName(), ""}
}

func subscriptionTopic(s EventSubscription) topicKey {
	if t, ok := s.(TopicSubscription); ok {
		src, key := t.Topic()
		if src == "" {
			src = AnyTopic
		}
		if key == "" {
			key = AnyTopic
		}
		return topicKey{src, key}
	}
	return topicKey{AnyTopic, AnyTopic}
}

// indexAdd and indexRemove keep the topic index; called with uss.mutex held.
// Slices are replaced, never changed in place: an Emit may be reading one.
func (uss *UnifiedSubscriptionSystem) indexAdd(t EventType, s EventSubscription) {
	if uss.index == nil {
		uss.index = map[EventType]map[topicKey][]EventSubscription{}
	}
	m := uss.index[t]
	if m == nil {
		m = map[topicKey][]EventSubscription{}
		uss.index[t] = m
	}
	k := subscriptionTopic(s)
	list := m[k]
	next := make([]EventSubscription, len(list), len(list)+1)
	copy(next, list)
	m[k] = append(next, s)
}

func (uss *UnifiedSubscriptionSystem) indexRemove(t EventType, s EventSubscription) {
	m := uss.index[t]
	if m == nil {
		return
	}
	k := subscriptionTopic(s)
	list := m[k]
	next := make([]EventSubscription, 0, len(list))
	for _, x := range list {
		if x != s {
			next = append(next, x)
		}
	}
	if len(next) == 0 {
		delete(m, k)
	} else {
		m[k] = next
	}
}

// subscribersFor are the subscriptions an event is for: its topic, its source
// with any key, its key from any source, and those that name no topic.
// Called with uss.mutex read-held.
func (uss *UnifiedSubscriptionSystem) subscribersFor(t EventType, e WantEvent) []EventSubscription {
	m := uss.index[t]
	if len(m) == 0 {
		return nil
	}
	k := eventTopic(e)
	var out []EventSubscription
	seen := map[topicKey]bool{}
	for _, q := range []topicKey{k, {k.source, AnyTopic}, {AnyTopic, k.key}, {AnyTopic, AnyTopic}} {
		if seen[q] {
			continue
		}
		seen[q] = true
		out = append(out, m[q]...)
	}
	return out
}

// UnsubscribeOwner removes every subscription a want made for itself.
func (uss *UnifiedSubscriptionSystem) UnsubscribeOwner(owner string) {
	if owner == "" {
		return
	}
	uss.mutex.Lock()
	defer uss.mutex.Unlock()
	for t, subs := range uss.subscriptions {
		next := make([]EventSubscription, 0, len(subs))
		for _, s := range subs {
			if o, ok := s.(OwnedSubscription); ok && o.SubscriptionOwner() == owner {
				uss.indexRemove(t, s)
				uss.mailboxes.Delete(s)
				continue
			}
			next = append(next, s)
		}
		uss.subscriptions[t] = next
	}
}

// A subscription's mailbox, for events delivered as values (a state, a
// global state): what is waiting, one per topic, newest kept — a value
// changed twice before its handler ran is handed over once, as it is now. One
// goroutine drains it while there is something in it, in the order the topics
// came, and is gone when it is empty: none waits on an idle board. Before, an
// asynchronous event started a goroutine for every subscriber, every time,
// and two of them for the same value could land in either order.
type mailbox struct {
	mu      sync.Mutex
	order   []topicKey
	pending map[topicKey]WantEvent
	running bool
}

func (uss *UnifiedSubscriptionSystem) post(s EventSubscription, e WantEvent, c *busCounters) {
	v, _ := uss.mailboxes.LoadOrStore(s, &mailbox{pending: map[topicKey]WantEvent{}})
	mb := v.(*mailbox)
	k := eventTopic(e)
	mb.mu.Lock()
	if _, waiting := mb.pending[k]; !waiting {
		mb.order = append(mb.order, k)
	}
	mb.pending[k] = e
	start := !mb.running
	mb.running = true
	mb.mu.Unlock()
	if !start {
		return
	}
	c.goroutines.Add(1)
	go func() {
		for {
			mb.mu.Lock()
			if len(mb.order) == 0 {
				mb.running = false
				mb.mu.Unlock()
				return
			}
			k := mb.order[0]
			mb.order = mb.order[1:]
			ev := mb.pending[k]
			delete(mb.pending, k)
			mb.mu.Unlock()
			c.calls.Add(1)
			s.OnEvent(context.Background(), ev)
		}
	}()
}

// EventTypeGlobalStateChange is a global state key changed: what imports it
// reads a new value (docs/want-pubsub-design.md, global state → imports).
const EventTypeGlobalStateChange EventType = "global_state_change"

// globalStateSource is the source of a global state change.
const globalStateSource = "__global__"

// GlobalStateChangeEvent is one global state key changed.
type GlobalStateChangeEvent struct {
	BaseEvent
	Key      string
	Value    any
	Previous any
}

func emitGlobalStateChange(key string, value, previous any) {
	bumpGlobalKeySeq(key) // a new value, not yet read by the wants importing it (import_reads.go)
	GetGlobalSubscriptionSystem().Emit(context.Background(), &GlobalStateChangeEvent{
		BaseEvent: BaseEvent{EventType: EventTypeGlobalStateChange, SourceName: globalStateSource, Timestamp: time.Now()},
		Key:       key, Value: value, Previous: previous,
	})
}

// EventTypeWantOutput is a want's murmur: its answer told at one of its
// type's timings. Published on the topic "type:<its type>", for the wants
// that hear that type (spec.hear) — each subscribed for itself, so a murmur
// no longer searches the board for its hearers.
const EventTypeWantOutput EventType = "want_output"

// TypeTopic is the topic source for every want of a type.
func TypeTopic(wantType string) string { return "type:" + wantType }

// WantOutputEvent is one murmur. Data is what the server publishing it hands
// its hearers (OnHearing): the murmur and what it is about.
type WantOutputEvent struct {
	BaseEvent
	FromName string // the want that said it
	FromType string
	Data     any
}

// PublishWantOutput publishes a murmur of a want of wantType, synchronously:
// its hearers are handed it before this returns, in order.
func PublishWantOutput(fromName, fromType string, data any) {
	GetGlobalSubscriptionSystem().Emit(context.Background(), &WantOutputEvent{
		BaseEvent: BaseEvent{EventType: EventTypeWantOutput, SourceName: TypeTopic(fromType), Timestamp: time.Now()},
		FromName:  fromName, FromType: fromType, Data: data,
	})
}

// OnHearing is what hearing a murmur does, set by the server: whether the
// hearer hears it — its entries' timings, and whether it is among the nearest
// of the type on the board, which only the server knows — and if so handing
// it over and waking it. Heard once, however many of its entries match.
var OnHearing func(hearer *Want, entries []HearSpec, ev *WantOutputEvent)

// hearHandler is a want hearing the wants of one type (its spec.hear
// entries for that type).
type hearHandler struct {
	want    *Want
	typ     string
	entries []HearSpec
}

func (h *hearHandler) GetSubscriberName() string {
	return h.want.Metadata.Name + ":hear:" + h.typ
}
func (h *hearHandler) Topic() (string, string)   { return TypeTopic(h.typ), AnyTopic }
func (h *hearHandler) SubscriptionOwner() string { return h.want.Metadata.Name }

func (h *hearHandler) OnEvent(_ context.Context, event WantEvent) EventResponse {
	ev, ok := event.(*WantOutputEvent)
	if !ok || ev.FromName == h.want.Metadata.Name || OnHearing == nil {
		return EventResponse{}
	}
	OnHearing(h.want, h.entries, ev)
	return EventResponse{Handled: true}
}

// subscribeHearing subscribes a want to the types it hears, one subscription
// a type. What comes from off the board (HearOutside) is not a want's murmur.
func subscribeHearing(w *Want) {
	byType := map[string][]HearSpec{}
	var order []string
	for _, h := range w.Spec.Hear {
		if h.Type == "" || h.Type == HearOutside {
			continue
		}
		if _, ok := byType[h.Type]; !ok {
			order = append(order, h.Type)
		}
		byType[h.Type] = append(byType[h.Type], h)
	}
	for _, t := range order {
		w.GetSubscriptionSystem().Subscribe(EventTypeWantOutput, &hearHandler{want: w, typ: t, entries: byType[t]})
	}
}
