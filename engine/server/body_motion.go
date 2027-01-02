package server

import (
	"strconv"
	"strings"
)

// Motion for anything with a position — a character (driveOneCharacterTick) or a thing (thingMotion): speed,
// going, collision and write-back shared here; only where the position is kept differs.

// Label keys a thing's own motion is kept under, alongside the canvas-x/y it
// has always had. Prefixed like every other board label so a thing carries its
// movement the same way it carries its place.
const (
	thingSpeedXLabel = "mywant.io/speed-x"
	thingSpeedYLabel = "mywant.io/speed-y"
	thingMovingLabel = "mywant.io/moving"
	// The pin: whether a thing is on the board at all. Three states, and the
	// absent one matters — no label means nobody has answered and the board's
	// own rule decides. "false" is a thing taken off by hand.
	thingCanvasPinLabel = "mywant.io/canvas"
	// The archive: a thing put away. Not the pin — an unpinned thing is only
	// off the board, an archived one is out of play (it does not move or set
	// off a rule) and the board shows it only when asked to show the archive.
	// The same label a want is archived with.
	thingArchivedLabel = "mywant.io/archived" // mywant.ArchivedLabel
)

// body is what the mover needs to know about anything it moves: where it is
// and how fast it is going. Deliberately not an interface over characters and
// things — they keep their positions in places with nothing in common, and an
// interface would only be a way to pretend otherwise. A plain value, filled in
// by whoever holds the real state and read back by them afterwards.
type body struct {
	x, y   float64
	dx, dy float64
}

// stepBody advances one body one tick: the whole segment is checked, so a fast body cannot step over a wall;
// held against one it stays and tries again. No velocity: not moved, not a collision.
func stepBody(blocked map[[2]int]bool, b body) (x, y float64, moved, stopped bool) {
	if b.dx == 0 && b.dy == 0 {
		return b.x, b.y, false, false
	}
	x, y, stopped = resolveMove(blocked, b.x, b.y, b.x+b.dx, b.y+b.dy, true)
	moved = x != b.x || y != b.y
	return x, y, moved, stopped
}

// thingBodyOf reads a thing's position and velocity off its labels.
//
// `moving` gates the velocity rather than being handed on: a thing that has
// been given a speed and then told to stop should keep the speed it was given,
// so that starting it again resumes what it was doing rather than needing the
// vector set a second time. Same shape as a character's own going flag, which
// likewise does not erase the heading it was steering by.
func thingBodyOf(labels map[string]string) (b body, moving bool, ok bool) {
	x, errX := strconv.ParseFloat(labels["mywant.io/canvas-x"], 64)
	y, errY := strconv.ParseFloat(labels["mywant.io/canvas-y"], 64)
	if errX != nil || errY != nil {
		// Not placed on the board at all. Nothing to move.
		return body{}, false, false
	}
	moving = labels[thingMovingLabel] == "true"
	dx, _ := strconv.ParseFloat(labels[thingSpeedXLabel], 64)
	dy, _ := strconv.ParseFloat(labels[thingSpeedYLabel], 64)
	if !moving {
		dx, dy = 0, 0
	}
	return body{x: x, y: y, dx: dx, dy: dy}, moving, true
}

// posLabel formats a coordinate for a label: three decimals, trailing zeros trimmed, so a thing may rest
// between cells.
func posLabel(v float64) string {
	s := strconv.FormatFloat(v, 'f', 3, 64)
	s = strings.TrimRight(s, "0")
	return strings.TrimSuffix(s, ".")
}

// parseFloatLabel reads a number off a label.
func parseFloatLabel(raw string) (float64, error) {
	return strconv.ParseFloat(strings.TrimSpace(raw), 64)
}
