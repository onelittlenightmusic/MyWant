package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"go.opentelemetry.io/otel/attribute"
	"math"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	mywant "mywant/engine/core"

	ws "github.com/onelittlenightmusic/want-spec"

	"github.com/gorilla/mux"
)

// Wants hearing each other (core/want_hear.go): a want's murmur reaches the
// wants that listen for it — spec.hear names its type and timings, and how
// many of the nearest wants of that type on the board it hears (default 1),
// so a want hears what is said near it. Each hearer is handed the murmur and
// woken; it answers in its Progress (SayInReply) or, if its type answers
// nothing, by its voice script told it heard. Every hearing is told to the
// pages as an event (converse), for the board to draw the two talking.

// hearAnswerWait is how long a hearer may take to run before its voice answers
// for it.
const hearAnswerWait = 60 * time.Second

// converseEvent is the event stream's name for a want heard by another.
const converseEvent = "converse"

// wantConverse is one hearing: who said it, who heard, which murmur.
type wantConverse struct {
	From     string `json:"from"`
	To       string `json:"to"`
	MurmurID string `json:"murmurId"`
	At       string `json:"at,omitempty"` // RFC3339
}

// hearMurmur hands a murmur just said to every want that hears it, and wakes
// each. Its hearers are subscribed to its type (core: subscribeHearing, from
// spec.hear), so it is published, not searched for: each is asked here
// (hearOne) whether it hears this one.
func (s *Server) hearMurmur(src *mywant.Want, murmurID, text string, out mywant.ResultHistoryEntry, labels map[string]string) {
	if src == nil || murmurID == "" || s.globalBuilder == nil {
		return
	}
	keepMurmur(timingMurmur(src, murmurID, text, out, labels))
	// Heard by the characters that hear its type wherever it is (their
	// spec.hear, range any).
	go s.hearFar(src, text, out.Timings)
	mywant.PublishWantOutput(src.Metadata.Name, src.Metadata.Type, &murmurHearing{
		s: s, src: src, murmurID: murmurID, text: text, out: out, labels: labels,
	})
}

// murmurHearing is one murmur as its hearers are handed it.
type murmurHearing struct {
	s        *Server
	src      *mywant.Want
	murmurID string
	text     string
	out      mywant.ResultHistoryEntry
	labels   map[string]string

	once  sync.Once
	board []*mywant.Want // the wants on the board, for who is nearest — read once a murmur, and only when a hearer asks
}

func (h *murmurHearing) wants() []*mywant.Want {
	h.once.Do(func() { h.board = h.s.globalBuilder.GetWants() })
	return h.board
}

// hearOne is one want hearing a murmur of a type it listens for (core:
// OnHearing): heard if one of its entries for the type listens at the
// murmur's timings and the speaker is among the nearest of the type to it —
// then handed over and woken, once, however many entries match.
func hearOne(w *mywant.Want, entries []mywant.HearSpec, ev *mywant.WantOutputEvent) {
	h, ok := ev.Data.(*murmurHearing)
	if !ok || h.src == nil || w.Metadata.ID == h.src.Metadata.ID {
		return
	}
	s, src, out := h.s, h.src, h.out
	srcType := src.Metadata.Type
	for _, e := range entries {
		if !hearsAt(e.Timings, out.Timings) {
			continue
		}
		if !amongNearest(src, w, h.wants(), srcType, e.Nearest) {
			continue
		}
		m := mywant.HeardMurmur{
			MurmurID: h.murmurID, FromID: src.Metadata.ID, FromName: src.Metadata.Name, FromType: srcType,
			Timings: out.Timings, Text: h.text, Result: out.Result, Fields: out.Fields, Labels: h.labels, At: time.Now(),
			Change: out.Change, Advice: out.Advice,
		}
		if w.Metadata.Type == characterChatWantType {
			s.hearInMouth(w, src, h.text)
		} else {
			mywant.DeliverHeard(w.Metadata.ID, m)
			go s.answerHeard(w.Metadata.ID, m)
		}
		murmurHeard(h.murmurID, ws.MurmurHearing{WantID: w.Metadata.ID, WantName: w.Metadata.Name, At: time.Now().Format(time.RFC3339)})
		c := wantConverse{From: src.Metadata.ID, To: w.Metadata.ID, MurmurID: h.murmurID, At: time.Now().Format(time.RFC3339)}
		noteConverse(c)
		broadcastSSE(converseEvent, c)
		return // heard once, however many of its entries match
	}
}

