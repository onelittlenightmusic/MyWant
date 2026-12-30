package server

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

// A character's contexts are rows of state.db: the files from before taken
// in (the context in use too, and the answers from before contexts), turns
// added after, a context deleted with its use.
func TestCharacterContextsKeptAsRows(t *testing.T) {
	dir := t.TempDir()
	old := wantContexts
	wantContexts = &wantContextStore{dir: dir, now: time.Now}
	defer func() { wantContexts = old }()
	characterContexts.Lock()
	characterContexts.cache, characterContexts.taken = nil, nil
	characterContexts.Unlock()

	_ = os.MkdirAll(filepath.Join(dir, "character-c1"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "character-c1", "default.jsonl"), []byte(`{"at":"2026-12-01T10:00:00+09:00","kind":"chat","said":"a","answer":"A"}
{"at":"2026-12-01T10:01:00+09:00","kind":"chat","said":"b","answer":"B"}
`), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "character-c1", "dev.jsonl"), []byte(`{"at":"2026-12-02T10:00:00+09:00","kind":"imported","said":"x"}
`), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "character-c1", "current"), []byte("dev\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "character-c2.answers.jsonl"), []byte(`{"at":"2026-11-01T10:00:00+09:00","kind":"chat","said":"old"}
`), 0o644)

	if got := contextNames("c1"); !reflect.DeepEqual(got, []string{"default", "dev"}) {
		t.Fatalf("names: %v", got)
	}
	if es := contextEntries("c1", "default"); len(es) != 2 || es[0].Said != "a" || es[1].Answer != "B" {
		t.Fatalf("default: %+v", es)
	}
	if currentContext("c1") != "dev" || currentContext("c2") != "default" {
		t.Fatalf("current: %s %s", currentContext("c1"), currentContext("c2"))
	}
	if es := contextEntries("c2", "default"); len(es) != 1 || es[0].Said != "old" {
		t.Fatalf("answers from before: %+v", es)
	}
	for _, f := range []string{"character-c1/default.jsonl", "character-c1/current", "character-c2.answers.jsonl"} {
		if _, err := os.Stat(filepath.Join(dir, f+".imported")); err != nil {
			t.Errorf("%s not .imported", f)
		}
	}

	if err := appendEntries("c1", "default", []contextEntry{{Kind: "chat", Said: "c"}}); err != nil {
		t.Fatal(err)
	}
	if err := appendEntries("c1", "empty", nil); err != nil || !hasContext("c1", "empty") {
		t.Fatalf("a context made with none: %v", err)
	}
	// Read again from the rows, as at the next start.
	characterContexts.Lock()
	characterContexts.cache, characterContexts.taken = nil, nil
	characterContexts.Unlock()
	es := contextEntries("c1", "default")
	if len(es) != 3 || es[2].Said != "c" || es[2].At == "" {
		t.Fatalf("after adding: %+v", es)
	}
	if err := deleteContext("c1", "dev"); err != nil {
		t.Fatal(err)
	}
	if hasContext("c1", "dev") || currentContext("c1") != "default" {
		t.Fatal("deleted context still there, or still in use")
	}
	if err := useContext("c1", "empty"); err != nil || currentContext("c1") != "empty" {
		t.Fatal("use")
	}
}
