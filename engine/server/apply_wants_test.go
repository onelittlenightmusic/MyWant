package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	mywant "mywant/engine/core"
)

// applyDo sends doc (YAML) as an apply to path.
func applyDo(t *testing.T, s *Server, path, doc string) (*httptest.ResponseRecorder, applyResult) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPatch, path, strings.NewReader(doc))
	req.Header.Set("Content-Type", ApplyPatchContentType)
	rec := httptest.NewRecorder()
	s.router.ServeHTTP(rec, req)
	var res applyResult
	_ = json.Unmarshal(rec.Body.Bytes(), &res)
	return rec, res
}

// applyWaitWant waits for a want named name, as the builder has it.
func applyWaitWant(t *testing.T, s *Server, name string) *mywant.Want {
	t.Helper()
	for i := 0; i < 200; i++ {
		if w, ok := s.globalBuilder.FindWantByName(name); ok && w.Metadata.ID != "" {
			if w2, _, ok := s.globalBuilder.FindWantByID(w.Metadata.ID); ok {
				return w2
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("want %s never appeared", name)
	return nil
}

// applyEventually waits until ok holds of the want.
func applyEventually(t *testing.T, s *Server, id, what string, ok func(*mywant.Want) bool) {
	t.Helper()
	for i := 0; i < 200; i++ {
		if w, _, found := s.globalBuilder.FindWantByID(id); found && ok(w) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	w, _, _ := s.globalBuilder.FindWantByID(id)
	t.Fatalf("%s: never — spec %+v labels %v", what, w.GetSpec(), w.GetLabels())
}

const applyBase = `apiVersion: mywant.io/v1
kind: Want
metadata:
  name: apply-me
  type: queue
  labels: {keep: "1", team: golf}
spec:
  params: {service_time: 0.1, drop: x}
`

// A want applied: made when it is not there, laid over when it is — what is
// written put, what is left out kept, what is written null cleared — and,
// applied again as it is, nothing written at all.
func TestApplyWant(t *testing.T) {
	s := patchTestServer(t)

	rec, res := applyDo(t, s, "/api/v1/wants/apply-me", applyBase)
	if rec.Code != http.StatusCreated || res.Result != applyCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	w := applyWaitWant(t, s, "apply-me")
	id := w.Metadata.ID
	w.StoreState("kept_state", "here")

	// The same again: unchanged, and not written (its hash stays).
	hash := mywant.CalculateWantHash(w)
	if rec, res = applyDo(t, s, "/api/v1/wants/apply-me", applyBase); rec.Code != http.StatusOK || res.Result != applyUnchanged {
		t.Fatalf("again: %d %s", rec.Code, rec.Body)
	}
	if got := mywant.CalculateWantHash(w); got != hash {
		t.Errorf("unchanged apply wrote: %s → %s", hash, got)
	}

	// One param written: it is put, the other kept; one label added.
	if rec, res = applyDo(t, s, "/api/v1/wants/apply-me", `apiVersion: mywant.io/v1
kind: Want
metadata: {name: apply-me, labels: {added: "yes"}}
spec: {params: {service_time: 0.5}}
`); res.Result != applyConfigured {
		t.Fatalf("partial: %d %s", rec.Code, rec.Body)
	}
	applyEventually(t, s, id, "service_time 0.5, drop kept, labels merged", func(w *mywant.Want) bool {
		p, l := w.GetSpec().Params, w.GetLabels()
		return p["service_time"] == 0.5 && p["drop"] == "x" && l["added"] == "yes" && l["keep"] == "1" && l["team"] == "golf"
	})

	// Written null: cleared — a param and a label. By id this time, with a
	// status that is not looked at.
	if rec, res = applyDo(t, s, "/api/v1/wants/"+id, `apiVersion: mywant.io/v1
kind: Want
metadata: {labels: {team: null}}
spec: {params: {drop: null}}
status: {phase: achieved}
`); res.Result != applyConfigured {
		t.Fatalf("null: %d %s", rec.Code, rec.Body)
	}
	applyEventually(t, s, id, "drop and team cleared", func(w *mywant.Want) bool {
		_, drop := w.GetSpec().Params["drop"]
		_, team := w.GetLabels()["team"]
		return !drop && !team && w.GetSpec().Params["service_time"] == 0.5 && w.Metadata.Name == "apply-me" && w.Metadata.Type == "queue"
	})

	// A list is put whole, and written null it is cleared — where PUT keeps
	// a using it is not sent.
	applyDo(t, s, "/api/v1/wants/apply-me", "apiVersion: mywant.io/v1\nkind: Want\nspec: {using: [{role: a}, {role: b}]}\n")
	applyEventually(t, s, id, "using set", func(w *mywant.Want) bool { return len(w.GetSpec().Using) == 2 })
	applyDo(t, s, "/api/v1/wants/apply-me", "apiVersion: mywant.io/v1\nkind: Want\nspec: {using: [{role: c}]}\n")
	applyEventually(t, s, id, "using put whole", func(w *mywant.Want) bool {
		u := w.GetSpec().Using
		return len(u) == 1 && u[0].Label("role") == "c"
	})
	applyDo(t, s, "/api/v1/wants/apply-me", "apiVersion: mywant.io/v1\nkind: Want\nspec: {using: null}\n")
	applyEventually(t, s, id, "using cleared", func(w *mywant.Want) bool { return len(w.GetSpec().Using) == 0 })

	// Its state is its own: no apply touches it.
	if v, _ := w.GetStateString("kept_state", ""); v != "here" {
		t.Errorf("state touched: %v", v)
	}
	n := 0
	for _, w := range s.globalBuilder.GetWants() {
		if w.Metadata.Name == "apply-me" {
			n++
		}
	}
	if n != 1 {
		t.Errorf("%d wants named apply-me, want 1 (applies made more)", n)
	}
}

// What apply will not do: another kind, a want another made, being made one's child.
func TestApplyWantRefuses(t *testing.T) {
	s := patchTestServer(t)
	if rec, _ := applyDo(t, s, "/api/v1/wants/x", "apiVersion: mywant.io/v1\nkind: Recipe\nmetadata: {name: x}\n"); rec.Code != http.StatusBadRequest {
		t.Errorf("another kind: %d", rec.Code)
	}
	applyDo(t, s, "/api/v1/wants/apply-me", applyBase)
	parent := applyWaitWant(t, s, "apply-me")
	child := strings.Replace(applyBase, "name: apply-me", "name: apply-child\n  ownerReferences: [{kind: Want, name: apply-me, id: "+parent.Metadata.ID+"}]", 1)
	if rec, _ := applyDo(t, s, "/api/v1/wants/apply-child", child); rec.Code != http.StatusBadRequest {
		t.Errorf("made a child: %d %s", rec.Code, rec.Body)
	}
	if rec, _ := applyDo(t, s, "/api/v1/wants/apply-me", strings.Replace(applyBase, "  type: queue", "  type: queue\n  ownerReferences: [{kind: Want, name: other, id: want-x}]", 1)); rec.Code != http.StatusBadRequest {
		t.Errorf("made one a child: %d %s", rec.Code, rec.Body)
	}
	// A want another made is that one's to change.
	parent.Metadata.OwnerReferences = []mywant.OwnerReference{{Kind: "Want", Name: "boss", ID: "want-boss"}}
	if rec, _ := applyDo(t, s, "/api/v1/wants/apply-me", applyBase); rec.Code != http.StatusConflict {
		t.Errorf("another's want: %d %s", rec.Code, rec.Body)
	}
}
