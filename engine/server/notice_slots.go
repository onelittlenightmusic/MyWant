package server

// notice_slots.go — what the devices show: one notification a slot, its
// words rewritten as they change, not one more for each thing said.
//
// What is said is kept first, a row of the log (notification_store.go), and
// the log tells this one place of each row written (OnChange). Here the slots
// that row is in are made again, and a slot whose words changed is handed on:
// to the pages as the notice event — the app, the browser extension showing
// it as their own notification under the slot's name, so the one before it is
// replaced — and as notice_read with the slot when it is empty (read). A
// slot unchanged is not sent again.
//
// The slots:
//   - from:<character> — what a character last said to the person (its
//     timings, a theme's word); a new word replaces the last.
//   - from:robot — the question the robot puts to the person for a want,
//     with its choices, until answered; then what was done, quietly.
//   - heard:<character> — what the wants told while the character was on
//     them or had them in its bag: the newest heardLines, newest first, until
//     read. A want's notice with no one on it or carrying it is not told to
//     the devices (2026-12-28, the person: 離れていたら出さなくていい).
//
// Each device shows the speakers' slots and its own character's heard slot
// (For): the stream goes to every page and the page chooses.

import (
	"context"
	"encoding/json"
	"fmt"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"net/http"
	"strings"
	"sync"
	"time"

	mywant "mywant/engine/core"
)

// heardLines is how many of what was heard a heard slot shows (2026-12-28).
const heardLines = 4

// askDoneShown is how long what was done with an answer stays in the
// robot's slot.
const askDoneShown = 10 * time.Minute

const robotSlot = "from:robot"

// isSlotName: id names a slot, not a notice.
func isSlotName(id string) bool {
	return strings.HasPrefix(id, "from:") || strings.HasPrefix(id, "heard:")
}

func speakerSlot(character string) string { return "from:" + character }
func heardSlot(character string) string   { return "heard:" + character }

// slotCharacter is whose a slot is — its picture on every device: the
// speaker of from:<character>, the hearer of heard:<character>.
func slotCharacter(slot string) string {
	for _, p := range []string{"from:", "heard:"} {
		if strings.HasPrefix(slot, p) {
			return strings.TrimPrefix(slot, p)
		}
	}
	return ""
}

var slotsSent struct {
	sync.Mutex
	last map[string]string // slot → what was sent (its JSON), "" for empty
	ids  map[string]string // slot → the row its last words came from
}

// hearersOf is who hears what w tells: the characters on it, and the one
// whose bag holds it.
func (s *Server) hearersOf(w *mywant.Want) []string {
	var out []string
	seen := map[string]bool{}
	for _, c := range wantContexts.standingOn(w.Metadata.ID) {
		if !seen[c] {
			seen[c] = true
			out = append(out, c)
		}
	}
	if o := w.GetAnnotation(containerOwnerAnnotation); o != "" && !seen[o] {
		out = append(out, o)
	}
	return out
}

// slotsOf is the slots e is in.
func slotsOf(e NotificationEntry) []string {
	switch {
	case e.Kind == askKind:
		return []string{robotSlot}
	case e.Notice == nil:
		return nil
	case e.Notice.Character != "":
		return []string{speakerSlot(e.Notice.Character)}
	}
	var out []string
	for _, c := range e.Notice.Hearers {
		out = append(out, heardSlot(c))
	}
	return out
}

// noticeChanged hands on the slots a row written is in (the log's OnChange).
func (s *Server) noticeChanged(e NotificationEntry) {
	traceRowChange(e)
	toldOn(e) // what it tells of, read once it reached them (told_items.go)
	ctx := rowCtx(e)
	for _, slot := range slotsOf(e) {
		s.sendSlotIn(ctx, slot)
	}
}

// sendSlot makes the slot again and hands it on when it changed.
func (s *Server) sendSlot(slot string) { s.sendSlotIn(context.Background(), slot) }

