package server

import (
	"math"
	"sync"
	"time"

	mywant "mywant/engine/core"
)

// Things that move: one ticker for all (the blocked-cell snapshot built once a tick), at a character's interval.

// thingMotionState: where a thing in flight is — in memory (a label write rewrites the whole file), as a real
// number (cells are where it rests). Made when it starts, dropped when it stops.
type thingMotionState struct {
	x, y float64
	// Velocity in cells per TICK, which is what stepBody adds to a position.
	// The same units the character mover uses, misleadingly named "speed in
	// cells per second" over there; keeping them identical is what makes a
	// thing and a character given the same numbers move alike.
	vx, vy float64
}

var (
	thingMotionMu     sync.Mutex
	thingMotionStates = map[string]*thingMotionState{}
)

// thingMotionInterval matches CharacterMotionInterval deliberately — see the
// note above about the same board. Not imported from core: that constant is
// about how often a want paces itself, and this is a ticker of the server's
// own; sharing the number is the point, sharing the declaration would tie two
// unrelated schedules together.
const thingMotionInterval = 250 * time.Millisecond

// Friction: the fraction of speed kept after one second (not per tick), so a shove coasts about three cells and
// stops. `mywant.io/damping` per thing: 1 frictionless, 0 no slide.
const (
	thingDampingPerSecond = 0.25
	thingDampingLabel     = "mywant.io/damping"
	// Below this (in cells per tick) a thing is not moving, it is drifting
	// imperceptibly, and it is put down properly instead.
	thingRestSpeed = 0.02
)

// startThingMotion begins the loop. Called once at server start.
func (s *Server) startThingMotion() {
	go func() {
		ticker := time.NewTicker(thingMotionInterval)
		defer ticker.Stop()
		for range ticker.C {
			s.thingMotionTick()
		}
	}()
}

// thingMotionTick advances every moving thing by one tick.
func (s *Server) thingMotionTick() {
	// Nothing to move things against before the board exists — and reading the
	// want list through a nil builder is a panic in a goroutine nobody is
	// watching.
	if s.thingLabels == nil || s.globalBuilder == nil {
		return
	}
	all := s.thingLabels.All()

	// Built once for the whole tick rather than per thing: it walks every want,
	// and every thing on the board is being stopped by the same walls.
	var blocked map[[2]int]bool
	var allWants []*mywant.Want
	built := false

	moves := make([]thingMove, 0, 4)
	rested := make([]string, 0, 2)

	for id, labels := range all {
		b, moving, ok := thingBodyOf(labels)
		// An archived thing is put away, not parked: it does not travel.
		if !ok || !moving || labels[thingArchivedLabel] == "true" {
			// Stopped from outside — somebody turned the flag off, or took the
			// thing off the board — rather than by running out of speed. Put it
			// down where it actually is first: the label still says where the
			// throw BEGAN, and dropping the flight state without writing would
			// teleport it back there.
			if x, y, flying := landThing(id); flying {
				s.putThingDown(id, x, y)
				rested = append(rested, id)
			}
			continue
		}

		if !built {
			blocked = s.blockedCellSnapshot()
			built = true
			allWants = s.globalBuilder.GetWants()
		}

		st := beginOrContinueFlight(id, b)

		// A want steering this thing is a motor, not a shove: it sets the
		// velocity outright every tick, so friction never accumulates against
		// it and a driven thing holds its speed. Friction is for what is
		// coasting on its own momentum, which is the only thing that should
		// come to a stop by itself.
		//
		// `decay` is also what the NEXT step will be scaled by, which is what
		// makes the velocity reported below a prediction rather than a guess —
		// see thingMove.
		decay := 1.0
		if dx, dy, steered := steerThing(allWants, id, labels); steered {
			st.vx, st.vy = dx, dy
		} else {
			decay = math.Pow(dampingOf(labels), thingMotionInterval.Seconds())
			st.vx *= decay
			st.vy *= decay
		}

		x, y, moved, _ := stepBody(blocked, body{x: st.x, y: st.y, dx: st.vx, dy: st.vy})

		// Two ways to be finished: slowed to nothing, or held against a wall.
		// Both are the thing coming to rest, and both end the same way — put it
		// down where it is and say so — because a thing pressed motionless
		// against a wall for the rest of the session is not in flight.
		if math.Hypot(st.vx, st.vy) < thingRestSpeed || !moved {
			landThing(id)
			s.putThingDown(id, x, y)
			rested = append(rested, id)
			// A last frame, at rest. Without it a browser filling the gaps
			// between frames would carry on past the true stopping point on the
			// velocity it was last told about, and only be corrected by the
			// next thing that happened to refetch. A zero velocity is the
			// instruction to stop predicting.
			moves = append(moves, thingMove{ID: id, X: x, Y: y})
			continue
		}

		st.x, st.y = x, y
		moves = append(moves, thingMove{
			ID: id, X: x, Y: y,
			VX: st.vx * decay, VY: st.vy * decay,
		})

		// Arriving somewhere can put it on a plate, exactly as a footstep can.
		s.syncThingOccupancy(id, x, y)
	}

	// One frame for the whole tick, carrying the positions themselves.
	//
	// Not a board change, which a browser answers by fetching the catalog: a
	// thing that moved is the same thing, and its position is small enough to
	// say, the way a character's is.
	if len(moves) > 0 {
		go broadcastSSE("thing_moved", moves)
	}
	// Coming to rest is a different event: the moving flag changed, which is a
	// fact about the thing rather than about where it is.
	for _, id := range rested {
		boardThingsChanged(id)
	}
}

