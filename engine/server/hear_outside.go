package server

// hear_outside.go — what comes to a want from off the board.
//
// A want whose spec.hear names core's HearOutside ("any-outside") hears what
// is handed to it from outside: a link or a text shared to it from another
// app on the phone (mywant-ios's share sheet, where such wants stand as
// share targets). It is heard as a murmur of the board's is (hear.go): handed
// to the want and the want woken; its answer is kept and told as every answer
// to a murmur is, and its timings notify as they do.
//
//	GET  /api/v1/hear/outside              the wants that hear it, the latest heard first
//	POST /api/v1/wants/{id}/hear-outside  {text, url, from}: handed to that want

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/mux"
	mywant "mywant/engine/core"
)

// outsideHeardAt is when each want last heard from outside, by id — for the
// share sheet to put the latest first. Not kept across a restart.
var (
	outsideHeardMu sync.Mutex
	outsideHeardAt = map[string]time.Time{}
)

// outsideHearer is one want that hears from outside, as a share target.
type outsideHearer struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Type     string `json:"type"`
	Title    string `json:"title,omitempty"`
	Category string `json:"category,omitempty"`
	// Icon is its type's glyph (a lucide name, its type-icon label), if named.
	Icon string `json:"icon,omitempty"`
	// Color is its type's block colour, the board's tile's (want_type_color.go).
	Color string `json:"color,omitempty"`
	// What it does with what it hears (its type's hearing).
	Action string `json:"action,omitempty"`
	// LastHeardAt is when it last heard from outside (RFC3339), if since the
	// server started.
	LastHeardAt string `json:"last_heard_at,omitempty"`
}

// listOutsideHearers handles GET /api/v1/hear/outside.
func (s *Server) listOutsideHearers(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		s.handleOptions(w, r)
		return
	}
	out := []outsideHearer{}
	if s.globalBuilder != nil {
		var colors map[string]string
		if s.wantTypeLoader != nil {
			colors = wantTypeColors(s.wantTypeLoader.GetAll())
		}
		outsideHeardMu.Lock()
		for _, want := range s.globalBuilder.GetWants() {
			if !mywant.HearsOutside(want) {
				continue
			}
			h := outsideHearer{ID: want.Metadata.ID, Name: want.Metadata.Name, Type: want.Metadata.Type, Color: colors[want.Metadata.Type]}
			if def := want.WantTypeDefinition; def != nil {
				h.Title = def.Metadata.Title
				h.Category = def.Metadata.Category
				h.Icon = def.Metadata.Labels["type-icon"]
			}
			_, h.Action = hearingOf(want)
			if at, ok := outsideHeardAt[h.ID]; ok {
				h.LastHeardAt = at.Format(time.RFC3339)
			}
			out = append(out, h)
		}
		outsideHeardMu.Unlock()
	}
	// The latest heard first; those never heard after, by name.
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].LastHeardAt != out[j].LastHeardAt {
			return out[i].LastHeardAt > out[j].LastHeardAt
		}
		return out[i].Name < out[j].Name
	})
	s.JSONResponse(w, http.StatusOK, map[string]any{"wants": out})
}

// outsideMessage is what is handed to a want from outside.
type outsideMessage struct {
	// Text is what was shared: words, or a link's own text.
	Text string `json:"text"`
	// URL is a link shared, if one was.
	URL string `json:"url,omitempty"`
	// From is where it came from: the app it was shared from ("Safari").
	From string `json:"from,omitempty"`
}

// hearFromOutside handles POST /api/v1/wants/{id}/hear-outside: what is handed to a
// want from off the board. Only a want that hears it (HearOutside) takes it.
func (s *Server) hearFromOutside(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		s.handleOptions(w, r)
		return
	}
	id := mux.Vars(r)["id"]
	want := s.findWantByIDInAll(id)
	if want == nil {
		s.JSONError(w, r, http.StatusNotFound, "want not found", id)
		return
	}
	if !mywant.HearsOutside(want) {
		s.JSONError(w, r, http.StatusConflict, "this want does not hear from outside",
			fmt.Sprintf("add {type: %s} to its spec.hear", mywant.HearOutside))
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	var msg outsideMessage
	if err := json.NewDecoder(r.Body).Decode(&msg); err != nil {
		s.JSONError(w, r, http.StatusBadRequest, "invalid body", err.Error())
		return
	}
	msg.Text, msg.URL, msg.From = strings.TrimSpace(msg.Text), strings.TrimSpace(msg.URL), strings.TrimSpace(msg.From)
	if msg.Text == "" && msg.URL == "" {
		s.JSONError(w, r, http.StatusBadRequest, "nothing to hear", "text or url is required")
		return
	}
	m := outsideMurmur(msg, time.Now())
	s.hearOutside(want, m)
	s.JSONResponse(w, http.StatusAccepted, map[string]any{"murmur_id": m.MurmurID, "want_id": want.Metadata.ID})
}

// outsideMurmur is what came from outside as a murmur heard: said by
// "outside", named by where it came from, its text the words and the link.
func outsideMurmur(msg outsideMessage, now time.Time) mywant.HeardMurmur {
	from := msg.From
	if from == "" {
		from = "外から"
	}
	text := msg.Text
	if msg.URL != "" && !strings.Contains(text, msg.URL) {
		text = strings.TrimSpace(text + "\n" + msg.URL)
	}
	fields := map[string]any{"text": msg.Text, "from": msg.From}
	if msg.URL != "" {
		fields["url"] = msg.URL
	}
	return mywant.HeardMurmur{
		MurmurID: fmt.Sprintf("outside-%d", now.UnixNano()),
		FromName: from,
		FromType: mywant.OutsideSpeakerType,
		Text:     text,
		Fields:   fields,
		At:       now,
	}
}

// hearOutside hands the murmur to the want, tells the pages it heard (a
// converse from outside: no want to draw it from), and has it answered.
func (s *Server) hearOutside(want *mywant.Want, m mywant.HeardMurmur) {
	id := want.Metadata.ID
	outsideHeardMu.Lock()
	outsideHeardAt[id] = m.At
	outsideHeardMu.Unlock()
	mywant.DeliverHeard(id, m)
	broadcastSSE(converseEvent, wantConverse{From: mywant.OutsideSpeakerType, To: id, MurmurID: m.MurmurID, At: m.At.Format(time.RFC3339)})
	go s.answerHeard(id, m)
}
