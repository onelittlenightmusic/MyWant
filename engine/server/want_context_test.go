package server

import (
	"encoding/json"
	"os"
	"path/filepath"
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
	for i := 0; i < 8; i++ {
		c.note(wcEvent(ws.StoryKindWantArrive, "chr-a", "want-1", now.Add(time.Duration(i+1)*time.Second)))
	}
	if b, _ := c.bond("want-1", "chr-a"); b["visits"] != 10 || b["milestone"] != "visits_10" {
		t.Fatalf("10th visit: %v %v", b["visits"], b["milestone"])
	}
	c.note(wcEvent(ws.StoryKindWantArrive, "chr-n", "want-1", now))
	for i := 0; i < 2; i++ {
		c.note(wcEvent(storyKindWantChange, "chr-n", "want-1", now))
	}
	c.note(wcEvent(ws.StoryKindWantArrive, "chr-n", "want-1", now.Add(time.Second)))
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
	data, err := os.ReadFile(filepath.Join(dir, "want-1.json"))
	if err != nil {
		t.Fatal(err)
	}
	var wc wantContext
	if err := json.Unmarshal(data, &wc); err != nil || wc.Characters["chr-a"].Visits != 10 {
		t.Fatalf("file: %s", data)
	}
	c2 := &wantContextStore{dir: dir, now: c.now}
	if b, _ := c2.bond("want-1", "chr-a"); b == nil || b["visits"] != 10 {
		t.Fatalf("read back: %v", b)
	}
	before, _ := os.Stat(filepath.Join(dir, "want-1.json"))
	if err := c.flush(); err != nil { // nothing changed: nothing written
		t.Fatal(err)
	}
	after, _ := os.Stat(filepath.Join(dir, "want-1.json"))
	if !before.ModTime().Equal(after.ModTime()) {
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
