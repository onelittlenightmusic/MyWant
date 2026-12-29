package server

// ask_rows.go — what a want asked of the person, kept as a row of the log
// (notification_store.go, Kind "ask") from when it was asked: waiting, shown,
// and how it ended — answered (done), taken back (withdrawn), asked again
// otherwise (replaced), or its want gone. Once only the answers were kept
// (asks.jsonl), and a question waiting was in memory alone: a restart lost
// it. Now the waiting are asked again on start (restoreAsks), within
// askRestoreWithin of being asked.
//
// A page a choice opens is not kept (the Google consent page carries the
// app's id and a state): the choice keeps that it opens one (Opens), and a
// want asking again gives the page anew.

import (
	"fmt"
	"log"
	"regexp"
	"sort"
	"strconv"
	"time"

	mywant "mywant/engine/core"
)

const askKind = "ask"

// The ways an ask ends, and its waiting.
const (
	askWaiting   = "waiting"
	askDone      = "done"
	askWithdrawn = "withdrawn"
	askReplaced  = "replaced"
	askGone      = "gone"
)

// askRestoreWithin: a question waiting longer than this is not asked again on
// start (2026-12-28, the person: seven days).
const askRestoreWithin = 7 * 24 * time.Hour

// askFacts is a want's questions as kept.
type askFacts struct {
	WantID    string            `json:"wantId,omitempty"   yaml:"wantId,omitempty"`
	Want      string            `json:"want,omitempty"     yaml:"want,omitempty"`
	WantType  string            `json:"wantType,omitempty" yaml:"wantType,omitempty"`
	Topic     string            `json:"topic,omitempty"    yaml:"topic,omitempty"`
	Proposals []mywant.Proposal `json:"proposals"          yaml:"proposals"`
	// Opens: per question, the choices that open a page (its address not kept).
	Opens map[string][]string `json:"opens,omitempty" yaml:"opens,omitempty"`
	// Learned: the questions whose recommendation is the person's usual answer.
	Learned []int  `json:"learned,omitempty" yaml:"learned,omitempty"`
	State   string `json:"state"             yaml:"state"`
	// Chosen: each question's answer, by its index; Left, those answered by お任せ.
	Chosen map[string][]string `json:"chosen,omitempty" yaml:"chosen,omitempty"`
	Left   []int               `json:"left,omitempty"   yaml:"left,omitempty"`
	EndAt  string              `json:"endAt,omitempty"  yaml:"endAt,omitempty"`
	// Done: what was done with the answers, as the robot said it.
	Done string `json:"done,omitempty" yaml:"done,omitempty"`
}

var pageAddress = regexp.MustCompile(`https?://\S+`)

// noAddress is said without the address of a page.
func noAddress(s string) string { return pageAddress.ReplaceAllString(s, "（ページ）") }

// keepAsk writes the set as it is now, ended as state ("" : as it stands).
func keepAsk(a *askSet, wantType, state, done string) {
	f := &askFacts{WantID: a.WantID, Want: a.WantName, WantType: wantType, Topic: a.Topic, State: state, Done: done}
	if f.State == "" {
		f.State = askWaiting
	}
	if f.State != askWaiting {
		f.EndAt = time.Now().Format(time.RFC3339)
	}
	for i, p := range a.Proposals {
		p.Ask = noAddress(p.Ask)
		p.Why = noAddress(p.Why)
		if len(p.Choices) > 0 {
			cs := make([]mywant.ProposalChoice, len(p.Choices))
			for j, c := range p.Choices {
				if c.Open != "" {
					if f.Opens == nil {
						f.Opens = map[string][]string{}
					}
					k := strconv.Itoa(i)
					f.Opens[k] = append(f.Opens[k], c.Label)
					c.Open = ""
				}
				cs[j] = c
			}
			p.Choices = cs
		}
		f.Proposals = append(f.Proposals, p)
		if a.Learned[i] {
			f.Learned = append(f.Learned, i)
		}
		if a.Left[i] {
			f.Left = append(f.Left, i)
		}
		if c, ok := a.Chosen[i]; ok {
			if f.Chosen == nil {
				f.Chosen = map[string][]string{}
			}
			f.Chosen[strconv.Itoa(i)] = c
		}
	}
	_, say := a.view()
	at := a.At
	if at.IsZero() {
		at = time.Now()
	}
	_ = noticeStore().edit(func(entries []NotificationEntry) ([]NotificationEntry, []int) {
		e := NotificationEntry{ID: a.ID, At: at.Format(time.RFC3339), Message: noAddress(say), Kind: askKind, Ask: f,
			Trace: a.Trace, Links: a.Links}
		if len(a.Items) > 0 {
			e.Labels = map[string]string{itemsOfLabel: a.ItemsOf, itemsLabel: encodeItems(a.Items)}
		}
		if i := entryAt(entries, a.ID); i >= 0 {
			e.At, e.Message = entries[i].At, entries[i].Message
			carryOver(&e, entries[i])
			entries[i] = e
			return entries, []int{i}
		}
		return append(entries, e), []int{len(entries)}
	})
}

