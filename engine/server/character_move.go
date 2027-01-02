package server

import (
	"math"

	mywant "mywant/engine/core"
)

// ── The one path every character move takes ──
// A cursor PUT and a drive tick both go through resolveMove, the only place that decides where a character
// ends up (walls included). The browser's own wall check is an optimisation for an immediate step.

// doorTypes are the want types that are a doorway rather than a plain tile.
// Mirrors DOOR_TYPES in web/src/components/dashboard/floorPlan.ts.
var doorTypes = map[string]bool{"door": true, "rpg_door": true}

// bumpEffectType is raised on a character's cursor each tick a move of theirs is stopped by something solid,
// through the per-cursor effects list (survives coalescing, replayed once by nonce); the client chooses the sound.
const bumpEffectType = "bump"

// blocksMovement reports whether a want makes the cells it covers impassable.
//
// A wall always does, and a window set in it. A door does only while it is locked — an unlocked door
// is a doorway, which is the whole point of it — which is why this reads the
// want's live `locked` state rather than deciding from the type alone.
func blocksMovement(w *mywant.Want) bool {
	if w.Metadata.Type == "wall" || w.Metadata.Type == "window" {
		return true
	}
	if !doorTypes[w.Metadata.Type] {
		return false
	}
	locked, ok := w.GetCurrent("locked")
	if !ok {
		return false
	}
	b, isBool := locked.(bool)
	return isBool && b
}

// blockedCells is the set of grid cells nothing may stand on.
//
// Whole footprints, not anchors: a wall stretched across four cells blocks
// four cells, and checking only its anchor left three of them walk-through.
// markWantOccupied already reads the canvas labels and expands the span, so
// this is the same geometry the layout itself uses rather than a second copy
// of it.
func blockedCells(allWants []*mywant.Want) map[[2]int]bool {
	cells := map[[2]int]bool{}
	for _, w := range allWants {
		if blocksMovement(w) {
			markWantOccupied(w, cells)
		}
	}
	return cells
}

// blockedCellSnapshot builds the blocked set from the live want list.
//
// Taken by callers BEFORE they lock cursorsMu: it walks every want and reads
// their labels, which is not work to do while holding the cursor lock, and
// resolving the move inside that lock afterwards is what keeps the check and
// the write atomic with respect to each other.
func (s *Server) blockedCellSnapshot() map[[2]int]bool {
	if s.globalBuilder == nil {
		return nil
	}
	return blockedCells(s.globalBuilder.GetWants())
}

// gridCellOf rounds a continuous position to the grid cell it stands on.
func gridCellOf(x, y float64) [2]int {
	return [2]int{int(math.Round(x)), int(math.Round(y))}
}

// resolveMove: where a character ends up. `continuous` (walking) checks the whole segment, so a fast step
// cannot jump a wall; a warp checks only where it lands. The destination is always checked.
func resolveMove(blocked map[[2]int]bool, fromX, fromY, toX, toY float64, continuous bool) (x, y float64, stopped bool) {
	if len(blocked) == 0 {
		return toX, toY, false
	}

	if !continuous {
		if blocked[gridCellOf(toX, toY)] {
			return fromX, fromY, true
		}
		return toX, toY, false
	}

	dx, dy := toX-fromX, toY-fromY
	dist := math.Hypot(dx, dy)
	if dist == 0 {
		return toX, toY, false
	}

	// Sampled at half a cell so no cell on the way can be stepped over, and
	// the last sample that stood somewhere legal is where they stop — walking
	// into a wall leaves you against it, not back where you started.
	steps := int(math.Ceil(dist / 0.5))
	lastX, lastY := fromX, fromY
	for i := 1; i <= steps; i++ {
		t := float64(i) / float64(steps)
		px, py := fromX+dx*t, fromY+dy*t
		if blocked[gridCellOf(px, py)] {
			return lastX, lastY, true
		}
		lastX, lastY = px, py
	}
	return toX, toY, false
}
