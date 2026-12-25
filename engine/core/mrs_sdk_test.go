package mywant

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPySDKIsWrittenOut(t *testing.T) {
	dir := pySDKPath()
	if dir == "" {
		t.Fatal("not written")
	}
	if _, err := os.Stat(filepath.Join(dir, "mywant", "plugin.py")); err != nil {
		t.Fatal(err)
	}
}

// macOS empties the temp directory's old files and leaves the folders: the
// package is written out again (it was not, while the folder was there).
func TestPySDKIsWrittenAgainWhenEmptied(t *testing.T) {
	dir := pySDKPath()
	_ = os.Remove(filepath.Join(dir, "mywant", "plugin.py"))
	_ = os.Remove(filepath.Join(dir, "mywant", "__init__.py"))
	if got := pySDKPath(); got != dir {
		t.Fatalf("path %q, want %q", got, dir)
	}
	if _, err := os.Stat(filepath.Join(dir, "mywant", "plugin.py")); err != nil {
		t.Fatal(err)
	}
}
