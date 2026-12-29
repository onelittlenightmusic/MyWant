package server

// The one store of what is said (murmurs.go), holding a want's chat too:
// each line of its chat a murmur — what is said to the want from whoever said
// it (a person, a character, from outside) to it, what it says from it — kept
// with the line as the chat shows it (fields.chat), quietly (no bubble on the
// board: a chat is not a murmur on the board). What is asked of a want by a
// capability (an inquiry) and what it answers go in here too. A want's whole
// conversation — chat, murmurs, inquiries, what came from outside — is read
// in one list, each line with its kind (GET /api/v1/wants/{id}/conversation),
// for the pages to draw each kind its own way.

import (
	"fmt"
	"log"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/mux"
	ws "github.com/onelittlenightmusic/want-spec"

	mywant "mywant/engine/core"
)

// The reasons a line of the store is said, besides the board's own
// (ws.MurmurReasonTiming, ws.MurmurReasonHeard, ws.MurmurReasonOutside).
const (
	reasonChat    = "chat"    // a line of a want's chat (its side: chatSideLabel)
	reasonInquiry = "inquiry" // a capability asked of a want
	reasonAnswer  = "answer"  // what the want answered it
)

// chatSideLabel: which side of the chat a chat line is (core ChatMessage,
// ChatResponse), or the mark where it started afresh.
const (
	chatSideLabel  = "chat"
	chatSideReset  = "reset"
	chatFieldEntry = "chat"
	// chatMurmurKey: a chat entry's id in the store, when chosen ahead.
	chatMurmurKey = "murmur"
	capabilityLbl = "capability"
)

// keepQuietly keeps a line in the store with no bubble on the board: the
// pages and watches told, the board's murmur event not.
func keepQuietly(m ws.Murmur) ws.Murmur {
	m.APIVersion, m.Kind = ws.ResourceAPIVersion, ws.MurmurKind
	now := time.Now()
	if m.Metadata.ID == "" {
		m.Metadata.ID = fmt.Sprintf("murmur-%d", now.UnixNano())
	}
	if m.Metadata.At == "" {
		m.Metadata.At = now.Format(time.RFC3339)
	}
	if m.Status == nil {
		m.Status = &ws.MurmurStatus{}
	}
	murmursMu.Lock()
	loadMurmursLocked()
	murmurs = append(murmurs, m)
	saveMurmursLocked(m)
	tellWatchesLocked(m)
	murmursMu.Unlock()
	return m
}

// chatSpeaker is who said a chat message: the character named, else whoever
// sent it, from outside.
func chatSpeaker(entry map[string]any) ws.MurmurParty {
	if id, _ := entry["character"].(string); id != "" {
		p := ws.MurmurParty{Kind: ws.MurmurPartyCharacter, ID: id}
		if c, ok := mywant.GetCharacter(id); ok {
			p.Name = c.Name
		}
		return p
	}
	sender, _ := entry["sender"].(string)
	if sender == "" {
		sender = "person"
	}
	return ws.MurmurParty{Kind: ws.MurmurPartyOutside, Name: sender}
}

// keepChat keeps a line of the want's chat (core ChatKeepFunc): its chat
// from before moved in first.
func (s *Server) keepChat(w *mywant.Want, side string, entry map[string]any) {
	s.moveChat(w)
	s.keepChatLine(w, side, entry)
}

