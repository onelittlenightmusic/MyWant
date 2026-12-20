package server

import (
	"context"
	"sync"
	"testing"
	"time"

	mywant "mywant/engine/core"

	ws "github.com/onelittlenightmusic/want-spec"
)

func sampleAnswer(at time.Time) mywant.ResultHistoryEntry {
	return mywant.ResultHistoryEntry{Timestamp: at, Current: true,
		Fields: map[string]any{"leaves": "21:02", "arrives": "21:35", "late": false}}
}

// What is offered is read off the answer, by the type's suggest (fields of
// no type in particular: the engine knows none).
func TestSuggestFromTheAnswer(t *testing.T) {
	answered := time.Date(2026, 12, 13, 12, 33, 0, 0, time.Local)
	caps := []mywant.WantCapabilityDef{
		{Name: "other", Description: "ほかのこと", Suggest: &ws.CapabilitySuggest{If: "late", Fact: "遅れている"}}, // not the engine's to do
		{Name: "restart", Description: "今の時刻で調べ直す（再検索）", Suggest: &ws.CapabilitySuggest{After: "leaves", Fact: "前の答えは{answered_on}の{leaves}発"}},
	}
	all := func(string) bool { return true }
	// Before the train leaves: nothing.
	if _, ok := suggestFrom(caps, all, sampleAnswer(answered), answered.Add(time.Hour), nil, nil); ok {
		t.Fatal("offered before it left")
	}
	sg, ok := suggestFrom(caps, all, sampleAnswer(answered), time.Date(2026, 12, 20, 11, 0, 0, 0, time.Local), nil, nil)
	if !ok || sg.Capability != "restart" || sg.Fact != "前の答えは12/13の21:02発" || sg.Label != "今の時刻で調べ直す" {
		t.Fatalf("offer: %+v %v", sg, ok)
	}
	// Not allowed by spec.answer.visitor: nothing.
	if _, ok := suggestFrom(caps, func(n string) bool { return n != "restart" }, sampleAnswer(answered), answered.AddDate(0, 0, 7), nil, nil); ok {
		t.Fatal("offered what the want does not allow")
	}
	// Before, within.
	c := ws.CapabilitySuggest{Before: "leaves", Within: "60m"}
	if suggestHolds(c, sampleAnswer(answered), answered) || !suggestHolds(c, sampleAnswer(answered), answered.Add(8*time.Hour+10*time.Minute)) {
		t.Fatal("before/within")
	}
	// A field missing from the answer: not offered.
	if _, ok := fillFields("{nothing}発", sampleAnswer(answered)); ok {
		t.Fatal("a missing field filled")
	}
}

func TestCleanSuggestion(t *testing.T) {
	fact := "前の答えは12/13の21:02発"
	if w, ok := cleanSuggestion("「前のは12/13の21:02発だよ。今の時刻で調べ直そうか？」", fact); !ok || w != "前のは12/13の21:02発だよ。今の時刻で調べ直そうか？" {
		t.Fatalf("good: %q %v", w, ok)
	}
	for _, bad := range []string{"11:48発に乗ってね", "きまり: そのわけを言う", "前の答えは古いよ、今すぐ調べ直して、新しい電車の時間をちゃんと確かめて、それから駅までゆっくり歩いて出かけようね"} {
		if w, ok := cleanSuggestion(bad, fact); ok {
			t.Fatalf("bad taken: %q", w)
		}
	}
}

