package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	ws "github.com/onelittlenightmusic/want-spec"
)

func wcEvent(kind, character, want string, at time.Time) ws.StoryEvent {
	p := &ws.StoryPlace{Kind: "want", ID: want, Name: "weather-1", Type: "weather"}
	ev := ws.StoryEvent{At: at.Format(time.RFC3339), Character: character, Kind: kind}
	if kind == ws.StoryKindWantLeave {
		ev.From = p
	} else {
		ev.To = p
	}
	return ev
}

func TestWantContextCountsABond(t *testing.T) {
	saved := wantBondStages
	defer func() { wantBondStages = saved }()
	wantBondStages = append(wantBondStages[:0:0], saved...)
	wantBondStages[1].Score, wantBondStages[2].Score, wantBondStages[3].Score = 3, 15, 50
	dir := t.TempDir()
	now := time.Date(2026, 12, 19, 9, 0, 0, 0, time.Local)
	c := &wantContextStore{dir: dir, now: func() time.Time { return now }}

	day1 := now.AddDate(0, 0, -5)
	c.note(wcEvent(ws.StoryKindWantArrive, "chr-a", "want-1", day1))
	c.noteExperience("want-1", "chr-a", 2)
	c.note(wcEvent(ws.StoryKindWantOpen, "chr-a", "want-1", day1.Add(time.Minute)))
	c.note(wcEvent(ws.StoryKindWantLeave, "chr-a", "want-1", day1.Add(10*time.Minute)))
	keep := wcEvent(storyKindMemoryKeep, "chr-a", "want-1", day1.Add(11*time.Minute))
	keep.Detail = map[string]string{"say": "傘を忘れないでね", "mood": "worried"}
	c.note(keep)
	c.note(keep) // the same words again are not a second moment
	// Today: back after five days, and it found 3 answers meanwhile.
	c.note(wcEvent(ws.StoryKindWantArrive, "chr-a", "want-1", now))
	c.noteExperience("want-1", "chr-a", 5)

	bond, key := c.bond("want-1", "chr-a")
	if bond == nil {
		t.Fatal("no bond")
	}
	if bond["visits"] != 2 || bond["looks"] != 1 || bond["heard"] != 2 || bond["time_together_min"] != int64(10) {
		t.Fatalf("counts: %v", bond)
	}
	if bond["days_away"] != 5 || bond["missed"] != 3 || bond["standing"] != true {
		t.Fatalf("away: %v", bond)
	}
	if shared, _ := bond["shared"].([]map[string]any); len(shared) != 1 || shared[0]["say"] != "傘を忘れないでね" {
		t.Fatalf("shared: %v", bond["shared"])
	}
	// score 2 + 2 + 2 + 600/300 = 8: acquainted since the visit before.
	if bond["stage"] != "acquainted" || bond["milestone"] != "stage_acquainted" {
		t.Fatalf("stage: %v %v", bond["stage"], bond["milestone"])
	}
	if key == "" {
		t.Fatal("no voice key")
	}
	// The 10th visit is a milestone; so is a stage reached at a visit.
	at := now
	for i := 0; i < 8; i++ {
		c.note(wcEvent(ws.StoryKindWantLeave, "chr-a", "want-1", at.Add(time.Minute)))
		at = at.Add(time.Minute + wantVisitGap + time.Second)
		c.note(wcEvent(ws.StoryKindWantArrive, "chr-a", "want-1", at))
	}
	if b, _ := c.bond("want-1", "chr-a"); b["visits"] != 10 || b["milestone"] != "visits_10" {
		t.Fatalf("10th visit: %v %v", b["visits"], b["milestone"])
	}
	c.note(wcEvent(ws.StoryKindWantArrive, "chr-n", "want-1", now))
	for i := 0; i < 2; i++ {
		c.note(wcEvent(storyKindWantChange, "chr-n", "want-1", now))
	}
	c.note(wcEvent(ws.StoryKindWantLeave, "chr-n", "want-1", now.Add(time.Minute)))
	c.note(wcEvent(ws.StoryKindWantArrive, "chr-n", "want-1", now.Add(time.Hour)))
	if b, _ := c.bond("want-1", "chr-n"); b["stage"] != "acquainted" || b["milestone"] != "stage_acquainted" {
		t.Fatalf("stage reached: %v %v", b["stage"], b["milestone"])
	}
	if b, _ := c.bond("want-1", "chr-b"); b != nil {
		t.Fatalf("a stranger has a bond: %v", b)
	}

	// Written only what changed, and read back as it was.
	if err := c.flush(); err != nil {
		t.Fatal(err)
	}
	rows, err := c.table("want_bonds")
	if err != nil {
		t.Fatal(err)
	}
	var data []byte
	_ = rows.EachWithPrefix("want-1", func(_ string, d []byte) error { data = d; return nil })
	var wc wantContext
	if err := json.Unmarshal(data, &wc); err != nil || wc.Characters["chr-a"].Visits != 10 {
		t.Fatalf("row: %s", data)
	}
	c2 := &wantContextStore{dir: dir, now: c.now}
	if b, _ := c2.bond("want-1", "chr-a"); b == nil || b["visits"] != 10 {
		t.Fatalf("read back: %v", b)
	}
	db := filepath.Join(dir, "state.db")
	before, _ := os.Stat(db + "-wal")
	if err := c.flush(); err != nil { // nothing changed: nothing written
		t.Fatal(err)
	}
	after, _ := os.Stat(db + "-wal")
	if before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) {
		t.Fatal("an unchanged context was written again")
	}
}

