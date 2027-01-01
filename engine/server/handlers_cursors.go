package server

import (
	"fmt"
	"log"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	mywant "mywant/engine/core"

	"github.com/gorilla/mux"
)

// ── In-memory cursor store ────────────────────────────────────────────────────

const cursorTTL = 8 * time.Second // entries older than this are excluded from GET

// sayTTL is how long a speech bubble stays up. Mirrors sayTtlMs() in
// web/src/shared/characterPresence.ts.
const sayTTL = 8 * time.Second

// effectEvent is one effect firing, carried on the cursor so a burst of them
// survives to the client. A single scalar effectType/nonce loses rapid repeats:
// the client's setState coalesces snapshots, so only the last nonce is seen and
// only one animation plays. A short list lets one snapshot piggyback every
// recent fire, and the client replays each nonce it hasn't seen. Trimmed by age
// (effectTTL) so it stays tiny and old fires don't replay on a fresh connect.
type effectEvent struct {
	Type  string  `json:"type"`
	Nonce int64   `json:"nonce"` // Unix ms, monotonic across client and server sources
	X     float64 `json:"x"`
	Y     float64 `json:"y"`
}

const effectTTL = 3 * time.Second

// trimEffects drops events older than effectTTL.
func trimEffects(prev []effectEvent) []effectEvent {
	cutoff := time.Now().Add(-effectTTL).UnixMilli()
	out := make([]effectEvent, 0, len(prev))
	for _, e := range prev {
		if e.Nonce >= cutoff {
			out = append(out, e)
		}
	}
	return out
}

// appendNoop just ages the list (used on effect-less position PUTs).
func appendNoop(prev []effectEvent) []effectEvent { return trimEffects(prev) }

// appendEffect ages the list and adds ev.
func appendEffect(prev []effectEvent, ev effectEvent) []effectEvent {
	return append(trimEffects(prev), ev)
}

// splitEffectTypes splits a comma-separated effectType into non-empty types.
func splitEffectTypes(s string) []string {
	out := []string{}
	for _, t := range strings.Split(s, ",") {
		if t = strings.TrimSpace(t); t != "" {
			out = append(out, t)
		}
	}
	return out
}

type cursorEntry struct {
	DeviceID string `json:"deviceId,omitempty"`
	// Seq is the sequence number of the write that put the character HERE,
	// echoed back on every broadcast so a client can recognise its own work
	// coming back to it.
	//
	// A cursor broadcast is not news to whoever caused it: it carries a
	// position that client already has, or one it has since moved on from.
	// Applying it anyway is what made a character pace between two cells on a
	// slow link — every step the browser took was contradicted a moment later
	// by the echo of the step before it, which was still in flight when the
	// step was taken. Locally the echo comes back inside a frame and there is
	// nothing to see; over a phone's network it is two or three steps behind.
	//
	// A client ignores a broadcast whose seq it has already sent (see
	// useOwnCursorSync). That works across clients too, because cursorSeq is
	// one high-water mark per character shared by every writer, not a counter
	// per client — a seq this client has sent is by definition not news from
	// anybody else either.
	//
	// A move the SERVER made (the drive engine, a summons) is stamped one past
	// that mark, so it is news to every client including the one whose
	// character it is — which is the whole reason the own-cursor sync exists.
	Seq         int64         `json:"seq,omitempty"`
	X           float64       `json:"x"`
	Y           float64       `json:"y"`
	Avatar      string        `json:"avatar,omitempty"`
	Color       string        `json:"color,omitempty"`
	Name        string        `json:"name,omitempty"`
	LastSeen    int64         `json:"lastSeen"` // Unix ms
	Effects     []effectEvent `json:"effects,omitempty"`
	EffectType  string        `json:"effectType,omitempty"`
	EffectNonce int64         `json:"effectNonce,omitempty"`
	// Speech-bubble text set by `i say` / the canvas Say action. The client
	// keeps resending it on each position PUT while the bubble should stay
	// up, so it expires naturally with the entry's own cursorTTL — there is
	// no separate clear call.
	Message   string `json:"message,omitempty"`
	MessageAt int64  `json:"messageAt,omitempty"` // Unix ms the message was first said
}

