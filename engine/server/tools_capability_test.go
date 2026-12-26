package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	mywant "mywant/engine/core"
)

// A capability's skill runs only from inside its type's own directory.
func TestFMCapSkillPath(t *testing.T) {
	dir := "/home/me/.mywant/custom-types/golf"
	if p, ok := capSkillPath(dir, "score.py"); !ok || p != dir+"/score.py" {
		t.Errorf("in the directory: %q %v", p, ok)
	}
	if p, ok := capSkillPath(dir, "tools/score.py"); !ok || p != dir+"/tools/score.py" {
		t.Errorf("below it: %q %v", p, ok)
	}
	for _, bad := range []string{"../other/x.py", "/usr/bin/env", "tools/../../x.py", ".", ""} {
		if p, ok := capSkillPath(dir, bad); ok {
			t.Errorf("%q let out as %q", bad, p)
		}
	}
	if _, ok := capSkillPath("", "score.py"); ok {
		t.Error("a type with no directory runs nothing")
	}
}

// Its answers, newest first, the one that is its answer now said so.
func TestFMCapAnswersText(t *testing.T) {
	w := mywant.NewWantWithLocals(mywant.Metadata{Name: "golf"}, mywant.WantSpec{}, nil, "base")
	at := func(s string) time.Time { v, _ := time.Parse(time.RFC3339, s); return v }
	w.RestoreResultHistory([]mywant.ResultHistoryEntry{
		{Timestamp: at("2026-11-01T07:00:00+09:00"), Result: map[string]any{"store": "A"}},
		{Timestamp: at("2026-11-03T12:00:00+09:00"), Result: map[string]any{"store": "B"}, Current: true},
	})
	got := capAnswersText(w)
	a, b := strings.Index(got, `"A"`), strings.Index(got, `"B"`)
	if a < 0 || b < 0 || b > a {
		t.Fatalf("newest first: %q", got)
	}
	if !strings.Contains(got, "(its answer now)") || strings.Count(got, "(its answer now)") != 1 {
		t.Errorf("the current one marked: %q", got)
	}
}

// A capability that does (a skill, nothing to read) is run for its want: the
// skill sees the want (current()), says what it did, and changes only the
// state its type declares.
func TestCapabilitySkillDoes(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("MYWANT_MRS_SHARED", "0") // a process of its own, gone when it is done
	s := patchTestServer(t)
	dir := t.TempDir()
	script := `import json, sys
from mywant import current
me = current()
q = json.loads(sys.argv[1])["question"]
print(json.dumps({"said": me.name + " did " + q, "state": {"service_time": 2.5, "not_its": 1}}))
`
	if err := os.WriteFile(filepath.Join(dir, "act.py"), []byte(script), 0o644); err != nil {
		t.Fatal(err)
	}
	c := mywant.WantCapabilityDef{Name: "act", Description: "does", Skill: "act.py"}
	if !capDoes(c) || capDoes(mywant.WantCapabilityDef{Name: "x", Skill: "a.py", Prompt: "reads"}) {
		t.Fatal("capDoes")
	}
	w := inquiryTestWant(t, s, "act-test", []mywant.WantCapabilityDef{c}, nil)
	said, err := s.runCapabilitySkill(wantCap{want: w, def: c, dir: dir}, "3")
	if err != nil || said != "act-test did 3" {
		t.Fatalf("said %q %v", said, err)
	}
	if mywant.GetState[any](w, "not_its", nil) != nil {
		t.Fatal("a field its type does not declare was kept")
	}
}