func TestWantContextIgnores(t *testing.T) {
	c := &wantContextStore{dir: t.TempDir(), now: time.Now}
	c.note(wcEvent(ws.StoryKindWantArrive, storyUnknown, "want-1", time.Now()))
	c.note(wcEvent(ws.StoryKindCanvasMove, "chr-a", "want-1", time.Now()))
	robot := wcEvent(ws.StoryKindWantArrive, "chr-a", "want-r", time.Now())
	robot.To.Type = "robot"
	if characterWantTypes["robot"] {
		c.note(robot)
	}
	if len(c.byWant) != 0 {
		t.Fatalf("counted: %v", c.byWant)
	}
}

func TestWantContextFromStories(t *testing.T) {
	stories, dir := t.TempDir(), t.TempDir()
	at := time.Now().Add(-48 * time.Hour)
	if err := os.MkdirAll(filepath.Join(stories, "chr-a"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := appendStoryLines(filepath.Join(stories, "chr-a", at.Format("2006-01-02")+".jsonl"), []ws.StoryEvent{
		wcEvent(ws.StoryKindWantArrive, "chr-a", "want-1", at),
		wcEvent(ws.StoryKindWantExpand, "chr-a", "want-1", at.Add(time.Second)),
	}); err != nil {
		t.Fatal(err)
	}
	c := &wantContextStore{dir: dir, now: time.Now}
	if err := c.fromStories(stories); err != nil {
		t.Fatal(err)
	}
	b, _ := c.bond("want-1", "chr-a")
	if b == nil || b["visits"] != 1 || b["looks"] != 1 || b["standing"] != false {
		t.Fatalf("bond: %v", b)
	}
	// Once only.
	c3 := &wantContextStore{dir: dir, now: time.Now}
	if err := c3.fromStories(stories); err != nil {
		t.Fatal(err)
	}
	if b, _ := c3.bond("want-1", "chr-a"); b["visits"] != 1 {
		t.Fatalf("counted twice: %v", b)
	}
}

// A visit is a stay: stepping back on soon is the same visit, passing over a
// tile is none, and a step off unheard is let go after wantVisitGap.
func TestWantContextVisitIsAStay(t *testing.T) {
	now := time.Date(2026, 12, 19, 9, 0, 0, 0, time.Local)
	c := &wantContextStore{dir: t.TempDir(), now: func() time.Time { return now }}
	ev := func(kind string, at time.Time) { c.note(wcEvent(kind, "chr-a", "want-1", at)) }
	visits := func() int { b, _ := c.bond("want-1", "chr-a"); return b["visits"].(int) }

	ev(ws.StoryKindWantArrive, now)
	ev(ws.StoryKindWantArrive, now.Add(5*time.Second)) // on it still
	ev(ws.StoryKindWantLeave, now.Add(time.Minute))
	ev(ws.StoryKindWantArrive, now.Add(10*time.Minute)) // back soon
	ev(ws.StoryKindWantLeave, now.Add(11*time.Minute))
	if visits() != 1 {
		t.Fatalf("one stay: %d visits", visits())
	}
	ev(ws.StoryKindWantOpen, now.Add(10*time.Minute))
	ev(ws.StoryKindWantOpen, now.Add(10*time.Minute+time.Second))
	if b, _ := c.bond("want-1", "chr-a"); b["looks"] != 1 {
		t.Fatalf("one look a visit: %v", b["looks"])
	}
	// Passed over an hour later: no visit, and no visit's end.
	ev(ws.StoryKindWantArrive, now.Add(time.Hour))
	ev(ws.StoryKindWantLeave, now.Add(time.Hour+time.Second))
	if visits() != 1 {
		t.Fatalf("a pass: %d visits", visits())
	}
	ev(ws.StoryKindWantArrive, now.Add(time.Hour+2*time.Second))
	ev(ws.StoryKindWantOpen, now.Add(time.Hour+2*time.Second))
	ev(ws.StoryKindWantLeave, now.Add(time.Hour+3*time.Second))
	if b, _ := c.bond("want-1", "chr-a"); b["looks"] != 1 || b["visits"] != 1 {
		t.Fatalf("a pass's look: %v", b)
	}
	ev(ws.StoryKindWantArrive, now.Add(time.Hour+5*time.Second))
	if visits() != 2 {
		t.Fatalf("a visit after a pass: %d visits", visits())
	}
	// On it, never heard to step off: a new visit after wantVisitGap.
	ev(ws.StoryKindWantArrive, now.Add(3*time.Hour))
	if visits() != 3 {
		t.Fatalf("a step off unheard: %d visits", visits())
	}

	// The greeting of the visit holds while back within it.
	c2 := &wantContextStore{dir: t.TempDir(), now: func() time.Time { return now }}
	c2.note(wcEvent(ws.StoryKindWantArrive, "chr-a", "want-1", now))
	b := c2.byWant["want-1"].Characters["chr-a"]
	b.Greetings = map[string]string{"first": "はじめまして"}
	c2.note(wcEvent(ws.StoryKindWantLeave, "chr-a", "want-1", now.Add(time.Minute)))
	now = now.Add(5 * time.Minute)
	if g := c2.greeting("want-1", "chr-a"); g != "はじめまして" {
		t.Fatalf("back within the visit: %q", g)
	}
	// Made ahead on leaving: the next visit's, not this one's.
	if occ, _ := b.occasionOf(b.aheadAt(now)); occ.Key == "first" {
		t.Fatalf("ahead: %v", occ)
	}
}

// What is kept besides counts is kept by a rule, and names it.
func TestWantContextKeepsByRule(t *testing.T) {
	now := time.Date(2026, 12, 19, 9, 0, 0, 0, time.Local)
	c := &wantContextStore{dir: t.TempDir(), now: func() time.Time { return now }}
	p := &ws.StoryPlace{Kind: "want", ID: "want-1", Name: "golf"}
	act := func(action string) {
		c.note(ws.StoryEvent{At: now.Format(time.RFC3339), Character: "chr-a", Kind: ws.StoryKindActDone, To: p,
			Detail: map[string]string{"action": action, "phase": "Succeeded", "capability": "rounds"}})
	}
	turn := func(outcome string) {
		c.note(ws.StoryEvent{At: now.Format(time.RFC3339), Character: "chr-a", Kind: ws.StoryKindTurnOutcome,
			Detail: map[string]string{"outcome": outcome, "plan.capability": "rounds", "shown": "want-1", "question": "ラウンドは？"}})
	}
	act("new")
	act("existing")
	act("existing") // the first answer only
	turn("reask")
	b, _ := c.bond("want-1", "chr-a")
	moments, _ := b["moments"].([]map[string]any)
	if len(moments) != 2 || moments[0]["rule"] != "made" || moments[1]["rule"] != "first_answer" || moments[1]["why"] == "" {
		t.Fatalf("moments: %v", b["moments"])
	}
	un, _ := b["unanswered"].([]map[string]any)
	if len(un) != 1 || un[0]["capability"] != "rounds" {
		t.Fatalf("unanswered: %v", b["unanswered"])
	}
	if b["last_seen_at"] != "" || b["visits"] != 0 {
		t.Fatalf("asked from afar counted as being there: %v", b)
	}
	data, _ := json.Marshal(c.byWant["want-1"])
	if strings.Contains(string(data), "ラウンドは") {
		t.Fatalf("the question's words kept: %s", data)
	}
	turn("success")
	if b, _ := c.bond("want-1", "chr-a"); b["unanswered"] != nil {
		t.Fatalf("answered, still unanswered: %v", b["unanswered"])
	}
}

// Counted by an older rule: counted again, the greetings made kept.
func TestWantContextCountsAgain(t *testing.T) {
	stories, dir := t.TempDir(), t.TempDir()
	at := time.Now().Add(-48 * time.Hour)
	os.MkdirAll(filepath.Join(stories, "chr-a"), 0755)
	appendStoryLines(filepath.Join(stories, "chr-a", at.Format("2006-01-02")+".jsonl"), []ws.StoryEvent{
		wcEvent(ws.StoryKindWantArrive, "chr-a", "want-1", at),
		wcEvent(ws.StoryKindWantLeave, "chr-a", "want-1", at.Add(time.Second)),
		wcEvent(ws.StoryKindWantArrive, "chr-a", "want-1", at.Add(2*time.Second)),
	})
	old := `{"want":"want-1","characters":{"chr-a":{"visits":2,"greetings":{"first":"はじめまして"}}}}`
	os.WriteFile(filepath.Join(dir, "want-1.json"), []byte(old), 0644)
	gone := `{"want":"want-9","characters":{"chr-a":{"visits":7}}}`
	os.WriteFile(filepath.Join(dir, "want-9.json"), []byte(gone), 0644)
	c := &wantContextStore{dir: dir, now: time.Now}
	if err := c.fromStories(stories); err != nil {
		t.Fatal(err)
	}
	b := c.byWant["want-1"].Characters["chr-a"]
	if b.Visits != 1 || b.Greetings["first"] != "はじめまして" {
		t.Fatalf("counted again: %+v", b)
	}
	if c.byWant["want-9"] == nil || c.byWant["want-9"].Characters["chr-a"].Visits != 7 {
		t.Fatal("a context the stories no longer hold was lost")
	}
}

// The rest kept by rule: what is asked often, what was told while away,
// a value set again and again, the want gone on to next.
func TestWantContextKeepsTheRest(t *testing.T) {
	now := time.Date(2026, 12, 19, 9, 0, 0, 0, time.Local)
	c := &wantContextStore{dir: t.TempDir(), now: func() time.Time { return now }}
	place := func(id string) *ws.StoryPlace { return &ws.StoryPlace{Kind: "want", ID: id, Name: id + "-name"} }
	at := now.Add(-time.Hour)
	visit := func(id string, stay time.Duration) {
		c.note(ws.StoryEvent{At: at.Format(time.RFC3339), Character: "chr-a", Kind: ws.StoryKindWantArrive, To: place(id)})
		at = at.Add(stay)
		c.note(ws.StoryEvent{At: at.Format(time.RFC3339), Character: "chr-a", Kind: ws.StoryKindWantLeave, From: place(id)})
		at = at.Add(time.Minute)
	}
	for i := 0; i < 5; i++ {
		visit("weather", time.Minute)
		visit("passed", time.Second) // passed over on the way: not next
		visit("transit", time.Minute)
		at = at.Add(wantVisitGap + time.Minute)
	}
	b, _ := c.bond("weather", "chr-a")
	next, _ := b["usual_next"].([]map[string]any)
	if len(next) != 1 || next[0]["want"] != "transit" || next[0]["count"] != 5 || next[0]["name"] != "transit-name" {
		t.Fatalf("usual_next: %v", b["usual_next"])
	}
	for i := 0; i < 3; i++ {
		c.note(ws.StoryEvent{At: now.Format(time.RFC3339), Character: "chr-a", Kind: ws.StoryKindTurnOutcome,
			Detail: map[string]string{"outcome": "success", "plan.capability": "forecast", "shown": "weather"}})
	}
	for _, v := range []string{"東京", "中野", "中野", "中野"} {
		c.note(ws.StoryEvent{At: now.Format(time.RFC3339), Character: "chr-a", Kind: storyKindWantChange, To: place("weather"),
			Detail: map[string]string{"param.city": v}})
	}
	c.note(ws.StoryEvent{At: now.Format(time.RFC3339), Character: "chr-a", Kind: storyKindCharacterTiming, To: place("weather"),
		Detail: map[string]string{"timing": "uneasy", "said": "雨が降りそう", "notify": "true"}})
	b, _ = c.bond("weather", "chr-a")
	if a, _ := b["asked_often"].([]map[string]any); len(a) != 1 || a[0]["capability"] != "forecast" {
		t.Fatalf("asked_often: %v", b["asked_often"])
	}
	if p, _ := b["preferences"].([]map[string]any); len(p) != 1 || p[0]["param"] != "city" || p[0]["value"] != "中野" || p[0]["count"] != 3 {
		t.Fatalf("preferences: %v", b["preferences"])
	}
	if told, _ := b["told"].(map[string]any); told == nil || told["said"] != "雨が降りそう" {
		t.Fatalf("told: %v", b["told"])
	}
	// Said at their next visit: done.
	at = now
	visit("weather", time.Minute)
	if b, _ := c.bond("weather", "chr-a"); b["told"] != nil {
		t.Fatalf("told after the visit: %v", b["told"])
	}
	// Not asked for a month: let go.
	now = now.Add(31 * 24 * time.Hour)
	if b, _ := c.bond("weather", "chr-a"); b["asked_often"] != nil || b["usual_next"] != nil || b["preferences"] == nil {
		t.Fatalf("a month on: %v %v %v", b["asked_often"], b["usual_next"], b["preferences"])
	}
}
