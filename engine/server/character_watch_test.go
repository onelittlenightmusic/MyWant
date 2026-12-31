package server

import (
	"strings"
	"testing"
	"time"

	mywant "mywant/engine/core"

	ws "github.com/onelittlenightmusic/want-spec"
	"gopkg.in/yaml.v3"
)

// What two want types say of when to tell: a booking soon, a usual slot open.
const (
	bookingTell = `
if: is_reserved
at: next_datetime_rfc3339
within: 24h
checkedAt: checked_at
say: "予約は{when}、{next_store}です{asof}。"
open: 予約を見る
once: "{at} {next_store}"
`
	slotTell = `
each: true
at: "{date} {time}"
from: 90m
fresh: 12h
like: {wantType: booking, at: datetime_rfc3339, same: store, hour: 1h, dayKind: true}
unless: {wantType: booking, if: is_reserved, at: next_datetime_rfc3339, checkedAt: checked_at, known: 72h}
say: "いつもの{store}、{when}が空いています{asof}。"
open: 空きを見る
once: "{day} {store}"
`
)

func tellFrom(t *testing.T, text string) mywant.CapabilityTell {
	t.Helper()
	var tell mywant.CapabilityTell
	if err := yaml.Unmarshal([]byte(text), &tell); err != nil {
		t.Fatal(err)
	}
	if err := tell.Check(); err != nil {
		t.Fatal(err)
	}
	return tell
}

func watchOf(state map[string]any, answers ...any) watchRead {
	r := watchRead{ID: "w", Field: func(f string) any { return state[f] }}
	for _, a := range answers {
		r.Answers = append(r.Answers, mywant.ResultHistoryEntry{Result: a})
	}
	return r
}

// What a character that looks after both finds worth telling, and what not.
func TestWatchWord(t *testing.T) {
	tells := map[string]mywant.CapabilityTell{"booking#soon": tellFrom(t, bookingTell), "slots#usual": tellFrom(t, slotTell)}
	tellOf := func(w, c string) (mywant.CapabilityTell, bool) { tell, ok := tells[w+"#"+c]; return tell, ok }
	watch := mywant.CharacterWatch{Triggers: []ws.CharacterTrigger{
		{WantType: "booking", Capability: "soon"}, {WantType: "gone", Capability: "soon"}, {WantType: "slots", Capability: "usual"},
	}}
	now := testAt("2026-12-26 14:00") // a Saturday
	round := func(at, store string) any {
		return map[string]any{"datetime_rfc3339": testAt(at).Format(time.RFC3339), "store": store}
	}
	slot := func(date, at, store string) any {
		return map[string]any{"date": date, "time": at, "store": store}
	}
	type known struct {
		rounds    []any
		state     map[string]any
		slotsSeen time.Time
		noSlots   bool
		noBooking bool
	}
	base := func(f func(*known)) known {
		k := known{
			rounds:    []any{round("2026-11-21 08:00", "駅前"), round("2026-12-05 16:00", "駅前"), round("2026-11-18 19:00", "公園")},
			state:     map[string]any{"checked_at": now.Add(-10 * time.Minute).Format("2006-01-02 15:04"), "is_reserved": false},
			slotsSeen: now.Add(-10 * time.Minute),
		}
		if f != nil {
			f(&k)
		}
		return k
	}
	reserve := func(at string) func(*known) {
		return func(k *known) {
			k.state["is_reserved"], k.state["next_store"] = true, "駅前"
			k.state["next_datetime_rfc3339"] = testAt(at).Format(time.RFC3339)
		}
	}
	for name, c := range map[string]struct {
		k               known
		kind, says, key string
	}{
		"usual slot":          {base(nil), "usual", "いつもの駅前、明日16:00が空いています。", "usual 2026-12-27 駅前"},
		"slots seen earlier":  {base(func(k *known) { k.slotsSeen = testAt("2026-12-26 09:10") }), "usual", "（09:10の時点）。", ""},
		"slots too old":       {base(func(k *known) { k.slotsSeen = now.Add(-13 * time.Hour) }), "", "", ""},
		"reservation unknown": {base(func(k *known) { k.state["checked_at"] = "2026-12-23 06:00" }), "", "", ""},
		"never checked":       {base(func(k *known) { delete(k.state, "checked_at") }), "", "", ""},
		"went yesterday":      {base(func(k *known) { k.rounds = append(k.rounds, round("2026-12-25 16:00", "駅前")) }), "usual", "いつもの駅前、明日16:00", ""},
		"never went":          {base(func(k *known) { k.rounds = nil }), "", "", ""},
		"reserved today":      {base(reserve("2026-12-26 16:00")), "soon", "予約は今日16:00、駅前です。", "soon " + testAt("2026-12-26 16:00").Format(time.RFC3339) + " 駅前"},
		"reserved far off":    {base(reserve("2026-12-30 16:00")), "", "", ""},
		// The last reservation's fields stay when there is none.
		"reservation past": {base(reserve("2026-12-05 16:00")), "usual", "明日16:00", ""},
		"no slots want":    {base(func(k *known) { k.noSlots = true }), "", "", ""},
		"no booking want":  {base(func(k *known) { k.noBooking = true }), "", "", ""},
	} {
		slots := watchOf(nil, []any{
			slot("2026-12-26", "15:00", "駅前"), // too soon to get to
			slot("2026-12-26", "21:00", "駅前"), // not an hour they go
			slot("2026-12-26", "16:00", "公園"), // not their usual store
			slot("2026-12-28", "16:00", "駅前"), // a weekday
			slot("2026-12-27", "16:30", "駅前"),
			slot("2026-12-27", "16:00", "駅前"),
		})
		slots.Answers[0].Timestamp = c.k.slotsSeen
		w, ok := watchWord(watch, tellOf, func(wantType string) (watchRead, bool) {
			switch wantType {
			case "booking":
				return watchOf(c.k.state, c.k.rounds...), !c.k.noBooking
			case "slots":
				return slots, !c.k.noSlots
			}
			t.Fatalf("read %s", wantType)
			return watchRead{}, false
		}, now)
		if ok != (c.kind != "") || w.Kind != c.kind || !strings.Contains(w.Text, c.says) || (c.key != "" && w.Key != c.key) {
			t.Errorf("%s: %v %+v", name, ok, w)
		}
		if ok && (!w.Until.After(now) || w.Yes == "" || w.Later == "" || strings.ContainsAny(w.Text+w.Next, "{}")) {
			t.Errorf("%s: %+v", name, w)
		}
	}
}

