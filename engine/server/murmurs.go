package server

// murmurs.go — the murmurs said on the board, each a want-spec Murmur.
//
// A murmur is said by a want at one of its timings (handlers_want_output.go
// → hearMurmur), by a want answering one it heard (sayInReply), or from off
// the board to a want (POST /murmurs, and hear-outside as it was). Each is
// kept here as it was said, and what became of it — the wants that heard it,
// their answers — is added to its status. A notice is not a murmur: it is
// told to the person, and kept in the notifications log.
//
//	GET  /api/v1/murmurs[?from=&to=&type=&timing=&since=&limit=]  MurmurList, newest first
//	GET  /api/v1/murmurs?watch=true[&…]                           each new one as it is said (SSE: event murmur)
//	GET  /api/v1/murmurs/{id}                                     Murmur
//	POST /api/v1/murmurs                                          Murmur from Outside → Murmur, as kept
//	GET  /api/v1/wants/{id}/murmurs?as=speaker|hearer             MurmurList
//	POST /api/v1/wants/{id}/reading-prompt                        ReadingPromptRequest → ReadingPrompt
//
// Every answer comes as YAML with ?format=yaml (or Accept: application/yaml).
// Kept in ~/.mywant/murmurs.json, the newest maxMurmurs.

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/mux"
	ws "github.com/onelittlenightmusic/want-spec"

	mywant "mywant/engine/core"
	types "mywant/engine/types"
)

// maxMurmurs is how many murmurs are kept; the oldest go first.
// Kept: the board's murmurs and every want's chat, inquiries and answers.
const maxMurmurs = 5000

// murmurEvent is the event stream's name for a murmur said.
const murmurEvent = "murmur"

var (
	murmursMu     sync.Mutex
	murmurs       []ws.Murmur // oldest first
	murmursLoaded bool
	murmurWatches = map[chan ws.Murmur]struct{}{}
)

func murmursFile() string { return initiativeHomeFile("murmurs.json") }

// murmurTable keeps them, a row each, in ~/.mywant/state.db (core
// memory_db.go): a murmur said, heard or answered writes its row, not the
// 3.7MB of them all as murmurs.json did. Nil when the database could not be
// opened: then murmurs.json, as before.
var murmurTable *mywant.KeptTable

func loadMurmursLocked() {
	if murmursLoaded {
		return
	}
	murmursLoaded = true
	t, err := mywant.Table("murmurs")
	if err != nil {
		log.Printf("[MURMURS] the database: %v — kept in murmurs.json", err)
		if b, err := os.ReadFile(murmursFile()); err == nil {
			_ = json.Unmarshal(b, &murmurs)
		}
		return
	}
	murmurTable = t
	if _, err := t.TakeIn(murmursFile(), func(b []byte) ([]mywant.KeptRow, error) {
		var list []json.RawMessage
		if err := json.Unmarshal(b, &list); err != nil {
			return nil, err
		}
		rows := make([]mywant.KeptRow, 0, len(list))
		for _, raw := range list {
			var m ws.Murmur
			if err := json.Unmarshal(raw, &m); err != nil {
				return nil, err
			}
			rows = append(rows, mywant.KeptRow{ID: m.Metadata.ID, Data: raw})
		}
		return rows, nil
	}); err != nil {
		log.Printf("[MURMURS] taking in murmurs.json: %v", err)
	}
	_ = t.Each(func(_ string, data []byte) error {
		var m ws.Murmur
		if json.Unmarshal(data, &m) == nil {
			murmurs = append(murmurs, m)
		}
		return nil
	})
}

// saveMurmursLocked keeps what changed — the murmurs given, said or added
// to — and lets the oldest beyond maxMurmurs go.
func saveMurmursLocked(changed ...ws.Murmur) {
	var gone []string
	if len(murmurs) > maxMurmurs {
		for _, m := range murmurs[:len(murmurs)-maxMurmurs] {
			gone = append(gone, m.Metadata.ID)
		}
		murmurs = append([]ws.Murmur(nil), murmurs[len(murmurs)-maxMurmurs:]...)
	}
	if murmurTable == nil {
		if b, err := json.Marshal(murmurs); err == nil {
			_ = os.WriteFile(murmursFile(), b, 0o644)
		}
		return
	}
	for _, m := range changed {
		if b, err := json.Marshal(m); err == nil {
			if err := murmurTable.Put(m.Metadata.ID, b); err != nil {
				log.Printf("[MURMURS] keeping %s: %v", m.Metadata.ID, err)
			}
		}
	}
	if len(gone) > 0 {
		_ = murmurTable.Delete(gone...)
	}
}

