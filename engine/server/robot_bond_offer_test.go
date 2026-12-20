package server

import (
	"testing"
	"time"
)

// The offers the bonds give: what comes next five times, what is asked
// three times in this part of the day, what was asked again lately, and what
// the robot heard newer than the person's last time — nothing else.
func TestBondSeeds(t *testing.T) {
	now := time.Date(2026, 12, 20, 18, 0, 0, 0, time.Local) // 夕方
	at := func(d time.Duration) string { return now.Add(-d).Format(time.RFC3339) }
	c := &wantContextStore{now: func() time.Time { return now }, loaded: true, dirty: map[string]bool{},
		lastVisit: map[string]wantVisitSeen{"me": {want: "room", at: now.Add(-time.Minute)}}}
	c.byWant = map[string]*wantContext{
		"room": {Characters: map[string]*wantBond{"me": {Next: map[string]*wantBondTally{
			"golf": {Count: 5, LastAt: at(time.Hour)},
			"once": {Count: 1, LastAt: at(time.Hour)},
		}}}},
		"transit": {Characters: map[string]*wantBond{
			"me": {LastSeenAt: at(3 * time.Hour),
				Asked:      map[string]*wantBondTally{"-": {Count: 3, LastAt: at(24 * time.Hour)}, "x": {Count: 3, LastAt: at(6 * time.Hour)}},
				Unanswered: map[string]wantBondEvent{"route": {Rule: "reask", At: at(time.Hour)}}},
			"robot": {Shared: []wantBondMoment{{At: at(2 * time.Hour), Say: "13:15発"}}},
		}},
		"weather": {Characters: map[string]*wantBond{
			"me":    {LastSeenAt: at(time.Hour)},
			"robot": {Shared: []wantBondMoment{{At: at(2 * time.Hour), Say: "傘"}}},
		}},
	}
	got := map[string]bool{}
	for _, s := range c.bondSeeds("me", "robot", "", now) {
		got[s.rule+":"+s.want+":"+s.capability] = true
	}
	want := []string{"usual_next:golf:", "asked_often:transit:-", "reask:transit:route", "heard:transit:"}
	for _, k := range want {
		if !got[k] {
			t.Errorf("missing %s (got %v)", k, got)
		}
	}
	if len(got) != len(want) {
		t.Errorf("more than the rules give: %v", got)
	}
}