var (
	cursorsMu sync.RWMutex
	cursors   = map[string]cursorEntry{} // characterId → entry

	// cursorSeq is the highest client-assigned sequence number applied so
	// far for each character — see updateCursor's own seq handling. A
	// client's own rapid-fire position PUTs can arrive at the server out of
	// the order they were sent (ordinary network jitter across concurrent
	// requests); without this, whichever one is *processed* last wins,
	// which is not necessarily the one the client *sent* last, and the
	// character's position visibly regresses to an already-superseded cell.
	// Comparing seq (not arrival order) rejects exactly the stale one.
	// Absent entirely (seq==0, the zero value) for a character nothing has
	// ever sent a seq for — every caller that doesn't send one (drive-tick
	// updates, older clients, the CLI) is untouched by this check.
	cursorSeq = map[string]int64{}

	// Where each character was last seen, kept regardless of how long ago that
	// was. `cursors` answers "who is here now" and is pruned to cursorTTL (8s),
	// which is right for drawing other people's cursors — a cursor that stops
	// reporting should vanish rather than hang there as a ghost.
	//
	// It is wrong for "where is so-and-so". A tab that went quiet for ten
	// seconds has not moved its character to nowhere; the character is exactly
	// where it was left. Placement (canvas-near) asks that second question, and
	// asking it of the pruned map put wants in the corner of the world whenever
	// the browser's last publish had just aged out.
	lastCursorPos = map[string]cursorEntry{} // characterId → last known position

	// Which device is currently driving each character, and where each device
	// last said that character was.
	//
	// Two devices signed in as the same character both publish for it — a phone
	// in a hand, and a laptop left open on the same board. Each sends a
	// keepalive every few seconds carrying the position IT believes in, and
	// each one's keepalive undoes the other's movement: the character paces
	// between two cells, and neither person is doing anything wrong.
	//
	// So one device is preferred, and a device that is not it does not get to
	// say where the character is. Moving the character is what makes a device
	// the preferred one — pick up the phone and walk, and the phone holds it
	// from that step on, while the laptop's keepalives go on proving it is
	// alive and stop overruling where the character stands.
	//
	// Chosen by playing rather than by configuration, because that is the
	// question actually being asked: not "which of my devices is the important
	// one" but "which one is being used right now".
	cursorHolder  = map[string]string{}                            // characterId → deviceId
	deviceLastPos = map[string]map[string]struct{ X, Y float64 }{} // characterId → deviceId → last published
)

// serverAuthoredSeq stamps a position the server itself chose so every client
// applies it — one past the high-water mark, without raising it, so the next
// client PUT is still accepted. Callers must hold cursorsMu.
func serverAuthoredSeq(characterID string) int64 {
	return cursorSeq[characterID] + 1
}

// Per-character canvas position, as written into gui_state by the canvas Call
// action and by `mywant-guiex i take`. Read by character_want_bridge.go.
const (
	cursorStateXPrefix = "canvas_cursor_x_"
	cursorStateYPrefix = "canvas_cursor_y_"
)

// trimCursorKeyPrefix returns the character id a canvas_cursor_{x,y}_<id> key
// names. The unsuffixed keys (the CursorMan robot cursor) yield no id.
func trimCursorKeyPrefix(key, prefix string) (string, bool) {
	if !strings.HasPrefix(key, prefix) {
		return "", false
	}
	id := strings.TrimPrefix(key, prefix)
	return id, id != ""
}

// cursorCoord coerces a gui_state value to a coordinate. JSON round-trips make
// these float64, but a want's state can also hold them as int after a YAML load.
func cursorCoord(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	}
	return 0, false
}

// formatCanvasCoord renders a coordinate the way a canvas label holds it: a
// whole cell, as a string. Matches what the GUI writes when a tile is dragged.
func formatCanvasCoord(v float64) string {
	return strconv.Itoa(int(math.Round(v)))
}

// hasLiveCursor reports whether someone is currently publishing for a character
// from a device — a tab that owns where they are. One with no device (the CLI's
// `i say`) only carries words: it moves with the character (carryCursor).
func hasLiveCursor(characterID string) bool {
	cutoff := time.Now().Add(-cursorTTL).UnixMilli()
	cursorsMu.RLock()
	e, ok := cursors[characterID]
	cursorsMu.RUnlock()
	return ok && e.LastSeen >= cutoff && e.DeviceID != ""
}

// carryCursor moves a character's device-less cursor entry (its words, said
// from the CLI) to where they now are, so the board draws them there.
// walkPace: the characters the server is walking a cell at a time, and the
// ms each cell takes (cursorResponse.Pace). Under cursorsMu.
var walkPace = map[string]int64{}