// hearInMouth: a character's mouth (their chat want) hearing a want — its
// spec.hear naming the want's type, as any want's does (the older way; a
// character's own spec.hear, range any, is hearFar's).
func (s *Server) hearInMouth(mouth, src *mywant.Want, text string) {
	// Heard as a character hears anything (hearSaid): remembered, and
	// answered only when the want has something to do for the person now
	// (heard_answer.go) — not put to their mind as though it were asked
	// (2027-01-01: what is asked comes to them by name, a murmur to them).
	if character := mouth.GetStringParam("character_id", ""); character != "" {
		s.hearSaidFrom(character, src, text, mywant.GetCurrent(src, "last_murmur_at", ""), mywant.GetCurrent(src, "mood", ""), nil, true)
	}
}

// hearsAt says whether a murmur at `at` (its timings) is one a hear entry
// listens for: any of its timings, or — none named — any murmur. The standard
// "answer" alone counts only when named.
func hearsAt(listen, at []string) bool {
	if len(listen) == 0 {
		return true
	}
	for _, l := range listen {
		for _, t := range at {
			if l == t {
				return true
			}
		}
	}
	return false
}

// How far a want hears is the neighborhood's radius (neighborhood.go,
// hearingCells — config near_cells): a want of the type it hears further off
// is not heard, however near it is compared to the others. The board warns
// when a move takes the one it hears out of reach (GUI hearingNearest, the
// same radius). It was 10 cells of its own until 2027-01-01.

// amongNearest says whether src is one of the n wants of its type nearest to
// the hearer on the board (by their cells), within the neighborhood (hearingCells). A want
// with no cell is as far as can be.
func amongNearest(src, hearer *mywant.Want, wants []*mywant.Want, typ string, n int) bool {
	if n <= 0 {
		n = 1
	}
	hx, hy, ok := canvasCell(hearer)
	if !ok {
		return true // nowhere on the board: it hears every one
	}
	type far struct {
		id string
		d  float64
	}
	var all []far
	for _, w := range wants {
		if w.Metadata.Type != typ || w.Metadata.ID == hearer.Metadata.ID {
			continue
		}
		d := math.Inf(1)
		if x, y, ok := canvasCell(w); ok {
			d = cellDistance(x, y, hx, hy)
		}
		if d > hearingCells {
			continue // out of earshot
		}
		all = append(all, far{w.Metadata.ID, d})
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].d < all[j].d })
	for i := 0; i < len(all) && i < n; i++ {
		if all[i].id == src.Metadata.ID {
			return true
		}
	}
	return false
}

// canvasCell is a want's cell on the board, if it has one.
func canvasCell(w *mywant.Want) (float64, float64, bool) {
	labels := w.GetAnnotations()
	x, errX := strconv.ParseFloat(labels["mywant.io/canvas-x"], 64)
	y, errY := strconv.ParseFloat(labels["mywant.io/canvas-y"], 64)
	return x, y, errX == nil && errY == nil
}