// The flow: made as they step on, said after suggestAfter if still there;
// taken up, one more; not, none more and the bond counts it.
func TestSuggesterFlow(t *testing.T) {
	saved := []time.Duration{suggestAfter, suggestNextAfter, suggestReactWithin}
	defer func() { suggestAfter, suggestNextAfter, suggestReactWithin = saved[0], saved[1], saved[2] }()
	suggestAfter, suggestNextAfter, suggestReactWithin = 80*time.Millisecond, 80*time.Millisecond, 80*time.Millisecond

	store := &wantContextStore{dir: t.TempDir(), now: time.Now}
	g := newWantSuggester(nil, store)
	var mu sync.Mutex
	var said []*suggestion
	g.publish = func(_ string, data any) { mu.Lock(); said = append(said, data.(*suggestion)); mu.Unlock() }
	g.noticeFn = func(*suggestion) {}
	g.generate = func(ctx context.Context, prompt string) (string, modelBy, error) { return "1: 調べ直そうか？", "test", nil }
	caps := []string{"restart", "other"}
	g.candidate = func(want string, offered []string, now time.Time) (*suggestion, string, bool) {
		for _, c := range caps {
			done := false
			for _, o := range offered {
				done = done || o == c
			}
			if !done {
				return &suggestion{Want: want, Capability: c, Label: c, Fact: "古い"}, "乗り換え", true
			}
		}
		return nil, "", false
	}
	ev := func(kind string) {
		e := wcEvent(kind, "chr-a", "want-1", time.Now())
		store.note(e)
		g.note(e)
	}
	count := func() int { mu.Lock(); defer mu.Unlock(); return len(said) }

	// Passed over: nothing said.
	ev(ws.StoryKindWantArrive)
	ev(ws.StoryKindWantLeave)
	time.Sleep(150 * time.Millisecond)
	if count() != 0 {
		t.Fatal("said to one who passed over")
	}
	// Stays: said; taken up by opening the card; one more.
	ev(ws.StoryKindWantArrive)
	time.Sleep(120 * time.Millisecond)
	first := func(i int) *suggestion { mu.Lock(); defer mu.Unlock(); return said[i] }
	if count() != 1 || first(0).Say != "調べ直そうか？" {
		t.Fatalf("first: %d", count())
	}
	ev(ws.StoryKindWantOpen)
	time.Sleep(150 * time.Millisecond)
	if count() != 2 || first(1).Capability != "other" {
		t.Fatalf("second after taken: %d", count())
	}
	// Not taken up: none more; the bond counts it.
	time.Sleep(150 * time.Millisecond)
	store.mu.Lock()
	b := *store.byWant["want-1"].Characters["chr-a"]
	store.mu.Unlock()
	if b.SuggestUnanswered != 1 || b.SuggestQuietUntil != "" {
		t.Fatalf("unanswered: %d %q", b.SuggestUnanswered, b.SuggestQuietUntil)
	}
	// Unanswered again: counted, held back by nothing (suggestQuiet off).
	store.suggestOutcome("want-1", "chr-a", false, time.Now())
	if store.suggestQuiet("want-1", "chr-a", time.Now()) {
		t.Fatal("held back with suggestQuiet off")
	}
}

// Pressed after it was counted not taken up (read, then pressed): taken
// after all, and the count goes back.
func TestSuggestTakenLate(t *testing.T) {
	saved := []time.Duration{suggestAfter, suggestReactWithin}
	defer func() { suggestAfter, suggestReactWithin = saved[0], saved[1] }()
	suggestAfter, suggestReactWithin = 50*time.Millisecond, 50*time.Millisecond
	store := &wantContextStore{dir: t.TempDir(), now: time.Now}
	g := newWantSuggester(nil, store)
	var mu sync.Mutex
	var said []*suggestion
	g.publish = func(_ string, data any) { mu.Lock(); said = append(said, data.(*suggestion)); mu.Unlock() }
	g.noticeFn = func(*suggestion) {}
	g.generate = func(ctx context.Context, prompt string) (string, modelBy, error) { return "1: 調べ直そうか？", "test", nil }
	g.candidate = func(want string, offered []string, now time.Time) (*suggestion, string, bool) {
		return &suggestion{Want: want, Capability: "restart", Fact: "古い"}, "乗り換え", len(offered) == 0
	}
	e := wcEvent(ws.StoryKindWantArrive, "chr-a", "want-1", time.Now())
	store.note(e)
	g.note(e)
	time.Sleep(200 * time.Millisecond) // said, and counted not taken up
	mu.Lock()
	id := said[0].ID
	mu.Unlock()
	if _, ok := g.take(id, "chr-a"); !ok {
		t.Fatal("a late press was not taken")
	}
	store.mu.Lock()
	n := store.byWant["want-1"].Characters["chr-a"].SuggestUnanswered
	store.mu.Unlock()
	if n != 0 {
		t.Fatalf("still counted not taken up: %d", n)
	}
	if _, ok := g.take(id, "chr-a"); ok {
		t.Fatal("taken twice")
	}
}

