package mywant

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// rowWrites counts the rows the database has written since it was opened,
// through SQLite's total_changes().
func rowWrites(t *testing.T, m *memoryDB) int {
	t.Helper()
	var n int
	if err := m.db.QueryRow(`SELECT total_changes()`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func dbBuilder(t *testing.T, wants ...*Want) (*ChainBuilder, *memoryDB) {
	t.Helper()
	cb := newUpdateWantTestBuilder(wants[0])
	cb.config = append(cb.config, wants[1:]...)
	path := filepath.Join(t.TempDir(), "state.db")
	m, err := openMemoryDB(path)
	if err != nil {
		t.Fatal(err)
	}
	cb.memoryPath, cb.memDB = path, m
	return cb, m
}

// The wants written read back as they were, and a write after one want
// changed writes that one row only.
func TestMemoryDBWritesOnlyWhatChanged(t *testing.T) {
	a := &Want{Metadata: Metadata{ID: "want-a", Name: "a", Type: "t"}}
	b := &Want{Metadata: Metadata{ID: "want-b", Name: "b", Type: "t"}}
	a.StoreState("answers", []any{map[string]any{"room": "r1"}})
	b.StoreState("note", "line one\nline two")
	cb, m := dbBuilder(t, a, b)

	bumpStateEpoch()
	cb.writeStatsToMemory()
	if n := rowWrites(t, m); n != 2 {
		t.Fatalf("first write: %d rows, want 2", n)
	}
	got, err := LoadWantsFromMemoryFile(cb.memoryPath)
	if err != nil || len(got) != 2 || got[0].Metadata.Name != "a" || got[1].Metadata.Name != "b" {
		t.Fatalf("read back: %v, %d wants", err, len(got))
	}
	if v := GetState[string](got[1], "note", ""); v != "line one\nline two" {
		t.Fatalf("b's note read back as %v", v)
	}

	bumpStateEpoch()
	cb.writeStatsToMemory() // nothing changed
	if n := rowWrites(t, m); n != 2 {
		t.Fatalf("an unchanged write wrote %d rows", n-2)
	}

	cb.wants["want-a"].want.StoreState("answers", []any{map[string]any{"room": "r2"}}) // the running copy
	bumpStateEpoch()
	cb.writeStatsToMemory()
	if n := rowWrites(t, m); n != 3 {
		t.Fatalf("one want changed, %d rows written", n-2)
	}
}

// A want deleted (taken out of the config) is a row deleted.
func TestMemoryDBDeletesAWantGone(t *testing.T) {
	a := &Want{Metadata: Metadata{ID: "want-a", Name: "a", Type: "t"}}
	b := &Want{Metadata: Metadata{ID: "want-b", Name: "b", Type: "t"}}
	cb, m := dbBuilder(t, a, b)
	bumpStateEpoch()
	cb.writeStatsToMemory()

	cb.config = cb.config[:1]
	if err := cb.copyConfigToMemory(); err != nil {
		t.Fatal(err)
	}
	got, _ := m.load()
	if len(got) != 1 || got[0].Metadata.ID != "want-a" {
		t.Fatalf("after deleting b: %d wants", len(got))
	}
}

// A state.yaml beside the database is taken in once and kept as .imported.
func TestMemoryDBTakesInStateYAML(t *testing.T) {
	dir := t.TempDir()
	a := &Want{Metadata: Metadata{ID: "want-a", Name: "a", Type: "t"}}
	a.StoreState("count", 3)
	data, err := marshalMemory([]*Want{a}, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "state.yaml"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := LoadWantsFromMemoryFile(filepath.Join(dir, "state.db"))
	if err != nil || len(got) != 1 || got[0].Metadata.ID != "want-a" {
		t.Fatalf("taken in: %v, %d wants", err, len(got))
	}
	if v := GetState[int](got[0], "count", 0); v != 3 {
		t.Fatalf("count read back as %d", v)
	}
	if _, err := os.Stat(filepath.Join(dir, "state.yaml")); !os.IsNotExist(err) {
		t.Fatal("state.yaml was left to be taken in again")
	}
	if _, err := os.Stat(filepath.Join(dir, "state.yaml.imported")); err != nil {
		t.Fatal("state.yaml was not kept as .imported")
	}
}

// A log at its cap — the oldest going, a new one last — writes the new row
// and deletes the old one, nothing else; a changed order is numbered again.
func TestKeptTableKeepsPlacesWhileTheOrderHolds(t *testing.T) {
	m, err := openMemoryDB(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	tb, _ := m.table("log")
	rows := func(ids ...string) []KeptRow {
		var out []KeptRow
		for _, id := range ids {
			out = append(out, KeptRow{ID: id, Data: []byte(id)})
		}
		return out
	}
	tb.Sync(rows("a", "b", "c"))
	before := rowWrites(t, m)
	tb.Sync(rows("b", "c", "d"))
	if n := rowWrites(t, m) - before; n != 2 { // d written, a deleted
		t.Fatalf("%d rows written, want 2", n)
	}
	tb.Sync(rows("d", "b", "c")) // reordered
	var got []string
	tb.Each(func(id string, _ []byte) error { got = append(got, id); return nil })
	if fmt := strings.Join(got, ","); fmt != "d,b,c" {
		t.Fatalf("order %s", fmt)
	}
	tb.Put("e", []byte("e"))
	got = nil
	tb.Each(func(id string, _ []byte) error { got = append(got, id); return nil })
	if s := strings.Join(got, ","); s != "d,b,c,e" {
		t.Fatalf("order after put %s", s)
	}
}

// A backup carries the database: a copy, every value under a secret key
// emptied, the rest as it was — every table of it.
func TestBackupStateDBIsACopyWithoutSecrets(t *testing.T) {
	home := t.TempDir()
	m, err := openMemoryDB(filepath.Join(home, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	m.wants().Sync([]KeptRow{{ID: "want-a", Data: []byte(`{"metadata":{"id":"want-a","name":"a"},"spec":{"params":{"api_key":"sk-123","city":"中野"}}}`)}})
	tb, _ := m.table("murmurs")
	tb.Put("murmur-1", []byte(`{"spec":{"text":"こんにちは"}}`))

	data, err := BackupStateDB(home)
	if err != nil {
		t.Fatal(err)
	}
	copyPath := filepath.Join(t.TempDir(), "state.db")
	os.WriteFile(copyPath, data, 0o644)
	c, err := openMemoryDB(copyPath)
	if err != nil {
		t.Fatal(err)
	}
	var row string
	c.wants().Each(func(_ string, d []byte) error { row = string(d); return nil })
	if strings.Contains(row, "sk-123") || !strings.Contains(row, "中野") {
		t.Fatalf("the copy's want: %s", row)
	}
	ct, _ := c.table("murmurs")
	n := 0
	ct.Each(func(string, []byte) error { n++; return nil })
	if n != 1 {
		t.Fatalf("the copy has %d murmurs", n)
	}
	// The server's own database still has it.
	m.wants().Each(func(_ string, d []byte) error { row = string(d); return nil })
	if !strings.Contains(row, "sk-123") {
		t.Fatal("the secret was emptied in the server's database too")
	}
}

// A state.db put back from a backup sets aside the log of the one it
// replaces: that log applied to it would undo it.
func TestRestoredStateDBSetsAsideTheOldLog(t *testing.T) {
	home := t.TempDir()
	for name, body := range map[string]string{"state.db": "old", "state.db-wal": "old log", "state.db-shm": "old shm", BackupPendingDir + "/state.db": "restored"} {
		p := filepath.Join(home, name)
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(body), 0o644)
	}
	if _, err := ApplyPendingRestore(home); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(home, "state.db")); string(b) != "restored" {
		t.Fatalf("state.db is %q", b)
	}
	for _, side := range []string{"-wal", "-shm"} {
		if _, err := os.Stat(filepath.Join(home, "state.db"+side)); !os.IsNotExist(err) {
			t.Fatalf("the old state.db%s is still beside it", side)
		}
		if _, err := os.Stat(filepath.Join(home, "state.db.before-restore"+side)); err != nil {
			t.Fatalf("the old state.db%s was not kept aside", side)
		}
	}
}
