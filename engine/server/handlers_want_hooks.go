package server

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	mywant "mywant/engine/core"
)

// WantCreationHook is called for every want in a batch just before it is added
// to the ChainBuilder.  Implementations may mutate the want in place (e.g. to
// inject labels or params).  If a hook returns an error the whole batch is
// aborted with HTTP 400.
type WantCreationHook interface {
	// Name returns a short identifier used in logs.
	Name() string
	// Run is invoked once per want.  allWants is the full current list of
	// already-deployed wants (read-only context).  newBatch is the slice of
	// wants being created in this request (may be used to avoid conflicts).
	Run(want *mywant.Want, allWants []*mywant.Want, newBatch []*mywant.Want) error
}

// RegisterWantCreationHook appends a hook to the server's creation pipeline.
func (s *Server) RegisterWantCreationHook(h WantCreationHook) {
	s.wantCreationHooks = append(s.wantCreationHooks, h)
}

// runWantCreationHooks executes all registered hooks for every want in the batch.
func (s *Server) runWantCreationHooks(batch []*mywant.Want, allWants []*mywant.Want) error {
	for _, want := range batch {
		for _, hook := range s.wantCreationHooks {
			if err := hook.Run(want, allWants, batch); err != nil {
				return fmt.Errorf("hook %q failed for want %q: %w", hook.Name(), want.Metadata.Name, err)
			}
		}
	}
	return nil
}

// ── Built-in hook: OrderKey assignment ───────────────────────────────────────

// OrderKeyHook assigns a monotonically increasing OrderKey to wants that don't
// have one, preserving the stable list-view sort order.
type OrderKeyHook struct{}

func (h *OrderKeyHook) Name() string { return "order-key" }

func (h *OrderKeyHook) Run(want *mywant.Want, allWants []*mywant.Want, newBatch []*mywant.Want) error {
	if want.Metadata.OrderKey != "" {
		return nil
	}
	// Find the current maximum OrderKey across existing wants and already-assigned batch members.
	var lastKey string
	for _, w := range allWants {
		if w.Metadata.OrderKey > lastKey {
			lastKey = w.Metadata.OrderKey
		}
	}
	for _, bw := range newBatch {
		if bw.Metadata.ID == want.Metadata.ID {
			continue
		}
		if bw.Metadata.OrderKey > lastKey {
			lastKey = bw.Metadata.OrderKey
		}
	}
	want.Metadata.OrderKey = mywant.GenerateOrderKeyAfter(lastKey)
	return nil
}

// ── Built-in hook: want type defaults ─────────────────────────────────────────

// WantTypeDefaultsHook injects defaults from the registered WantTypeDefinition
// into the want spec (currently: Requires).
type WantTypeDefaultsHook struct {
	builder interface {
		GetWantTypeDefinition(typeName string) *mywant.WantTypeDefinition
	}
}

func (h *WantTypeDefaultsHook) Name() string { return "want-type-defaults" }

func (h *WantTypeDefaultsHook) Run(want *mywant.Want, _ []*mywant.Want, _ []*mywant.Want) error {
	typeDef := h.builder.GetWantTypeDefinition(want.Metadata.Type)
	if typeDef == nil {
		return nil
	}
	if len(want.Spec.Requires) == 0 && len(typeDef.Requires) > 0 {
		want.Spec.Requires = typeDef.Requires
	}
	return nil
}

// ── Built-in hook: memo recording ────────────────────────────────────────────

// ThingHook records parameter values into the ThingStore when the parameter's
// WantTypeDefinition declares a non-empty SubType.
//
// It records under the SubType, which is what the parameter says a value typed
// into it IS — a name typed into a route's `from` is a station, even though
// that field also takes a place, an address or a coordinate.
//
// But only when the value is new. A parameter that widened what it takes
// (Accepts) is usually filled from something already on the board, and naming
// it a second time under the field's own heading is how 東京ドーム — a location
// somebody had already named — became a station as well, standing beside
// itself under two kinds. So whatever the field accepts, and whatever is
// interchangeable with those, is looked at first: something already named is
// left as what it is.
type ThingHook struct {
	memo    *ThingStore
	events  *ThingEventStore
	builder interface {
		GetWantTypeDefinition(typeName string) *mywant.WantTypeDefinition
	}
}

func (h *ThingHook) Name() string { return "memo" }

