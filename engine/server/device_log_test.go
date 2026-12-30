package server

import (
	"testing"
	"time"

	mywant "mywant/engine/core"
)

func TestDeviceLogIsCutBack(t *testing.T) {
	tb, err := deviceLogTable()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	old := make([]deviceLogEntry, 3)
	_ = tb.PutMany(deviceLogRows(old, now.Add(-deviceLogKeep-time.Hour)))
	many := make([]deviceLogEntry, deviceLogMost+5)
	for i := range many {
		many[i].Detail = "x"
	}
	_ = tb.PutMany(deviceLogRows(many, now))
	trimDeviceLog(now)
	if n := tb.Len(); n != deviceLogMost {
		t.Fatalf("%d entries kept", n)
	}
	ids := tb.IDsWithPrefix("")
	for _, id := range ids {
		if id < now.UTC().Format(deviceLogIDTime) {
			t.Fatalf("an old one kept: %s", id)
		}
	}
	// What was let go is given back to the disk once there is enough of it.
	trimDeviceLog(now.Add(deviceLogKeep + time.Hour))
	if freed, err := mywant.CompactStateDB(mywant.MyWantHomeDir(), 1<<20); err != nil || freed == 0 {
		t.Fatalf("compacted %d: %v", freed, err)
	}
}