func init() {
	// A backup still carries murmurs.json, made from the table.
	mywant.RegisterBackupFile("murmurs.json", func(string) ([]byte, error) {
		t, err := mywant.Table("murmurs")
		if err != nil {
			return nil, err
		}
		return t.JSONList()
	})
}

// keepMurmur keeps a murmur just said — its id, time and kind given if it has
// none — and tells the pages and every watch of it. The murmur as kept.
func keepMurmur(m ws.Murmur) ws.Murmur {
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
	broadcastSSE(murmurEvent, m)
	return m
}

// murmurHeard adds a want that heard a murmur to its status.
func murmurHeard(id string, h ws.MurmurHearing) {
	updateMurmur(id, func(m *ws.Murmur) {
		for _, had := range m.Status.HeardBy {
			if had.WantID == h.WantID {
				return
			}
		}
		m.Status.HeardBy = append(m.Status.HeardBy, h)
	})
}

// murmurAnswered names the answer a want that heard a murmur said to it.
func murmurAnswered(id, wantID, replyID string) {
	updateMurmur(id, func(m *ws.Murmur) {
		for i := range m.Status.HeardBy {
			if m.Status.HeardBy[i].WantID == wantID {
				m.Status.HeardBy[i].ReplyID = replyID
				return
			}
		}
	})
}

func updateMurmur(id string, change func(*ws.Murmur)) {
	if id == "" {
		return
	}
	murmursMu.Lock()
	defer murmursMu.Unlock()
	loadMurmursLocked()
	for i := len(murmurs) - 1; i >= 0; i-- {
		if murmurs[i].Metadata.ID == id {
			if murmurs[i].Status == nil {
				murmurs[i].Status = &ws.MurmurStatus{}
			}
			change(&murmurs[i])
			saveMurmursLocked(murmurs[i])
			return
		}
	}
}

func tellWatchesLocked(m ws.Murmur) {
	for ch := range murmurWatches {
		select {
		case ch <- m:
		default: // a slow watcher misses it
		}
	}
}

// viaJSON copies src into dst through JSON (the same field names either side).
func viaJSON(src, dst any) {
	if b, err := json.Marshal(src); err == nil {
		_ = json.Unmarshal(b, dst)
	}
}

// wantParty is a want as a murmur's speaker or hearer.
func wantParty(w *mywant.Want) ws.MurmurParty {
	return ws.MurmurParty{Kind: ws.MurmurPartyWant, ID: w.Metadata.ID, Name: w.Metadata.Name, Type: w.Metadata.Type}
}

// timingMurmur is a want's answer said at its timings, as a Murmur.
func timingMurmur(src *mywant.Want, id, text string, out mywant.ResultHistoryEntry, labels map[string]string) ws.Murmur {
	m := ws.Murmur{
		Metadata: ws.MurmurMetadata{ID: id, Labels: map[string]string{}},
		Spec: ws.MurmurSpec{
			From: wantParty(src), Timings: out.Timings, Text: text, Fields: out.Fields,
		},
	}
	for k, v := range labels {
		m.Metadata.Labels[k] = v
	}
	if m.Metadata.Labels[ws.MurmurLabelReason] == "" {
		m.Metadata.Labels[ws.MurmurLabelReason] = ws.MurmurReasonTiming
	}
	if out.ID != "" {
		m.Spec.Output = &ws.MurmurOutputRef{WantID: src.Metadata.ID, ID: out.ID}
	}
	viaJSON(out.Change, &m.Spec.Change)
	viaJSON(out.Advice, &m.Spec.Advice)
	return m
}

// murmurFilter is what a list asks for.
type murmurFilter struct {
	from, to, typ, timing, hearer string
	since                         time.Time
}