// The items' time is when they were first found, not when read back.
func TestWatchItemsAt(t *testing.T) {
	list := func(at string) []any { return []any{map[string]any{"time": at}} }
	at := testAt("2026-12-25 04:08")
	items, seen, id := watchItems([]mywant.ResultHistoryEntry{
		{ID: "out-1", Timestamp: at.Add(-time.Hour), Result: list("15:00")},
		{ID: "out-2", Timestamp: at, Result: list("16:00")},
		{ID: "out-3", Timestamp: at.Add(8 * time.Hour), Result: list("16:00")},
		{Timestamp: at.Add(9 * time.Hour), Status: "failed"},
	}, "")
	if len(items) != 1 || items[0]("time") != "16:00" || !seen.Equal(at) || id != "out-2" {
		t.Errorf("%d items seen %v id %q", len(items), seen, id)
	}
}

// Turned off, it sets nobody off.
func TestTriggerOff(t *testing.T) {
	now, off := testAt("2026-12-26 14:00"), false
	read := func(string) (watchRead, bool) {
		return watchOf(map[string]any{"is_reserved": true, "next_datetime_rfc3339": now.Add(time.Hour).Format(time.RFC3339)}), true
	}
	tellOf := func(string, string) (mywant.CapabilityTell, bool) { return tellFrom(t, bookingTell), true }
	trigger := ws.CharacterTrigger{WantType: "booking", Capability: "soon"}
	if _, ok := watchWord(mywant.CharacterWatch{Triggers: []ws.CharacterTrigger{trigger}}, tellOf, read, now); !ok {
		t.Error("on: not told")
	}
	trigger.Enabled = &off
	if w, ok := watchWord(mywant.CharacterWatch{Triggers: []ws.CharacterTrigger{trigger}}, tellOf, read, now); ok {
		t.Errorf("off: %+v", w)
	}
}

func TestThemeAwake(t *testing.T) {
	for at, want := range map[string]bool{"06:59": false, "07:00": true, "21:59": true, "22:00": false} {
		if got := themeAwake(mywant.CharacterWatch{}, testAt("2026-12-26 "+at)); got != want {
			t.Errorf("%s: %v", at, got)
		}
	}
	if themeAwake(mywant.CharacterWatch{Hours: "9-12"}, testAt("2026-12-26 13:00")) {
		t.Error("past its hours")
	}
}

