package server

import (
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	mywant "mywant/engine/core"
)

// Who said what, in order, kept by the server so every tab and outside reader agree. Small and in memory: the
// chat want's history is the durable record.

// SpeechEntry is one thing a character said.
type SpeechEntry struct {
	CharacterID string `json:"characterId"`
	Text        string `json:"text"`
	// Unix ms. The sort key, and what a client's expiry counts from.
	At int64 `json:"at"`
	// How it was said: "say" (a cursor message, e.g. `mywant guiex i say`) or
	// "chat" (posted to the character's chat want). Kept because they are
	// different acts even though they land in the same column.
	Source string `json:"source"`
	// What kind of line it is, for a page to mark it: "ask" (a question
	// waiting on a reply — the robot's offer), "notice" (news it brings
	// unasked — a want's new answer told), or empty (anything else).
	Kind string `json:"kind,omitempty"`
}

// The kinds of line a page marks (SpeechEntry.Kind).
const (
	speechAsk    = "ask"
	speechNotice = "notice"
)

const speechLogMax = 200

var (
	speechMu  sync.RWMutex
	speechLog []SpeechEntry // oldest first
)

// recordSpeech appends an utterance. Empty text is not an utterance.
func recordSpeech(characterID, text, source string) {
	recordSpeechAs(characterID, text, source, "")
}

// recordSpeechAs is recordSpeech with what kind of line it is (SpeechEntry.Kind).
func recordSpeechAs(characterID, text, source, kind string) {
	if characterID == "" || text == "" {
		return
	}
	// Said on the board, it is heard by the wants they come near while it
	// is up (handlers_character_walk.go) — what they say, not a mind's answer.
	if source == "say" || source == walkSpeechSource {
		saidPassing(characterID, text)
	}
	at := time.Now().UnixMilli()
	speechMu.Lock()
	speechLog = append(speechLog, SpeechEntry{
		CharacterID: characterID,
		Text:        text,
		At:          at,
		Source:      source,
		Kind:        kind,
	})
	if len(speechLog) > speechLogMax {
		speechLog = speechLog[len(speechLog)-speechLogMax:]
	}
	speechMu.Unlock()
	// Said to every page as it is said (moments.go), at the same `at` as the
	// record — what a page that reads both tells one from the other by.
	m := speechMoment("character", characterID, text, "")
	m.At = at
	m.Mark = kind
	moments.add(m)
}

// listSpeech handles GET /api/v1/speech — the recent conversation, oldest
// first, so a client can render it top to bottom without re-sorting.
//
// ?limit=N trims to the newest N, still in order. ?since=<unix ms> returns only
// what was said after a moment the caller already has, which is what makes this
// pollable without re-reading the whole column.
func (s *Server) listSpeech(w http.ResponseWriter, r *http.Request) {
	limit := speechLogMax
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n < speechLogMax {
			limit = n
		}
	}
	var since int64
	if v := r.URL.Query().Get("since"); v != "" {
		since, _ = strconv.ParseInt(v, 10, 64)
	}

	speechMu.RLock()
	out := make([]SpeechEntry, 0, len(speechLog))
	for _, e := range speechLog {
		if e.At > since {
			out = append(out, e)
		}
	}
	speechMu.RUnlock()

	if len(out) > limit {
		out = out[len(out)-limit:]
	}
	s.JSONResponse(w, http.StatusOK, out)
}

// characterIDForChatWant answers whose voice a chat want is, so a message
// posted to it can be recorded against a person rather than against a want.
//
// The want's own parameter is asked first because it is what the want was
// created with; the character's binding is the fallback for one that was
// pointed at a character by hand.
func characterIDForChatWant(want *mywant.Want) string {
	if want == nil {
		return ""
	}
	if id, ok := want.Spec.Params["character_id"].(string); ok && id != "" {
		return id
	}
	wantID := want.Metadata.ID
	for _, c := range mywant.ListCharacters() {
		if c.AuraCardWantID == wantID {
			return c.ID
		}
	}
	return ""
}

// recordRobotSayFromGUIState joins `mywant guiex robot say` (a gui_state write) to the conversation, only when
// its nonce changes (the dashboard rewrites gui_state often).
func recordRobotSayFromGUIState(want *mywant.Want, updates map[string]any) {
	message, _ := updates["robot_message"].(string)
	if message == "" {
		return
	}
	nonce := toInt64(updates["robot_nonce"])
	if nonce == 0 || nonce == toInt64(want.GetAllState()["robot_nonce"]) {
		return
	}
	recordSpeech(robotCharacterID, message, "say")
}

// toInt64 coerces a JSON number, which arrives as float64 however it was
// written, without caring which shape it took on the way.
func toInt64(v any) int64 {
	switch n := v.(type) {
	case float64:
		return int64(n)
	case int64:
		return n
	case int:
		return int64(n)
	}
	return 0
}

// ── Addressing the robot ─────────────────────────────────────────────────────

// robotMention addresses the robot's coding agent on purpose; everything else said is speech to the room. One
// rule, where the utterance is recorded, for every way of speaking.
const robotMention = "@robot"