// answerHeard wakes the hearer, waits for it to run, and — when it said
// nothing in answer to the murmur itself — answers by its voice. What it
// heard is then let go.
func (s *Server) answerHeard(id string, m mywant.HeardMurmur) {
	defer mywant.TakeHeard(id)
	// In the murmur's trace: who heard it, and what came of it.
	if mywant.TracingOn() {
		_, sp := mywant.Span(mywant.ContextOf(noticeStore().RowTrace(m.MurmurID)), "murmur.heard",
			mywant.Ref{Kind: mywant.ActorWant, ID: id}, mywant.Ref{Kind: "murmur", ID: m.MurmurID},
			attribute.String(mywant.AttrWantID, id), attribute.String("heard.from", m.FromID))
		defer sp.End()
	}
	w := s.findWantByIDInAll(id)
	if w == nil {
		return
	}
	// An effect with no hearer of its own goes off at what it heard: an
	// effect does one thing, and that is what hearing asks of it.
	if mywant.IsEffectWant(w) && !mywant.HasHearer(w.Metadata.Type, s.sideScript(mywant.SideScriptHear, w.Metadata.Type)) {
		mywant.TriggerWant(w, map[string]any{"action": "trigger"})
		return
	}
	// A type that answers by its hearer (want_hearer.go) is answered for at
	// once: nothing to wake (the robot, mid-conversation, is not restarted).
	// Else it is woken, for its Progress to read what it heard.
	if !mywant.HasHearer(w.Metadata.Type, s.sideScript(mywant.SideScriptHear, w.Metadata.Type)) {
		if err := s.globalBuilder.RestartWant(id); err != nil {
			return
		}
		s.robotWaitSettled(id, hearAnswerWait)
		if w = s.findWantByIDInAll(id); w == nil {
			return
		}
	}
	if replied, _ := w.GetStateString(mywant.SayReplyToState, ""); replied == m.MurmurID {
		// Its Progress answered it: kept as its murmur all the same.
		said, _ := w.GetStateString("say", "")
		s.noteReply(w, m, said)
		return
	}
	// Its type's hearer (want_hearer.go): a line, and what it proposes — asked
	// of the person, not done.
	if script := s.sideScript(mywant.SideScriptHear, w.Metadata.Type); mywant.HasHearer(w.Metadata.Type, script) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		out := mywant.HearOn(ctx, w, m, script)
		cancel()
		if out.Say != "" {
			s.sayInReply(w, m, out.Say)
		}
		// What it does at once, unasked: only to itself (a fireworks
		// effect's trigger).
		for _, a := range out.Do {
			s.actOn(w, a)
		}
		if len(out.Proposals) > 0 {
			// Asked together, by the robot (asks.go).
			topic := out.Topic
			if topic == "" && m.FromName != "" {
				topic = "「" + m.FromName + "」から聞いたこと"
			}
			s.askPersonHeard(w, topic, out.Proposals, &m)
		}
		if out.Say != "" || len(out.Proposals) > 0 || len(out.Do) > 0 {
			return
		}
	}
	if line := s.heardVoice(w, m); line != "" {
		s.sayInReply(w, m, line)
	}
}

// sayInReply says the hearer's answer to a murmur, and keeps it.
func (s *Server) sayInReply(w *mywant.Want, m mywant.HeardMurmur, line string) {
	w.StoreState(mywant.SayReplyToState, m.MurmurID)
	w.StoreState("say", line)
	s.noteReply(w, m, line)
}

// sideScript is a type's side script of a kind (want_side_scripts.go), or "".
func (s *Server) sideScript(kind, wantType string) string {
	if s.wantTypeLoader == nil {
		return ""
	}
	return s.wantTypeLoader.GetSideScript(kind, wantType)
}

// noteReply keeps an answer to a murmur as a murmur of the hearer's own, its
// labels saying why: it heard (reason), whose murmur (reply_to, from_want_id).
// Not handed on to the wants that hear the hearer: a conversation is the two.
func (s *Server) noteReply(w *mywant.Want, m mywant.HeardMurmur, line string) {
	if line == "" {
		return
	}
	// Said on the board, an answer to the one heard (a Murmur of its own).
	reply := keepMurmur(ws.Murmur{
		Metadata: ws.MurmurMetadata{Labels: map[string]string{ws.MurmurLabelReason: ws.MurmurReasonHeard}},
		Spec:     ws.MurmurSpec{From: wantParty(w), Text: line, ReplyTo: m.MurmurID},
	})
	murmurAnswered(m.MurmurID, w.Metadata.ID, reply.Metadata.ID)
	if s.notifications == nil {
		return
	}
	_ = s.notifications.Record(NotificationEntry{
		ID:         "notif-" + time.Now().UTC().Format("20060102T150405.000000000"),
		Message:    line,
		Kind:       "alert",
		TargetType: "want",
		TargetID:   w.Metadata.ID,
		Labels: map[string]string{
			"reason": "heard", "reply_to": m.MurmurID, "from_want_id": m.FromID,
		},
	})
}

