package server

import (
	"testing"
	"time"
)

func testAt(v string) time.Time {
	t, err := time.ParseInLocation("2006-01-02 15:04", v, time.Local)
	if err != nil {
		panic(err)
	}
	return t
}

func TestThemeHold(t *testing.T) {
	now := testAt("2026-12-26 14:00")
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
		if got := themeHold(c.kept, "c", "p", w, false, 3, now); got != c.want {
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