func (h *ThingHook) Run(want *mywant.Want, _ []*mywant.Want, _ []*mywant.Want) error {
	typeDef := h.builder.GetWantTypeDefinition(want.Metadata.Type)
	if typeDef == nil {
		return nil
	}
	for _, pd := range typeDef.Parameters {
		if pd.SubType == "" {
			continue
		}
		// Skip if recordMemo is explicitly false.
		if !pd.ShouldRecordThing() {
			continue
		}
		val, ok := want.Spec.Params[pd.Name]
		if !ok {
			continue
		}
		// One value or a list of them. A parameter that takes several places —
		// a route's stops on the way — names each of them as surely as the one
		// that takes a single place does, and reading only the string form left
		// every one of them unremembered.
		for _, str := range stringValues(val) {
			// Already named — as this, or as anything this field takes.
			// Nothing to record, and no event either: nothing happened to the
			// board's things.
			if known := h.memo.KnownAs(thingSubtypesFor(pd), str); known != "" {
				continue
			}
			if err := h.memo.Record(pd.SubType, str); err != nil {
				mywant.WarnLog("[ThingHook] failed to record %s=%q: %v", pd.SubType, str, err)
			}
			if h.events != nil {
				_ = h.events.Record(ThingEvent{
					Catalog:  subtypeToKey(pd.SubType),
					Subtype:  pd.SubType,
					Value:    str,
					Source:   MemoSourceWantParam,
					WantID:   want.Metadata.ID,
					WantType: want.Metadata.Type,
				})
			}
		}
	}
	return nil
}

// stringValues is the strings a parameter holds: the one it is, or the ones in
// the list it is. Anything else — a number, a nested object — is not a name and
// is not remembered as one. Blanks are dropped: an empty entry in a list is
// somebody part-way through typing one.
func stringValues(val any) []string {
	add := func(out []string, v any) []string {
		s, ok := v.(string)
		if !ok {
			return out
		}
		if s = strings.TrimSpace(s); s == "" {
			return out
		}
		return append(out, s)
	}
	switch v := val.(type) {
	case string:
		return add(nil, v)
	case []string:
		out := make([]string, 0, len(v))
		for _, item := range v {
			out = add(out, item)
		}
		return out
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			out = add(out, item)
		}
		return out
	}
	return nil
}

// thingSubtypesFor is every heading a parameter's value might already be
// recorded under, most specific first.
//
// The parameter's own SubType, then everything it says it Accepts — and for
// each of those, the subtypes sharing its base type, which is the same
// "near enough to be the same thing" the usage listing and the field matcher
// already use (see subtypesInterchangeable). A station and a location are one
// place under two names; a want type that takes either should not create the
// second when the first is already there.
func thingSubtypesFor(pd mywant.ParameterDef) []string {
	out := make([]string, 0, 8)
	seen := map[string]bool{}
	add := func(s string) {
		if s == "" || seen[s] {
			return
		}
		seen[s] = true
		out = append(out, s)
	}
	for _, accepted := range pd.AcceptedSubTypes() {
		add(accepted)
		for _, sibling := range orderedInterchangeable(accepted) {
			add(sibling)
		}
	}
	return out
}

// ── Built-in hook: canvas coordinate assignment ───────────────────────────────

const (
	canvasLabelX        = "mywant.io/canvas-x"
	canvasLabelY        = "mywant.io/canvas-y"
	canvasLabelRotation = "mywant.io/canvas-rotation"
	canvasLabelLength   = "mywant.io/canvas-length"
	// canvasLabelHidden marks a want that has a cell but is not drawn in it.
	canvasLabelHidden = "mywant.io/canvas-hidden"
)

// CanvasTileSizeHook sets default canvas-rotation (0) and canvas-length (0, a
// single cell) on wants that do not already have them.  Must run before
// CanvasCoordinateHook.
//
// Every want type starts as a 1×1 tile. Certain categories (travel, transport,
// tunnel) used to default to length 1 — a tile two cells long — but a tile's
// size is a layout choice the user makes by stretching it on the canvas, not a
// property of what the want is, and having some types arrive pre-stretched only
// made the canvas harder to arrange. Length stays freely settable per want; it
// just is no longer decided by category.
// No builder dependency: the default no longer depends on the want type at all.
type CanvasTileSizeHook struct{}

func (h *CanvasTileSizeHook) Name() string { return "canvas-tile-size" }