// walking marks c as walked by the server until the returned func is called.
// Nothing is sent for it: the pace goes out with the steps themselves.
func walking(c string) func() {
	cursorsMu.Lock()
	walkPace[c] = walkStep.Milliseconds()
	cursorsMu.Unlock()
	return func() {
		cursorsMu.Lock()
		delete(walkPace, c)
		cursorsMu.Unlock()
	}
}

func carryCursor(characterID string, x, y float64) {
	cursorsMu.Lock()
	e, ok := cursors[characterID]
	if !ok || e.DeviceID != "" {
		cursorsMu.Unlock()
		return
	}
	e.X, e.Y = x, y
	cursors[characterID] = e
	lastCursorPos[characterID] = e
	cursorsMu.Unlock()
	go broadcastSSE("cursor", snapshotCursors())
}

// cursorResponse is returned by GET /api/v1/cursors.
type cursorResponse struct {
	CharacterID string `json:"characterId"`
	DeviceID    string `json:"deviceId,omitempty"`
	// Which write put them here — see cursorEntry.Seq. Carried out to the
	// client because that is the whole point of recording it: a browser
	// recognising its own echo and declining to be moved by it.
	Seq         int64         `json:"seq,omitempty"`
	X           float64       `json:"x"`
	Y           float64       `json:"y"`
	Avatar      string        `json:"avatar,omitempty"`
	Color       string        `json:"color,omitempty"`
	Name        string        `json:"name,omitempty"`
	LastSeen    int64         `json:"lastSeen"`
	Effects     []effectEvent `json:"effects,omitempty"`
	EffectType  string        `json:"effectType,omitempty"`
	EffectNonce int64         `json:"effectNonce,omitempty"`
	Message     string        `json:"message,omitempty"`
	MessageAt   int64         `json:"messageAt,omitempty"`
	// Whether somebody is publishing for this character right now. False means
	// this is where they were left — they are still on the board, because a
	// character does not stop existing when the browser showing them is closed.
	Live bool `json:"live"`
	// Pace: being walked by the server a cell at a time (walkTo, themeWalk —
	// `i go`, a visit, a ride), the ms each cell takes: the page glides them
	// from cell to cell over it at an even pace, as one smooth walk, rather
	// than jumping and waiting for the next. 0 for any other move.
	Pace int64 `json:"pace,omitempty"`
}

// snapshotCursors returns all non-stale cursor entries as a response slice.
// Shared by listCursors (HTTP GET) and the SSE broadcast after updateCursor.
// Every character the board should draw: those being played right now, and
// those merely standing where they were left.
//
// It used to be only the first kind. Presence expires after cursorTTL, so a
// character whose browser closed — or whose tab simply went quiet for eight
// seconds — vanished from the board mid-game, and a cast of characters was only
// ever as visible as the number of browsers open at that moment. Existing and
// being watched are different things, and only one of them should decide
// whether somebody is on the board.
//
// The distinction is kept rather than erased: each entry says whether it is
// live, so a client can draw a character who is present differently from one
// who is only standing there. Everything else — the effects, the message, the
// device — belongs to a live entry and is left empty on the others, which is
// what they are: a position and a person, with nobody driving.
func snapshotCursors() []cursorResponse {
	cutoff := time.Now().Add(-cursorTTL).UnixMilli()
	cursorsMu.RLock()
	result := make([]cursorResponse, 0, len(cursors))
	seen := make(map[string]bool, len(cursors))
	for charID, e := range cursors {
		if e.LastSeen < cutoff {
			continue
		}
		seen[charID] = true
		result = append(result, cursorResponse{
			Live:        true,
			CharacterID: charID,
			DeviceID:    e.DeviceID,
			Seq:         e.Seq,
			X:           e.X,
			Y:           e.Y,
			Avatar:      e.Avatar,
			Color:       e.Color,
			Name:        e.Name,
			LastSeen:    e.LastSeen,
			Effects:     e.Effects,
			EffectType:  e.EffectType,
			EffectNonce: e.EffectNonce,
			Message:     e.Message,
			MessageAt:   e.MessageAt,
			Pace:        walkPace[charID],
		})
	}
	// ...and everybody else, where they were last seen. Read under the same
	// lock so a character cannot appear twice by going live between the two
	// halves.
	for charID, e := range lastCursorPos {
		if seen[charID] || drawnFromOwnWant(charID) {
			continue
		}
		result = append(result, cursorResponse{
			CharacterID: charID,
			// Carried here too: a remembered position this tab itself last
			// published is no more news than a live one would be.
			Seq:      e.Seq,
			X:        e.X,
			Y:        e.Y,
			Avatar:   e.Avatar,
			Color:    e.Color,
			Name:     e.Name,
			LastSeen: e.LastSeen,
			Pace:     walkPace[charID],
		})
	}
	cursorsMu.RUnlock()
	return result
}

