package mywant

import (
	"os"
	"testing"
)

// TestMain gives the tests a home of their own: what they keep (resources.db,
// state.db, characters) never in the person's ~/.mywant.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "mywant-core-test-")
	if err != nil {
		panic(err)
	}
	_ = os.Setenv("HOME", dir)
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}