// heardVoice is the hearer's answer by its type's voice script, told it heard
// — or, with no voice of its own, a plain word that it did.
func (s *Server) heardVoice(w *mywant.Want, m mywant.HeardMurmur) string {
	script := ""
	if s.wantTypeLoader != nil {
		script = s.wantTypeLoader.GetVoiceScript(w.GetMetadata().Type)
	}
	if script != "" {
		ev := mywant.VoiceEvent{Kind: mywant.VoiceEventHeard, Heard: &m}
		if line := mywant.WantNewsVoice(context.Background(), w, script, ev); line.Say != "" {
			return line.Say
		}
		return ""
	}
	return fmt.Sprintf("「%s」の話、聞いたよ", m.FromName)
}

// murmurLabels is what a murmur is about in set words (core MurmurLabelTime,
// MurmurLabelPlace): its voice's, else read off the want — the time a field of
// its type marked a date holds (in its answer, else its state), the place its
// first place parameter names. Nothing found, no label.
func (s *Server) murmurLabels(w *mywant.Want, out mywant.ResultHistoryEntry, voiced map[string]string) map[string]string {
	labels := map[string]string{}
	def := w.WantTypeDefinition
	if def != nil {
		for _, sd := range def.State {
			if sd.SubType != "date" && sd.SubType != "datetime" {
				continue
			}
			v, ok := out.Fields[sd.Name]
			if !ok {
				v, _ = w.GetStateString(sd.Name, "")
			}
			if at, ok := parseWhen(v); ok {
				labels[mywant.MurmurLabelTime] = at.Format(time.RFC3339)
				break
			}
		}
		for _, pk := range placeParams(def) {
			if v, _ := w.Spec.Params[pk[0]].(string); strings.TrimSpace(v) != "" {
				labels[mywant.MurmurLabelPlace] = strings.TrimSpace(v)
				break
			}
		}
	}
	for k, v := range voiced {
		labels[k] = v
	}
	if len(labels) == 0 {
		return nil
	}
	return labels
}

// whenRe finds a date and time written in a value: 2026-11-22T10:00(+09:00),
// 2026-11-22 10:00.
var whenRe = regexp.MustCompile(`\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}(?::\d{2})?(?:Z|[+-]\d{2}:\d{2})?`)

