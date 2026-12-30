package server

import (
	"os"
	"testing"
	"time"
)

func TestDecisionsAreTheRobotsStory(t *testing.T) {
	now := time.Now()
	old := initiativeRecord{ID: "init-old", At: now.Add(-30 * 24 * time.Hour).Format(time.RFC3339), Event: "output", State: "古い", Did: "stay"}
	rec := initiativeRecord{ID: "init-t1", At: now.Add(-time.Hour).Format(time.RFC3339), Event: "output", State: "天気が変わった", Did: "report"}
	// From the files of before: only the learning window's is taken in.
	if err := appendJSONLine(initiativeHomeFile("robot-initiative.jsonl"), old); err != nil {
		t.Fatal(err)
	}
	_ = appendJSONLine(initiativeHomeFile("robot-initiative.jsonl"), rec)
	_ = appendJSONLine(initiativeHomeFile("robot-initiative-labels.jsonl"), initiativeLabel{ID: "init-t1", At: rec.At,
		Gold: map[string]string{newsQuestionID: "news"}, By: "person"})
	takeInDecisionFiles(now)
	if _, err := os.Stat(initiativeHomeFile("robot-initiative.jsonl.imported")); err != nil {
		t.Fatalf("not renamed: %v", err)
	}
	ids := map[string]bool{}
	eachDecision(learnSince(now), func(r initiativeRecord) { ids[r.ID] = true })
	if !ids["init-t1"] || ids["init-old"] {
		t.Fatalf("decisions: %v", ids)
	}
	if l := initiativeLabels()["init-t1"]; l.gold()[newsQuestionID] != "news" {
		t.Fatalf("label: %+v", l)
	}
	recent, _, _ := initiativeTrainingRows(now)
	found := false
	for _, r := range recent {
		found = found || r["state"] == "天気が変わった"
	}
	if !found {
		t.Fatalf("training rows: %v", recent)
	}
}

func TestPushDecisionsAreTheRobotsStory(t *testing.T) {
	now := time.Now()
	d := pushDecision{At: now.Add(-time.Hour).Format(time.RFC3339), WantID: "want-p1", Want: "spotify", WantType: "spotify",
		Text: "出来事", Choice: "routine", Probs: map[string]float64{"news": 0.12}, Min: 0.3, Push: "held", Reason: "routine", By: "laya@test"}
	keepPushDecision(d)
	found := false
	evs, _ := story.read(robotCharacterID, storyQuery{since: now.Add(-2 * time.Hour), until: now.Add(time.Minute),
		kinds: map[string]bool{storyKindRobotPush: true}})
	for _, ev := range evs {
		found = found || (ev.Detail["want"] == "want-p1" && ev.Detail["push"] == "held" && ev.Detail["p_news"] == "0.120")
	}
	if !found {
		t.Fatalf("push decision not in the story: %v", evs)
	}
}