// beginOrContinueFlight returns the thing's live motion state, seeding it from
// its labels the first tick of a flight.
func beginOrContinueFlight(id string, b body) *thingMotionState {
	thingMotionMu.Lock()
	defer thingMotionMu.Unlock()
	if st, ok := thingMotionStates[id]; ok {
		return st
	}
	st := &thingMotionState{x: b.x, y: b.y, vx: b.dx, vy: b.dy}
	thingMotionStates[id] = st
	return st
}

// landThing ends a flight, reporting where the thing had got to. Reports false
// for a thing that was not in flight, so a thing sitting still is not put down
// again every tick.
//
// Also drops the heading it was steering by: starting again begins from where
// its label says it is, with no heading, rather than from a stale one.
func landThing(id string) (x, y float64, flying bool) {
	thingMotionMu.Lock()
	st, ok := thingMotionStates[id]
	if ok {
		x, y = st.x, st.y
		delete(thingMotionStates, id)
	}
	thingMotionMu.Unlock()
	forgetThingMotion(id)
	return x, y, ok
}

// putThingDown writes where a thing ended up onto its labels — flight's one write to disk, fraction kept. The speed
// labels are the shove, left as they are, so setting moving again repeats the throw.
func (s *Server) putThingDown(id string, x, y float64) {
	if s.thingLabels != nil {
		_ = s.thingLabels.Set(id, "mywant.io/canvas-x", posLabel(x))
		_ = s.thingLabels.Set(id, "mywant.io/canvas-y", posLabel(y))
		_ = s.thingLabels.Set(id, thingMovingLabel, "false")
	}
	// Where it stopped counts as an arrival: a thing that slid onto a plate and
	// settled there is standing on it.
	s.syncThingOccupancy(id, x, y)
}

// dampingOf reads how slippery a thing is, as the fraction of speed kept per
// second. Anything outside 0..1 is not a damping factor — a value above one is
// a thing that accelerates itself — so the standard rate stands in.
func dampingOf(labels map[string]string) float64 {
	raw, ok := labels[thingDampingLabel]
	if !ok {
		return thingDampingPerSecond
	}
	v, err := parseFloatLabel(raw)
	if err != nil || v < 0 || v > 1 {
		return thingDampingPerSecond
	}
	return v
}

// thingMove: one thing's new position for the browser, as numbers, with the NEXT step's velocity (already damped
// once) so the browser can fill frames between ticks without overshooting. Zero velocity means stopped.
type thingMove struct {
	ID string  `json:"id"`
	X  float64 `json:"x"`
	Y  float64 `json:"y"`
	// Cells per tick — the same units the speed labels use.
	VX float64 `json:"vx"`
	VY float64 `json:"vy"`
}

// liveThingPositions returns where the things currently in flight actually are,
// for anything that reads positions off the labels — which, mid-flight, are
// where the thing was when it last came to rest.
//
// Without this a page loading while something is sliding draws it at its old
// cell until the next frame arrives, and worse, any refetch during the flight
// yanks it back there.
func liveThingPositions() map[string][2]float64 {
	thingMotionMu.Lock()
	defer thingMotionMu.Unlock()
	if len(thingMotionStates) == 0 {
		return nil
	}
	out := make(map[string][2]float64, len(thingMotionStates))
	for id, st := range thingMotionStates {
		out[id] = [2]float64{st.x, st.y}
	}
	return out
}

// overlayThingMotion rewrites the canvas coordinates of anything in flight to
// where it is now. Copies the map it edits: All() hands out the store's own
// label maps, and a reader must not write through them.
func overlayThingMotion(labels map[string]map[string]string) map[string]map[string]string {
	live := liveThingPositions()
	if len(live) == 0 {
		return labels
	}
	out := make(map[string]map[string]string, len(labels))
	for id, l := range labels {
		pos, moving := live[id]
		if !moving {
			out[id] = l
			continue
		}
		copied := make(map[string]string, len(l))
		for k, v := range l {
			copied[k] = v
		}
		copied["mywant.io/canvas-x"] = posLabel(pos[0])
		copied["mywant.io/canvas-y"] = posLabel(pos[1])
		out[id] = copied
	}
	return out
}
