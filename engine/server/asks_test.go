package server

import (
	"strings"
	"testing"
	"time"

	mywant "mywant/engine/core"
	"mywant/engine/types"
)

// askTestServer is a test server for the questions: what they do after an
// answer (the next question, shown a moment later) let finish before the
// next test, which would otherwise see it.
func askTestServer(t *testing.T) *Server {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Cleanup(func() { time.Sleep(800 * time.Millisecond) })
	s := patchTestServer(t)
	askTestReset()
	t.Cleanup(askTestReset)
	return s
}

func askTestReset() {
	personAsks.Lock()
	personAsks.queue = nil
	personAsks.Unlock()
}

// appendTo is a proposal's choice that writes label to the want's "log".
func appendTo(label string) mywant.ProposalChoice {
	return mywant.ProposalChoice{Label: label, Action: mywant.ProposeAppend, Field: "log", Value: label}
}

func askLog(w *mywant.Want) []any { return mywant.GetState[[]any](w, "log", nil) }

func TestAskSetLeaveItAndOneLeft(t *testing.T) {
	s := askTestServer(t)
	w := inquiryTestWant(t, s, "asker", nil, nil)
	ps := []mywant.Proposal{
		{Ask: "リマインダーは？", Multi: true, Choices: []mywant.ProposalChoice{appendTo("30分前"), appendTo("1時間前"), appendTo("前日")}, Recommended: []string{"1時間前"}},
		{Ask: "カレンダーに入れますか？", Action: mywant.ProposeAppend, Field: "log", Value: "calendar", Recommended: []string{mywant.ChoiceYes}},
		{Ask: "どの店舗？", Choices: []mywant.ProposalChoice{appendTo("北新宿店"), appendTo("中野新橋店")}}, // no recommendation
	}
	for i := range ps {
		if !mywant.ValidProposal(ps[i]) {
			t.Fatalf("proposal %d not valid", i)
		}
	}
	s.askPerson(w, "北新宿店 12/14 9:00 の予約", ps)
	s.askPerson(w, "北新宿店 12/14 9:00 の予約", ps) // asked again: once
	if pendingAsks() != 1 {
		t.Fatalf("queued %d", pendingAsks())
	}
	a := s.currentAsk()
	if v, say := a.view(); v.Step != 0 || v.Total != 3 || len(v.Replies) != 2 || v.Replies[0] != askLeaveIt || say == "" {
		t.Fatalf("whole set view %+v %q", v, say)
	}
	if _, ok := s.askReply("今日の天気は？"); ok {
		t.Fatal("an unrelated question taken as an answer")
	}
	// お任せ: the two recommended taken, the one with none asked.
	if _, ok := s.askReply("お任せで"); !ok {
		t.Fatal("お任せ not taken")
	}
	if v, _ := s.currentAsk().view(); v.Question != "どの店舗？" || v.Step != 3 {
		t.Fatalf("not asked the one without a recommendation: %+v", v)
	}
	done, ok := s.askReply("中野新橋店にして")
	if !ok || pendingAsks() != 0 {
		t.Fatalf("not finished: %q %v %d", done, ok, pendingAsks())
	}
	got := askLog(w)
	if len(got) != 3 || got[0] != "1時間前" || got[1] != "calendar" || got[2] != "中野新橋店" {
		t.Fatalf("carried out %v (%s)", got, done)
	}
}

func TestAskSetOneByOne(t *testing.T) {
	s := askTestServer(t)
	w := inquiryTestWant(t, s, "asker2", nil, nil)
	s.askPerson(w, "予約", []mywant.Proposal{
		{Ask: "リマインダーは？", Multi: true, Choices: []mywant.ProposalChoice{appendTo("30分前"), appendTo("1時間前"), appendTo("前日")}, Recommended: []string{"1時間前"}},
		{Ask: "カレンダーに入れますか？", Action: mywant.ProposeAppend, Field: "log", Value: "calendar", Recommended: []string{mywant.ChoiceYes}},
		{Ask: "天気を知らせますか？", Action: mywant.ProposeAppend, Field: "log", Value: "weather", Recommended: []string{mywant.ChoiceNo}},
	})
	s.askReply("ひとつずつ決める")
	// Several at once, in words.
	s.askReply("30分前と前日")
	// Buttons, one by one, then 決定 — on the next multi… here a yes/no:
	s.askReply("いいえ")
	// The rest left to it: 天気 → いいえ (recommended), nothing done.
	if _, ok := s.askReply("あとはお任せ"); !ok || pendingAsks() != 0 {
		t.Fatalf("not finished %d", pendingAsks())
	}
	got := askLog(w)
	if len(got) != 2 || got[0] != "30分前" || got[1] != "前日" {
		t.Fatalf("carried out %v", got)
	}
}

