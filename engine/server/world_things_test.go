package server

import (
	"os"
	"path/filepath"
	"testing"
)

// A world's things are kept in its own database: the files from before taken
// in, a copy made under another name, a bundle read and written whole, and a
// switch of world reading the other one.
func TestWorldThingsKeptInItsDatabase(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "worlds")
	things := filepath.Join(dir, "things")
	_ = os.MkdirAll(things, 0o755)
	_ = os.WriteFile(worldThingsPath(dir, "w1"), []byte("version: 2\nthings:\n  - {id: a, catalog: cities, value: Nakano}\n  - {id: b, catalog: stations, value: Ogikubo}\n"), 0o644)
	_ = os.WriteFile(worldThingLabelsPath(dir, "w1"), []byte("cities::Nakano: {x: \"3\"}\n"), 0o644)
	_ = os.WriteFile(filepath.Join(things, "w1-reads.yaml"), []byte("Nakano: {lastRead: \"2026-12-30T10:00:00+09:00\"}\n"), 0o644)

	ts, ls, rs := newThingStore(), newThingLabelStore(), newThingReadStore()
	point := func(w string) {
		ts.SetPath(worldThingsPath(dir, w))
		ls.SetPath(worldThingLabelsPath(dir, w))
		rs.SetPath(filepath.Join(things, w+"-reads.yaml"))
	}
	point("w1")
	if got := ts.Entries(); len(got) != 2 || got[0].Value != "Nakano" {
		t.Fatalf("things taken in: %+v", got)
	}
	if ls.Get("cities::Nakano")["x"] != "3" {
		t.Fatal("labels not taken in")
	}
	if r, ok := rs.Get("Nakano"); !ok || r.LastRead == "" {
		t.Fatal("reads not taken in")
	}
	for _, f := range []string{"w1.yaml", "w1-labels.yaml", "w1-reads.yaml"} {
		if _, err := os.Stat(filepath.Join(things, f+".imported")); err != nil {
			t.Errorf("%s not .imported", f)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "w1.db")); err != nil {
		t.Fatal("no w1.db")
	}

	if _, err := ts.Add("cities", "Koenji"); err != nil {
		t.Fatal(err)
	}
	_ = ls.Set("cities::Koenji", "x", "5")
	copyWorldThings(dir, "w1", "w2")

	point("w2")
	if got := ts.Entries(); len(got) != 3 || ls.Get("cities::Koenji")["x"] != "5" {
		t.Fatalf("copy: %+v %v", got, ls.All())
	}
	_ = ts.Delete("a")
	point("w1")
	if got := ts.Entries(); len(got) != 3 {
		t.Fatalf("w1 changed by w2: %+v", got)
	}

	b, err := readWorldBundle2(dir, "w1")
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Things) != 3 || b.ThingLabels["cities::Nakano"]["x"] != "3" {
		t.Fatalf("bundle: %+v", b)
	}
	b.Things = b.Things[:1]
	if err := writeWorldBundle(dir, "w3", b, true); err != nil {
		t.Fatal(err)
	}
	point("w3")
	if got := ts.Entries(); len(got) != 1 {
		t.Fatalf("written bundle: %+v", got)
	}
}

// readWorldBundle2 is readWorldBundle without a wants file (only its things).
func readWorldBundle2(dir, name string) (*worldBundle, error) {
	_ = os.WriteFile(worldFilePath(dir, name), []byte("[]\n"), 0o644)
	return readWorldBundle(dir, name)
}
