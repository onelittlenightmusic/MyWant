package mywant

import (
	"fmt"
	"runtime"
	"sync"
	"testing"
	"time"

	"mywant/engine/core/chain"
)

// read takes what arrives on ch until nothing has come for quiet.
func read(ch chain.Chan, quiet time.Duration) []TransportPacket {
	var got []TransportPacket
	for {
		select {
		case v := <-ch:
			got = append(got, v.(TransportPacket))
		case <-time.After(quiet):
			return got
		}
	}
}

// ints are the payloads, in the order they came; done counts Done packets.
func ints(ps []TransportPacket) (vals []int, done int) {
	for _, p := range ps {
		if p.Done {
			done++
			continue
		}
		vals = append(vals, p.Payload.(int))
	}
	return
}

// check: each of 0..n-1 exactly once, in order.
func checkAll(t *testing.T, what string, vals []int, n int) {
	t.Helper()
	if len(vals) != n {
		t.Fatalf("%s: got %d packets, want %d", what, len(vals), n)
	}
	for i, v := range vals {
		if v != i {
			t.Fatalf("%s: packet %d is %d (duplicated, lost or out of order)", what, i, v)
		}
	}
}

func TestPacketBusDeliversInOrder(t *testing.T) {
	b := newPacketBus()
	ch := b.subscribe("t", "w")
	for i := 0; i < 100; i++ {
		b.publish("t", TransportPacket{Payload: i})
	}
	b.publish("t", TransportPacket{Done: true})
	vals, done := ints(read(ch, 100*time.Millisecond))
	checkAll(t, "subscriber", vals, 100)
	if done != 1 {
		t.Fatalf("done packets %d, want 1", done)
	}
}

func TestPacketBusReplaysToLateWant(t *testing.T) {
	b := newPacketBus()
	for i := 0; i < 50; i++ {
		b.publish("t", TransportPacket{Payload: i})
	}
	vals, _ := ints(read(b.subscribe("t", "late"), 100*time.Millisecond))
	checkAll(t, "late subscriber", vals, 50)
}

func TestPacketBusReplayIsBounded(t *testing.T) {
	b := newPacketBus()
	n := packetReplay + 500
	for i := 0; i < n; i++ {
		b.publish("t", TransportPacket{Payload: i})
	}
	vals, _ := ints(read(b.subscribe("t", "late"), 200*time.Millisecond))
	if len(vals) != packetReplay || vals[0] != 500 || vals[len(vals)-1] != n-1 {
		t.Fatalf("replayed %d packets from %v to %v, want %d from 500 to %d", len(vals), vals[0], vals[len(vals)-1], packetReplay, n-1)
	}
}

func TestPacketBusSameWantSameChannel(t *testing.T) {
	b := newPacketBus()
	a, c := b.subscribe("t", "w"), b.subscribe("t", "w")
	if a != c {
		t.Fatal("subscribing again made a second channel")
	}
	b.publish("t", TransportPacket{Payload: 0})
	vals, _ := ints(read(a, 100*time.Millisecond))
	checkAll(t, "subscriber", vals, 1)
}

func TestPacketBusTopicsAreApart(t *testing.T) {
	b := newPacketBus()
	x, y := b.subscribe("x", "w"), b.subscribe("y", "w")
	b.publish("x", TransportPacket{Payload: 0})
	if got := read(y, 50*time.Millisecond); len(got) != 0 {
		t.Fatalf("topic y got %d packets of x", len(got))
	}
	vals, _ := ints(read(x, 50*time.Millisecond))
	checkAll(t, "x", vals, 1)
}

// A want connecting while packets are sent gets each once, in order — the
// watermill bus duplicated some and reordered them.
func TestPacketBusSubscribeWhilePublishing(t *testing.T) {
	for r := 0; r < 60; r++ {
		b := newPacketBus()
		topic := fmt.Sprint("t", r)
		const n = 200
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < n; i++ {
				b.publish(topic, TransportPacket{Payload: i})
			}
		}()
		time.Sleep(time.Duration(r%5) * 20 * time.Microsecond)
		ch := b.subscribe(topic, "w")
		wg.Wait()
		vals, _ := ints(read(ch, 100*time.Millisecond))
		checkAll(t, fmt.Sprint("run ", r), vals, n)
	}
}

