package mywant

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

// A world's things database goes into a backup as a consistent copy, its
// side files (-wal, -shm) not beside it.
func TestBackupCarriesWorldThingsDB(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, "worlds", "things", "w.yaml")
	tb, err := WorldThingTable(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := tb.Put("a", []byte(`{"id":"a","catalog":"cities","value":"Nakano"}`)); err != nil {
		t.Fatal(err)
	}
	srcs, err := backupSources(home)
	if err != nil {
		t.Fatal(err)
	}
	var db []byte
	for _, s := range srcs {
		switch s.path {
		case "worlds/things/w.db":
			db = s.data
		case "worlds/things/w.db-wal", "worlds/things/w.db-shm":
			t.Errorf("side file in the backup: %s", s.path)
		}
	}
	if db == nil {
		t.Fatal("w.db not in the backup")
	}
	copyPath := filepath.Join(t.TempDir(), "w.db")
	_ = os.WriteFile(copyPath, db, 0o644)
	c, err := sql.Open("sqlite", "file:"+copyPath)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	var n int
	if err := c.QueryRow(`SELECT count(*) FROM things`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("copy: %d %v", n, err)
	}
	if _, err := os.Stat(filepath.Join(home, "worlds", "things", "w.db")); err != nil {
		t.Fatal(err)
	}
}