func murmurFilterOf(r *http.Request) murmurFilter {
	q := r.URL.Query()
	f := murmurFilter{from: q.Get("from"), to: q.Get("to"), typ: q.Get("type"), timing: q.Get("timing")}
	if t, err := time.Parse(time.RFC3339, q.Get("since")); err == nil {
		f.since = t
	}
	return f
}

func (f murmurFilter) matches(m ws.Murmur) bool {
	is := func(p *ws.MurmurParty, v string) bool {
		return p != nil && (p.ID == v || p.Name == v || (v == ws.MurmurPartyOutside && p.Kind == ws.MurmurPartyOutside))
	}
	if f.from != "" && !is(&m.Spec.From, f.from) {
		return false
	}
	if f.to != "" && !is(m.Spec.To, f.to) {
		return false
	}
	if f.typ != "" && m.Spec.From.Type != f.typ && !(f.typ == mywant.HearOutside && m.Spec.From.Kind == ws.MurmurPartyOutside) {
		return false
	}
	if f.timing != "" {
		found := false
		for _, t := range m.Spec.Timings {
			found = found || t == f.timing
		}
		if !found {
			return false
		}
	}
	if f.hearer != "" {
		heard := m.Spec.To != nil && m.Spec.To.ID == f.hearer
		if m.Status != nil {
			for _, h := range m.Status.HeardBy {
				heard = heard || h.WantID == f.hearer
			}
		}
		if !heard {
			return false
		}
	}
	if !f.since.IsZero() {
		if at, err := time.Parse(time.RFC3339, m.Metadata.At); err != nil || at.Before(f.since) {
			return false
		}
	}
	return true
}

// murmursMatching are the kept murmurs a filter asks for, newest first.
func murmursMatching(f murmurFilter, limit int) []ws.Murmur {
	murmursMu.Lock()
	defer murmursMu.Unlock()
	loadMurmursLocked()
	out := []ws.Murmur{}
	for i := len(murmurs) - 1; i >= 0 && (limit <= 0 || len(out) < limit); i-- {
		if f.matches(murmurs[i]) {
			out = append(out, murmurs[i])
		}
	}
	return out
}

func limitOf(r *http.Request, def int) int {
	if n, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && n > 0 {
		return n
	}
	return def
}

func (s *Server) writeMurmurList(w http.ResponseWriter, r *http.Request, items []ws.Murmur) {
	s.writeDocument(w, r, http.StatusOK, ws.MurmurList{
		APIVersion: ws.ResourceAPIVersion, Kind: ws.ListKind(ws.MurmurKind), Items: items,
	})
}

// listMurmurs handles GET /api/v1/murmurs: the murmurs said, newest first —
// ?from= (a speaker's id or name, or Outside), ?to=, ?type= (the speaker's
// type; any-outside for what came from outside), ?timing=, ?since=
// (RFC3339), ?limit= (100). ?watch=true streams each new one instead (SSE,
// event murmur).
func (s *Server) listMurmurs(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		s.handleOptions(w, r)
		return
	}
	f := murmurFilterOf(r)
	if r.URL.Query().Get("watch") == "true" {
		s.watchMurmurs(w, r, f)
		return
	}
	s.writeMurmurList(w, r, murmursMatching(f, limitOf(r, 100)))
}

// watchMurmurs streams each murmur said from now on that the filter asks for.
func (s *Server) watchMurmurs(w http.ResponseWriter, r *http.Request, f murmurFilter) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		s.JSONError(w, r, http.StatusInternalServerError, "streaming unsupported", "")
		return
	}
	ch := make(chan ws.Murmur, 16)
	murmursMu.Lock()
	murmurWatches[ch] = struct{}{}
	murmursMu.Unlock()
	defer func() {
		murmursMu.Lock()
		delete(murmurWatches, ch)
		murmursMu.Unlock()
	}()
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()
	keepAlive := time.NewTicker(25 * time.Second)
	defer keepAlive.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-keepAlive.C:
			_, _ = io.WriteString(w, ": keep-alive\n\n")
			flusher.Flush()
		case m := <-ch:
			if !f.matches(m) {
				continue
			}
			b, _ := json.Marshal(m)
			_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", murmurEvent, b)
			flusher.Flush()
		}
	}
}

