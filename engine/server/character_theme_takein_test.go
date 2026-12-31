package server

import (
	"os"
	"sync"
	"testing"
	"time"

	mywant "mywant/engine/core"
)

// The tells of before are taken into the offers' log at the first look, and
// the look comes back: the take-in does not wait on itself.
func TestThemeTellsTakenIn(t *testing.T) {
	useOfferLog(t, t.TempDir())
	file := themeTellsFile()
	_ = os.MkdirAll(mywant.MyWantHomeDir(), 0o755)
	line := `{"at":"2026-12-30T08:00:00+09:00","character":"chr-c","person":"chr-p","kind":"soon","key":"soon x"}` + "\n"
	if err := os.WriteFile(file, []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Remove(file + ".imported") })
	themeTellsTaken = sync.Once{}
	done := make(chan []themeTold, 1)
	go func() { done <- themeKept() }()
	select {
	case kept := <-done:
		if len(kept) != 1 || kept[0].Key != "soon x" {
			t.Fatalf("kept %+v", kept)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the take-in waits on itself")
	}
	if _, err := os.Stat(file + ".imported"); err != nil {
		t.Fatal("not renamed:", err)
	}
}
