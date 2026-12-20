package types

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// What is kept for good is in the backup: the bonds, the days, the memories.
func TestBackupKept(t *testing.T) {
	home := t.TempDir()
	os.MkdirAll(filepath.Join(home, "want-contexts"), 0755)
	os.MkdirAll(filepath.Join(home, "stories", "chr-a", "digest"), 0755)
	os.WriteFile(filepath.Join(home, "want-contexts", "want-1.json"), []byte(`{"want":"want-1"}`), 0644)
	os.WriteFile(filepath.Join(home, "want-contexts", "broken.json"), []byte(`{`), 0644)
	os.WriteFile(filepath.Join(home, "stories", "chr-a", "digest", "2026-12-20.yaml"), []byte("visits: 3\n"), 0644)
	os.WriteFile(filepath.Join(home, "stories", "chr-a", "memory.json"), []byte(`{"mood":"calm"}`), 0644)
	kept := backupKept(home)
	out, _ := json.Marshal(kept)
	var back struct {
		WantContexts map[string]map[string]any    `json:"want_contexts"`
		StoryDigests map[string]map[string]string `json:"story_digests"`
		Memories     map[string]map[string]any    `json:"memories"`
	}
	if err := json.Unmarshal(out, &back); err != nil {
		t.Fatal(err)
	}
	if back.WantContexts["want-1"]["want"] != "want-1" || len(back.WantContexts) != 1 {
		t.Fatalf("want_contexts: %s", out)
	}
	if back.StoryDigests["chr-a"]["2026-12-20"] != "visits: 3\n" || back.Memories["chr-a"]["mood"] != "calm" {
		t.Fatalf("stories: %s", out)
	}
}
