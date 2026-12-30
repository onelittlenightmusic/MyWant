package server

// resource_form.go — documents that say what they are.
//
// Every resource the API hands over says what it is, as a Kubernetes object
// does: apiVersion (mywant.io/v1) and kind (want-spec's resource.go). A list
// says it is a list (kind WantList, …); the items in it are of that kind and
// do not each say so again.
//
// Asked for (?form=spec), a resource comes as want-spec writes it — the same
// document its YAML is: a want as {apiVersion, kind, metadata, spec, status},
// its status an object (phase, state, finalResult, hash, updatedAt), and a
// list as {apiVersion, kind: <Kind>List, items}. ?format=yaml (or Accept:
// application/yaml) is that document in YAML. Without either, the answer is
// the one clients read today, with apiVersion and kind said.

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	ws "github.com/onelittlenightmusic/want-spec"
	"gopkg.in/yaml.v3"
	mywant "mywant/engine/core"
)

// wantsYAML says whether the request asks for YAML.
func wantsYAML(r *http.Request) bool {
	if strings.EqualFold(r.URL.Query().Get("format"), "yaml") {
		return true
	}
	accept := r.Header.Get("Accept")
	return strings.Contains(accept, "application/yaml") || strings.Contains(accept, "application/x-yaml") || strings.Contains(accept, "text/yaml")
}

// specForm says whether the request asks for documents as want-spec writes
// them (?form=spec, or YAML).
func specForm(r *http.Request) bool {
	return strings.EqualFold(r.URL.Query().Get("form"), "spec") || wantsYAML(r)
}

// writeDocument writes v as YAML when asked, else JSON.
func (s *Server) writeDocument(w http.ResponseWriter, r *http.Request, code int, v any) {
	if !wantsYAML(r) {
		s.JSONResponse(w, code, v)
		return
	}
	// Through JSON first, so the document's keys are its JSON names.
	var plain any
	if b, err := json.Marshal(v); err == nil && json.Unmarshal(b, &plain) == nil {
		v = plain
	}
	out, err := yaml.Marshal(v)
	if err != nil {
		s.JSONError(w, r, http.StatusInternalServerError, "could not write YAML", err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/yaml; charset=utf-8")
	w.WriteHeader(code)
	_, _ = w.Write(out)
}

// typed is v (a JSON object) with apiVersion and kind said at its top — those
// it says already are kept.
func typed(kind string, v any) any {
	b, err := json.Marshal(v)
	if err != nil {
		return v
	}
	var m map[string]any
	if json.Unmarshal(b, &m) != nil || m == nil {
		return v
	}
	if _, ok := m["apiVersion"]; !ok {
		m["apiVersion"] = ws.ResourceAPIVersion
	}
	if _, ok := m["kind"]; !ok {
		m["kind"] = kind
	}
	return m
}

// specList is a list as want-spec writes it.
func specList(kind string, items any) map[string]any {
	return map[string]any{"apiVersion": ws.ResourceAPIVersion, "kind": ws.ListKind(kind), "items": items}
}

// typedList is a list answer (a map of the keys clients read) saying it is
// a list of kind.
func typedList(kind string, body map[string]any) map[string]any {
	body["apiVersion"] = ws.ResourceAPIVersion
	body["kind"] = ws.ListKind(kind)
	return body
}

// wantDocument is a want as want-spec writes it: what it is, what is wanted
// of it, and how it is going (status, the engine's).
func wantDocument(want *mywant.Want) ws.Want {
	tm := ws.TypeMetaOf(ws.WantKind)
	state := want.GetAllStateDeep()
	status := &ws.WantStatus{
		Phase: string(want.GetStatus()),
		State: state,
		Hash:  mywant.CalculateWantHash(want),
	}
	if field := want.Spec.FinalResultField; field != "" {
		status.FinalResult = state[field]
	} else if v, ok := state["final_result"]; ok {
		status.FinalResult = v
	}
	if at := want.Metadata.UpdatedAt; at > 0 {
		status.UpdatedAt = time.Unix(at, 0).Format(time.RFC3339)
	}
	// Its labels and annotations as copies (they are written while it runs),
	// and never null: written out and applied back (mywant apply), a null
	// would clear them.
	md := want.Metadata
	md.Labels, md.Annotations = want.GetLabels(), want.GetAnnotations()
	if md.Labels == nil {
		md.Labels = map[string]string{}
	}
	return ws.Want{APIVersion: tm.APIVersion, Kind: tm.Kind, Metadata: md, Spec: want.Spec, Status: status}
}

// checkKind refuses a document that says it is something other than kind.
func (s *Server) checkKind(w http.ResponseWriter, r *http.Request, apiVersion, docKind, kind string) bool {
	if err := ws.CheckKind(apiVersion, docKind, kind); err != nil {
		s.JSONError(w, r, http.StatusBadRequest, "not a "+kind, err.Error())
		return false
	}
	return true
}
