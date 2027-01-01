package server

// The neighborhood (近傍): who is within hearing of whom on the board.
//
// A character's move is told here once (applyIntersections), and here alone
// it is worked out what came within hearingCells of them and what went out of
// it — the wants on the board, and the other characters. That is all the
// neighborhood decides: two events, come (近づく) and go (遠ざかる). What a
// coming or a going means is each listener's own judgement — a want heard
// saying what it last said, words said going by heard, a want's offers to its
// visitor ended, a theme's character arrived within earshot of its person.
//
//	move ─▶ applyNeighborhood ─▶ come / go ─▶ nearListeners (each decides)
//
// An event is traced when a listener acts on it (cause): a span of its own,
// near.come / near.go, by the character, to the want or character — linked to
// the want's trace — and what the listener did is marked in it (near.acted).
// What that wrote in the log keeps it as caused_by (kind near, the trace id),
// so a row's trace says why. Comings and goings nothing acted on are not
// kept: a walk crosses many.

import (
	"context"
	"math"
	"strconv"
	"sync"

	mywant "mywant/engine/core"

	"go.opentelemetry.io/otel/attribute"
)

// hearingCells: how far words carry on the board — what is said going by, a
// want's murmur (spec.hear too), a theme's character calling — the distance
// the board shows a bubble's words at (GUI nearCells). The neighborhood's one
// radius: config.yaml's near_cells (SetNearCells), 5 when not set.
var hearingCells = defaultNearCells

// defaultNearCells is the neighborhood's radius when near_cells is not set.
const defaultNearCells = 5.0

// SetNearCells sets the neighborhood's radius, in cells (config near_cells);
// 0 or less keeps the default. Set once at start, before any move is told.
func SetNearCells(n float64) {
	if n > 0 {
		hearingCells = n
	}
}

// NearCells is the neighborhood's radius, in cells, as the pages are told it.
func NearCells() float64 { return hearingCells }

// cellDistance is how far apart two places on the board are, in cells.
func cellDistance(ax, ay, bx, by float64) float64 { return math.Hypot(ax-bx, ay-by) }

// withinHearing: (ax, ay) and (bx, by) are within hearingCells of each other.
func withinHearing(ax, ay, bx, by float64) bool {
	return cellDistance(ax, ay, bx, by) <= hearingCells
}

// wantsWithin returns every want on the board within reach cells of (x, y).
func wantsWithin(x, y, reach float64, allWants []*mywant.Want) []*mywant.Want {
	var out []*mywant.Want
	for _, want := range allWants {
		if want.IsArchived() {
			continue
		}
		wx, err1 := strconv.ParseFloat(want.GetAnnotation(canvasLabelX), 64)
		wy, err2 := strconv.ParseFloat(want.GetAnnotation(canvasLabelY), 64)
		if err1 != nil || err2 != nil {
			continue
		}
		if cellDistance(wx, wy, x, y) <= reach {
			out = append(out, want)
		}
	}
	return out
}

type nearKind string

const (
	nearCome nearKind = "come" // came within hearing
	nearGo   nearKind = "go"   // went out of it
)

// nearEvent is one coming or going: Character came near (or went from) a
// Want, or the Other character.
type nearEvent struct {
	Kind      nearKind
	Character string
	Want      *mywant.Want
	Other     string
	Distance  float64
	traced    *nearTrace
}

// nearTrace is an event's span, made by the first listener to act on it.
type nearTrace struct {
	once sync.Once
	ctx  context.Context
	id   string
}

// cause traces the event as what made listener act (once for the event, a
// mark for each listener) and returns the link to keep on what it wrote.
func (ev nearEvent) cause(listener string) (context.Context, rowLink) {
	t := ev.traced
	if t == nil {
		t = &nearTrace{}
	}
	t.once.Do(func() {
		target := mywant.Ref{Kind: mywant.ActorCharacter, ID: ev.Other}
		var links []string
		attrs := []attribute.KeyValue{attribute.Float64("near.distance", ev.Distance), attribute.Float64("near.radius", hearingCells)}
		if ev.Want != nil {
			target = mywant.Ref{Kind: mywant.ActorWant, ID: ev.Want.Metadata.ID}
			links = append(links, mywant.Traceparent(mywant.ContextFor(mywant.ActorWant, ev.Want.Metadata.ID)))
			attrs = append(attrs, attribute.String(mywant.AttrWantID, ev.Want.Metadata.ID), attribute.String(mywant.AttrWantType, ev.Want.Metadata.Type))
		}
		ctx, sp := mywant.SpanLinked("near."+string(ev.Kind), mywant.Ref{Kind: mywant.ActorCharacter, ID: ev.Character}, target, links, attrs...)
		sp.End()
		t.ctx, t.id = ctx, sp.SpanContext().TraceID().String()
	})
	mywant.Event(t.ctx, "near.acted", mywant.Ref{Kind: mywant.ActorCharacter, ID: ev.Character}, mywant.Ref{}, attribute.String("near.listener", listener))
	return t.ctx, rowLink{Rel: relCausedBy, Kind: "near", ID: t.id}
}

