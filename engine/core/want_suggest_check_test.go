package mywant

import (
	"testing"

	want_spec "github.com/onelittlenightmusic/want-spec"
)

func TestSuggestFieldsMissing(t *testing.T) {
	def := &WantTypeDefinition{
		State: []StateDef{{Name: "leaves_at"}, {Name: "place"}, {Name: "page"}},
		Capabilities: []WantCapabilityDef{
			{Name: "restart", Suggest: &want_spec.CapabilitySuggest{After: "leaves_at", Fact: "{answered_on}の{place}", Done: "{plcae}"}},
			{Name: "goto", Suggest: &want_spec.CapabilitySuggest{Before: "starts_at", Fact: "{place}", Open: &want_spec.SuggestOpen{URL: "page", GotoValues: "way"}}},
			{Name: "plain"},
		},
	}
	got := SuggestFieldsMissing(def)
	want := []string{"goto: starts_at", "goto: way", "restart: plcae"}
	if len(got) != len(want) {
		t.Fatalf("missing: %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("missing: %v", got)
		}
	}
}