func (h *CanvasTileSizeHook) Run(want *mywant.Want, _ []*mywant.Want, _ []*mywant.Want) error {
	if want.GetAnnotation(canvasLabelRotation) == "" {
		want.SetAnnotation(canvasLabelRotation, "0")
	}
	if want.GetAnnotation(canvasLabelLength) == "" {
		want.SetAnnotation(canvasLabelLength, "0")
	}
	return nil
}

// tileFootprint returns all grid cells occupied by a want anchored at (ax, ay).
// rotation: 0=right, 90=down, 180=left, 270=up. length = extra cells beyond the anchor.
func tileFootprint(ax, ay, rotation, length int) [][2]int {
	span := length + 1
	cells := make([][2]int, span)
	for i := range span {
		switch rotation {
		case 90:
			cells[i] = [2]int{ax, ay + i}
		case 180:
			cells[i] = [2]int{ax - i, ay}
		case 270:
			cells[i] = [2]int{ax, ay - i}
		default: // 0
			cells[i] = [2]int{ax + i, ay}
		}
	}
	return cells
}

// markWantOccupied adds all cells of a want (including multi-cell spans) into occupied.
func markWantOccupied(w *mywant.Want, occupied map[[2]int]bool) {
	// One snapshot under the read lock: reading label-by-label would let a
	// concurrent move land between the x and y reads.
	labels := w.GetAnnotations()
	// A cell is taken by something you can see standing in it. A hidden want
	// has coordinates for its own bookkeeping and draws nothing, so treating it
	// as furniture pushed real tiles out of the way for no visible reason.
	//
	// Every character carries one: a chat want, hidden, that rides along at
	// whatever cell they are standing on. So the cell under your own feet was
	// permanently occupied by an invisible tile, and a want deployed where you
	// stand always arrived somewhere else — which looked like the board
	// refusing to put anything under you, and was never a rule anybody wrote.
	if labels[canvasLabelHidden] == "true" {
		return
	}
	rx, errX := strconv.Atoi(labels[canvasLabelX])
	ry, errY := strconv.Atoi(labels[canvasLabelY])
	if errX != nil || errY != nil {
		return
	}
	rot := 0
	length := 0
	if v, err := strconv.Atoi(labels[canvasLabelRotation]); err == nil {
		rot = v
	}
	if v, err := strconv.Atoi(labels[canvasLabelLength]); err == nil {
		length = v
	}
	for _, c := range tileFootprint(rx, ry, rot, length) {
		occupied[c] = true
	}
}

// tileGeometry reads a want's own rotation/length (set by CanvasTileSizeHook).
func tileGeometry(w *mywant.Want) (rot, length int) {
	if v, err := strconv.Atoi(w.GetAnnotation(canvasLabelRotation)); err == nil {
		rot = v
	}
	if v, err := strconv.Atoi(w.GetAnnotation(canvasLabelLength)); err == nil {
		length = v
	}
	return rot, length
}

// canvasOccupancy returns the cells already taken — by everything on the board
// and by everything else arriving in the same batch — together with a test for
// whether `want` fits at a given anchor, its full footprint included.
//
// Batch members matter as much as the board: three wants deployed together are
// placed one at a time, and each has to see where the previous two landed or
// all three claim the same cell.
func canvasOccupancy(want *mywant.Want, allWants, newBatch []*mywant.Want) (map[[2]int]bool, func(x, y int) bool) {
	occupied := make(map[[2]int]bool)
	for _, w := range allWants {
		markWantOccupied(w, occupied)
	}
	for _, bw := range newBatch {
		if bw.Metadata.ID == want.Metadata.ID {
			continue
		}
		markWantOccupied(bw, occupied)
	}
	rot, length := tileGeometry(want)
	return occupied, func(x, y int) bool {
		for _, c := range tileFootprint(x, y, rot, length) {
			if occupied[c] {
				return false
			}
		}
		return true
	}
}

// ── Built-in hook: "put this near someone" ───────────────────────────────────

// canvasLabelNear names whoever a want wants to arrive beside: a character id,
// or the sentinel below for the CursorMan.
const canvasLabelNear = "mywant.io/canvas-near"

// canvasNearCursor asks for whoever is at the controls: the live cursor that
// moved most recently, or the CursorMan if it is on the board and nobody else
// is. Spelled as a word because a deploy file that says "near the cursor"
// should not have to know an id.
const canvasNearCursor = "cursor"

