package usage

import (
	"path/filepath"
	"testing"
)

func TestCountsGoOnAfterARestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.json")
	reset := func(since string) { kept, dirty = Log{Since: since, Counts: map[string]Count{}}, false }
	defer reset(today())

	reset("2026-01-01")
	Note("GET /a", false)
	Note("GET /a", true)
	if err := save(path); err != nil {
		t.Fatal(err)
	}

	reset("2026-02-02")
	Note("GET /a", false) // before the file is read
	open(path)
	got := All()
	if c := got.Counts["GET /a"]; c.Uses != 2 || c.Internal != 1 || c.Last != today() {
		t.Fatalf("counts %+v", c)
	}
	if got.Since != "2026-01-01" {
		t.Fatalf("since %s: it is the first day counted", got.Since)
	}
}
