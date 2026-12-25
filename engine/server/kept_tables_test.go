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

// murmurs.json is taken in once; a murmur said and one heard write its row.
func TestMurmursKeptInTable(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".mywant")
	os.MkdirAll(dir, 0o755)
	old := []ws.Murmur{{Metadata: ws.MurmurMetadata{ID: "murmur-1", At: "2026-12-25T10:00:00+09:00"}, Spec: ws.MurmurSpec{Text: "おはよう"}}}
	b, _ := json.Marshal(old)
	os.WriteFile(filepath.Join(dir, "murmurs.json"), b, 0o644)

	murmursMu.Lock()
	murmurs, murmursLoaded, murmurTable = nil, false, nil
	murmursMu.Unlock()

	m := keepMurmur(ws.Murmur{Spec: ws.MurmurSpec{Text: "こんにちは"}})
	murmurHeard(m.Metadata.ID, ws.MurmurHearing{WantID: "want-x"})

	if _, err := os.Stat(filepath.Join(dir, "murmurs.json.imported")); err != nil {
		t.Fatal("murmurs.json not taken in")
	}
	if n := keptRowCount(t, "murmurs"); n != 2 {
		t.Fatalf("%d rows, want 2", n)
	}
	// Read again as at the next start.
	murmursMu.Lock()
	murmurs, murmursLoaded, murmurTable = nil, false, nil
	loadMurmursLocked()
	got := append([]ws.Murmur(nil), murmurs...)
	murmursMu.Unlock()
	if len(got) != 2 || got[0].Metadata.ID != "murmur-1" || got[1].Spec.Text != "こんにちは" {
		t.Fatalf("read back %+v", got)
	}
	if got[1].Status == nil || len(got[1].Status.HeardBy) != 1 {
		t.Fatal("the hearing was not kept")
	}
	if b, err := backupMadeForTest("murmurs.json"); err != nil || len(b) < 10 {
		t.Fatalf("backup's murmurs.json: %v %q", err, b)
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
	if b, err := backupMadeForTest("notifications.yaml"); err != nil || len(b) < 10 {
		t.Fatalf("backup's notifications.yaml: %v %q", err, b)
	}
}

func backupMadeForTest(rel string) ([]byte, error) { return mywant.BackupMadeFile(rel) }