func (s *Server) keepChatLine(w *mywant.Want, side string, entry map[string]any) {
	text, _ := entry["text"].(string)
	m := ws.Murmur{
		Metadata: ws.MurmurMetadata{Labels: map[string]string{ws.MurmurLabelReason: reasonChat, chatSideLabel: side}},
		Spec:     ws.MurmurSpec{Text: text, Fields: map[string]any{chatFieldEntry: entry}},
	}
	if at, _ := entry["timestamp"].(string); at != "" {
		if t, err := time.Parse(time.RFC3339, at); err == nil {
			m.Metadata.At = t.Format(time.RFC3339)
		}
	}
	if id, _ := entry[chatMurmurKey].(string); id != "" {
		m.Metadata.ID = id
	}
	self := wantParty(w)
	if side == mywant.ChatMessage {
		if own, _ := entry["own"].(bool); own {
			// Said by the character whose mouth this is: theirs, from it.
			m.Spec.From = self
		} else {
			m.Spec.From = chatSpeaker(entry)
			m.Spec.To = &self
		}
	} else {
		m.Spec.From = self
		// An answer to the last thing said to it, when that came after its
		// own last word.
		if last := lastChatMessageFor(w.Metadata.ID); last != nil {
			m.Spec.ReplyTo = last.Metadata.ID
			to := last.Spec.From
			m.Spec.To = &to
		}
	}
	keepQuietly(m)
}

// isChatLine: the store's line is one of the want's chat, on that side.
func isChatLine(m ws.Murmur, wantID, side string) bool {
	if m.Metadata.Labels[ws.MurmurLabelReason] != reasonChat || m.Metadata.Labels[chatSideLabel] != side {
		return false
	}
	if side == mywant.ChatMessage {
		if m.Spec.To != nil && m.Spec.To.ID == wantID {
			return true
		}
		own, _ := m.Spec.Fields[chatFieldEntry].(map[string]any)["own"].(bool)
		return own && m.Spec.From.ID == wantID
	}
	return m.Spec.From.ID == wantID
}

// lastChatMessageFor is the latest message to the want not yet answered.
func lastChatMessageFor(wantID string) *ws.Murmur {
	murmursMu.Lock()
	defer murmursMu.Unlock()
	loadMurmursLocked()
	for i := len(murmurs) - 1; i >= 0; i-- {
		m := murmurs[i]
		if isChatLine(m, wantID, mywant.ChatResponse) || isResetFor(m, wantID) {
			return nil
		}
		if isChatLine(m, wantID, mywant.ChatMessage) && m.Spec.To != nil {
			cp := m
			return &cp
		}
	}
	return nil
}

func isResetFor(m ws.Murmur, wantID string) bool {
	return m.Metadata.Labels[ws.MurmurLabelReason] == reasonChat && m.Metadata.Labels[chatSideLabel] == chatSideReset && m.Spec.From.ID == wantID
}

// chatLines are the latest lines of a side of the want's chat, oldest first,
// since it last started afresh — as the chat shows them.
func (s *Server) chatLines(w *mywant.Want, side string, limit int) []any {
	murmursMu.Lock()
	defer murmursMu.Unlock()
	loadMurmursLocked()
	var out []any
	for i := len(murmurs) - 1; i >= 0 && len(out) < limit; i-- {
		m := murmurs[i]
		if isResetFor(m, w.Metadata.ID) {
			break
		}
		if !isChatLine(m, w.Metadata.ID, side) {
			continue
		}
		entry, _ := m.Spec.Fields[chatFieldEntry].(map[string]any)
		if entry == nil {
			entry = map[string]any{"text": m.Spec.Text, "timestamp": m.Metadata.At}
		}
		out = append(out, entry)
	}
	for l, r := 0, len(out)-1; l < r; l, r = l+1, r-1 {
		out[l], out[r] = out[r], out[l]
	}
	if out == nil {
		out = []any{}
	}
	return out
}

// amendLastChat changes the want's latest response in place.
func (s *Server) amendLastChat(w *mywant.Want, change func(entry map[string]any) bool) bool {
	s.moveChat(w)
	murmursMu.Lock()
	defer murmursMu.Unlock()
	loadMurmursLocked()
	for i := len(murmurs) - 1; i >= 0; i-- {
		if isResetFor(murmurs[i], w.Metadata.ID) {
			return false
		}
		if !isChatLine(murmurs[i], w.Metadata.ID, mywant.ChatResponse) {
			continue
		}
		old, _ := murmurs[i].Spec.Fields[chatFieldEntry].(map[string]any)
		entry := map[string]any{}
		for k, v := range old {
			entry[k] = v
		}
		if !change(entry) {
			return false
		}
		fields := map[string]any{}
		for k, v := range murmurs[i].Spec.Fields {
			fields[k] = v
		}
		fields[chatFieldEntry] = entry
		murmurs[i].Spec.Fields = fields
		if t, ok := entry["text"].(string); ok {
			murmurs[i].Spec.Text = t
		}
		saveMurmursLocked(murmurs[i])
		return true
	}
	return false
}