// seedLastKnownPositions fills the durable map from where the canvas last
// recorded everybody, so characters are on the board from the moment the server
// is up rather than from the moment somebody opens a browser and republishes.
//
// gui_state has what was kept over the restart (character_spots.go): the
// presence map is memory, and a character nobody is playing publishes nothing
// to refill it.
func seedLastKnownPositions(state map[string]any) {
	if state == nil {
		return
	}
	cursorsMu.Lock()
	defer cursorsMu.Unlock()
	for _, c := range mywant.ListCharacters() {
		if _, known := lastCursorPos[c.ID]; known {
			continue
		}
		x, okX := cursorCoord(state[cursorStateXPrefix+c.ID])
		y, okY := cursorCoord(state[cursorStateYPrefix+c.ID])
		if !okX || !okY {
			continue
		}
		lastCursorPos[c.ID] = cursorEntry{
			X: x, Y: y, Avatar: c.Avatar, Color: c.Color, Name: c.Name,
			// Long ago on purpose: this is a position, not a sighting, and
			// nothing should read it as somebody having just been here.
			LastSeen: 0,
		}
	}
}

// listCursors handles GET /api/v1/cursors
// Returns all cursor positions that have been updated within cursorTTL.
func (s *Server) listCursors(w http.ResponseWriter, r *http.Request) {
	result := snapshotCursors()

	// Lazily prune stale entries (best-effort, no accuracy guarantee).
	cutoff := time.Now().Add(-cursorTTL).UnixMilli()
	go func() {
		cursorsMu.Lock()
		for charID, e := range cursors {
			if e.LastSeen < cutoff {
				delete(cursors, charID)
			}
		}
		cursorsMu.Unlock()
	}()

	if checkETag(w, r, result) {
		w.WriteHeader(http.StatusNotModified)
		return
	}

	s.JSONResponse(w, http.StatusOK, result)
}