// sendSlotIn is sendSlot in the trace of the row that changed it: the slot
// made, and what it was handed to (SSE, Slack), as a span there.
func (s *Server) sendSlotIn(ctx context.Context, slot string) {
	what := "unchanged"
	var sp trace.Span
	if mywant.TracingOn() {
		ctx, sp = mywant.Span(ctx, "notice.slot", mywant.Ref{Kind: mywant.ActorEngine, ID: "slots"}, mywant.Ref{Kind: "slot", ID: slot},
			attribute.String("slot", slot))
		defer func() {
			sp.SetAttributes(attribute.String("slot.sent", what))
			sp.End()
		}()
	}
	n, ok := s.composeSlot(slot)
	b, _ := json.Marshal(n)
	sent := ""
	if ok {
		sent = string(b)
	}
	slotsSent.Lock()
	if slotsSent.last == nil {
		slotsSent.last, slotsSent.ids = map[string]string{}, map[string]string{}
	}
	had, was := slotsSent.last[slot]
	if was && had == sent {
		slotsSent.Unlock()
		return
	}
	lastID := slotsSent.ids[slot]
	slotsSent.last[slot] = sent
	if ok {
		slotsSent.ids[slot] = n.ID
	}
	slotsSent.Unlock()
	if !ok {
		if was && had != "" {
			what = "emptied"
			broadcastSSE(noticeReadEvent, map[string]any{"slots": []string{slot}, "ids": []string{lastID}})
			slackSlot(slot, nil, mywant.Traceparent(ctx))
		}
		return
	}
	what = "sent"
	if sp != nil {
		sp.SetAttributes(attribute.String("slot.row", n.ID), attribute.Int("slot.lines", len(n.Lines)))
	}
	broadcastSSE(noticeEvent, n)
	slackSlot(slot, &n, mywant.Traceparent(ctx))
}

// composeSlot is the slot as the devices show it now; false when empty.
func (s *Server) composeSlot(slot string) (wantNotice, bool) {
	off := mywant.GetDeviceStore().Settings().NoticesOff
	switch {
	case slot == robotSlot:
		return s.composeRobotSlot(off)
	case strings.HasPrefix(slot, "from:"):
		return composeSpeakerSlot(slot, strings.TrimPrefix(slot, "from:"), off)
	case strings.HasPrefix(slot, "heard:"):
		return composeHeardSlot(slot, strings.TrimPrefix(slot, "heard:"), off)
	}
	return wantNotice{}, false
}

func unread(e *NotificationEntry) bool {
	return e.FirstRead() == "" && !(e.Kind == "alert" && e.Read)
}

func composeSpeakerSlot(slot, character string, off []string) (wantNotice, bool) {
	var last *NotificationEntry
	noticeStore().eachRow(func(e *NotificationEntry) bool {
		if e.Notice != nil && e.Notice.Character == character {
			c := *e
			last = &c
		}
		return true
	})
	if last == nil || !unread(last) {
		return wantNotice{}, false
	}
	n := wantNotice{ID: last.ID, Slot: slot, WantID: last.Notice.WantID, WantType: "character:" + character,
		Body: last.Message, Character: character, Off: off, Labels: last.Labels}
	if c, ok := mywant.GetCharacter(character); ok {
		n.Title, n.Avatar, n.Color = c.Name, c.Avatar, c.Color
	}
	return n, true
}

func composeHeardSlot(slot, character string, off []string) (wantNotice, bool) {
	var heard []NotificationEntry // newest first
	noticeStore().eachRow(func(e *NotificationEntry) bool {
		if e.Notice == nil || e.Notice.Character != "" || !unread(e) {
			return true
		}
		for _, h := range e.Notice.Hearers {
			if h == character {
				heard = append([]NotificationEntry{*e}, heard...)
				break
			}
		}
		return true
	})
	if len(heard) == 0 {
		return wantNotice{}, false
	}
	if len(heard) > heardLines {
		heard = heard[:heardLines]
	}
	top := heard[0]
	// Its picture is the one who heard it (Character): what is told is
	// theirs, gathered from the wants they are on.
	n := wantNotice{ID: top.ID, Slot: slot, For: character, Character: character, WantID: top.Notice.WantID, WantType: top.Notice.WantType,
		Title: firstNonEmptyStr(top.Notice.Want, "MyWant"), Off: off, Labels: top.Labels}
	if c, ok := mywant.GetCharacter(character); ok {
		n.Avatar, n.Color = c.Avatar, c.Color
	}
	for i, e := range heard {
		line := e.Message
		if e.Notice.Want != "" && i > 0 {
			line = e.Notice.Want + "：" + line
		}
		n.Lines = append(n.Lines, line)
	}
	n.Body = strings.Join(n.Lines, "\n")
	if len(heard) > 1 {
		n.Title = fmt.Sprintf("%s ほか %d 件", n.Title, len(heard)-1)
	}
	return n, true
}