// resetChat marks where the want's chat starts afresh.
func (s *Server) resetChat(w *mywant.Want) {
	s.moveChat(w)
	keepQuietly(ws.Murmur{
		Metadata: ws.MurmurMetadata{Labels: map[string]string{ws.MurmurLabelReason: reasonChat, chatSideLabel: chatSideReset}},
		Spec:     ws.MurmurSpec{From: wantParty(w)},
	})
}

// askerParty is who asked by a capability: a want on the board by its name
// or id, the robot, else someone from outside.
func (s *Server) askerParty(asker string) ws.MurmurParty {
	if asker == "" {
		return ws.MurmurParty{Kind: ws.MurmurPartyOutside, Name: "API"}
	}
	if w := s.findWantByIDOrName(asker); w != nil {
		return wantParty(w)
	}
	return ws.MurmurParty{Kind: ws.MurmurPartyOutside, Name: asker}
}

// noteInquiry keeps what was asked of the want by its capability, and what it
// answered (core InquiredFunc).
func (s *Server) noteInquiry(w *mywant.Want, asker, audience string, inq *mywant.Inquiry) {
	if w == nil || inq == nil {
		return
	}
	who := s.askerParty(asker)
	self := wantParty(w)
	question := inq.Capability
	if def := w.WantTypeDefinition; def != nil {
		for _, c := range def.Capabilities {
			if c.Name == inq.Capability {
				question = skillName(c)
			}
		}
	}
	q := keepQuietly(ws.Murmur{
		Metadata: ws.MurmurMetadata{Labels: map[string]string{ws.MurmurLabelReason: reasonInquiry, capabilityLbl: inq.Capability, "audience": audience}},
		Spec:     ws.MurmurSpec{From: who, To: &self, Text: question + "は？"},
	})
	lines := make([]string, 0, len(inq.Items))
	for _, it := range inq.Items {
		lines = append(lines, itemSentence(it))
	}
	answer := strings.Join(lines, "\n")
	if answer == "" {
		answer = "なし"
	}
	keepQuietly(ws.Murmur{
		Metadata: ws.MurmurMetadata{Labels: map[string]string{ws.MurmurLabelReason: reasonAnswer, capabilityLbl: inq.Capability}},
		Spec:     ws.MurmurSpec{From: self, To: &who, Text: answer, ReplyTo: q.Metadata.ID, Fields: map[string]any{"items": len(inq.Items)}},
	})
}

// conversationLine is a line of a want's conversation, with its kind for the
// pages to draw it by: chat-message, chat-response, murmur, heard, outside,
// inquiry, answer.
type conversationLine struct {
	Kind    string    `json:"kind"`
	Mine    bool      `json:"mine"` // said by this want
	Murmur  ws.Murmur `json:"murmur"`
	Payload any       `json:"chat,omitempty"` // a chat line as the chat shows it
}

// lineKind is a line's kind, as the conversation names it.
func lineKind(m ws.Murmur) string {
	switch reason := m.Metadata.Labels[ws.MurmurLabelReason]; reason {
	case reasonChat:
		if m.Metadata.Labels[chatSideLabel] == mywant.ChatMessage {
			return "chat-message"
		}
		return "chat-response"
	case reasonInquiry, reasonAnswer:
		return reason
	case ws.MurmurReasonHeard:
		return "heard"
	}
	if m.Spec.From.Kind == ws.MurmurPartyOutside {
		return "outside"
	}
	return "murmur"
}

