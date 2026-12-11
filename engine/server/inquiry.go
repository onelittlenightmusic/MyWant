package server

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/gorilla/mux"

	mywant "mywant/engine/core"
)

// A want asking another (core want_inquiry.go): who can answer words
// ("ゴルフの予約") with items said by the labels needed (time) — found as
// look finds a want by a name (robotLookMatches: its name, what it or its
// type is also called, its constellation), or by what its capability says it
// answers — and the answer itself, read as the want stands.

// findAnswerers is every want on the board (not put away) with a capability
// that answers as data, its items said by every label in need, that the
// words name — in the board's order, the one wholly named by them first.
// Empty words: every such want.
func (s *Server) findAnswerers(words string, need []string) ([]mywant.Answerer, error) {
	if s.globalBuilder == nil {
		return nil, fmt.Errorf("no board")
	}
	type cand struct {
		w   *mywant.Want
		cap mywant.WantCapabilityDef
	}
	var cands []cand
	for _, w := range s.globalBuilder.GetWants() {
		if w.GetLabels()[robotArchived] == "true" {
			continue
		}
		for _, c := range mywant.ReturnsCapabilities(w) {
			// Only those it answers the wants by (spec.answer).
			if mywant.GivesLabels(*c.Returns, need) && mywant.AnswersOn(w, c.Name, mywant.AnswerWant) {
				cands = append(cands, cand{w, c})
			}
		}
	}
	words = strings.TrimSpace(words)
	why := make([][]string, len(cands))
	if words != "" {
		// By its name, what it is called, its constellation — as look.
		if s.router != nil {
			looks := make([]robotLookCandidate, len(cands))
			for i, c := range cands {
				looks[i] = robotLookCandidate{name: c.w.Metadata.Name, typ: c.w.Metadata.Type, labels: c.w.GetLabels(), params: c.w.Spec.Params}
			}
			matches, _ := s.robotLookMatches(words, looks)
			for _, m := range matches {
				why[m.i] = append(why[m.i], m.why...)
			}
		}
		// By what its capability says it answers, or its name.
		l := robotLooseName(words)
		for i, c := range cands {
			desc := robotLooseName(c.cap.Description)
			if l != "" && (strings.Contains(desc, l) || robotLooseName(c.cap.Name) == l) {
				why[i] = append(why[i], "what it answers ("+c.cap.Name+")")
			}
		}
	}
	var out, first []mywant.Answerer
	l := robotLooseName(words)
	for i, c := range cands {
		if words != "" && len(why[i]) == 0 {
			continue
		}
		a := mywant.Answerer{
			WantID:      c.w.Metadata.ID,
			WantName:    c.w.Metadata.Name,
			WantType:    c.w.Metadata.Type,
			Capability:  c.cap.Name,
			Description: c.cap.Description,
			Labels:      mywant.ReturnsLabels(*c.cap.Returns),
			Why:         why[i],
		}
		if l != "" && robotLooseName(c.w.Metadata.Name) == l {
			first = append(first, a)
		} else {
			out = append(out, a)
		}
	}
	return append(first, out...), nil
}

// GET /api/v1/answerers?words=ゴルフの予約&labels=time,place
func (s *Server) listAnswerers(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var need []string
	for _, v := range q["labels"] {
		for _, l := range strings.Split(v, ",") {
			if l = strings.TrimSpace(l); l != "" {
				need = append(need, l)
			}
		}
	}
	got, err := s.findAnswerers(q.Get("words"), need)
	if err != nil {
		s.JSONError(w, r, http.StatusServiceUnavailable, err.Error(), "")
		return
	}
	if got == nil {
		got = []mywant.Answerer{}
	}
	s.JSONResponse(w, http.StatusOK, map[string]any{"answerers": got})
}

// GET /api/v1/wants/{id}/capabilities/{name} — the want (id or name) asked
// by its capability that answers as data ("-": its only such one).
func (s *Server) inquireWant(w http.ResponseWriter, r *http.Request) {
	vars := mux.Vars(r)
	want := s.findWantByIDOrName(vars["id"])
	if want == nil {
		s.JSONError(w, r, http.StatusNotFound, "want not found", vars["id"])
		return
	}
	name := vars["name"]
	if name == "-" {
		name = "" // its only capability that answers as data
	}
	// Who asks (?as=: a want's name, an agent's): kept with the answer in
	// the want's conversation.
	got, err := mywant.InquireBy(want, name, mywant.AnswerWant, r.URL.Query().Get("as"))
	if err != nil {
		s.JSONError(w, r, http.StatusNotFound, err.Error(), "")
		return
	}
	s.JSONResponse(w, http.StatusOK, got)
}

// capReturnsText is a capability's items as the robot reads them: one a
// line, as it would say them — what it is, when (in words, not RFC3339),
// where — so a model that copies a line still says it well. Asked by the
// robot, and kept so in the want's conversation.
func capReturnsText(w *mywant.Want, c mywant.WantCapabilityDef) string {
	got, err := mywant.InquireBy(w, c.Name, mywant.AnswerWant, robotWantName)
	if err != nil {
		return ""
	}
	if len(got.Items) == 0 {
		return "What it answers: nothing now (なし).\n"
	}
	var b strings.Builder
	b.WriteString("What it answers, one a line (say them as they are written):\n")
	for _, it := range got.Items {
		b.WriteString("- " + itemSentence(it) + "\n")
	}
	return b.String()
}

// itemSentence is an answered item in words: 「ゴルフ 北新宿店/Room02：12月11日(木) 20:00〜、北新宿店」.
func itemSentence(it mywant.ChangeItem) string {
	l := it.Labels
	what := l[mywant.ItemLabelTitle]
	when := spokenTime(l[mywant.MurmurLabelTime])
	if end := spokenClock(l[mywant.ItemLabelEnd]); when != "" && end != "" {
		when += "〜" + end
	}
	where := l[mywant.MurmurLabelPlace]
	if where != "" && strings.Contains(what, where) {
		where = ""
	}
	var parts []string
	for _, p := range []string{when, where} {
		if p != "" {
			parts = append(parts, p)
		}
	}
	switch {
	case what == "" && len(parts) == 0:
		return it.Key
	case what == "":
		return strings.Join(parts, "、")
	case len(parts) == 0:
		return what
	}
	return what + "：" + strings.Join(parts, "、")
}

var spokenWeekday = []string{"日", "月", "火", "水", "木", "金", "土"}

// spokenTime is an RFC3339 time as said: 12月11日(木) 20:00 (in its own zone).
func spokenTime(v string) string {
	t, err := time.Parse(time.RFC3339, strings.TrimSpace(v))
	if err != nil {
		return strings.TrimSpace(v)
	}
	return fmt.Sprintf("%d月%d日(%s) %s", int(t.Month()), t.Day(), spokenWeekday[t.Weekday()], t.Format("15:04"))
}

func spokenClock(v string) string {
	t, err := time.Parse(time.RFC3339, strings.TrimSpace(v))
	if err != nil {
		return ""
	}
	return t.Format("15:04")
}
