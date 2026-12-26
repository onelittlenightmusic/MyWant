package server

import (
	"strings"
	"testing"
	"time"

	mywant "mywant/engine/core"
)

func golfAt(v string) time.Time {
	t, err := time.ParseInLocation("2006-01-02 15:04", v, time.Local)
	if err != nil {
		panic(err)
	}
	return t
}

// What the caddie finds worth telling, and what it does not.
func TestGolfWord(t *testing.T) {
	now := golfAt("2026-12-26 14:00") // a Saturday
	rounds := []golfRound{{golfAt("2026-11-21 08:00"), "駅前"}, {golfAt("2026-12-05 16:00"), "駅前"}, {golfAt("2026-11-18 19:00"), "公園"}}
	slots := []golfRound{
		{golfAt("2026-12-26 15:00"), "駅前"},  // too soon to get to
		{golfAt("2026-12-26 21:00"), "駅前"},  // not an hour they go
		{golfAt("2026-12-26 16:00"), "公園"}, // not their usual store
		{golfAt("2026-12-27 16:00"), "駅前"},
	}
	known := func(f func(*golfKnown)) golfKnown {
		k := golfKnown{Rounds: rounds, CheckedAt: now.Add(-10 * time.Minute), Slots: slots, SlotsAt: now.Add(-10 * time.Minute)}
		if f != nil {
			f(&k)
		}
		return k
	}
	reserve := func(at string) func(*golfKnown) {
		return func(k *golfKnown) { k.Reserved, k.Next = true, golfRound{golfAt(at), "駅前"} }
	}
	for name, c := range map[string]struct {
		k    golfKnown
		kind string
		says string
	}{
		"usual slot":          {known(nil), "usual", "前のゴルフから21日。いつもの駅前、明日16:00が空いています。"},
		"slots seen earlier":  {known(func(k *golfKnown) { k.SlotsAt = golfAt("2026-12-26 09:10") }), "usual", "（09:10の時点）"},
		"slots too old":       {known(func(k *golfKnown) { k.SlotsAt = now.Add(-13 * time.Hour) }), "", ""},
		"reservation unknown": {known(func(k *golfKnown) { k.CheckedAt = now.Add(-80 * time.Hour) }), "", ""},
		"went lately":         {known(func(k *golfKnown) { k.Rounds = append(rounds[:3:3], golfRound{golfAt("2026-12-23 16:00"), "駅前"}) }), "", ""},
		"never went":          {known(func(k *golfKnown) { k.Rounds = nil }), "", ""},
		"reserved today":      {known(reserve("2026-12-26 16:00")), "soon", "ゴルフは今日16:00、駅前です。"},
		"reserved far off":    {known(reserve("2026-12-30 16:00")), "", ""},
		// The last reservation's fields stay when there is none.
		"reservation past": {known(reserve("2026-12-05 16:00")), "usual", "明日16:00"},
		"nothing known":    {golfKnown{}, "", ""},
	} {
		w, ok := golfWord(c.k, now)
		if ok != (c.kind != "") || w.Kind != c.kind || !strings.Contains(w.Text, c.says) {
			t.Errorf("%s: %v %+v", name, ok, w)
		}
		if ok && !w.Until.After(now) {
			t.Errorf("%s: until %v", name, w.Until)
		}
	}
}

// The slots' time is when they were first found, not when read back.
func TestGolfSlotsAt(t *testing.T) {
	list := func(at string) []any {
		return []any{map[string]any{"date": "2026-12-27", "time": at, "store": "駅前"}}
	}
	at := golfAt("2026-12-25 04:08")
	slots, seen := golfSlots([]mywant.ResultHistoryEntry{
		{Timestamp: at.Add(-time.Hour), Result: list("15:00")},
		{Timestamp: at, Result: list("16:00")},
		{Timestamp: at.Add(8 * time.Hour), Result: list("16:00")},
		{Timestamp: at.Add(9 * time.Hour), Status: "failed"},
	})
	if len(slots) != 1 || !seen.Equal(at) {
		t.Errorf("%v seen %v", slots, seen)
	}
}