func TestAskMultiByButtonsAndWithdraw(t *testing.T) {
	s := askTestServer(t)
	w := inquiryTestWant(t, s, "asker3", nil, nil)
	s.askPerson(w, "", []mywant.Proposal{
		{Ask: "どれ？", Multi: true, Choices: []mywant.ProposalChoice{appendTo("A"), appendTo("B"), appendTo("C")}},
	})
	s.askReply("A")
	s.askReply("C")
	s.askReply("A") // pressed again: taken back
	if v, _ := s.currentAsk().view(); len(v.Picked) != 1 || v.Picked[0] != "C" {
		t.Fatalf("picked %v", v.Picked)
	}
	s.askReply(askChooseDone)
	if got := askLog(w); len(got) != 1 || got[0] != "C" {
		t.Fatalf("carried out %v", got)
	}
	// A picker sends its choices at once, one of them too.
	s.askPerson(w, "", []mywant.Proposal{
		{Ask: "どれ？2", Multi: true, Choices: []mywant.ProposalChoice{appendTo("A"), appendTo("B"), appendTo("C")}},
	})
	s.askReply("B 決定")
	if got := askLog(w); len(got) != 2 || got[1] != "B" {
		t.Fatalf("carried out %v", got)
	}

	s.askPerson(w, "", []mywant.Proposal{{Ask: "消しますか？", Action: mywant.ProposeAppend, Field: "log", Value: "x"}})
	s.withdrawAsk(w)
	if pendingAsks() != 0 {
		t.Fatal("not withdrawn")
	}
}

func TestAskLearnsTheUsualAnswer(t *testing.T) {
	s := askTestServer(t)
	w := inquiryTestWant(t, s, "asker4", nil, nil)
	remind := func(when string) []mywant.Proposal {
		return []mywant.Proposal{{ID: "remind", Ask: when + " いつリマインドしますか？", Multi: true,
			Choices: []mywant.ProposalChoice{appendTo("30分前"), appendTo("1時間前"), appendTo("前日")}, Recommended: []string{"1時間前"}}}
	}
	// Left to お任せ: says nothing of their own.
	s.askPerson(w, "", remind("12/1"))
	s.askReply("お任せ")
	// Chosen twice: 前日.
	for _, d := range []string{"12/2", "12/3"} {
		s.askPerson(w, "", remind(d))
		s.askReply("前日 決定")
	}
	s.askPerson(w, "", remind("12/4"))
	a := s.currentAsk()
	if r := a.Proposals[0].Recommended; len(r) != 1 || r[0] != "前日" || !a.Learned[0] {
		t.Fatalf("recommended %v learned %v", r, a.Learned)
	}
	if _, say := a.view(); !strings.Contains(say, "いつもの") {
		t.Fatalf("say %q", say)
	}
	// Taken by お任せ now: 前日.
	s.askReply("お任せ")
	if got := askLog(w); got[len(got)-1] != "前日" {
		t.Fatalf("carried out %v", got)
	}
	// Another type's question of the same id learns nothing from these.
	if _, ok := usualAnswer("other", remind("x")[0]); ok {
		t.Fatal("learned across types")
	}
}

// Google's consent asked: its choice carries the page to open (and the want's
// id, for the page to tell it), and choosing it does nothing on the server —
// the consent screen comes back to the callback, which runs the want again.
func TestAskGoogleConsentOpensThePage(t *testing.T) {
	s := askTestServer(t)
	w := inquiryTestWant(t, s, "mailer", nil, nil)
	url := "https://accounts.google.com/o/oauth2/v2/auth?redirect_uri=http%3A%2F%2Flocalhost%3A8080%2Fapi%2Fv1%2Foauth%2Fcallback"
	p := types.GoogleConsentAsk("Gmail には Google の許可が要ります。", url)
	if !mywant.ValidProposal(p) || strings.Contains(p.Ask, "https://") {
		t.Fatalf("ask %+v", p)
	}
	s.askPerson(w, "Gmail の許可", []mywant.Proposal{p})
	v, _ := s.currentAsk().view()
	if v.WantID != w.Metadata.ID || len(v.Choices) != 2 || v.Choices[0].Open != url || v.Choices[1].Open != "" {
		t.Fatalf("view %+v", v)
	}
	done, ok := s.askReply("Google で許可する")
	if !ok || pendingAsks() != 0 || !strings.Contains(done, "開いたページ") {
		t.Fatalf("answer %q %v %d", done, ok, pendingAsks())
	}
}