// The tell's conditions, in a line, as its YAML names them.
func TestTellRule(t *testing.T) {
	got := tellRule(mywant.CapabilityTell{Each: true, At: "{date} {time}", From: "1h", Within: "12h", If: "available",
		Like: &ws.TellHabit{WantType: "smartgolf_check_reserved", Same: "store", Hour: "2h"}})
	want := "each at={date} {time} from=1h within=12h if=available like=smartgolf_check_reserved(same=store hour=2h)"
	if got != want {
		t.Errorf("rule\n got %q\nwant %q", got, want)
	}
}

// A tell with no at is now: told while its if holds, once as its once says.
func TestWatchNowTell(t *testing.T) {
	mail := tellFrom(t, `
each: true
items: emails
if: "subject ~ チェックイン|搭乗 && !read"
say: "{sender}から「{subject}」が来ています。"
open: メールを見る
once: "{id}"
`)
	tellOf := func(w, c string) (mywant.CapabilityTell, bool) { return mail, w == "gmail" }
	watch := mywant.CharacterWatch{Triggers: []ws.CharacterTrigger{{WantType: "gmail", Capability: "travel_mail"}}}
	now := testAt("2026-12-30 19:00")
	read := func(items ...any) func(string) (watchRead, bool) {
		r := watchOf(nil, "未読2通")
		r.Answers[0].Timestamp, r.Answers[0].Fields = now.Add(-time.Minute), map[string]any{"emails": items}
		return func(string) (watchRead, bool) { return r, true }
	}
	m := func(id, sender, subject string, read bool) any {
		return map[string]any{"id": id, "sender": sender, "subject": subject, "read": read}
	}
	w, ok := watchWord(watch, tellOf, read(m("1", "店", "セールのお知らせ", false), m("2", "ANA", "【ANA】チェックインのご案内", false)), now)
	if !ok || w.Text != "ANAから「【ANA】チェックインのご案内」が来ています。" || w.Key != "travel_mail 2" || !w.Until.After(now) {
		t.Fatalf("%v %+v", ok, w)
	}
	if _, ok := watchWord(watch, tellOf, read(m("2", "ANA", "【ANA】チェックインのご案内", true)), now); ok {
		t.Fatal("told of one read")
	}
}

// A tell with usual is told only in the part of the day the person most
// comes to the type in, counted enough.
func TestWatchUsualTell(t *testing.T) {
	saved := storyFacts
	t.Cleanup(func() { storyFacts = saved })
	now := testAt("2026-12-30 21:00")
	storyFacts = &storyFactBook{now: func() time.Time { return now }}
	storyFacts.load(map[string]*statsCounts{
		"p|spotify|夜|2026-12": {N: map[string]int64{"arrive": 12}},
		"p|spotify|昼|2026-12": {N: map[string]int64{"arrive": 4}},
		"q|spotify|夜|2026-12": {N: map[string]int64{"arrive": 3}},
	})
	tell := tellFrom(t, `
usual: {least: 10}
if: "!is_playing"
say: いつもの時間ですね。
once: "{day}"
`)
	tellOf := func(w, c string) (mywant.CapabilityTell, bool) { return tell, true }
	watch := mywant.CharacterWatch{Triggers: []ws.CharacterTrigger{{WantType: "spotify", Capability: "usual_time"}}}
	for _, c := range []struct {
		person string
		at     time.Time
		told   bool
	}{{"p", now, true}, {"p", testAt("2026-12-30 13:00"), false}, {"q", now, false}} {
		read := func(string) (watchRead, bool) {
			return watchRead{ID: "s", Person: c.person, Field: func(string) any { return false }}, true
		}
		if _, ok := watchWord(watch, tellOf, read, c.at); ok != c.told {
			t.Errorf("%s at %v: told %v", c.person, c.at, ok)
		}
	}
}