func (s *Server) composeRobotSlot(off []string) (wantNotice, bool) {
	var last *NotificationEntry
	noticeStore().eachRow(func(e *NotificationEntry) bool {
		if e.Kind == askKind && e.Ask != nil {
			c := *e
			last = &c
		}
		return true
	})
	if last == nil {
		return wantNotice{}, false
	}
	f := last.Ask
	n := wantNotice{ID: last.ID, Slot: robotSlot, WantID: f.WantID, WantType: "character:" + robotCharacterID,
		Character: robotCharacterID, Off: off}
	if c, ok := mywant.GetCharacter(robotCharacterID); ok {
		n.Title, n.Avatar, n.Color = c.Name, c.Avatar, c.Color
	}
	if n.Title == "" {
		n.Title = "ロボット"
	}
	switch f.State {
	case askWaiting:
		// The question as it is asked now, its choices the ones a
		// notification can carry: one question's, when few; お任せ when it
		// recommends. The rest is answered in the app.
		personAsks.Lock()
		var v askView
		say := last.Message
		found := false
		if len(personAsks.queue) > 0 && personAsks.queue[0].ID == last.ID {
			v, say = personAsks.queue[0].view()
			found = true
		}
		personAsks.Unlock()
		if !found {
			return wantNotice{}, false // waiting behind another, or not asked yet
		}
		n.Body, n.Ask = noAddress(say), last.ID
		if v.Step > 0 && !v.Multi && len(v.Choices) <= 4 {
			for _, c := range v.Choices {
				n.Choices = append(n.Choices, c.Label)
			}
		}
		for _, r := range v.Replies {
			if r == askLeaveIt || r == askLeaveRest {
				n.Choices = append(n.Choices, r)
			}
		}
		return n, true
	case askDone:
		at, err := time.Parse(time.RFC3339, f.EndAt)
		if err != nil || time.Since(at) > askDoneShown || f.Done == "" {
			return wantNotice{}, false
		}
		n.Body, n.Quiet = f.Done, true
		return n, true
	}
	return wantNotice{}, false
}

// readHeardWith reads, with the row of id, the rest of what its hearers'
// slots show — a heard slot is read as one (its notification pressed or
// swept away).
func readHeardWith(id, by string) []string { return readHeardWithBy(id, rowReader{How: by}) }

// readHeardWithBy is readHeardWith keeping who read it (rowReader); a row
// that is no one's heard is kept read by them alone.
func readHeardWithBy(id string, reader rowReader) []string {
	var hearers map[string]bool
	noticeStore().eachRow(func(e *NotificationEntry) bool {
		if e.ID == id && e.Notice != nil && e.Notice.Character == "" && len(e.Notice.Hearers) > 0 {
			hearers = map[string]bool{}
			for _, h := range e.Notice.Hearers {
				hearers[h] = true
			}
			return false
		}
		return true
	})
	if hearers == nil {
		if reader.Device != "" || reader.Character != "" {
			_ = noticeStore().NoteReadsBy([]string{id}, reader)
		}
		return nil
	}
	var ids []string
	noticeStore().eachRow(func(e *NotificationEntry) bool {
		if e.ID == id || e.Notice == nil || e.Notice.Character != "" || !unread(e) {
			return true
		}
		for _, h := range e.Notice.Hearers {
			if hearers[h] {
				ids = append(ids, e.ID)
				break
			}
		}
		return true
	})
	// With it, in one write: the slot goes once, not row by row.
	_ = noticeStore().NoteReadsBy(append(ids, id), reader)
	return ids
}

// postAskAnswer handles POST /api/v1/asks/answer {"id": ask, "choice": label}:
// a question answered from a notification — as if said in the chat.
// → {said}: what the robot says to it (the next question, or what was done).
func (s *Server) postAskAnswer(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ID        string `json:"id"`
		Choice    string `json:"choice"`
		Device    string `json:"device"`
		Character string `json:"character"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.ID == "" || body.Choice == "" {
		s.JSONError(w, r, http.StatusBadRequest, `want {"id": ask, "choice": label}`, "")
		return
	}
	a := s.currentAsk()
	if a == nil || a.ID != body.ID {
		s.JSONError(w, r, http.StatusConflict, "not the question asked now", body.ID)
		return
	}
	said, ok := s.askReply(body.Choice)
	if !ok {
		s.JSONError(w, r, http.StatusBadRequest, "not an answer to it", body.Choice)
		return
	}
	if body.Device != "" || body.Character != "" {
		_ = s.notifications.NoteReadsBy([]string{body.ID}, rowReader{How: "answered", Device: body.Device, Character: body.Character})
	}
	s.JSONResponse(w, http.StatusOK, map[string]any{"said": said})
}