// Recorded again by a server started again (LastSeen today, About its last
// murmur's time), the answer is still the day it was found: a route found on
// 12/12 has its 16:02 gone; one searched again today is recorded anew.
func TestSuggestAnsweredWhenFound(t *testing.T) {
	found := time.Date(2026, 12, 12, 15, 56, 0, 0, time.Local)
	ans := sampleAnswer(found)
	ans.Fields["leaves"] = "16:02"
	ans.About = "2026-12-20T11:00:00+09:00"
	ans.LastSeen = time.Date(2026, 12, 20, 12, 0, 0, 0, time.Local)
	now := time.Date(2026, 12, 20, 12, 2, 0, 0, time.Local)
	if !suggestHolds(ws.CapabilitySuggest{After: "leaves"}, ans, now) {
		t.Fatal("12/12's 16:02 taken as today's")
	}
	if f, _ := fillFields("{answered_on}", ans); f != "12/12" {
		t.Fatalf("answered_on: %s", f)
	}
	ans.Timestamp = time.Date(2026, 12, 20, 11, 57, 0, 0, time.Local)
	if suggestHolds(ws.CapabilitySuggest{After: "leaves"}, ans, now) {
		t.Fatal("searched today: 16:02 is still to come")
	}
}

func TestSuggestPlain(t *testing.T) {
	sg := &suggestion{Fact: "前の答えは12/12の16:02発", Label: "もう一度検索して最新にする"}
	if w := suggestPlain(sg); w != "前の答えは12/12の16:02発。もう一度検索して最新にする？" {
		t.Fatalf("plain: %q", w)
	}
	if _, ok := cleanSuggestion(suggestPlain(sg), sg.Fact); !ok {
		t.Fatal("the plain words are not taken themselves")
	}
}

// goto: offered with the place its page opens, while the slot is to come.
func TestSuggestGoto(t *testing.T) {
	// starts_at is 07:00 UTC, 16:00 in Japan: the times asked are Japan's, so
	// the test says the same on a machine in any zone (CI runs in UTC).
	jst := time.FixedZone("JST", 9*60*60)
	ans := mywant.ResultHistoryEntry{Timestamp: time.Date(2026, 12, 20, 11, 59, 0, 0, jst), Current: true,
		Fields: map[string]any{"starts_at": "2026-12-20T07:00:00.000Z", "starts": "16:00", "place": "北の店",
			"page": "https://example.com/r", "way": map[string]any{"when": "12/20 16:00"}}}
	caps := []mywant.WantCapabilityDef{
		{Name: "restart", Suggest: &ws.CapabilitySuggest{After: "starts_at", Fact: "いちばん早い{starts}の枠はもう過ぎた"}},
		{Name: "goto", Suggest: &ws.CapabilitySuggest{Before: "starts_at", Fact: "{place}の{starts}が空いてる", Open: &ws.SuggestOpen{URL: "page", GotoValues: "way"}}},
	}
	all := func(string) bool { return true }
	sg, ok := suggestFrom(caps, all, ans, time.Date(2026, 12, 20, 12, 30, 0, 0, jst), nil, nil)
	if !ok || sg.Capability != "goto" || sg.Open == nil || sg.Open.URL != "https://example.com/r" || sg.Fact != "北の店の16:00が空いてる" {
		t.Fatalf("goto: %+v", sg)
	}
	sg, ok = suggestFrom(caps, all, ans, time.Date(2026, 12, 20, 16, 30, 0, 0, jst), nil, nil)
	if !ok || sg.Capability != "restart" {
		t.Fatalf("after the slot: %+v", sg)
	}
	delete(ans.Fields, "page")
	if sg, ok := suggestFrom(caps[1:], all, ans, time.Date(2026, 12, 20, 12, 30, 0, 0, jst), nil, nil); ok {
		t.Fatalf("goto with no page: %+v", sg)
	}
}