// updateCursor handles PUT /api/v1/cursors/:characterId
// Upserts this character's cursor position. Last-write-wins, no locking.
func (s *Server) updateCursor(w http.ResponseWriter, r *http.Request) {
	characterID := mux.Vars(r)["characterId"]
	if characterID == "" {
		s.JSONError(w, r, http.StatusBadRequest, "characterId is required", "")
		return
	}

	var body struct {
		X           float64 `json:"x"`
		Y           float64 `json:"y"`
		DeviceID    string  `json:"deviceId,omitempty"`
		Avatar      string  `json:"avatar,omitempty"`
		Color       string  `json:"color,omitempty"`
		Name        string  `json:"name,omitempty"`
		EffectType  string  `json:"effectType,omitempty"`
		EffectNonce int64   `json:"effectNonce,omitempty"`
		Message     string  `json:"message,omitempty"`
		MessageAt   int64   `json:"messageAt,omitempty"`
		// RobotAnswered: the browser saying this answers the robot's part
		// itself, with the model it has (the extension's fmtool) — so a message
		// addressed to @robot is said in the room as ever but not handed to the
		// server's robot as well, which would answer it a second time.
		RobotAnswered bool `json:"robotAnswered,omitempty"`
		// Seq, if the client sends one, orders that client's own PUTs for
		// this character — see cursorSeq's own comment. Zero (the default
		// for a caller that omits it) means "no ordering information",
		// never treated as stale.
		Seq int64 `json:"seq,omitempty"`
	}
	if !s.decodeBody(w, r, &body) {
		return
	}

	// Built before the lock — it walks every want — so the check and the write
	// below stay atomic with respect to each other.
	blocked := s.blockedCellSnapshot()

	cursorsMu.Lock()
	// A later PUT from the same client already landed — this one carries a
	// position the client has moved past.
	//
	// Only the POSITION is stale, though. This used to answer 204 and apply
	// none of the request, on the grounds that nothing in it could be more
	// current than what was already there. That is true of the move PUTs the
	// check was written for, each of which is a whole snapshot; it is not true
	// of a message or an effect, which are events rather than state. Those have
	// never been said before whatever their seq, and dropping them loses
	// somebody's words for no better reason than that they spoke while walking
	// — the same reason a refused step goes on to deliver its message below.
	stalePos := body.Seq > 0 && body.Seq <= cursorSeq[characterID]
	if body.Seq > 0 && !stalePos {
		cursorSeq[characterID] = body.Seq
	}
	prev := cursors[characterID]

	// A device that is not moving the character does not get to place it.
	//
	// This is what tells a step from a keepalive without the client having to
	// label them: a step carries a position that device has not sent before, a
	// keepalive carries the one it sent last. Only a step takes the wheel — see
	// cursorHolder. A caller with no device id (the CLI, a test) is taken at
	// its word, having no history to be judged against.
	if body.DeviceID != "" && !stalePos {
		byDevice := deviceLastPos[characterID]
		if byDevice == nil {
			byDevice = map[string]struct{ X, Y float64 }{}
			deviceLastPos[characterID] = byDevice
		}
		was, seen := byDevice[body.DeviceID]
		byDevice[body.DeviceID] = struct{ X, Y float64 }{body.X, body.Y}
		if !seen || was.X != body.X || was.Y != body.Y {
			cursorHolder[characterID] = body.DeviceID
		} else if holder, held := cursorHolder[characterID]; held && holder != body.DeviceID {
			// Somebody else is playing this character. Say you are alive, and
			// let them say where you are.
			stalePos = true
		}
	}

	// Where they asked to be, verified. A PUT is an arrival, not a walk —
	// the browser already refuses to *step* into a wall (WantCanvas keeps its
	// own wall set so a keypress can be answered in the same frame), and a
	// warp deliberately does not visit the cells it crosses. So the
	// destination is what's checked here, not the path: landing inside a wall
	// is impossible by any route, while a teleport over one still works.
	//
	// Blocked keeps them where they were rather than rejecting the request,
	// because a position update is not all this carries: the same PUT may be
	// delivering a message or an effect, and dropping those over a rejected
	// step would lose somebody's words.
	var moveStopped bool
	if stalePos {
		// Stay where the newer PUT put them, and carry on with what else this
		// one brought.
		body.X, body.Y = prev.X, prev.Y
	} else {
		body.X, body.Y, moveStopped = resolveMove(blocked, prev.X, prev.Y, body.X, body.Y, false)
	}

	// Somebody who says something without stamping it said it now.
	//
	// The test below is "does this carry a messageAt we have not seen", which
	// silently answered no for a client that sends none: `mywant guiex i say`
	// sends the words and no timestamp, so its utterances compared 0 against 0
	// and were taken for a repeat of themselves — never recorded, never spoken.
	// Stamping here is what makes them utterances; browsers already stamp their
	// own, and are unaffected.
	if body.Message != "" && body.MessageAt == 0 {
		if body.Message == prev.Message {
			// The same words, carried along by an ordinary position update —
			// a keepalive, a step, an echo. Keep the moment they were first
			// said, or every republish would count as saying it again and the
			// conversation would fill with copies of one remark.
			body.MessageAt = prev.MessageAt
		} else {
			body.MessageAt = time.Now().UnixMilli()
		}
	}
	// Only the FIRST PUT carrying a given messageAt is a real utterance — that's
	// the one worth archiving. Later PUTs just carry it along.
	// Newly said means said LATER, not merely said differently.
	//
	// A tab republishes what its character is saying on every keepalive, from a
	// copy it adopted earlier. If that copy has fallen behind — the character
	// has said two more things since — the republish carries an old message
	// with an old timestamp, and "different from the current one" counted that
	// as a fresh utterance: an old remark reappeared at the end of the
	// conversation, after the newer ones it had already been replaced by.
	isNewMessage := body.Message != "" && body.MessageAt > prev.MessageAt

	// A live speech bubble survives position updates that say nothing about it.
	// Without this, a message set by one writer is wiped by the next position
	// PUT from another: `mywant-guiex i say` publishes the message, the SSE echo
	// makes the speaker's own browser re-sync and re-PUT its position, and that
	// PUT — which knows nothing of the CLI's message — would blank the bubble
	// milliseconds after it appeared.
	message, messageAt := body.Message, body.MessageAt
	if message == "" && prev.Message != "" && time.Since(time.UnixMilli(prev.MessageAt)) < sayTTL {
		message, messageAt = prev.Message, prev.MessageAt
	}

	// Carry the recent-effects list across position PUTs (which say nothing
	// about effects), appending any newly fired ones so a rapid burst all rides
	// the snapshot. effectType may be comma-separated (several effects fired by
	// one press).
	effects := appendNoop(prev.Effects)
	// A step the server had to refuse. The browser plays its own knock for
	// the walls it knows about, and declines to send the PUT at all in that
	// case — so one arriving here means the client thought the cell was free
	// and made no sound. Raising it keeps "blocked means a noise" true no
	// matter which side caught it, without ever doubling up. See
	// bumpEffectType.
	if moveStopped {
		effects = appendEffect(effects, effectEvent{
			Type: bumpEffectType, Nonce: time.Now().UnixMilli(), X: body.X, Y: body.Y,
		})
	}
	if body.EffectType != "" {
		nonce := body.EffectNonce
		if nonce == 0 {
			nonce = time.Now().UnixMilli()
		}
		for _, t := range splitEffectTypes(body.EffectType) {
			effects = appendEffect(effects, effectEvent{Type: t, Nonce: nonce, X: body.X, Y: body.Y})
		}
	}

	// The seq that owns the position: this PUT's when it placed the character,
	// the previous one's when it did not (a stale or overruled PUT changes
	// nothing about where they are, so it must not claim to).
	posSeq := body.Seq
	if stalePos {
		posSeq = prev.Seq
	}

	cursors[characterID] = cursorEntry{
		DeviceID:    body.DeviceID,
		Seq:         posSeq,
		X:           body.X,
		Y:           body.Y,
		Avatar:      body.Avatar,
		Color:       body.Color,
		Name:        body.Name,
		LastSeen:    time.Now().UnixMilli(),
		Effects:     effects,
		EffectType:  body.EffectType,
		EffectNonce: body.EffectNonce,
		Message:     message,
		MessageAt:   messageAt,
	}
	lastCursorPos[characterID] = cursors[characterID]
	storyAt := cursors[characterID]
	cursorsMu.Unlock()
	// Where they are now, and what they said, into their story (story.go).
	storySaid := ""
	if isNewMessage {
		storySaid = body.Message
	}
	s.storyCursor(characterID, storyAt.X, storyAt.Y, body.DeviceID, storySaid)

	// The want bound to this character follows them, so the card is reachable
	// from where they are. The same mover the robot has always used — it is
	// gated on the want being one that stands for a character, so a starred
	// weather tile is not dragged around by its owner walking.
	s.moveCharacterWant(characterID, body.X, body.Y)

	// Add/remove this character from any form-type:button want's `characters`
	// list depending on whether they just stepped onto or off of its tile.
	s.syncButtonOccupancy(characterID, body.X, body.Y)

	// A new utterance joins the conversation record. Only the first PUT carrying
	// a given messageAt — the later ones are the same words being carried along
	// by position updates, not somebody saying it again.
	if isNewMessage {
		recordSpeech(characterID, body.Message, "say")
		go s.heardWhereTheyStand(characterID)
		// ...and into their own chat window, which is the same conversation
		// seen from their card rather than from the board.
		s.appendToCharacterChat(characterID, body.Message)
		// ...and if it was addressed to the robot, the robot hears it. Said in
		// the room either way — see forwardToRobotIfAddressed.
		if !body.RobotAnswered {
			s.forwardToRobotIfAddressed(characterID, body.Message)
		}
	}

	go broadcastSSE("cursor", snapshotCursors())

	// Log to ~/.mywant/work.log.
	// important=true only when an effect (aura / want interaction) fired or a
	// new Say message was uttered — those are the traces worth keeping for
	// future players. Plain position updates are kept for 1 hour then
	// discarded by rotation.
	mywant.AppendWorkLog(mywant.WorkLogEntry{
		Type:      "cursor",
		Important: body.EffectType != "" || isNewMessage,
		Data: map[string]any{
			"character_id": characterID,
			"device_id":    body.DeviceID,
			"x":            body.X,
			"y":            body.Y,
			"avatar":       body.Avatar,
			"color":        body.Color,
			"name":         body.Name,
			"effect_type":  body.EffectType,
			"effect_nonce": body.EffectNonce,
			"message":      body.Message,
		},
	})

	w.WriteHeader(http.StatusNoContent)

}