// parseWhen reads a time out of a value, in local time when it names no zone.
func parseWhen(v any) (time.Time, bool) {
	str, _ := v.(string)
	m := whenRe.FindString(str)
	if m == "" {
		return time.Time{}, false
	}
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04", "2006-01-02 15:04", "2006-01-02T15:04:05", "2006-01-02 15:04:05"} {
		if t, err := time.ParseInLocation(layout, m, time.Local); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// interpretHeard finds what an ask means in a murmur that carries no label for
// it (core HearInterpret): its candidates — the times written in it, or the
// places (its own named values, the hearer's place parameters) — read by Laya
// with the murmur's words, else the first of them.
func (s *Server) interpretHeard(hearer *mywant.Want, m mywant.HeardMurmur, ask string) (mywant.HeardChoice, bool) {
	cands := heardCandidates(hearer, m, ask)
	if len(cands) == 0 {
		return mywant.HeardChoice{}, false
	}
	// Asked through the same queue as every decision Laya makes (decideMany:
	// whichever worker is free takes it); no worker, the first candidate.
	if len(cands) > 1 {
		criteria := map[string]string{}
		for _, c := range cands {
			criteria[c] = c
		}
		what := map[string]string{mywant.HearWhen: "この知らせが話している時刻はどれか", mywant.HearWhere: "この知らせが話している場所はどれか"}[ask]
		if what == "" {
			what = "この知らせの「" + ask + "」はどれか"
		}
		text := fmt.Sprintf("出来事: 「%s」が知らせた。%s", m.FromName, m.Text)
		if a, _, err := (&robotDecider{}).decide(text, map[string]decisionQuestion{ask: {Type: "choice", Instructions: what, Criteria: criteria}}); err == nil {
			if ans, ok := a[ask]; ok && ans.Choice != "" {
				return mywant.HeardChoice{Choice: ans.Choice, Probabilities: ans.Probabilities}, true
			}
		}
	}
	return mywant.HeardChoice{Choice: cands[0], Probabilities: map[string]float64{cands[0]: 1}}, true
}

// heardCandidates are the values an ask could mean in a murmur, likeliest
// first: for when, every time written in its answer, fields and words; for
// where, the values of its answer's place-like keys, then the hearer's own
// place parameters.
func heardCandidates(hearer *mywant.Want, m mywant.HeardMurmur, ask string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(v string) {
		if v = strings.TrimSpace(v); v != "" && !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	var walk func(v any, key string)
	switch ask {
	case mywant.HearWhen:
		walk = func(v any, _ string) {
			switch x := v.(type) {
			case string:
				if at, ok := parseWhen(x); ok {
					add(at.Format(time.RFC3339))
				}
			case map[string]any:
				for _, y := range x {
					walk(y, "")
				}
			case []any:
				for _, y := range x {
					walk(y, "")
				}
			}
		}
	case mywant.HearWhere:
		walk = func(v any, key string) {
			switch x := v.(type) {
			case string:
				if placeKey.MatchString(key) {
					add(x)
				}
			case map[string]any:
				for k, y := range x {
					walk(y, k)
				}
			case []any:
				for _, y := range x {
					walk(y, key)
				}
			}
		}
	default:
		return nil
	}
	walk(m.Result, "")
	for k, v := range m.Fields {
		walk(v, k)
	}
	if ask == mywant.HearWhen {
		walk(m.Text, "")
	}
	if ask == mywant.HearWhere && hearer != nil {
		for _, pk := range placeParams(hearer.WantTypeDefinition) {
			if v, _ := hearer.Spec.Params[pk[0]].(string); v != "" {
				add(v)
			}
		}
	}
	return out
}

// placeKey is a key whose value is a place.
var placeKey = regexp.MustCompile(`(?i)^(place|location|store|station|city|at|to|from|where|venue|area|shop)$|_(place|location|store|station|city)$`)

// hearWant handles POST /api/v1/wants/{id}/hear — body {asks: ["when",
// "where"]}: what the want heard, each murmur with what the asks mean in it
// (core Interpret: its labels first, else Laya). A plugin script's
// current().hear(*asks).
func (s *Server) hearWant(w http.ResponseWriter, r *http.Request) {
	id := mux.Vars(r)["id"]
	var body struct {
		Asks []string `json:"asks"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	want, _, found := s.globalBuilder.FindWantByID(id)
	if !found {
		s.JSONError(w, r, http.StatusNotFound, "want not found", id)
		return
	}
	heard := want.Hear(body.Asks...)
	if heard == nil {
		heard = []mywant.HeardMurmur{}
	}
	s.JSONResponse(w, http.StatusOK, map[string]any{"heard": heard})
}

// actOn does what a hearer does at once to itself.
func (s *Server) actOn(w *mywant.Want, a mywant.Act) {
	switch a.Action {
	case mywant.ActWebhook:
		// Triggered as its webhook would (core TriggerWant) — not restarted,
		// which would put the payload back to nothing — its effect, if it is
		// one, seen over it on every board.
		mywant.TriggerWant(w, a.Payload)
	case mywant.ActAppendText:
		// Written into what it keeps (a note's content), and kept.
		field, _ := a.Payload["field"].(string)
		text, _ := a.Payload["text"].(string)
		if mywant.AppendText(w, field, text) && s.globalBuilder != nil {
			s.globalBuilder.TriggerSave()
		}
	case mywant.ActAppendItem:
		// Put on the list it keeps (a checklist's items), and kept.
		field, _ := a.Payload["field"].(string)
		if mywant.AppendItem(w, field, a.Payload["value"]) && s.globalBuilder != nil {
			s.globalBuilder.TriggerSave()
		}
	}
}

// carryOut does a proposal the person said yes to, for the hearer that made it.
func (s *Server) carryOut(hearer *mywant.Want, p mywant.Proposal, links ...*[]rowLink) error {
	did := func(rel, id string) {
		for _, l := range links {
			*l = append(*l, rowLink{Rel: rel, Kind: mywant.ActorWant, ID: id})
		}
	}
	switch p.Action {
	case mywant.ProposeAppend:
		did(relChanged, hearer.Metadata.ID)
		return mywant.AppendTo(hearer, p)
	case mywant.ProposeCreateWant:
		name := p.Want.Name
		if name == "" {
			name = p.Want.Type
		}
		want := map[string]any{
			"metadata": map[string]any{
				"name": freeWantName(s.globalBuilder.GetWants(), name),
				"type": p.Want.Type,
				"labels": map[string]string{
					mywant.MadeByLabel: hearer.Metadata.ID,
					mywant.AboutLabel:  p.About,
				},
				"annotations": map[string]string{"mywant.io/canvas-near": "cursor"},
			},
			"spec": map[string]any{"params": p.Want.Params},
		}
		var made struct {
			ID  string   `json:"id"`
			IDs []string `json:"want_ids"`
		}
		if err := s.backend("POST", "/api/v1/wants", want, &made); err != nil {
			return err
		}
		for _, id := range append(made.IDs, made.ID) {
			if id != "" {
				did(relMade, id)
			}
		}
		return nil
	case mywant.ProposeDeleteWants:
		var ids []string
		for _, w := range s.globalBuilder.GetWants() {
			l := w.GetLabels()
			if l[mywant.MadeByLabel] == hearer.Metadata.ID && l[mywant.AboutLabel] == p.About {
				w.SetStatus(mywant.WantStatusDeleting)
				ids = append(ids, w.Metadata.ID)
			}
		}
		if len(ids) == 0 {
			return fmt.Errorf("消すものが見つかりませんでした")
		}
		s.globalBuilder.DeleteWantsAsyncWithTracking(ids)
		for _, id := range ids {
			boardWantsChanged(id)
			did(relChanged, id)
		}
		return nil
	case mywant.ProposePostWebhook:
		url := ""
		if v, ok := hearer.Spec.Params[p.URLParam].(string); ok {
			url = strings.TrimSpace(v)
		}
		if url == "" {
			return fmt.Errorf("送り先（%s）が設定されていません", p.URLParam)
		}
		body, err := json.Marshal(p.Body)
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return err
		}
		resp.Body.Close()
		if resp.StatusCode >= 300 {
			return fmt.Errorf("送り先が %d を返しました", resp.StatusCode)
		}
		return nil
	case mywant.ProposeSetParam:
		// The param set through PATCH, as the GUI sets it — which runs the
		// want again with it.
		did(relChanged, hearer.Metadata.ID)
		patch := map[string]any{"spec": map[string]any{"params": map[string]any{p.Field: p.Value}}}
		if err := s.backend("PATCH", "/api/v1/wants/"+hearer.Metadata.ID, patch, nil); err != nil {
			return err
		}
		return s.globalBuilder.RestartWant(hearer.Metadata.ID)
	case mywant.ProposeRestart:
		did(relChanged, hearer.Metadata.ID)
		return s.globalBuilder.RestartWant(hearer.Metadata.ID)
	}
	return fmt.Errorf("できない提案です: %s", p.Action)
}

// freeWantName is name, or name-2, -3… when a want on the board has it.
func freeWantName(wants []*mywant.Want, name string) string {
	taken := map[string]bool{}
	for _, w := range wants {
		taken[w.Metadata.Name] = true
	}
	if !taken[name] {
		return name
	}
	for i := 2; ; i++ {
		if n := fmt.Sprintf("%s-%d", name, i); !taken[n] {
			return n
		}
	}
}
