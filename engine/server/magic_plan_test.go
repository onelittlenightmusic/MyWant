package server

import (
	"testing"

	ws "github.com/onelittlenightmusic/want-spec"
)

func TestMagicPlanATypeAndLookOnTheSameWantAreOne(t *testing.T) {
	s := askTestServer(t)
	inquiryTestWant(t, s, "smartgolf-check", nil, nil) // a queue want, the only one

	look := magicMatch{tool: "look", params: map[string]string{"name": "smartgolf-check"}}
	typ := magicMatch{wantType: "queue", params: map[string]string{}}
	if p := s.magicPlanOf(look); p.Action != ws.PlanActionExisting || p.Target != "smartgolf-check" || p.Capability != planAnswer {
		t.Fatalf("look %+v", p)
	}
	// The type's one want, made again: that want, answered.
	if p := s.magicPlanOf(typ); p.Action != ws.PlanActionExisting || p.Target != "smartgolf-check" || p.Capability != planAnswer {
		t.Fatalf("type %+v", p)
	}
	got := s.samePlanOnce([]magicMatch{look, typ})
	if len(got) != 1 || got[0].tool != "look" {
		t.Fatalf("not one: %+v", got)
	}
	if l := s.candidateLabel(got[0]); l != "「smartgolf-check」に聞きにいく" {
		t.Fatalf("label %q", l)
	}
	// Another parameter: a new want, not that one.
	other := magicMatch{wantType: "queue", params: map[string]string{"service_time": "5"}}
	if p := s.magicPlanOf(other); p.Action != ws.PlanActionNew || p.Type != "queue" {
		t.Fatalf("other params %+v", p)
	}
	if got := s.samePlanOnce([]magicMatch{look, other}); len(got) != 2 {
		t.Fatalf("two different plans merged: %+v", got)
	}
	if l := s.candidateLabel(s.samePlanOnce([]magicMatch{other})[0]); l == "" || l[len(l)-len("を新しく作る"):] != "を新しく作る" {
		t.Fatalf("new label %q", l)
	}
	// Two of the type: which is not the type's to say — made new.
	inquiryTestWant(t, s, "smartgolf-check-2", nil, nil)
	if p := s.magicPlanOf(typ); p.Action != ws.PlanActionNew {
		t.Fatalf("two wants of the type %+v", p)
	}
}
