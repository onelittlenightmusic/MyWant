package safefile

import (
	"os"
	"path/filepath"
	"testing"
)

func TestKept(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "kept.yaml")
	k := &Kept{Path: path}
	var got map[string]int
	if k.Load(&got) {
		t.Fatal("loaded a file that is not there")
	}
	k.Save(map[string]int{"a": 1})
	if !(&Kept{Path: path}).Load(&got) || got["a"] != 1 {
		t.Fatalf("read back %v", got)
	}

	// The same again is not written: the file taken away stays away.
	os.Remove(path)
	k.Save(map[string]int{"a": 1})
	if _, err := os.Stat(path); err == nil {
		t.Fatal("written though nothing changed")
	}
	k.Save(map[string]int{"a": 2})
	if _, err := os.Stat(path); err != nil {
		t.Fatal("a change was not written")
	}

	// A file that does not read is no load, and is not written over by it.
	os.WriteFile(path, []byte("a: [1"), 0o644)
	if k.Load(&got) {
		t.Fatal("loaded a broken file")
	}
	if b, _ := os.ReadFile(path); string(b) != "a: [1" {
		t.Fatalf("the broken file is now %q", b)
	}
}

func TestWriteYAMLAndJSON(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "new")
	if err := WriteYAML(filepath.Join(dir, "a.yaml"), []int{1}); err != nil {
		t.Fatal(err)
	}
	if err := WriteJSON(filepath.Join(dir, "a.json"), []int{1}); err != nil {
		t.Fatal(err)
	}
	y, _ := os.ReadFile(filepath.Join(dir, "a.yaml"))
	j, _ := os.ReadFile(filepath.Join(dir, "a.json"))
	if string(y) != "- 1\n" || string(j) != "[\n  1\n]" {
		t.Fatalf("%q %q", y, j)
	}
}
