package server

import (
	"testing"
	"time"

	mywant "mywant/engine/core"
)

func slotAnswer(keys ...string) mywant.ResultHistoryEntry {
	var items []mywant.ChangeItem
	for _, k := range keys {
		items = append(items, mywant.ChangeItem{Key: k, Labels: map[string]string{
			mywant.MurmurLabelPlace: "中野新橋店", mywant.MurmurLabelTime: "2099-01-01T06:00:00"}})
	}
	return mywant.ResultHistoryEntry{ID: "out-1", Timestamp: time.Now(),
		Change: []mywant.Change{{Kind: mywant.ChangeAdded, Field: "slots", Items: items}}}
}

// A slot added is one event row, unread; said again it is the same row.
// A row telling of it, once it reaches the person, reads it — and an
// offer or a question on it is not made again; a new slot is.
func TestEventReadOnceTold(t *testing.T) {
	s := slotTestServer(t)
	golf := wantAt("golf", "smartgolf_list_available", 0, 0)
	s.notifications.noteEvents(golf, slotAnswer("s1"), "")
	s.notifications.noteEvents(golf, slotAnswer("s1"), "")
	if fresh, tracked := s.notifications.unreadEvents("golf", 0); !tracked || len(fresh) != 1 || fresh[0] != "s1" {
		t.Fatalf("unread %v %v", fresh, tracked)
	}
	if n := len(s.notifications.All(0)); n != 0 {
		t.Fatalf("event rows in the log's list: %d", n)
	}
	// The want's notice of it, heard near: told.
	noteNotice(noticeRecord{ID: "n1", WantID: "golf", Want: "golf", Text: "中野新橋店の06:00が空いてるよ",
		Hearers: []string{"me"}, Labels: map[string]string{itemsLabel: "s1"}})
	_ = s.notifications.NoteRead("n1", "near")
	waitFor(t, func() bool { return s.notifications.eventRead("golf", "s1") }, "told")
	e := rowOf(eventRowID("golf", "s1"))
	if e.FirstRead() != "told" || len(e.Links) != 1 || e.Links[0].ID != "n1" {
		t.Fatalf("event row %+v", e)
	}
	if fresh, _ := s.notifications.unreadEvents("golf", 0); len(fresh) != 0 {
		t.Fatalf("still unread %v", fresh)
	}
	// A new slot: unread, offered on.
	s.notifications.noteEvents(golf, slotAnswer("s2"), "")
	if fresh, _ := s.notifications.unreadEvents("golf", 0); len(fresh) != 1 || fresh[0] != "s2" {
		t.Fatalf("new slot %v", fresh)
	}
}

// Shown on a screen only, superseded or left: not told.
func TestEventNotReadWhenOnlyShown(t *testing.T) {
	s := slotTestServer(t)
	s.notifications.noteEvents(wantAt("golf", "x", 0, 0), slotAnswer("s1"), "")
	noteNotice(noticeRecord{ID: "n1", WantID: "golf", Want: "golf", Text: "空いてるよ", Labels: map[string]string{itemsLabel: "s1"}})
	_ = s.notifications.NoteRead("n1", "shown")
	time.Sleep(50 * time.Millisecond)
	if s.notifications.eventRead("golf", "s1") {
		t.Fatal("shown only, read")
	}
}

// A slot whose time has gone by is over, told or not.
func TestEventOverWhenItsTimeHasGone(t *testing.T) {
	s := slotTestServer(t)
	out := slotAnswer("old")
	out.Change[0].Items[0].Labels[mywant.MurmurLabelTime] = "2020-01-01T06:00:00"
	s.notifications.noteEvents(wantAt("golf", "x", 0, 0), out, "")
	if !s.notifications.eventRead("golf", "old") {
		t.Fatal("past slot not over")
	}
	if fresh, tracked := s.notifications.unreadEvents("golf", 0); !tracked || len(fresh) != 0 {
		t.Fatalf("past slot unread %v", fresh)
	}
}

// The robot does not ask about a slot told already; it asks about one not.
func TestAskSkipsToldItems(t *testing.T) {
	s := askTestServer(t)
	s.notifications = noticeStore()
	s.notifications.noteEvents(wantAt("golf", "x", 0, 0), slotAnswer("s1", "s2"), "")
	_ = s.notifications.readEvents("golf", []string{"s1"}, "told", rowReader{Character: "me"}, "")
	robot := inquiryTestWant(t, s, "asker", nil, nil)
	heard := &mywant.HeardMurmur{MurmurID: "m", FromID: "golf", FromName: "golf"}
	s.askPersonHeard(robot, "t", []mywant.Proposal{{Ask: "s1 を予約？", About: "s1"}}, heard)
	if a := s.currentAsk(); a != nil {
		t.Fatalf("asked about a told slot: %+v", a)
	}
	s.askPersonHeard(robot, "t", []mywant.Proposal{{Ask: "s2 を予約？", About: "s2"}}, heard)
	a := s.currentAsk()
	if a == nil || a.ItemsOf != "golf" || len(a.Items) != 1 || a.Items[0] != "s2" {
		t.Fatalf("ask %+v", a)
	}
}

// A time gone by is a happening of its own: an event row, unread until told;
// told, it is not offered again; the next time gone by is new.
func TestPassedIsAnEvent(t *testing.T) {
	s := slotTestServer(t)
	at := time.Date(2026, 12, 29, 13, 0, 0, 0, time.Local)
	k := passedEventKey(at)
	s.notifications.noteEvent("golf", "x", k, "13:00の枠はもう過ぎた")
	s.notifications.noteEvent("golf", "x", k, "13:00の枠はもう過ぎた")
	if s.notifications.eventRead("golf", k) {
		t.Fatal("read before told")
	}
	noteNotice(noticeRecord{ID: "o1", WantID: "golf", Want: "golf", Text: "探し直す？", Hearers: []string{"me"},
		Labels: map[string]string{itemsLabel: k}})
	_ = s.notifications.answerRow("o1", "いいえ", rowReader{Character: "me", How: "answered"})
	waitFor(t, func() bool { return s.notifications.eventRead("golf", k) }, "told")
	if s.notifications.eventRead("golf", passedEventKey(at.Add(2*time.Hour))) {
		t.Fatal("the next one read")
	}
}