// getMurmur handles GET /api/v1/murmurs/{id}.
func (s *Server) getMurmur(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		s.handleOptions(w, r)
		return
	}
	id := mux.Vars(r)["id"]
	murmursMu.Lock()
	loadMurmursLocked()
	var found *ws.Murmur
	for i := len(murmurs) - 1; i >= 0; i-- {
		if murmurs[i].Metadata.ID == id {
			m := murmurs[i]
			found = &m
			break
		}
	}
	murmursMu.Unlock()
	if found == nil {
		s.JSONError(w, r, http.StatusNotFound, "murmur not found", id)
		return
	}
	s.writeDocument(w, r, http.StatusOK, found)
}

// listWantMurmurs handles GET /api/v1/wants/{id}/murmurs?as=speaker|hearer:
// what the want said, what it heard, or (neither asked) both.
func (s *Server) listWantMurmurs(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		s.handleOptions(w, r)
		return
	}
	id := mux.Vars(r)["id"]
	f := murmurFilterOf(r)
	limit := limitOf(r, 100)
	switch r.URL.Query().Get("as") {
	case "speaker":
		f.from = id
		s.writeMurmurList(w, r, murmursMatching(f, limit))
	case "hearer":
		f.hearer = id
		s.writeMurmurList(w, r, murmursMatching(f, limit))
	default:
		said, heard := f, f
		said.from, heard.hearer = id, id
		murmursMu.Lock()
		loadMurmursLocked()
		out := []ws.Murmur{}
		for i := len(murmurs) - 1; i >= 0 && len(out) < limit; i-- {
			if said.matches(murmurs[i]) || heard.matches(murmurs[i]) {
				out = append(out, murmurs[i])
			}
		}
		murmursMu.Unlock()
		s.writeMurmurList(w, r, out)
	}
}

// postMurmur handles POST /api/v1/murmurs: a Murmur (JSON or YAML) said from
// off the board — from Outside, named by where it came from — to a want that
// hears it (spec.hear any-outside, at its timings), or with no to, to every
// want that does. Only Outside may be its speaker: a want says its own.
func (s *Server) postMurmur(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		s.handleOptions(w, r)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 256<<10))
	if err != nil {
		s.JSONError(w, r, http.StatusBadRequest, "invalid body", err.Error())
		return
	}
	var m ws.Murmur
	if err := unmarshalDoc(body, &m); err != nil {
		s.JSONError(w, r, http.StatusBadRequest, "invalid murmur", err.Error())
		return
	}
	if !s.checkKind(w, r, m.APIVersion, m.Kind, ws.MurmurKind) {
		return
	}
	kept, code, why := s.sayFromOutside(m)
	if code != 0 {
		s.JSONError(w, r, code, why, "")
		return
	}
	s.writeDocument(w, r, http.StatusCreated, kept)
}

