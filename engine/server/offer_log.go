package server

// offer_log.go — every offer made, a row each, and how it was answered: the
// raw record the hourly statistics count (offer_stats.go: stats_offers).
//
//	state.db table offer_log   id → {at, speaker, person, kind, type, …, outcome}
//
// An offer is written when it is put before the person — the robot's after
// news, the pills in its chat, a character's beside them, a want's to its
// visitor — and its row again when they answer it:
//
//	accepted  yes said, the pill pressed, the offer taken up
//	declined  no said, another pill beside it pressed
//	none      no answer within offerNoAnswerAfter (the hourly batch marks it)
//
// none is kept but not counted for or against: they may not have seen it.
// Rows are let go offerLogKeep after they are made, long counted by then.

import (
	"encoding/json"
	"log"
	"strings"
	"sync"
	"time"

	mywant "mywant/engine/core"
)

const (
	offerAccepted = "accepted"
	offerDeclined = "declined"
	offerNone     = "none"

	offerNoAnswerAfter = time.Hour
	offerLogKeep       = 30 * 24 * time.Hour
)

// offerRow is one offer made and its answer.
type offerRow struct {
	ID          string `json:"id"`
	At          string `json:"at"`
	Speaker     string `json:"speaker"`      // robot, a character's id, a want's id
	SpeakerKind string `json:"speaker_kind"` // robot | character | want
	Person      string `json:"person,omitempty"`
	Trigger     string `json:"trigger"`
	Kind        string `json:"kind"` // the rule that made it: usual_next, asked_often, reask, heard, home, cap, restart, visitor
	Type        string `json:"type,omitempty"`
	Capability  string `json:"capability,omitempty"`
	Want        string `json:"want,omitempty"`
	Part        string `json:"part"`
	Outcome     string `json:"outcome,omitempty"`
	AnsweredAt  string `json:"answered_at,omitempty"`
	CountedAs   string `json:"counted_as,omitempty"` // the outcome counted in stats_offers so far
	// A theme's tell (character_theme.go): what it is about (told once a
	// key), held back on a quiet day rather than told, what became of it
	// (shown, yes, later, dismissed, ignored, expired), and none told when
	// only its answer is known.
	Key    string `json:"key,omitempty"`
	Held   bool   `json:"held,omitempty"`
	How    string `json:"how,omitempty"`
	NoTell bool   `json:"no_tell,omitempty"`
}

type offerLogStore struct {
	mu  sync.Mutex
	dir string // "" is ~/.mywant
	t   *mywant.KeptTable
	at  string // the directory t is in
}

var offerLog = &offerLogStore{}

func (o *offerLogStore) table() (*mywant.KeptTable, error) {
	dir := o.dir
	if dir == "" {
		dir = mywant.MyWantHomeDir()
	}
	if o.t != nil && o.at == dir {
		return o.t, nil
	}
	t, err := mywant.StateTableIn(dir, "offer_log")
	if err != nil {
		return nil, err
	}
	o.t, o.at = t, dir
	return t, nil
}

// offerKind is the rule a candidate came from: its key's first part
// (usual_next:cap:… → usual_next).
func offerKind(key string) string {
	if i := strings.Index(key, ":"); i > 0 {
		return key[:i]
	}
	if key == "" {
		return "other"
	}
	return key
}

func (s *Server) speakerKind(speaker string) string {
	if speaker == robotCharacterID {
		return "robot"
	}
	if _, ok := mywant.GetCharacter(speaker); ok {
		return "character"
	}
	return "want"
}

// made keeps an offer put before the person; its id is returned to answer it by.
func (o *offerLogStore) made(r offerRow, now time.Time) string {
	if r.ID == "" {
		r.ID = "of-" + now.Format("20060102150405.000000000")
	}
	r.At = now.Format(time.RFC3339)
	r.Part = dayPart(now)
	o.put(r)
	return r.ID
}

// offerMade keeps an offer of a candidate (offer_model.go).
func (s *Server) offerMade(id string, req offerRequest, c offerCandidate, now time.Time) string {
	typ := c.Type
	if typ == "" && c.WantID != "" {
		if w := s.findWantByIDOrName(c.WantID); w != nil {
			typ = w.Metadata.Type
		}
	}
	return offerLog.made(offerRow{ID: id, Speaker: req.Speaker, SpeakerKind: s.speakerKind(req.Speaker),
		Person: req.Person, Trigger: string(req.Trigger), Kind: offerKind(c.Key), Type: typ,
		Capability: c.Capability, Want: c.WantID}, now)
}

// answered notes how an offer was answered; the first answer stands, but
// none is overruled by a late yes or no.
func (o *offerLogStore) answered(id, outcome string, now time.Time) {
	if id == "" {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	t, err := o.table()
	if err != nil {
		return
	}
	data, ok, err := t.Get(id)
	if err != nil || !ok {
		return
	}
	var r offerRow
	if json.Unmarshal(data, &r) != nil || (r.Outcome != "" && r.Outcome != offerNone) {
		return
	}
	r.Outcome, r.AnsweredAt = outcome, now.Format(time.RFC3339)
	o.putLocked(r)
}

func (o *offerLogStore) put(r offerRow) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.putLocked(r)
}

func (o *offerLogStore) putLocked(r offerRow) {
	t, err := o.table()
	if err != nil {
		log.Printf("[offer-log] %v", err)
		return
	}
	data, _ := json.Marshal(r)
	if err := t.Put(r.ID, data); err != nil {
		log.Printf("[offer-log] %s: %v", r.ID, err)
	}
}

// rows reads every row (the hourly batch).
func (o *offerLogStore) rows() []offerRow {
	o.mu.Lock()
	defer o.mu.Unlock()
	t, err := o.table()
	if err != nil {
		return nil
	}
	var out []offerRow
	_ = t.Each(func(_ string, data []byte) error {
		var r offerRow
		if json.Unmarshal(data, &r) == nil {
			out = append(out, r)
		}
		return nil
	})
	return out
}

// settle writes the rows changed by a batch and lets go of the old ones.
func (o *offerLogStore) settle(changed []offerRow, gone []string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	t, err := o.table()
	if err != nil {
		return
	}
	rows := make([]mywant.KeptRow, 0, len(changed))
	for _, r := range changed {
		data, _ := json.Marshal(r)
		rows = append(rows, mywant.KeptRow{ID: r.ID, Data: data})
	}
	if len(rows) > 0 {
		_ = t.PutMany(rows)
	}
	if len(gone) > 0 {
		_ = t.Delete(gone...)
	}
}

// get reads one row.
func (o *offerLogStore) get(id string) (offerRow, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	t, err := o.table()
	if err != nil {
		return offerRow{}, false
	}
	data, ok, err := t.Get(id)
	var r offerRow
	if err != nil || !ok || json.Unmarshal(data, &r) != nil {
		return offerRow{}, false
	}
	return r, true
}

// edit changes one row, made by fn when there is none (ok false).
func (o *offerLogStore) edit(id string, fn func(r *offerRow, ok bool)) {
	o.mu.Lock()
	defer o.mu.Unlock()
	t, err := o.table()
	if err != nil {
		return
	}
	var r offerRow
	data, ok, err := t.Get(id)
	ok = ok && err == nil && json.Unmarshal(data, &r) == nil
	fn(&r, ok)
	r.ID = id
	o.putLocked(r)
}

// tableErr opens the table, for a writer that must know it can keep.
func (o *offerLogStore) tableErr() (*mywant.KeptTable, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.table()
}
