package server

import (
	"os"
	"strings"
	"testing"
	"time"

	mywant "mywant/engine/core"
)

func askRowOf(t *testing.T, id string) NotificationEntry {
	t.Helper()
	for _, e := range noticeStore().allRows() {
		if e.ID == id && e.Kind == askKind {
			return e
		}
	}
	t.Fatalf("no ask row %s", id)
	return NotificationEntry{}
}

// An ask is a row from when it is asked: waiting, shown, then how it ended.
func TestAskKeptFromAskedToDone(t *testing.T) {
	s := askTestServer(t)
	w := inquiryTestWant(t, s, "asker", nil, nil)
	s.askPerson(w, "予約", []mywant.Proposal{{ID: "shop", Ask: "どの店舗？ https://example.com/x?y=1",
		Choices: []mywant.ProposalChoice{appendTo("北新宿店"), {Label: "ページで", Open: "https://accounts.example.com/auth?state=s"}}}})
	id := s.currentAsk().ID
	e := askRowOf(t, id)
	if e.Ask.State != askWaiting || e.Reads["shown"] == "" || e.Ask.WantID != w.Metadata.ID {
		t.Fatalf("waiting %+v %+v", e, e.Ask)
	}
	if strings.Contains(e.Message+e.Ask.Proposals[0].Ask, "example.com") || e.Ask.Proposals[0].Choices[1].Open != "" || e.Ask.Opens["0"][0] != "ページで" {
		t.Fatalf("a page's address kept: %q %+v", e.Message, e.Ask.Proposals[0])
	}
	if _, ok := s.askReply("北新宿店"); !ok {
		t.Fatal("not answered")
	}
	e = askRowOf(t, id)
	if e.Ask.State != askDone || e.Ask.Chosen["0"][0] != "北新宿店" || e.Ask.Done == "" || e.Ask.EndAt == "" {
		t.Fatalf("done %+v", e.Ask)
	}
	if got := answeredAsks(w.Metadata.Type, "shop"); len(got) != 1 || got[0][0] != "北新宿店" {
		t.Fatalf("answered %v", got)
	}
	if len(noticeStore().All(0)) != 0 {
		t.Fatal("an ask in GET /notifications")
	}
}

// Asked something else, the first is replaced; taken back, withdrawn.
func TestAskReplacedAndWithdrawn(t *testing.T) {
	s := askTestServer(t)
	w := inquiryTestWant(t, s, "asker", nil, nil)
	s.askPerson(w, "", []mywant.Proposal{{Ask: "A?", Action: mywant.ProposeAppend, Field: "log", Value: "a"}})
	first := s.currentAsk().ID
	s.askPerson(w, "", []mywant.Proposal{{Ask: "B?", Action: mywant.ProposeAppend, Field: "log", Value: "b"}})
	second := s.currentAsk().ID
	if askRowOf(t, first).Ask.State != askReplaced || askRowOf(t, second).Ask.State != askWaiting {
		t.Fatal("not replaced")
	}
	s.withdrawAsk(w)
	if askRowOf(t, second).Ask.State != askWithdrawn {
		t.Fatal("not withdrawn")
	}
}

// What was waiting is asked again on start, within seven days; the same
// asked by its want then goes on in the same row.
func TestAskRestoredOnStart(t *testing.T) {
	s := askTestServer(t)
	w := inquiryTestWant(t, s, "asker", nil, nil)
	ps := []mywant.Proposal{{Ask: "A?", Action: mywant.ProposeAppend, Field: "log", Value: "a"}}
	s.askPerson(w, "", ps)
	id := s.currentAsk().ID
	old := &askSet{ID: "ask-old", WantID: w.Metadata.ID, WantName: "x", Proposals: ps, Chosen: map[int][]string{},
		Left: map[int]bool{}, Learned: map[int]bool{}, At: time.Now().Add(-8 * 24 * time.Hour)}
	keepAsk(old, "", askWaiting, "")
	askTestReset() // the server stopped
	s.restoreAsks()
	if pendingAsks() != 1 || s.currentAsk().ID != id || !s.currentAsk().Restored {
		t.Fatalf("restored %d", pendingAsks())
	}
	s.askPerson(w, "", ps)
	if pendingAsks() != 1 || s.currentAsk().ID != id || s.currentAsk().Restored {
		t.Fatal("asked again: not the same row")
	}
}

// asks.jsonl is taken in: one row a set, done.
func TestAsksTakenIn(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	now := "2026-12-27T21:28:55+09:00"
	for _, a := range []askAnswer{
		{At: now, WantType: "gmail", Want: "gmail", QuestionID: "consent", Ask: "許可してください：https://accounts.google.com/x", Choices: []string{"許可しました", "あとで"}, Chosen: []string{"あとで"}, How: "chose"},
		{At: now, WantType: "gmail", Want: "gmail", QuestionID: "two", Ask: "もう一つ", Choices: []string{"a", "b"}, Chosen: []string{"a"}, How: "left"},
	} {
		_ = appendJSONLine(initiativeHomeFile(asksFile), a)
	}
	rows := noticeStore().allRows()
	if len(rows) != 1 || rows[0].Ask == nil || len(rows[0].Ask.Proposals) != 2 || rows[0].Ask.State != askDone {
		t.Fatalf("rows %+v", rows)
	}
	if strings.Contains(rows[0].Ask.Proposals[0].Ask, "google.com") {
		t.Fatal("address kept")
	}
	if got := answeredAsks("gmail", "consent"); len(got) != 1 {
		t.Fatalf("answered %v", got)
	}
	if got := answeredAsks("gmail", "two"); len(got) != 0 {
		t.Fatalf("left counted %v", got)
	}
	if _, err := os.Stat(initiativeHomeFile(asksFile) + ".imported"); err != nil {
		t.Fatal("asks.jsonl not taken in")
	}
}
