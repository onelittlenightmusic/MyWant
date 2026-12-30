package server

// robot_decisions.go — the robot's decisions and their labels, kept in its
// story as any character's doings are (stories/robot/<day>.jsonl). The kinds
// are any character's: whose decision it is, is the event's character.
//
//	decide        a decision: what it read, what it was asked, what it did
//	              (the initiativeRecord, whole, in detail.record)
//	label         what came of one (the initiativeLabel, in detail.label;
//	              ref, the decision)
//	push          whether a want's new answer lit the phone (push_news.go:
//	              the pushDecision, its fields in detail)
//
// So they are gzipped and let go as the story is (story.go), and counted
// each hour with it (stats_batch.go). Laya learns from the last
// initiativeLearnWindow of them; what is older is in the statistics.
//
// Before, they were robot-initiative.jsonl and robot-initiative-labels.jsonl
// in ~/.mywant: taken in once (the last window's), renamed .imported.
// push-decisions.jsonl, read by nothing, was let go.

import (
	"encoding/json"
	"log"
	"os"
	"strconv"
	"time"

	ws "github.com/onelittlenightmusic/want-spec"
)

const (
	storyKindRobotDecide = "decide"
	storyKindRobotLabel  = "label"
	storyKindRobotPush   = "push"
)

// The names these had for a day (v0.17.236), read still.
var storyKindsBefore = map[string]string{"robot.decide": storyKindRobotDecide, "robot.label": storyKindRobotLabel, "robot.push": storyKindRobotPush}

// decisionKind is an event's kind under its name now.
func decisionKind(kind string) string {
	if k, ok := storyKindsBefore[kind]; ok {
		return k
	}
	return kind
}

// keepDecision puts a decision in the robot's story.
func keepDecision(rec initiativeRecord) {
	data, err := json.Marshal(rec)
	if err != nil {
		return
	}
	at := rec.At
	if at == "" {
		at = time.Now().Format(time.RFC3339)
	}
	story.add(ws.StoryEvent{At: at, Character: robotCharacterID, Kind: storyKindRobotDecide, Ref: rec.ID,
		Detail: map[string]string{"event": rec.Event, "did": rec.Did, "want": rec.WantID, "want_type": rec.WantType,
			"record": string(data)}})
}

// keepLabel puts a decision's label in the robot's story.
func keepLabel(l initiativeLabel) error {
	if l.At == "" {
		l.At = time.Now().Format(time.RFC3339)
	}
	data, err := json.Marshal(l)
	if err != nil {
		return err
	}
	story.add(ws.StoryEvent{At: l.At, Character: robotCharacterID, Kind: storyKindRobotLabel, Ref: l.ID,
		Detail: map[string]string{"by": l.By, "label": string(data)}})
	return nil
}

// robotStory reads the robot's decisions and labels since then.
func robotStory(since time.Time, fn func(ev ws.StoryEvent)) {
	evs, err := story.read(robotCharacterID, storyQuery{since: since, until: time.Now().Add(time.Minute),
		kinds: map[string]bool{storyKindRobotDecide: true, storyKindRobotLabel: true, "robot.decide": true, "robot.label": true}})
	if err != nil {
		log.Printf("[initiative] the robot's story: %v", err)
		return
	}
	for _, ev := range evs {
		ev.Kind = decisionKind(ev.Kind)
		fn(ev)
	}
}

// eachDecision calls fn with each decision since then, oldest first.
func eachDecision(since time.Time, fn func(initiativeRecord)) {
	robotStory(since, func(ev ws.StoryEvent) {
		if ev.Kind != storyKindRobotDecide {
			return
		}
		var rec initiativeRecord
		if json.Unmarshal([]byte(ev.Detail["record"]), &rec) == nil {
			fn(rec)
		}
	})
}

// labelsSince is the label of each decision given since then, the last
// one given winning.
func labelsSince(since time.Time) map[string]initiativeLabel {
	out := map[string]initiativeLabel{}
	robotStory(since, func(ev ws.StoryEvent) {
		if ev.Kind != storyKindRobotLabel {
			return
		}
		var l initiativeLabel
		if json.Unmarshal([]byte(ev.Detail["label"]), &l) == nil {
			out[l.ID] = l
		}
	})
	return out
}

// learnSince is from when the decisions are read to learn and label.
func learnSince(now time.Time) time.Time {
	return now.Add(-initiativeLearnWindow() - initiativeLabelWait())
}

// takeInDecisionFiles moves the last window's decisions and labels from the
// files of before into the robot's story, once.
func takeInDecisionFiles(now time.Time) {
	logPath := initiativeHomeFile("robot-initiative.jsonl")
	labelPath := initiativeHomeFile("robot-initiative-labels.jsonl")
	if _, err := os.Stat(logPath); err != nil {
		return
	}
	since := learnSince(now)
	ids := map[string]bool{}
	n, m := 0, 0
	readJSONLines(logPath, func(rec initiativeRecord) {
		if at, err := time.Parse(time.RFC3339, rec.At); err == nil && !at.Before(since) {
			keepDecision(rec)
			ids[rec.ID] = true
			n++
		}
	})
	readJSONLines(labelPath, func(l initiativeLabel) {
		if ids[l.ID] {
			_ = keepLabel(l)
			m++
		}
	})
	if err := story.flush(); err != nil {
		log.Printf("[initiative] taking in the decisions: %v", err)
		return
	}
	for _, p := range []string{logPath, labelPath} {
		if _, err := os.Stat(p); err == nil {
			_ = os.Rename(p, p+".imported")
		}
	}
	log.Printf("[initiative] %d decisions and %d labels taken into the robot's story", n, m)
}

// keepPushDecision puts a push decision in the robot's story.
func keepPushDecision(d pushDecision) {
	detail := map[string]string{"want": d.WantID, "want_name": d.Want, "want_type": d.WantType, "text": d.Text,
		"choice": d.Choice, "push": d.Push, "reason": d.Reason, "by": d.By,
		"min": strconv.FormatFloat(d.Min, 'f', 2, 64), "ms": strconv.FormatInt(d.Ms, 10)}
	if p, ok := d.Probs["news"]; ok {
		detail["p_news"] = strconv.FormatFloat(p, 'f', 3, 64)
	}
	if d.Error != "" {
		detail["error"] = d.Error
	}
	for k, v := range detail {
		if v == "" {
			delete(detail, k)
		}
	}
	story.add(ws.StoryEvent{At: d.At, Character: robotCharacterID, Kind: storyKindRobotPush, Detail: detail})
}