// askShown keeps when the set was first put to the person.
func askShown(id string) { _ = noticeStore().NoteRead(id, "shown") }

// restoreAsks puts back the questions still waiting, asked within
// askRestoreWithin, in the order asked; their wants still there are asked
// again (currentAsk drops the rest, kept as gone).
func (s *Server) restoreAsks() {
	since := time.Now().Add(-askRestoreWithin)
	var back []*askSet
	for _, e := range noticeStore().allRows() {
		f := e.Ask
		if e.Kind != askKind || f == nil || f.State != askWaiting {
			continue
		}
		at, err := time.Parse(time.RFC3339, e.At)
		if err != nil || at.Before(since) {
			continue
		}
		a := &askSet{ID: e.ID, WantID: f.WantID, WantName: f.Want, Topic: f.Topic, Proposals: f.Proposals,
			Chosen: map[int][]string{}, Left: map[int]bool{}, Learned: map[int]bool{}, Step: -1, At: at, Restored: true,
			ItemsOf: e.Labels[itemsOfLabel], Items: decodeItems(e.Labels[itemsLabel])}
		if e.Reads["shown"] != "" {
			a.Said = e.Message // said before the restart: shown again, not said
		}
		if a.ItemsOf != "" && len(a.Items) > 0 {
			// What it asks about told meanwhile, or its time gone: no more to ask.
			over := true
			for _, k := range a.Items {
				over = over && noticeStore().eventRead(a.ItemsOf, k)
			}
			if over {
				keepAsk(a, f.WantType, askWithdrawn, "")
				continue
			}
		}
		for _, i := range f.Learned {
			a.Learned[i] = true
		}
		if len(a.Proposals) == 1 {
			a.Step = 0
		}
		back = append(back, a)
	}
	if len(back) == 0 {
		return
	}
	personAsks.Lock()
	personAsks.queue = append(back, personAsks.queue...)
	personAsks.Unlock()
	log.Printf("[ask] %d waiting asked again", len(back))
	s.presentAsk()
}

// answeredAsks is each question answered by choosing (not お任せ), oldest
// first, of the want type and question id — what usualAnswer counts.
func answeredAsks(wantType, questionID string) [][]string {
	var out [][]string
	for _, e := range noticeStore().allRows() {
		f := e.Ask
		if e.Kind != askKind || f == nil || f.State != askDone || f.WantType != wantType {
			continue
		}
		left := map[int]bool{}
		for _, i := range f.Left {
			left[i] = true
		}
		for i, p := range f.Proposals {
			if c := f.Chosen[strconv.Itoa(i)]; p.ID == questionID && !left[i] && len(c) > 0 {
				out = append(out, c)
			}
		}
	}
	return out
}

// takeInAsks takes asks.jsonl into the log, once: the answers of one set
// (one want, one moment) a row, done.
func takeInAsks(entries []NotificationEntry) ([]NotificationEntry, bool) {
	path := initiativeHomeFile(asksFile)
	type key struct{ at, want string }
	sets := map[key]*NotificationEntry{}
	var order []key
	found := false
	readJSONLines(path, func(a askAnswer) {
		found = true
		k := key{a.At, a.Want}
		e := sets[k]
		if e == nil {
			e = &NotificationEntry{ID: fmt.Sprintf("ask-taken-%d", len(order)+1), At: a.At, Kind: askKind,
				Message: noAddress(firstNonEmptyStr(a.Topic, a.Want)),
				Ask:     &askFacts{Want: a.Want, WantType: a.WantType, Topic: a.Topic, State: askDone, EndAt: a.At}}
			sets[k] = e
			order = append(order, k)
		}
		f := e.Ask
		i := len(f.Proposals)
		p := mywant.Proposal{ID: a.QuestionID, Ask: noAddress(a.Ask), Multi: a.Multi, Recommended: a.Recommended}
		for _, c := range a.Choices {
			p.Choices = append(p.Choices, mywant.ProposalChoice{Label: c})
		}
		f.Proposals = append(f.Proposals, p)
		if a.Learned {
			f.Learned = append(f.Learned, i)
		}
		if a.How == "left" {
			f.Left = append(f.Left, i)
		}
		if f.Chosen == nil {
			f.Chosen = map[string][]string{}
		}
		f.Chosen[strconv.Itoa(i)] = a.Chosen
	})
	if !found {
		return entries, false
	}
	for _, k := range order {
		entries = append(entries, *sets[k])
	}
	return entries, true
}

// sortByAt puts entries in the order they were said.
func sortByAt(entries []NotificationEntry) {
	when := func(e NotificationEntry) time.Time { t, _ := time.Parse(time.RFC3339, e.At); return t }
	sort.SliceStable(entries, func(a, b int) bool { return when(entries[a]).Before(when(entries[b])) })
}