// CanvasNearHook turns "near so-and-so" into a coordinate.
//
// A deployment file is written before the game is played, so it cannot say
// where to put anything: the one thing it knows is who the new want is FOR.
// Coordinates are what the board wants, and only the server knows both — it is
// holding every player's live position — so the translation belongs here rather
// than in whatever wrote the YAML. The file states the intent; this resolves it
// at the moment of deployment.
//
// Runs before CanvasCoordinateHook, which then does the real work: this only
// seeds canvas-x/y, and the seeding is deliberately a full placement search so
// the coordinate handed on is one that fits.
type CanvasNearHook struct{}

func (h *CanvasNearHook) Name() string { return "canvas-near" }

func (h *CanvasNearHook) Run(want *mywant.Want, allWants []*mywant.Want, newBatch []*mywant.Want) error {
	target := want.GetAnnotation(canvasLabelNear)
	if target == "" {
		return nil
	}
	// An explicit position wins. Somebody said exactly where; "near someone" is
	// the vaguer of the two answers and has no business overruling it.
	if want.GetAnnotation(canvasLabelX) != "" && want.GetAnnotation(canvasLabelY) != "" {
		return nil
	}
	// Asked for by whoever is at the controls: theirs, as the GUI stamps what
	// it adds — the robot's deploy is a person's ask, and their habits are
	// learned from what they asked for (character_home.go).
	if target == canvasNearCursor && want.GetLabel(wantLabelOwnerCharacter) == "" {
		if id := newestCursorCharacter(); id != "" {
			want.SetLabel(wantLabelOwnerCharacter, id)
		}
	}
	cx, cy, ok := resolveCanvasNear(target, allWants)
	if !ok {
		// Nobody by that name, or they have never been anywhere. Not an error
		// worth failing a deployment over — the want still gets placed, just by
		// the ordinary scan, which is exactly where it would have gone before
		// anyone thought to ask for this.
		return nil
	}

	_, isFreeAt := canvasOccupancy(want, allWants, newBatch)
	// From radius 1: beside them, not underneath them. See spiralFreeCell.
	x, y, found := spiralFreeCell(cx, cy, 1, isFreeAt)
	if !found {
		return nil
	}
	want.SetAnnotation(canvasLabelX, strconv.Itoa(x))
	want.SetAnnotation(canvasLabelY, strconv.Itoa(y))
	return nil
}

// resolveCanvasNear finds the cell a canvas-near target is standing on.
//
// Three places to look, in order of how current they are: a live cursor is
// someone with a tab open reporting where they are right now; the per-character
// gui_state keys are where a character was left when nobody is playing them;
// and the unsuffixed keys are the CursorMan. A character with a tab open and a
// stale gui_state entry must resolve to the tab, which is why the live map is
// asked first.
func resolveCanvasNear(target string, allWants []*mywant.Want) (int, int, bool) {
	var state map[string]any
	for _, w := range allWants {
		if w.Metadata.ID == guiStateWantID {
			state = w.GetAllState()
			break
		}
	}

	if target == canvasNearCursor {
		return resolveCursorSentinel(state)
	}

	cursorsMu.RLock()
	e, ok := lastCursorPos[target]
	cursorsMu.RUnlock()
	if ok {
		return int(math.Round(e.X)), int(math.Round(e.Y)), true
	}
	if state == nil {
		return 0, 0, false
	}
	x, okX := cursorCoord(state[cursorStateXPrefix+target])
	y, okY := cursorCoord(state[cursorStateYPrefix+target])
	if !okX || !okY {
		return 0, 0, false
	}
	return int(math.Round(x)), int(math.Round(y)), true
}

// resolveCursorSentinel answers "near the cursor" — meaning whoever is at the
// controls, not any particular character.
//
// The characters a browser has ever published for are asked first, most
// recently seen winning: somebody whose browser reports a position IS a person
// driving, and with two players the one who moved last is the one who just
// deployed this. Last-seen, not currently-live — see lastCursorPos. Presence
// times out in eight seconds and a deploy can easily land in the gap.
//
// The CursorMan's own keys (the unsuffixed canvas_cursor_x/y) come second, and
// only while it is on the board. They are plain gui_state keys that default to
// 0, so on a board where the CursorMan has never been summoned they read as a
// perfectly confident (0, 0) — which is how the first version of this put wants
// in the top-left corner of the world and reported success. An unset key is not
// a position, and cursor_visible is what tells the two apart.
// newestCursorCharacter is the character a browser reported a position for
// most recently — the person at the controls — never the robot, or "".
func newestCursorCharacter() string {
	cursorsMu.RLock()
	defer cursorsMu.RUnlock()
	id, newest := "", cursorEntry{}
	for cid, e := range lastCursorPos {
		if cid == robotCharacterID {
			continue
		}
		if id == "" || e.LastSeen > newest.LastSeen {
			id, newest = cid, e
		}
	}
	return id
}