// A want that does not read holds neither the sender nor the other wants,
// and gets everything, in order, once it reads — the watermill bus lost
// those beyond its cache.
func TestPacketBusSlowWantHoldsNobody(t *testing.T) {
	b := newPacketBus()
	slow := b.subscribe("t", "slow")
	fast := b.subscribe("t", "fast")
	const n = 3000
	sent := make(chan struct{})
	go func() {
		for i := 0; i < n; i++ {
			b.publish("t", TransportPacket{Payload: i})
		}
		close(sent)
	}()
	var fastVals []int
	done := make(chan struct{})
	go func() {
		fastVals, _ = ints(read(fast, 200*time.Millisecond))
		close(done)
	}()
	select {
	case <-sent:
	case <-time.After(3 * time.Second):
		t.Fatal("the sender was held by a want not reading")
	}
	<-done
	checkAll(t, "fast want", fastVals, n)
	time.Sleep(300 * time.Millisecond)
	vals, _ := ints(read(slow, 200*time.Millisecond))
	checkAll(t, "slow want, reading late", vals, n)
}

func TestPacketBusConcurrentSenders(t *testing.T) {
	b := newPacketBus()
	ch := b.subscribe("t", "w")
	const senders, each = 8, 250
	var wg sync.WaitGroup
	for s := 0; s < senders; s++ {
		wg.Add(1)
		go func(s int) {
			defer wg.Done()
			for i := 0; i < each; i++ {
				b.publish("t", TransportPacket{Payload: s*each + i})
			}
		}(s)
	}
	wg.Wait()
	vals, _ := ints(read(ch, 200*time.Millisecond))
	if len(vals) != senders*each {
		t.Fatalf("got %d packets, want %d", len(vals), senders*each)
	}
	seen := map[int]bool{}
	last := map[int]int{}
	for _, v := range vals {
		if seen[v] {
			t.Fatalf("packet %d twice", v)
		}
		seen[v] = true
		s := v / each
		if prev, ok := last[s]; ok && v < prev {
			t.Fatalf("sender %d's packets out of order", s)
		}
		last[s] = v
	}
}

// A deleted want's subscription ends: nothing more is queued for it and its
// queue's goroutine stops.
func TestPacketBusUnsubscribeWant(t *testing.T) {
	b := newPacketBus()
	g0 := runtime.NumGoroutine()
	ch := b.subscribe("t", "gone")
	keep := b.subscribe("t", "kept")
	b.unsubscribeWant("gone")
	for i := 0; i < 100; i++ {
		b.publish("t", TransportPacket{Payload: i})
	}
	if got := read(ch, 50*time.Millisecond); len(got) != 0 {
		t.Fatalf("a deleted want got %d packets", len(got))
	}
	vals, _ := ints(read(keep, 100*time.Millisecond))
	checkAll(t, "the other want", vals, 100)
	if b.subscribe("t", "gone") == ch {
		t.Fatal("subscribing again after deletion gave the old channel")
	}
	b.unsubscribeWant("gone")
	b.unsubscribeWant("kept")
	time.Sleep(50 * time.Millisecond)
	if n := runtime.NumGoroutine() - g0; n > 0 {
		t.Fatalf("%d goroutines left after every want was unsubscribed", n)
	}
}

// A want that never reads holds at most packetQueueMax: the oldest go.
func TestPacketBusQueueIsBounded(t *testing.T) {
	b := newPacketBus()
	ch := b.subscribe("t", "w")
	n := packetQueueMax + packetChanBuf + 1 + 500
	for i := 0; i < n; i++ {
		b.publish("t", TransportPacket{Payload: i})
	}
	vals, _ := ints(read(ch, 200*time.Millisecond))
	if len(vals) > packetQueueMax+packetChanBuf+1 {
		t.Fatalf("held %d packets, more than %d", len(vals), packetQueueMax+packetChanBuf+1)
	}
	if vals[len(vals)-1] != n-1 {
		t.Fatalf("the newest packet %d is missing (last %d)", n-1, vals[len(vals)-1])
	}
	for i := 1; i < len(vals); i++ {
		if vals[i] <= vals[i-1] {
			t.Fatalf("out of order at %d", i)
		}
	}
}