// A trigger's with: each line told too is a stop of its own want, in order
// (a tour goes to them); one not holding is no stop.
func TestWatchWithStops(t *testing.T) {
	woke := tellFrom(t, `
if: woke_by
say: "おはようございます。"
once: "{woke_by}"
`)
	final := tellFrom(t, `
if: game_final
checkedAt: game_start
fresh: 18h
say: "{team_name} {team_score}-{opponent_score} {opponent_name}"
once: "{game_start}"
`)
	sunny := tellFrom(t, `
if: summary
say: "{summary}"
once: "{summary}"
`)
	tells := map[string]mywant.CapabilityTell{"bed": woke, "game_score": final, "weather": sunny}
	tellOf := func(w, c string) (mywant.CapabilityTell, bool) { v, ok := tells[w]; return v, ok }
	now := testAt("2027-01-04 07:30")
	states := map[string]map[string]any{
		"bed":        {"woke_by": "me"},
		"game_score": {"game_final": true, "game_start": "2027-01-03T21:25Z", "team_name": "49ers", "team_score": 27, "opponent_score": 20, "opponent_name": "Eagles"},
		"weather":    {"summary": "快晴 7°C"},
	}
	read := func(wt string) (watchRead, bool) {
		st, ok := states[wt]
		if !ok {
			return watchRead{}, false
		}
		r := watchOf(st)
		r.ID = "id-" + wt
		return r, true
	}
	watch := mywant.CharacterWatch{Triggers: []ws.CharacterTrigger{{WantType: "bed", Capability: "woke", With: []string{"weather#today", "gmail#travel_mail", "game_score#final"}}}}
	w, ok := watchWord(watch, tellOf, read, now)
	if !ok || w.Text != "おはようございます。\n快晴 7°C\n49ers 27-20 Eagles" {
		t.Fatalf("%v %q", ok, w.Text)
	}
	if len(w.Stops) != 2 || w.Stops[0].WantID != "id-weather" || w.Stops[1].WantID != "id-game_score" || w.Stops[1].Text != "49ers 27-20 Eagles" {
		t.Fatalf("%+v", w.Stops)
	}
	// The game long over (a day and more after kickoff): not told.
	if w, _ := watchWord(watch, tellOf, read, testAt("2027-01-05 07:30")); len(w.Stops) != 1 {
		t.Fatalf("an old game told: %+v", w.Stops)
	}
}

// Of several wants of a type, the one come to most at this part of the day
// (3 times at least); else the last.
func TestWatchUsualWant(t *testing.T) {
	mk := func(id string) *mywant.Want { w := &mywant.Want{}; w.Metadata.ID = id; return w }
	ws3 := []*mywant.Want{mk("a"), mk("b"), mk("c")}
	visits := map[string]int{"a": 5, "b": 2}
	if got := watchUsualWant(ws3, func(id string) int { return visits[id] }); got.Metadata.ID != "a" {
		t.Fatalf("usual: %s", got.Metadata.ID)
	}
	if got := watchUsualWant(ws3, func(string) int { return 2 }); got.Metadata.ID != "c" {
		t.Fatalf("none usual, the last: %s", got.Metadata.ID)
	}
}

// A with-line held back only by an old answer is to be looked up again.
func TestWatchWithStale(t *testing.T) {
	woke := tellFrom(t, `
if: woke_by
say: "おはようございます。"
once: "{woke_by}"
`)
	train := tellFrom(t, `
if: departure
checkedAt: answered_at
fresh: 30m
say: "{departure}発"
once: "{departure}"
`)
	tells := map[string]mywant.CapabilityTell{"bed": woke, "transit_search": train}
	tellOf := func(w, c string) (mywant.CapabilityTell, bool) { v, ok := tells[w]; return v, ok }
	now := testAt("2027-01-04 07:30")
	answered := "2027-01-03T20:00:00+09:00"
	read := func(wt string) (watchRead, bool) {
		st := map[string]any{"woke_by": "me", "departure": "08:12", "answered_at": answered}
		r := watchOf(st)
		r.ID = "id-" + wt
		return r, true
	}
	watch := mywant.CharacterWatch{Triggers: []ws.CharacterTrigger{{WantType: "bed", Capability: "woke", With: []string{"transit_search#commute"}}}}
	w, ok := watchWord(watch, tellOf, read, now)
	if !ok || len(w.Stops) != 0 || len(w.Stale) != 1 || w.Stale[0] != "id-transit_search" {
		t.Fatalf("yesterday's train: %v %+v %v", ok, w.Stops, w.Stale)
	}
	answered = now.Add(-5 * time.Minute).Format(time.RFC3339)
	if w, _ := watchWord(watch, tellOf, read, now); len(w.Stops) != 1 || len(w.Stale) != 0 || w.Stops[0].Text != "08:12発" {
		t.Fatalf("this morning's: %+v %v", w.Stops, w.Stale)
	}
}
