package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	mywant "mywant/engine/core"

	"gopkg.in/yaml.v3"
)

// Every want written out (get -o yaml) and applied back as it is changes
// nothing: the document a want is written as reads back to the same want.
// Run on a board's own wants: APPLY_ROUNDTRIP_DIR=<dir of their YAML>.
func TestApplyWantRoundTrip(t *testing.T) {
	dir := os.Getenv("APPLY_ROUNDTRIP_DIR")
	if dir == "" {
		t.Skip("APPLY_ROUNDTRIP_DIR not set")
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*.yaml"))
	bad := 0
	for _, f := range files {
		b, _ := os.ReadFile(f)
		var doc map[string]any
		if err := yaml.Unmarshal(b, &doc); err != nil {
			t.Errorf("%s: %v", f, err)
			continue
		}
		delete(doc, "status")
		given, _ := jsonPlain(doc)
		// The want the server would hold, read from that document.
		var w *mywant.Want
		jb, _ := json.Marshal(given)
		if err := json.Unmarshal(jb, &w); err != nil {
			t.Errorf("%s: %v", f, err)
			continue
		}
		on, _ := jsonPlain(appliedWantDocument(w))
		if _, changed, _ := laid(on, given); changed {
			bad++
			a, _ := json.Marshal(on)
			g, _ := json.Marshal(given)
			t.Errorf("%s changes when applied back:\n held  %s\n given %s", filepath.Base(f), a, g)
		}
	}
	t.Logf("%d wants, %d change", len(files), bad)
}

// Every object of every kind, as get writes it, applied back changes nothing:
// read as the server would hold it, it is what it was. Run on a board's own:
// APPLY_LIVE_DIR=<dir>/<Kind>/<name>.json.
func TestApplyKindsRoundTrip(t *testing.T) {
	dir := os.Getenv("APPLY_LIVE_DIR")
	if dir == "" {
		t.Skip("APPLY_LIVE_DIR not set")
	}
	s := patchTestServer(t)
	for _, k := range applyKinds() {
		files, _ := filepath.Glob(filepath.Join(dir, k.Kind, "*.json"))
		bad := 0
		for _, f := range files {
			b, _ := os.ReadFile(f)
			var on map[string]any
			if err := json.Unmarshal(b, &on); err != nil {
				t.Fatal(f, err)
			}
			delete(on, "status")
			given, _ := jsonPlain(on)
			for _, d := range k.Derived {
				delPath(given, d)
			}
			merged, changed, err := laid(on, given)
			if err == nil && k.normalize != nil {
				var held map[string]any
				if held, err = k.normalize(s, merged); err == nil {
					changed = !same(held, on)
					if changed && bad < 3 {
						hb, _ := json.Marshal(held)
						_ = os.WriteFile(f+".held", hb, 0644)
						t.Errorf("%s %s changes (held written beside it)", k.Kind, filepath.Base(f))
					}
				}
			}
			if err != nil {
				t.Errorf("%s %s: %v", k.Kind, filepath.Base(f), err)
			}
			if changed {
				bad++
			}
		}
		t.Logf("%s: %d, %d change", k.Kind, len(files), bad)
	}
}