// forwardToRobotIfAddressed hands an utterance to the robot's coding agent when
// it is addressed to the robot, and does nothing otherwise.
//
// The mention is stripped before forwarding: it is how the message was routed,
// not part of what was asked. A message that is only a mention asks nothing and
// is left as the speech it already is.
//
// The robot never triggers itself. Its own answers go through the speech record
// too (see CharacterSpeaks), and one quoting a mention would otherwise ask the
// agent to answer its own reply.
func (s *Server) forwardToRobotIfAddressed(speakerID, text string) {
	if speakerID == robotCharacterID || !mentionsRobot(text) {
		return
	}
	request := strings.TrimSpace(stripRobotMention(text))
	if request == "" {
		return
	}
	robot := s.findWantByIDOrName(robotCharacterID)
	if robot == nil {
		log.Printf("[Speech] %s addressed the robot, but no robot want exists", speakerID)
		return
	}
	// Talking to the robot goes to its own want, answered by its provider (`mywant do` is for multi-step work). What
	// the speaker can see goes beside the words (contextForSpeaker), read by the model, not shown in the chat.
	context := s.contextForSpeaker(speakerID)
	// Written straight into the want's state rather than posted back through
	// our own HTTP endpoint: same destination, one fewer round trip, and no way
	// for the forward to fail because the server is busy answering itself.
	storeWebhookMessage(robot, webhookMessage{
		Sender:    speakerID,
		Text:      request,
		Timestamp: time.Now().Format(time.RFC3339),
		Context:   context,
		Character: speakerID,
	}, ccStateCfg)
	log.Printf("[Speech] %s asked the robot: %s", speakerID, request)
}

// mentionsRobot reports whether an utterance is addressed to the robot.
//
// Matched as a whole word so an address is deliberate: "@robotics" is a subject,
// not a summons. Anywhere in the message, not only at the front, because
// "これ直せる? @robot" is the same request as the other way round.
func mentionsRobot(text string) bool {
	lower := strings.ToLower(text)
	for i := 0; ; {
		j := strings.Index(lower[i:], robotMention)
		if j < 0 {
			return false
		}
		end := i + j + len(robotMention)
		if end == len(lower) || !isMentionChar(rune(lower[end])) {
			return true
		}
		i = end
	}
}

// isMentionChar reports whether a rune would continue a mention, so that the
// character after "@robot" decides whether the mention ended there.
func isMentionChar(r rune) bool {
	return r == '_' || r == '-' ||
		(r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
}

// stripRobotMention removes the address, leaving what was actually asked.
func stripRobotMention(text string) string {
	lower := strings.ToLower(text)
	for i := 0; ; {
		j := strings.Index(lower[i:], robotMention)
		if j < 0 {
			return text
		}
		start := i + j
		end := start + len(robotMention)
		if end == len(lower) || !isMentionChar(rune(lower[end])) {
			// Joined with a single space, not by concatenating what is left:
			// removing a mention from the middle of a sentence would otherwise
			// leave the spaces that surrounded it sitting next to each other.
			return strings.TrimSpace(
				strings.TrimSpace(text[:start]) + " " + strings.TrimSpace(text[end:]),
			)
		}
		i = end
	}
}

// postSpeech handles POST /api/v1/speech {"characterId", "text"} — saying
// something as a character without saying where they are.
//
// The other way to speak, a cursor PUT, carries a position, which is right for
// a browser standing on the board and wrong for everyone else: the control
// pill on some other site knows who is speaking but not where they stand, and
// a PUT from it would either invent a cell or walk them to one. So this takes
// the same path a new cursor message takes — the conversation record, their
// chat window, the robot when addressed — and moves nobody. If they ARE on the
// board, the words appear over them there too, as any `say` would.
func (s *Server) postSpeech(w http.ResponseWriter, r *http.Request) {
	var body struct {
		CharacterID string `json:"characterId"`
		Text        string `json:"text"`
	}
	if !s.decodeBody(w, r, &body) {
		return
	}
	text := strings.TrimSpace(body.Text)
	if body.CharacterID == "" || text == "" {
		s.JSONError(w, r, http.StatusBadRequest, "characterId and text are required", "")
		return
	}

	now := time.Now().UnixMilli()
	cursorsMu.Lock()
	cur, onBoard := cursors[body.CharacterID]
	if onBoard {
		cur.Message, cur.MessageAt = text, now
		cursors[body.CharacterID] = cur
		lastCursorPos[body.CharacterID] = cur
	}
	cursorsMu.Unlock()
	if onBoard {
		go broadcastSSE("cursor", snapshotCursors())
	}

	recordSpeech(body.CharacterID, text, "say")
	go s.heardWhereTheyStand(body.CharacterID)
	s.appendToCharacterChat(body.CharacterID, text)
	s.forwardToRobotIfAddressed(body.CharacterID, text)

	mywant.AppendWorkLog(mywant.WorkLogEntry{
		Type:      "speech",
		Important: true,
		Data:      map[string]any{"character_id": body.CharacterID, "message": text},
	})
	s.JSONResponse(w, http.StatusOK, map[string]any{"at": now})
}
