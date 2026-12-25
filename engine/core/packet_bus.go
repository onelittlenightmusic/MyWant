package mywant

import (
	"log"
	"sync"

	"github.com/samber/ro"

	"mywant/engine/core/chain"
)

// packetBus carries the packets a want provides (Provide / ProvideDone) to
// the wants whose `using` selects its labels.
//
// A topic — a provider's labels, serialized — is a ReplaySubject (samber/ro):
// a want connected late is given the last packetReplay packets, then the new
// ones, in order, and none twice — the replay and the registration happen
// under the subject's one lock. The watermill bus before it (core/pubsub)
// duplicated packets sent while a want connected, reordered them, and dropped
// those of a want that fell more than its cache behind (2026-12-25: 55 of
// 12,000 duplicated, 1,000 of 6,000 lost to a reader one second late).
//
// A ReplaySubject hands each packet to every subscriber on the sender's
// goroutine, under its lock: one want not reading would hold the sender and
// every other want of the topic. So each subscription has a queue of its own
// (packetQueue) that takes a packet at once and passes it on to the want's
// channel as the want reads.
type packetBus struct {
	mu     sync.Mutex
	topics map[string]ro.Subject[TransportPacket]
	// One subscription for each want on each topic (topic + "\x00" + want
	// ID): connecting again hands back the same channel.
	subs map[string]*packetSub
}

type packetSub struct {
	wantID string
	ch     chain.Chan
	sub    ro.Subscription
	q      *packetQueue
}

// packetReplay is how many packets of a topic a want connected late is given.
const packetReplay = 10000

// packetChanBuf is the buffer of a want's input channel from the bus.
const packetChanBuf = 30

func newPacketBus() *packetBus {
	return &packetBus{topics: map[string]ro.Subject[TransportPacket]{}, subs: map[string]*packetSub{}}
}

func (b *packetBus) topic(name string) ro.Subject[TransportPacket] {
	b.mu.Lock()
	defer b.mu.Unlock()
	s, ok := b.topics[name]
	if !ok {
		s = ro.NewReplaySubject[TransportPacket](packetReplay)
		b.topics[name] = s
	}
	return s
}

// publish sends a packet to the topic's wants, and keeps it for those to come.
func (b *packetBus) publish(topic string, p TransportPacket) {
	b.topic(topic).Next(p)
}

// subscribe is the want's channel on the topic: made the first time, the
// same one after.
func (b *packetBus) subscribe(topic, wantID string) chain.Chan {
	key := topic + "\x00" + wantID
	b.mu.Lock()
	if s, ok := b.subs[key]; ok {
		b.mu.Unlock()
		return s.ch
	}
	s := &packetSub{wantID: wantID, ch: make(chain.Chan, packetChanBuf)}
	s.q = newPacketQueue(s.ch, topic+" → "+wantID)
	b.subs[key] = s
	b.mu.Unlock()

	s.sub = b.topic(topic).Subscribe(ro.NewObserver(s.q.push, func(error) {}, func() {}))
	return s.ch
}

// unsubscribeWant ends the want's subscriptions (it was deleted): nothing is
// queued for it any more, and its queues stop.
func (b *packetBus) unsubscribeWant(wantID string) {
	b.mu.Lock()
	var gone []*packetSub
	for key, s := range b.subs {
		if s.wantID == wantID {
			gone = append(gone, s)
			delete(b.subs, key)
		}
	}
	b.mu.Unlock()
	for _, s := range gone {
		if s.sub != nil {
			s.sub.Unsubscribe()
		}
		s.q.stop()
	}
}

// packetQueue takes packets without waiting and passes them, in order, to a
// want's channel as fast as the want reads it. It holds up to packetQueueMax
// the want has not read yet — as many as a want connected late is given —
// and beyond that drops the oldest, saying so: a want that never reads must
// not grow the server without end.
type packetQueue struct {
	mu      sync.Mutex
	ready   *sync.Cond
	items   []TransportPacket
	name    string
	warn    int // the next length that is said in the log
	dropped int
	done    chan struct{}
	stopped bool
}

const packetQueueMax = packetReplay

func newPacketQueue(out chain.Chan, name string) *packetQueue {
	q := &packetQueue{name: name, warn: 1000, done: make(chan struct{})}
	q.ready = sync.NewCond(&q.mu)
	go q.run(out)
	return q
}

func (q *packetQueue) push(p TransportPacket) {
	q.mu.Lock()
	if q.stopped {
		q.mu.Unlock()
		return
	}
	if len(q.items) >= packetQueueMax {
		q.items[0] = TransportPacket{}
		q.items = q.items[1:]
		if q.dropped++; q.dropped == 1 || q.dropped%packetQueueMax == 0 {
			log.Printf("[PubSub] %s: not read — %d oldest packets dropped", q.name, q.dropped)
		}
	}
	q.items = append(q.items, p)
	if n := len(q.items); n >= q.warn && n < packetQueueMax {
		log.Printf("[PubSub] %s: %d packets not read yet", q.name, n)
		q.warn *= 10
	}
	q.mu.Unlock()
	q.ready.Signal()
}

func (q *packetQueue) stop() {
	q.mu.Lock()
	if !q.stopped {
		q.stopped = true
		q.items = nil
		close(q.done)
	}
	q.mu.Unlock()
	q.ready.Signal()
}

func (q *packetQueue) run(out chain.Chan) {
	for {
		q.mu.Lock()
		for len(q.items) == 0 && !q.stopped {
			q.ready.Wait()
		}
		if q.stopped {
			q.mu.Unlock()
			return
		}
		p := q.items[0]
		q.items[0] = TransportPacket{}
		q.items = q.items[1:]
		if len(q.items) == 0 {
			q.items = nil // let the drained backing array go
			q.warn = 1000
		}
		q.mu.Unlock()
		select {
		case out <- p:
		case <-q.done:
			return
		}
	}
}
