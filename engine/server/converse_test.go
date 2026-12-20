package server

import (
	"testing"
	"time"

	mywant "mywant/engine/core"
)

// A pair talks still only while the one that heard listens for the one that
// spoke, and within a week of their talk.
func TestStillTalking(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.Local)
	checklist := &mywant.Want{Metadata: mywant.Metadata{ID: "c", Name: "checklist-instance", Type: "checklist"}}
	chime := &mywant.Want{Metadata: mywant.Metadata{ID: "h", Name: "chime", Type: "chime_effect"},
		Spec: mywant.WantSpec{Hear: []mywant.HearSpec{{Type: "game_score"}}}}
	talk := wantConverse{From: "c", To: "h", At: now.Add(-time.Hour).Format(time.RFC3339)}
	if stillTalking(talk, checklist, chime, now) {
		t.Fatal("a hearer that no longer listens still talking")
	}
	chime.Spec.Hear = append(chime.Spec.Hear, mywant.HearSpec{Type: "checklist"})
	if !stillTalking(talk, checklist, chime, now) {
		t.Fatal("a hearer that listens, an hour ago: not talking")
	}
	byName := &mywant.Want{Metadata: mywant.Metadata{ID: "n", Type: "note"}, Spec: mywant.WantSpec{Hear: []mywant.HearSpec{{Type: "checklist-instance"}}}}
	if !stillTalking(wantConverse{From: "c", To: "n", At: talk.At}, checklist, byName, now) {
		t.Fatal("heard by its name: not talking")
	}
	talk.At = now.Add(-8 * 24 * time.Hour).Format(time.RFC3339)
	if stillTalking(talk, checklist, chime, now) {
		t.Fatal("a week and more since they talked: still talking")
	}
	if stillTalking(talk, nil, chime, now) {
		t.Fatal("one of them gone: still talking")
	}
}