// nearListener decides what a coming or going means, for what it is about.
type nearListener struct {
	name string
	on   func(ctx intersectionContext, ev nearEvent)
}

// nearListeners are told every coming and going, in this order. Set in init:
// what they do reaches back to the board's moves.
var nearListeners []nearListener

func init() {
	nearListeners = []nearListener{passingListener, overhearListener, offerEndListener}
}

var (
	// nearWants: by character, the wants within hearing of them as of their
	// last move. nearPeople: by character, the characters within hearing of
	// them (both ways). Guarded by intersectionMu.
	nearWants  = map[string]map[string]bool{}
	nearPeople = map[string]map[string]bool{}
)

// applyNeighborhood is a character's move told to the neighborhood: what came
// within hearing and what went out of it, told to the listeners. Called with
// intersectionMu held.
func applyNeighborhood(ctx intersectionContext, m mover, x, y float64, allWants []*mywant.Want) {
	if m.kind != moverCharacter {
		return
	}
	var events []nearEvent
	was := nearWants[m.id]
	now := map[string]bool{}
	for _, w := range wantsWithin(x, y, hearingCells, allWants) {
		now[w.Metadata.ID] = true
		if !was[w.Metadata.ID] {
			events = append(events, nearEvent{Kind: nearCome, Character: m.id, Want: w, Distance: wantDistance(w, x, y)})
		}
	}
	for id := range was {
		if !now[id] {
			if w := wantByID(allWants, id); w != nil {
				events = append(events, nearEvent{Kind: nearGo, Character: m.id, Want: w, Distance: wantDistance(w, x, y)})
			}
		}
	}
	nearWants[m.id] = now
	events = append(events, nearPeopleMoved(m.id, x, y)...)
	for _, ev := range events {
		ev.traced = &nearTrace{}
		for _, l := range nearListeners {
			l.on(ctx, ev)
		}
	}
}

// nearPeopleMoved works out the characters within hearing of id at (x, y),
// both ways, and returns the comings and goings.
func nearPeopleMoved(id string, x, y float64) []nearEvent {
	var events []nearEvent
	was := nearPeople[id]
	now := map[string]bool{}
	for other, at := range characterPositions() {
		if other == id || !withinHearing(x, y, at[0], at[1]) {
			continue
		}
		now[other] = true
		if !was[other] {
			events = append(events, nearEvent{Kind: nearCome, Character: id, Other: other, Distance: cellDistance(x, y, at[0], at[1])})
		}
	}
	positions := characterPositions()
	for other := range was {
		if !now[other] {
			d := math.Inf(1)
			if at, ok := positions[other]; ok {
				d = cellDistance(x, y, at[0], at[1])
			}
			events = append(events, nearEvent{Kind: nearGo, Character: id, Other: other, Distance: d})
			delete(nearPeople[other], id)
		}
	}
	for other := range now {
		if nearPeople[other] == nil {
			nearPeople[other] = map[string]bool{}
		}
		nearPeople[other][id] = true
	}
	nearPeople[id] = now
	return events
}

// nearNow: a and b are within hearing of each other, as the neighborhood has
// it from their last moves.
func nearNow(a, b string) bool {
	intersectionMu.Lock()
	defer intersectionMu.Unlock()
	return nearPeople[a][b]
}

// forgetNearWants has the wants around a character come afresh at their next
// move (heardWhereTheyStand): each is told as come again.
func forgetNearWants(characterID string) {
	intersectionMu.Lock()
	delete(nearWants, characterID)
	intersectionMu.Unlock()
}

// characterPositions is where every character on the board is.
func characterPositions() map[string][2]float64 {
	cursorsMu.RLock()
	defer cursorsMu.RUnlock()
	out := make(map[string][2]float64, len(cursors)+len(lastCursorPos))
	for id, e := range lastCursorPos {
		out[id] = [2]float64{e.X, e.Y}
	}
	for id, e := range cursors {
		out[id] = [2]float64{e.X, e.Y}
	}
	return out
}

// aboutAWant: the event is a character and a want — a want on the board, not
// one that is a character itself, nor a system one.
func aboutAWant(ev nearEvent) bool {
	return ev.Want != nil && !characterWantTypes[ev.Want.Metadata.Type] && !ev.Want.Metadata.IsSystemWant
}

// wantDistance is how far (x, y) is from the want's cell.
func wantDistance(w *mywant.Want, x, y float64) float64 {
	wx, err1 := strconv.ParseFloat(w.GetAnnotation(canvasLabelX), 64)
	wy, err2 := strconv.ParseFloat(w.GetAnnotation(canvasLabelY), 64)
	if err1 != nil || err2 != nil {
		return math.Inf(1)
	}
	return cellDistance(wx, wy, x, y)
}