// What taking an offer does, as its type says it: walked to another want,
// its card opened, asked of the robot.
func TestSuggestKinds(t *testing.T) {
	ans := sampleAnswer(time.Date(2026, 12, 20, 9, 0, 0, 0, time.Local))
	now := time.Date(2026, 12, 20, 22, 0, 0, 0, time.Local)
	all := func(string) bool { return true }
	walkTo := func(typ string) *suggestPlace {
		if typ == "slots" {
			return &suggestPlace{ID: "w-2", Name: "slots-1"}
		}
		return nil
	}
	kind := func(c mywant.WantCapabilityDef) *suggestion {
		sg, _ := suggestFrom([]mywant.WantCapabilityDef{c}, all, ans, now, walkTo, nil)
		return sg
	}
	if sg := kind(mywant.WantCapabilityDef{Name: "find", Description: "空きを見に行く", Suggest: &ws.CapabilitySuggest{After: "leaves", Fact: "もう過ぎた", Walk: "slots"}}); sg == nil || sg.Kind != suggestKindWalk || sg.Walk.Name != "slots-1" {
		t.Fatalf("walk: %+v", sg)
	}
	if sg := kind(mywant.WantCapabilityDef{Name: "find", Suggest: &ws.CapabilitySuggest{Fact: "x", Walk: "none-here"}}); sg != nil {
		t.Fatalf("walk to a type not on the board: %+v", sg)
	}
	if sg := kind(mywant.WantCapabilityDef{Name: "items", Description: "残りを見る", Suggest: &ws.CapabilitySuggest{Fact: "残り2つ", Show: true}}); sg == nil || sg.Kind != suggestKindShow {
		t.Fatalf("show: %+v", sg)
	}
	sg := kind(mywant.WantCapabilityDef{Name: "rounds", Description: "これまでのラウンドを調べられる — いつ・どこで", Reads: []string{"answers"},
		Suggest: &ws.CapabilitySuggest{After: "leaves", Fact: "練習は終わった"}})
	if sg == nil || sg.Kind != suggestKindAsk || sg.Ask != "これまでのラウンドは？" {
		t.Fatalf("ask: %+v", sg)
	}
	// Nothing the engine can do: not offered.
	if sg := kind(mywant.WantCapabilityDef{Name: "reroute", Attends: []string{"reschedule"}, Suggest: &ws.CapabilitySuggest{Fact: "x"}}); sg != nil {
		t.Fatalf("offered what cannot be done: %+v", sg)
	}
}

// Back after a while, offered afresh; a flicker of the tile's edge is not.
func TestSuggestBackAfterAWhile(t *testing.T) {
	saved := []time.Duration{suggestAfter, suggestReactWithin, suggestFreshAfter}
	defer func() { suggestAfter, suggestReactWithin, suggestFreshAfter = saved[0], saved[1], saved[2] }()
	suggestAfter, suggestReactWithin, suggestFreshAfter = 40*time.Millisecond, 40*time.Millisecond, 150*time.Millisecond
	store := &wantContextStore{dir: t.TempDir(), now: time.Now}
	g := newWantSuggester(nil, store)
	var mu sync.Mutex
	n := 0
	g.publish = func(string, any) { mu.Lock(); n++; mu.Unlock() }
	g.noticeFn = func(*suggestion) {}
	g.generate = func(ctx context.Context, prompt string) (string, modelBy, error) { return "1: 調べ直そうか？", "test", nil }
	g.candidate = func(want string, offered []string, now time.Time) (*suggestion, string, bool) {
		return &suggestion{Want: want, Capability: "restart", Fact: "古い"}, "r", len(offered) == 0
	}
	ev := func(kind string) { e := wcEvent(kind, "chr-a", "want-1", time.Now()); store.note(e); g.note(e) }
	count := func() int { mu.Lock(); defer mu.Unlock(); return n }
	ev(ws.StoryKindWantArrive)
	time.Sleep(120 * time.Millisecond) // said, not taken up
	ev(ws.StoryKindWantLeave)
	ev(ws.StoryKindWantArrive) // a flicker: the same
	time.Sleep(100 * time.Millisecond)
	if count() != 1 {
		t.Fatalf("a flicker offered again: %d", count())
	}
	ev(ws.StoryKindWantLeave)
	time.Sleep(200 * time.Millisecond)
	ev(ws.StoryKindWantArrive) // back after a while
	time.Sleep(100 * time.Millisecond)
	if count() != 2 {
		t.Fatalf("back after a while, not offered: %d", count())
	}
	time.Sleep(200 * time.Millisecond) // its timers done before the timings go back,
	g.mu.Lock() // and seen to be (what they read, under it)
	g.mu.Unlock()
}