// deleteCursor handles DELETE /api/v1/cursors/:characterId
// Called when a device leaves canvas mode so its cursor disappears immediately.
func (s *Server) deleteCursor(w http.ResponseWriter, r *http.Request) {
	characterID := mux.Vars(r)["characterId"]
	cursorsMu.Lock()
	delete(cursors, characterID)
	delete(cursorHolder, characterID)
	delete(deviceLastPos, characterID)
	// Where they were left too: a cursor taken off the board is not one to
	// go on listing as standing where it last was.
	delete(lastCursorPos, characterID)
	cursorsMu.Unlock()
	// Nobody is riding somebody who has left the board.
	s.dropRidersOf(characterID)
	w.WriteHeader(http.StatusNoContent)
}

// dropRidersOf ends every ride whose mount is this character.
//
// A ride is a link one character holds to another, and it is written by the
// rider's browser. If the mount leaves — closes the tab, steps off the canvas
// — nothing on the rider's side is told, so the link outlives the ride and sits
// in gui_state indefinitely. It looks harmless while the mount is gone (the
// follow finds nobody and holds position), and stops being harmless the moment
// the mount comes back: the rider is silently yanked across the board to
// somebody they stopped riding hours ago, and every step they take afterwards
// is undone by the next place the mount moves to.
//
// So the ride ends where it actually ended: when the mount left.
func (s *Server) dropRidersOf(mountCharacterID string) {
	if mountCharacterID == "" {
		return
	}
	want := s.findWantByIDInAll(guiStateWantID)
	if want == nil {
		return
	}
	var ended []string
	for key, val := range want.GetAllState() {
		if !strings.HasPrefix(key, ridingKeyPrefix) {
			continue
		}
		if fmt.Sprint(val) != mountCharacterID {
			continue
		}
		ended = append(ended, key)
	}
	if len(ended) == 0 {
		return
	}
	for _, key := range ended {
		want.DeleteState(key)
	}
	log.Printf("[Cursors] %s left the board; ended %d ride(s) on them", mountCharacterID, len(ended))
	resp := guiStateResponse{Seq: nextGUIStateSeq(), State: s.guiStateWithConfig(want)}
	go broadcastSSE("gui_state", resp)
}

