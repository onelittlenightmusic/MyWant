package server

// What the person answered the questions wants put to them (asks.go), kept —
// ~/.mywant/asks.jsonl, one answer a line — and read back as their usual
// answer: a question asked again (by its id, of the same want type) is
// recommended what they have chosen for it, in place of what the type
// recommends. Only what they chose counts: an answer left to お任せ took the
// recommendation, it said nothing of its own. Counting, not a model — the
// lines are there for Laya to learn from too.

import (
	"sort"
	"strings"
	"time"

	mywant "mywant/engine/core"
)

const asksFile = "asks.jsonl"

const (
	// usualOf: how many of their latest answers to a question are read.
	usualOf = 10
	// usualMin: how many times the same answer, and more than half of those
	// read, before it is their usual one.
	usualMin = 2
)

// askAnswer is one question answered.
type askAnswer struct {
	At          string   `json:"at"`
	WantType    string   `json:"want_type"`
	Want        string   `json:"want"`
	Topic       string   `json:"topic,omitempty"`
	QuestionID  string   `json:"question_id,omitempty"`
	Ask         string   `json:"ask"`
	Choices     []string `json:"choices"`
	Multi       bool     `json:"multi,omitempty"`
	Recommended []string `json:"recommended,omitempty"`
	Learned     bool     `json:"learned,omitempty"`
	Chosen      []string `json:"chosen"`
	// How: chose (the person said it) or left (お任せ).
	How string `json:"how"`
}

func (s *Server) wantTypeOf(id string) string {
	if w := s.findWantByIDInAll(id); w != nil {
		return w.Metadata.Type
	}
	return ""
}

// recordAnswers keeps each answer of the set.
func recordAnswers(a *askSet, wantType string) {
	now := time.Now().Format(time.RFC3339)
	for i, p := range a.Proposals {
		var labels []string
		for _, c := range p.Options() {
			labels = append(labels, c.Label)
		}
		how := "chose"
		if a.Left[i] {
			how = "left"
		}
		_ = appendJSONLine(initiativeHomeFile(asksFile), askAnswer{
			At: now, WantType: wantType, Want: a.WantName, Topic: a.Topic, QuestionID: p.ID, Ask: p.Ask,
			Choices: labels, Multi: p.Multi, Recommended: p.Recommended, Learned: a.Learned[i],
			Chosen: a.Chosen[i], How: how,
		})
	}
}

// usualAnswer is what the person has usually chosen for the question (its id,
// of the want type) — choices it still offers, one for a question of one.
func usualAnswer(wantType string, p mywant.Proposal) ([]string, bool) {
	if p.ID == "" || wantType == "" {
		return nil, false
	}
	var chose [][]string
	readJSONLines(initiativeHomeFile(asksFile), func(a askAnswer) {
		if a.WantType == wantType && a.QuestionID == p.ID && a.How == "chose" && len(a.Chosen) > 0 {
			chose = append(chose, a.Chosen)
		}
	})
	if len(chose) > usualOf {
		chose = chose[len(chose)-usualOf:]
	}
	offered := map[string]bool{}
	for _, c := range p.Options() {
		offered[c.Label] = true
	}
	count := map[string]int{}
	sets := map[string][]string{}
	for _, c := range chose {
		set := append([]string{}, c...)
		sort.Strings(set)
		ok := true
		for _, l := range set {
			ok = ok && offered[l]
		}
		if !ok || (!p.Multi && len(set) != 1) {
			continue
		}
		k := strings.Join(set, "\x00")
		count[k]++
		sets[k] = c
	}
	best, n := "", 0
	for k, c := range count {
		if c > n || (c == n && k < best) {
			best, n = k, c
		}
	}
	if n < usualMin || n*2 <= len(chose) {
		return nil, false
	}
	return sets[best], true
}
