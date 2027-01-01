package mywant

import "testing"

func TestParseWireRef(t *testing.T) {
	cases := []struct{ in, target, state string; ok bool }{
		{"want:transit-1/departure", "transit-1", "departure", true},
		{"want:my transit/arrival", "my transit", "arrival", true},
		// A name with a slash in it still resolves: the LAST slash is the one
		// that separates the state, because the state never has one.
		{"want:a/b/departure", "a/b", "departure", true},
		{"leave_at", "", "", false},
		{"want:departure", "", "", false},
		{"want:/departure", "", "", false},
		{"want:transit-1/", "", "", false},
	}
	for _, c := range cases {
		target, state, ok := parseWireRef(c.in)
		if ok != c.ok || target != c.target || state != c.state {
			t.Errorf("parseWireRef(%q) = (%q,%q,%v), want (%q,%q,%v)", c.in, target, state, ok, c.target, c.state, c.ok)
		}
	}
}

// The reconciler's own question: is the provider already publishing this, in
// the flavour this inlet needs? A global state key and a global parameter are
// two different publications of the same field.
func TestHasExposeForTellsTheTwoFlavoursApart(t *testing.T) {
	w := &Want{}
	w.Spec.Exposes = []ExposeEntry{{CurrentState: "departure", AsGlobalParam: "k"}}

	if !hasExposeFor(w, "departure", "k", true) {
		t.Error("published as a global parameter, which is what a parameter inlet reads")
	}
	if hasExposeFor(w, "departure", "k", false) {
		t.Error("a global parameter is not a global state key; a state inlet is not fed by it")
	}
	if hasExposeFor(w, "arrival", "k", true) {
		t.Error("wrong field")
	}
}

// A result (result: true) is published without anyone asking, under the key a
// want reading it would write; a field that is not a result is not, and a
// second pass adds nothing.
func TestWirePhaseExposesResults(t *testing.T) {
	w := &Want{Metadata: Metadata{ID: "w-1", Name: "胃"}}
	w.WantTypeDefinition = &WantTypeDefinition{State: []StateDef{
		{Name: "output", Result: true},
		{Name: "ph"},
	}}
	cb := &ChainBuilder{wants: map[string]*runtimeWant{"w-1": {want: w}}}

	cb.wirePhase()
	cb.wirePhase()
	if len(w.Spec.Exposes) != 1 {
		t.Fatalf("one expose, for the result alone: %+v", w.Spec.Exposes)
	}
	if e := w.Spec.Exposes[0]; e.CurrentState != "output" || e.As != "want:胃/output" {
		t.Fatalf("published as want:<name>/<field>: %+v", e)
	}
	if !StateDefExposed(StateDef{Result: true}) || StateDefExposed(StateDef{Label: WantTypeStateLabelGoal}) {
		t.Fatal("a result is exposed; a goal by itself is not")
	}
}