// sayFromOutside keeps a murmur from off the board and has the wants it is to
// hear it. The murmur as kept; else a status code and why.
func (s *Server) sayFromOutside(m ws.Murmur) (ws.Murmur, int, string) {
	if m.Spec.From.Kind == "" {
		m.Spec.From.Kind = ws.MurmurPartyOutside
	}
	if m.Spec.From.Kind != ws.MurmurPartyOutside {
		return m, http.StatusBadRequest, "a murmur sent from outside is from Outside (spec.from.kind)"
	}
	m.Metadata.ID, m.Metadata.At, m.Status = "", "", nil
	m.Spec.Text, m.Spec.URL = strings.TrimSpace(m.Spec.Text), strings.TrimSpace(m.Spec.URL)
	if rd := m.Spec.Reading; rd != nil && len(rd.Lines) == 0 && len(rd.Meta) == 0 {
		m.Spec.Reading = nil
	}
	if m.Spec.Text == "" && m.Spec.URL == "" && m.Spec.Reading == nil {
		return m, http.StatusBadRequest, "nothing to hear: text, url or reading is required"
	}
	if len(m.Spec.Timings) == 0 {
		m.Spec.Timings = outsideTimings(m.Spec)
	}
	var hearers []*mywant.Want
	if m.Spec.To != nil && m.Spec.To.Kind == ws.MurmurPartyCharacter {
		// Said to a character: put in their mouth (their chat want), which
		// holds what is said to them — and, a mind's, answers it.
		c, ok := mywant.GetCharacter(m.Spec.To.ID)
		if !ok {
			return m, http.StatusNotFound, "character not found: " + m.Spec.To.ID
		}
		mouth := s.findWantByIDOrName(characterChatWantName(c.ID))
		if c.ID == robotCharacterID {
			mouth = s.findWantByIDOrName(robotWantName)
		}
		if mouth == nil {
			return m, http.StatusConflict, "this character has no mouth yet: " + c.ID
		}
		text := m.Spec.Text
		if m.Spec.URL != "" {
			text = strings.TrimSpace(text + "\n" + m.Spec.URL)
		}
		sender := m.Spec.From.Name
		if sender == "" {
			sender = "outside"
		}
		storeWebhookMessage(mouth, webhookMessage{Sender: sender, Text: text, Timestamp: time.Now().Format(time.RFC3339)}, ccStateCfg)
		m.Spec.To = &ws.MurmurParty{Kind: ws.MurmurPartyCharacter, ID: c.ID, Name: c.Name}
	} else if m.Spec.To != nil && m.Spec.To.ID != "" {
		want := s.findWantByIDInAll(m.Spec.To.ID)
		if want == nil {
			return m, http.StatusNotFound, "want not found: " + m.Spec.To.ID
		}
		if !mywant.HearsOutside(want) {
			return m, http.StatusConflict, fmt.Sprintf("this want does not hear from outside: add {type: %s} to its spec.hear", mywant.HearOutside)
		}
		if !mywant.HearsOutsideAt(want, m.Spec.Timings) {
			return m, http.StatusConflict, "this want does not hear from outside at " + strings.Join(m.Spec.Timings, ", ")
		}
		m.Spec.To = &ws.MurmurParty{Kind: ws.MurmurPartyWant, ID: want.Metadata.ID, Name: want.Metadata.Name, Type: want.Metadata.Type}
		hearers = []*mywant.Want{want}
	} else if s.globalBuilder != nil {
		m.Spec.To = nil
		for _, want := range s.globalBuilder.GetWants() {
			if mywant.HearsOutsideAt(want, m.Spec.Timings) {
				hearers = append(hearers, want)
			}
		}
	}
	// What the phone's model read, checked by the words — for the want it was
	// said to (one alone: the fields are its type's).
	if rd := m.Spec.Reading; rd != nil {
		if rd.Answer != "" && len(hearers) == 1 {
			if spec := readingSpecOf(hearers[0], rd.From); len(spec.Fields) > 0 {
				rd.Fields = types.ParsePhotoFieldsAnswer(rd.Answer, spec.Fields, rd.Lines)
			}
		}
		rd.Answer = ""
		if m.Spec.Text == "" {
			m.Spec.Text = readingText(rd)
		}
	}
	if m.Metadata.Labels == nil {
		m.Metadata.Labels = map[string]string{}
	}
	m.Metadata.Labels[ws.MurmurLabelReason] = ws.MurmurReasonOutside
	if rd := m.Spec.Reading; rd != nil {
		if t := rd.Meta[ws.ReadingMetaTakenAt]; t != "" {
			if at, err := time.ParseInLocation("2006-01-02 15:04", t, time.Local); err == nil {
				m.Metadata.Labels[ws.MurmurLabelTime] = at.Format(time.RFC3339)
			}
		}
		if p := rd.Meta[ws.ReadingMetaPlace]; p != "" {
			m.Metadata.Labels[ws.MurmurLabelPlace] = p
		}
	}
	kept := keepMurmur(m)
	for _, want := range hearers {
		s.hearOutside(want, heardFromOutside(kept))
	}
	return kept, 0, ""
}

