package server

import (
	"net/http"
	"testing"
)

// An agent and a capability applied are there again at the next start, and
// deleted, not.
func TestKeptAgentsSurviveRestart(t *testing.T) {
	s := patchTestServer(t)
	for path, doc := range map[string]string{
		"/api/v1/capabilities/kept_cap": "apiVersion: mywant.io/v1\nkind: Capability\nname: kept_cap\ngives: [kept_x]\ndescription: kept\n",
		"/api/v1/agents/kept_agent":     "apiVersion: mywant.io/v1\nkind: Agent\nname: kept_agent\ntype: do\ncapabilities: [kept_cap]\nlabels: {a: \"1\"}\n",
	} {
		if rec, res := applyDo(t, s, path, doc); res.Result != applyCreated {
			t.Fatalf("%s: %d %s", path, rec.Code, rec.Body)
		}
	}
	again := patchTestServer(t)
	a, ok := again.agentRegistry.GetAgent("kept_agent")
	if !ok || a.GetLabels()["a"] != "1" || len(a.GetCapabilities()) != 1 {
		t.Fatalf("agent after start: %v %v", ok, a)
	}
	if c, ok := again.agentRegistry.GetCapability("kept_cap"); !ok || c.Description != "kept" {
		t.Fatalf("capability after start: %v %+v", ok, c)
	}
	if rec, res := applyDo(t, again, "/api/v1/agents/kept_agent", "apiVersion: mywant.io/v1\nkind: Agent\nname: kept_agent\ntype: do\ncapabilities: [kept_cap]\nlabels: {a: \"1\"}\n"); res.Result != applyUnchanged {
		t.Errorf("applied again after start: %d %s", rec.Code, rec.Body)
	}
	for _, p := range []string{"/api/v1/agents/kept_agent", "/api/v1/capabilities/kept_cap"} {
		if w := patchTestDo(t, again, "DELETE", p, nil); w.Code != http.StatusNoContent {
			t.Fatalf("delete %s: %d", p, w.Code)
		}
	}
	third := patchTestServer(t)
	if _, ok := third.agentRegistry.GetAgent("kept_agent"); ok {
		t.Error("deleted agent came back")
	}
	if _, ok := third.agentRegistry.GetCapability("kept_cap"); ok {
		t.Error("deleted capability came back")
	}
}