// GET /api/v1/wants/{id}/conversation[?limit=&since=] — everything said to the
// want and by it, oldest first.
func (s *Server) wantConversation(w http.ResponseWriter, r *http.Request) {
	want := s.findWantByIDOrName(mux.Vars(r)["id"])
	if want == nil {
		s.JSONError(w, r, http.StatusNotFound, "want not found", mux.Vars(r)["id"])
		return
	}
	id := want.Metadata.ID
	limit := limitOf(r, 200)
	var since time.Time
	if t, err := time.Parse(time.RFC3339, r.URL.Query().Get("since")); err == nil {
		since = t
	}
	murmursMu.Lock()
	loadMurmursLocked()
	var lines []conversationLine
	for i := len(murmurs) - 1; i >= 0 && len(lines) < limit; i-- {
		m := murmurs[i]
		if m.Metadata.Labels[chatSideLabel] == chatSideReset {
			continue
		}
		mine := m.Spec.From.ID == id
		to := m.Spec.To != nil && m.Spec.To.ID == id
		heard := false
		if m.Status != nil {
			for _, h := range m.Status.HeardBy {
				heard = heard || h.WantID == id
			}
		}
		if !mine && !to && !heard {
			continue
		}
		if !since.IsZero() {
			if at, err := time.Parse(time.RFC3339, m.Metadata.At); err == nil && at.Before(since) {
				continue
			}
		}
		l := conversationLine{Kind: lineKind(m), Mine: mine, Murmur: m}
		if e, ok := m.Spec.Fields[chatFieldEntry]; ok {
			l.Payload = e
		}
		lines = append(lines, l)
	}
	murmursMu.Unlock()
	// Gathered newest first; the store's order is the order it was said in.
	for l, r := 0, len(lines)-1; l < r; l, r = l+1, r-1 {
		lines[l], lines[r] = lines[r], lines[l]
	}
	if lines == nil {
		lines = []conversationLine{}
	}
	s.JSONResponse(w, http.StatusOK, map[string]any{"want": want.Metadata.Name, "lines": lines})
}

// chatsMoved: the wants whose chat, kept in their own state before chats
// were kept here, has been moved into the store (this run).
var chatsMoved sync.Map

// moveChat moves the chat the want kept in its own state into the store —
// its messages and responses in the order they were said — the first time
// anything touches its chat (reads it, adds to it); one with any chat line
// here already has been, and has its view made from the store.
func (s *Server) moveChat(w *mywant.Want) {
	if _, done := chatsMoved.LoadOrStore(w, true); done {
		return
	}
	msgs := mywant.GetState[[]any](w, "cc_messages", nil)
	resps := mywant.GetState[[]any](w, "cc_responses", nil)
	if len(s.chatLines(w, mywant.ChatMessage, 1)) > 0 || len(s.chatLines(w, mywant.ChatResponse, 1)) > 0 {
		// Already here: its view made from the store.
		mywant.RefreshChatView(w)
		return
	}
	if len(msgs) == 0 && len(resps) == 0 {
		return
	}
	type line struct {
		side  string
		entry map[string]any
		at    string
	}
	var all []line
	for _, m := range msgs {
		if e, ok := m.(map[string]any); ok {
			at, _ := e["timestamp"].(string)
			all = append(all, line{mywant.ChatMessage, e, at})
		}
	}
	for _, r := range resps {
		if e, ok := r.(map[string]any); ok {
			at, _ := e["timestamp"].(string)
			all = append(all, line{mywant.ChatResponse, e, at})
		}
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].at < all[j].at })
	for _, l := range all {
		s.keepChatLine(w, l.side, l.entry)
	}
	log.Printf("[chat] moved %s's chat into the store: %d lines", w.Metadata.Name, len(all))
}

// moveChats moves every want's chat into the store, on the way up.
func (s *Server) moveChats() {
	if s.globalBuilder == nil {
		return
	}
	for _, w := range s.globalBuilder.GetWants() {
		s.moveChat(w)
	}
}