func resolveCursorSentinel(state map[string]any) (int, int, bool) {
	var newest cursorEntry
	found := false
	cursorsMu.RLock()
	for _, e := range lastCursorPos {
		if !found || e.LastSeen > newest.LastSeen {
			newest, found = e, true
		}
	}
	cursorsMu.RUnlock()
	if found {
		return int(math.Round(newest.X)), int(math.Round(newest.Y)), true
	}

	if state == nil {
		return 0, 0, false
	}
	if visible, _ := state["cursor_visible"].(bool); !visible {
		return 0, 0, false
	}
	x, okX := cursorCoord(state["canvas_cursor_x"])
	y, okY := cursorCoord(state["canvas_cursor_y"])
	if !okX || !okY {
		return 0, 0, false
	}
	return int(math.Round(x)), int(math.Round(y)), true
}

// CanvasCoordinateHook assigns mywant.io/canvas-x and canvas-y labels to wants.
// If a position is already set (e.g. from cursorman location), it verifies the
// footprint is free; if occupied it spirals outward to find the nearest free cell.
// Wants without a requested position are placed via a default row-by-row scan.
type CanvasCoordinateHook struct{}

func (h *CanvasCoordinateHook) Name() string { return "canvas-coordinate" }

func absInt(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

// spiralFreeCell walks Chebyshev rings outward from (cx, cy) and returns the
// first cell isFree accepts, or ok=false if the search gives up.
//
// minRadius is where the search starts: 0 means "(cx, cy) itself is a fine
// answer", 1 means "beside it, not on it". The second is what "put this near
// someone" wants — a want placed on the exact cell a player is standing on
// appears underneath them, which reads as the board swallowing them rather than
// as something arriving next to them.
func spiralFreeCell(cx, cy, minRadius int, isFree func(x, y int) bool) (int, int, bool) {
	if minRadius <= 0 && isFree(cx, cy) {
		return cx, cy, true
	}
	for radius := max(minRadius, 1); radius <= 100; radius++ {
		for _, d := range ringCells(radius) {
			if isFree(cx+d.dx, cy+d.dy) {
				return cx + d.dx, cy + d.dy, true
			}
		}
	}
	return 0, 0, false
}

type ringOffset struct{ dx, dy int }

// ringCells is one Chebyshev ring, in the order a person would look.
//
// The ring used to be walked as two nested loops from -radius, which made the
// first cell tried the top-left DIAGONAL every time. So a want asked for a cell
// somebody was already standing on did not arrive beside them, it arrived up
// and to the left — reliably, since the loop order never varied — and from the
// board that read as the tile landing in the wrong place by (-1, -1) rather
// than as a free cell being chosen.
//
// Two things decide the order instead. Orthogonal neighbours come before
// diagonal ones, because "next to" means sharing an edge before it means
// sharing a corner — that is Manhattan distance, which separates the two within
// a ring the Chebyshev radius treats as equal. Then it goes clockwise from due
// east, so the first answer is the cell to the right, where a reader of a
// left-to-right board looks for the next thing.
func ringCells(radius int) []ringOffset {
	out := make([]ringOffset, 0, 8*radius)
	for dx := -radius; dx <= radius; dx++ {
		for dy := -radius; dy <= radius; dy++ {
			// Ring, not disc: the interior was covered by earlier radii.
			if absInt(dx) != radius && absInt(dy) != radius {
				continue
			}
			out = append(out, ringOffset{dx, dy})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		mi := absInt(out[i].dx) + absInt(out[i].dy)
		mj := absInt(out[j].dx) + absInt(out[j].dy)
		if mi != mj {
			return mi < mj
		}
		return ringAngle(out[i]) < ringAngle(out[j])
	})
	return out
}

// ringAngle is the compass bearing of an offset, clockwise from due east.
//
// Canvas rows count downward, so atan2 taken with y as-is already turns
// clockwise on screen; shifting into [0, 2π) puts east at the start rather than
// on the wrap.
func ringAngle(d ringOffset) float64 {
	a := math.Atan2(float64(d.dy), float64(d.dx))
	if a < 0 {
		a += 2 * math.Pi
	}
	return a
}

func (h *CanvasCoordinateHook) Run(want *mywant.Want, allWants []*mywant.Want, newBatch []*mywant.Want) error {
	if len(want.Metadata.OwnerReferences) > 0 {
		return nil
	}

	myRot, myLen := tileGeometry(want)
	occupied, isFreeAt := canvasOccupancy(want, allWants, newBatch)
	placeAt := func(x, y int) {
		want.SetAnnotation(canvasLabelX, strconv.Itoa(x))
		want.SetAnnotation(canvasLabelY, strconv.Itoa(y))
		for _, c := range tileFootprint(x, y, myRot, myLen) {
			occupied[c] = true
		}
	}

	// If a requested position was provided by the frontend (e.g. cursorman position),
	// try it first; if occupied spiral outward (Chebyshev rings) to find nearest free cell.
	if want.GetAnnotation(canvasLabelX) != "" && want.GetAnnotation(canvasLabelY) != "" {
		reqX, errX := strconv.Atoi(want.GetAnnotation(canvasLabelX))
		reqY, errY := strconv.Atoi(want.GetAnnotation(canvasLabelY))
		if errX == nil && errY == nil {
			if x, y, ok := spiralFreeCell(reqX, reqY, 0, isFreeAt); ok {
				placeAt(x, y)
				return nil
			}
		}
		// Clear labels so the fallback scan can reassign.
		want.SetAnnotation(canvasLabelX, "")
		want.SetAnnotation(canvasLabelY, "")
	}

	// Fallback: scan left-to-right, top-to-bottom from (0,0).
	const rowWidth = 10
	for row := 0; ; row++ {
		for col := range rowWidth {
			if isFreeAt(col, row) {
				placeAt(col, row)
				return nil
			}
		}
	}
}

// ── Built-in hook: when it was made ──────────────────────────────────────────

// wantLabelCreatedAt is when a want was made, RFC 3339 — a label, as the
// canvas's own facts about a want are, since a want's metadata is want-spec's
// and has no field for it. Lists that show the newest first read it (the
// phone's keyboard); a want made before it was kept has none.
const wantLabelCreatedAt = "mywant.io/created-at"

// CreatedAtHook stamps a new want with the time it was made, unless whoever
// made it said (an import, a copy keeping its original's).
type CreatedAtHook struct{}

func (h *CreatedAtHook) Name() string { return "created-at" }

func (h *CreatedAtHook) Run(want *mywant.Want, _ []*mywant.Want, _ []*mywant.Want) error {
	if want.GetAnnotation(wantLabelCreatedAt) == "" {
		want.SetAnnotation(wantLabelCreatedAt, time.Now().Format(time.RFC3339))
	}
	return nil
}

// ── Built-in hook: when words ────────────────────────────────────────────────

// DatetimeWordsHook reads a datetime parameter given in words — 「明日」
// 「土曜の朝」「明日 9時半」, as a person or the robot says it — into the
// instant they name (RFC3339), once, as the value comes in (mywant.
// ReadWhenWords: a fixed dictionary, the person's now). Read then, it stays
// that instant: a want made for 「明日」 and run again the day after is still
// about the day it was made for. Words it cannot read are refused, rather than
// left for the want to find it has no time.
type DatetimeWordsHook struct {
	builder interface {
		GetWantTypeDefinition(typeName string) *mywant.WantTypeDefinition
	}
}

func (h *DatetimeWordsHook) Name() string { return "datetime-words" }

func (h *DatetimeWordsHook) Run(want *mywant.Want, _ []*mywant.Want, _ []*mywant.Want) error {
	typeDef := h.builder.GetWantTypeDefinition(want.Metadata.Type)
	if typeDef == nil || want.Spec.Params == nil {
		return nil
	}
	now := mywant.PersonNow()
	for _, pd := range typeDef.Parameters {
		if pd.SubType != "datetime" {
			continue
		}
		s, ok := want.Spec.Params[pd.Name].(string)
		if !ok || strings.TrimSpace(s) == "" || mywant.IsDatetimeValue(s) {
			continue
		}
		t, ok := mywant.ReadWhenWords(s, now)
		if !ok {
			return fmt.Errorf("%s: 「%s」を日時として読めません（明日、土曜の朝、明日 9時、12/3 18:00 など）", pd.Name, s)
		}
		at := t.Format(time.RFC3339)
		want.EditSpec(func(sp *mywant.WantSpec) { sp.Params[pd.Name] = at })
	}
	return nil
}
