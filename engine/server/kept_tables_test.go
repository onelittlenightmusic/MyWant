package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	ws "github.com/onelittlenightmusic/want-spec"

	mywant "mywant/engine/core"
)

func keptRowCount(t *testing.T, name string) int {
	t.Helper()
	tb, err := mywant.Table(name)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	_ = tb.Each(func(string, []byte) error { n++; return nil })
	return n
}

// murmurs.json is taken in once; a murmur said and one heard write its row
// of the log.
func TestMurmursKeptInTable(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".mywant")
	os.MkdirAll(dir, 0o755)
	old := []ws.Murmur{{Metadata: ws.MurmurMetadata{ID: "murmur-1", At: "2026-12-25T10:00:00+09:00"}, Spec: ws.MurmurSpec{Text: "おはよう"}}}
	b, _ := json.Marshal(old)
	os.WriteFile(filepath.Join(dir, "murmurs.json"), b, 0o644)

	murmursMu.Lock()
	murmurs, murmursLoaded = nil, false
	forgetNoticeStore()
	murmursMu.Unlock()

	m := keepMurmur(ws.Murmur{Spec: ws.MurmurSpec{Text: "こんにちは"}})
	murmurHeard(m.Metadata.ID, ws.MurmurHearing{WantID: "want-x"})

	if _, err := os.Stat(filepath.Join(dir, "murmurs.json.imported")); err != nil {
		t.Fatal("murmurs.json not taken in")
	}
	if n := keptRowCount(t, "notifications"); n != 2 {
		t.Fatalf("%d rows, want 2", n)
	}
	// Read again as at the next start.
	murmursMu.Lock()
	murmurs, murmursLoaded = nil, false
	forgetNoticeStore()
	loadMurmursLocked()
	got := append([]ws.Murmur(nil), murmurs...)
	murmursMu.Unlock()
	if len(got) != 2 || got[0].Metadata.ID != "murmur-1" || got[1].Spec.Text != "こんにちは" {
		t.Fatalf("read back %+v", got)
	}
	if got[1].Status == nil || len(got[1].Status.HeardBy) != 1 {
		t.Fatal("the hearing was not kept")
	}
}

// notifications.yaml is taken in once; a notice and a read are kept.
func TestNotificationsKeptInTable(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".mywant")
	os.MkdirAll(dir, 0o755)
	y, _ := notificationsYAML([]NotificationEntry{{ID: "notif-1", At: "2026-12-25T10:00:00+09:00", Message: "古い", Kind: "alert", TargetType: "want", TargetID: "w1"}})
	os.WriteFile(filepath.Join(dir, "notifications.yaml"), y, 0o644)

	n := newNotificationStore()
	if err := n.Record(NotificationEntry{Message: "新しい", Kind: "alert", TargetType: "want", TargetID: "w2"}); err != nil {
		t.Fatal(err)
	}
	if _, err := n.MarkWantRead("w1"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "notifications.yaml.imported")); err != nil {
		t.Fatal("notifications.yaml not taken in")
	}
	again := newNotificationStore() // the next start
	all := again.All(0)
	if len(all) != 2 || all[0].Message != "新しい" || !all[1].Read {
		t.Fatalf("read back %+v", all)
	}
	if c := again.UnreadWantCounts(); c["w2"] != 1 || c["w1"] != 0 {
		t.Fatalf("unread %v", c)
	}
}

// notices.jsonl and the ratings and reads beside it are taken in once: a
// notice onto the alert of its id, one with no alert a row of its own.
func TestNoticesTakenIntoTheLog(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".mywant")
	os.MkdirAll(dir, 0o755)
	y, _ := notificationsYAML([]NotificationEntry{{ID: "n1", At: "2026-12-25T10:00:00+09:00", Message: "空いた", Kind: "alert", TargetType: "want", TargetID: "w1"}})
	os.WriteFile(filepath.Join(dir, "notifications.yaml"), y, 0o644)
	_ = appendJSONLine(noticesFile(), noticeRecord{ID: "n1", At: "2026-12-25T10:00:00+09:00", WantID: "w1", Want: "golf", Text: "空いた", Timings: []string{"booked"}})
	_ = appendJSONLine(noticesFile(), noticeRecord{ID: "c1", At: "2026-12-25T09:00:00+09:00", Character: "chr-1", Text: "こんにちは"})
	_ = appendJSONLine(noticeRatingsFile(), noticeRating{ID: "n1", At: "2026-12-25T11:00:00+09:00", Rating: "up", Character: "chr-9"})
	_ = appendJSONLine(noticeReadsFile(), noticeRead{ID: "c1", At: "2026-12-25T12:00:00+09:00", By: "opened"})

	n := newNotificationStore()
	all := n.allRows()
	if len(all) != 2 || all[0].ID != "c1" || all[1].ID != "n1" {
		t.Fatalf("rows %+v", all)
	}
	if all[1].Kind != "alert" || all[1].Notice == nil || all[1].Notice.Want != "golf" || all[1].Notice.Rating != "up" || all[1].Notice.RatedBy != "chr-9" {
		t.Fatalf("n1 %+v %+v", all[1], all[1].Notice)
	}
	if all[0].Kind != noticeKind || all[0].FirstRead() != "opened" {
		t.Fatalf("c1 %+v", all[0])
	}
	for _, f := range []string{noticesFile(), noticeRatingsFile(), noticeReadsFile()} {
		if _, err := os.Stat(f + ".imported"); err != nil {
			t.Fatalf("%s not taken in", f)
		}
	}
	if len(n.All(0)) != 1 { // GET /notifications: not the notice told alone
		t.Fatalf("All %+v", n.All(0))
	}
	again := newNotificationStore() // the next start: from the table
	if r, ok := again.Notice("c1"); !ok || r.Character != "chr-1" {
		t.Fatalf("again %+v %v", r, ok)
	}
}

// The murmurs' own table is taken into the log once: a murmur onto the
// alert of its id.
func TestMurmurTableTakenIntoTheLog(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	tb, err := mywant.Table("murmurs")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []ws.Murmur{
		{Metadata: ws.MurmurMetadata{ID: "n1", At: "2026-12-25T10:00:00+09:00"}, Spec: ws.MurmurSpec{Text: "空いた"}},
		{Metadata: ws.MurmurMetadata{ID: "m2", At: "2026-12-25T11:00:00+09:00"}, Spec: ws.MurmurSpec{Text: "聞いた"}},
	} {
		b, _ := json.Marshal(m)
		_ = tb.Put(m.Metadata.ID, b)
	}
	forgetNoticeStore()
	_ = noticeStore().Record(NotificationEntry{ID: "n1", Message: "空いた", Kind: "alert", TargetType: "want", TargetID: "w1"})
	murmursMu.Lock()
	murmurs, murmursLoaded = nil, false
	loadMurmursLocked()
	got := len(murmurs)
	murmursMu.Unlock()
	if got != 2 || keptRowCount(t, "murmurs") != 0 {
		t.Fatalf("murmurs %d, rows left %d", got, keptRowCount(t, "murmurs"))
	}
	rows := noticeStore().allRows()
	if len(rows) != 2 || rows[0].Kind != "alert" || rows[0].Murmur == nil || rows[1].Kind != murmurKind {
		t.Fatalf("rows %+v", rows)
	}
	if c := noticeStore().UnreadWantCounts(); c["w1"] != 1 {
		t.Fatalf("unread %v", c)
	}
}