// rememberCharacterPosition records where a character now is, for a character
// nobody is playing.
//
// The durable roster is normally fed by the browser publishing a cursor. A
// character without one is moved by other means — called across the board,
// taken by `mywant-guiex i take`, driven by an agent — and those write the
// position into gui_state instead. This is how that reaches the roster the
// board actually draws from.
//
// The identity fields come from the character store rather than from whatever
// was last published, so somebody who has never had a browser open still
// arrives with their own face and colour.
func rememberCharacterPosition(characterID string, x, y float64) {
	c, ok := mywant.GetCharacter(characterID)
	if !ok || drawnFromOwnWant(characterID) {
		return
	}
	cursorsMu.Lock()
	prev := lastCursorPos[characterID]
	prev.X, prev.Y = x, y
	prev.Avatar, prev.Color, prev.Name = c.Avatar, c.Color, c.Name
	lastCursorPos[characterID] = prev
	cursorsMu.Unlock()
	// Everyone watching sees them arrive, rather than on whoever's next poll.
	go broadcastSSE("cursor", snapshotCursors())
}

// drawnFromOwnWant reports whether the board draws this character from a want
// of their own rather than from their cursor — the robot, which has no browser
// and so no cursor to be drawn from.
//
// Such a character must stay out of the roster entirely. Their want is where
// they are, and a second copy in the roster can only ever disagree with it:
// the want moves when they wander, the roster copy moves when they are called,
// so the two drift apart and the board draws the same robot in two places. The
// one you walked up to is then not the one that moves, which reads as the robot
// flying off the moment you reach it.
func drawnFromOwnWant(characterID string) bool {
	c, ok := mywant.GetCharacter(characterID)
	if !ok || c.AuraCardWantID == "" {
		return false
	}
	want, _, found := mywant.GetGlobalChainBuilder().FindWantByID(c.AuraCardWantID)
	if !found || want == nil {
		return false
	}
	// The same table the mover uses, minus the chat wants: those stand on their
	// character's cell and are drawn by nothing, so their character is still
	// drawn from the cursor and still belongs in the roster.
	return want.Metadata.Type == "robot"
}