// outsideTimings are what a murmur from outside holds: text, url, photo.
func outsideTimings(spec ws.MurmurSpec) []string {
	var out []string
	if spec.Text != "" {
		out = append(out, ws.OutsideTimingText)
	}
	if spec.URL != "" {
		out = append(out, ws.OutsideTimingURL)
	}
	if spec.Reading != nil {
		from := spec.Reading.From
		if from == "" {
			from = ws.ReadingFromPhoto
		}
		if from == ws.ReadingFromPhoto {
			out = append(out, ws.OutsideTimingPhoto)
		}
	}
	return out
}

// readingText is a reading said in words: its fields, else its lines.
func readingText(rd *ws.Reading) string {
	if len(rd.Fields) > 0 {
		names := make([]string, 0, len(rd.Fields))
		for k := range rd.Fields {
			names = append(names, k)
		}
		sort.Strings(names)
		var said []string
		for _, k := range names {
			said = append(said, k+": "+rd.Fields[k])
		}
		return strings.Join(said, "\n")
	}
	if len(rd.Lines) > 0 {
		return strings.Join(rd.Lines, "\n")
	}
	return "写真"
}

// heardFromOutside is a murmur from outside as a want hears it.
func heardFromOutside(m ws.Murmur) mywant.HeardMurmur {
	at, _ := time.Parse(time.RFC3339, m.Metadata.At)
	if at.IsZero() {
		at = time.Now()
	}
	from := m.Spec.From.Name
	if from == "" {
		from = "外から"
	}
	text := m.Spec.Text
	if m.Spec.URL != "" && !strings.Contains(text, m.Spec.URL) {
		text = strings.TrimSpace(text + "\n" + m.Spec.URL)
	}
	fields := map[string]any{"text": m.Spec.Text, "from": m.Spec.From.Name}
	for k, v := range m.Spec.Fields {
		fields[k] = v
	}
	if m.Spec.URL != "" {
		fields["url"] = m.Spec.URL
	}
	if rd := m.Spec.Reading; rd != nil {
		fields["reading"] = rd
	}
	labels := map[string]string{}
	for k, v := range m.Metadata.Labels {
		labels[k] = v
	}
	return mywant.HeardMurmur{
		MurmurID: m.Metadata.ID,
		FromName: from,
		FromType: mywant.OutsideSpeakerType,
		Timings:  m.Spec.Timings,
		Text:     text,
		Fields:   fields,
		Labels:   labels,
		At:       at,
		Reading:  m.Spec.Reading,
	}
}

// readingSpecOf is how a want's type reads a thing of this kind (photo when
// none is named): its reading, or its photo-* labels.
func readingSpecOf(want *mywant.Want, from string) photoTypeSpec {
	if from == "" {
		from = ws.ReadingFromPhoto
	}
	rd := want.WantTypeDefinition.ReadingOf()
	if !rd.Reads(from) {
		return photoTypeSpec{}
	}
	spec := photoTypeSpec{About: rd.About}
	for _, f := range rd.Fields {
		spec.Fields = append(spec.Fields, types.PhotoField{Name: f.Name, Words: f.Words, Rule: f.Rule})
	}
	return spec
}

// readingPrompt handles POST /api/v1/wants/{id}/reading-prompt: what to ask a
// model of words read from a photo (or words) to be handed to this want, for
// its type to read its fields from — none when its type reads nothing from
// such a thing. The device runs its model on it and sends the answer with
// the words (a murmur's reading); the values are checked here.
func (s *Server) readingPrompt(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		s.handleOptions(w, r)
		return
	}
	want := s.findWantByIDInAll(mux.Vars(r)["id"])
	if want == nil {
		s.JSONError(w, r, http.StatusNotFound, "want not found", mux.Vars(r)["id"])
		return
	}
	var req ws.ReadingPromptRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128<<10)).Decode(&req); err != nil {
		s.JSONError(w, r, http.StatusBadRequest, "invalid body", err.Error())
		return
	}
	out := ws.ReadingPrompt{Fields: []string{}}
	if spec := readingSpecOf(want, req.From); len(spec.Fields) > 0 && len(req.Lines) > 0 {
		for _, f := range spec.Fields {
			out.Fields = append(out.Fields, f.Name)
		}
		out.Prompt = types.PhotoFieldsPrompt(spec.About, spec.Fields, req.Lines)
	}
	s.writeDocument(w, r, http.StatusOK, out)
}