func TestThemeHold(t *testing.T) {
	now := golfAt("2026-12-26 14:00")
	told := func(key, how string, held bool) themeTold {
		return themeTold{At: now.Add(-time.Hour).Format(time.RFC3339), Character: "c", Person: "p", Key: key, How: how, Held: held}
	}
	w := themeWord{Key: "k"}
	for name, c := range map[string]struct {
		kept []themeTold
		want string
	}{
		"new":              {nil, ""},
		"told":             {[]themeTold{told("k", "", false)}, themeHoldTold},
		"enough today":     {[]themeTold{told("1", "", false), told("2", "", false), told("3", "", false)}, themeHoldDay},
		"answers no tells": {[]themeTold{told("1", "", false), told("1", "shown", false), told("1", "yes", false)}, ""},
		"held not counted": {[]themeTold{told("1", "", true), told("2", "", true), told("3", "", true)}, ""},
	} {
		if got := themeHold(c.kept, "c", "p", w, false, now); got != c.want {
			t.Errorf("%s: %q", name, got)
		}
	}
	quiet := 0
	for d := 0; d < 200; d++ {
		if themeQuietDay("c", now.AddDate(0, 0, d).Format(time.DateOnly)) {
			quiet++
		}
	}
	if quiet < 70 || quiet > 130 {
		t.Errorf("quiet days %d of 200", quiet)
	}
}

// Round the tiles, to beside them and not onto them.
func TestPathAround(t *testing.T) {
	wall := func(x, y int) bool { return !(x == 3 && y >= -2 && y <= 2) }
	path := pathAround(themeSpot{0, 0}, themeSpot{6, 0}, 1, wall)
	if len(path) == 0 || path[len(path)-1].from(themeSpot{6, 0}) != 1 {
		t.Fatalf("path %v", path)
	}
	at := themeSpot{0, 0}
	for _, p := range path {
		if !wall(p.x, p.y) || p.from(at) != 1 {
			t.Errorf("step %v → %v", at, p)
		}
		at = p
	}
	if got := pathAround(themeSpot{0, 0}, themeSpot{6, 0}, 1, func(x, y int) bool { return x < 3 }); got != nil {
		t.Errorf("no way: %v", got)
	}
}

// A visit is kept over a restart; its notice opened, it goes on; swept away,
// it is over and is not told again.
func TestThemeVisits(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	reset := func() { themes.Lock(); themes.loaded = false; themes.Unlock() }
	reset()
	defer reset()
	s := &Server{}
	lockThemes()
	themes.visits["c"] = &themeVisit{ID: "v", Character: "c", Person: "p", Notice: "n", Word: themeWord{Key: "k"}}
	keepVisits()
	themes.Unlock()
	reset()
	s.themeNoticeRead("n", "opened")
	lockThemes()
	if v := themes.visits["c"]; v == nil || !v.Read {
		t.Errorf("opened: %+v", v)
	}
	themes.Unlock()
	s.themeNoticeRead("n", "dismissed")
	lockThemes()
	if len(themes.visits) != 0 {
		t.Error("dismissed: still there")
	}
	themes.Unlock()
	if kept := themeKept(); len(kept) != 1 || kept[0].How != "dismissed" {
		t.Errorf("kept %+v", kept)
	}
	if s.themeLeave("v", "yes") {
		t.Error("left twice")
	}
}

func TestThemeUnseen(t *testing.T) {
	now := time.Now()
	came := now.Add(-2 * time.Minute)
	for name, c := range map[string]struct {
		v    *themeVisit
		want bool
	}{
		"nobody came":          {nil, false},
		"closed just before":   {&themeVisit{Here: true, At: came}, true},
		"only just come":       {&themeVisit{Here: true, At: now}, false},
		"seen":                 {&themeVisit{Here: true, At: came, Shown: came}, false},
		"away, told by notice": {&themeVisit{At: came, Notice: "n"}, false},
	} {
		if got := c.v.unseen(now); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}
