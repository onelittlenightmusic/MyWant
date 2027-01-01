package server

// want_document.go — a want, as want-spec's document.
//
// What the engine says of a want it is running — its phase, what it keeps
// (state, labelled current, goal, plan or internal), its answer, when each
// field changed, its history, how it connects — is its status, as want-spec's
// WantStatus has it: {apiVersion, kind, metadata, spec, status: {...}}. Once
// those sat at the document's top (state.current, state_timestamps, history,
// …); legacyWantJSON gives a reader still written for that the shape it
// reads (the engine's own tools reading its API, here).

import (
	"encoding/json"
	"time"

	want_spec "github.com/onelittlenightmusic/want-spec"
	mywant "mywant/engine/core"
)

// MarshalJSON writes the want as want-spec's document.
func (r wantAPIResponse) MarshalJSON() ([]byte, error) {
	st := want_spec.WantStatus{}
	if r.Status != nil {
		st.Phase = r.Status.Phase
	}
	state := map[string]any{}
	labels := map[string]string{}
	put := func(m map[string]any, label string) {
		for k, v := range m {
			state[k] = v
			if label != "" {
				labels[k] = label
			}
		}
	}
	put(r.State.Current, "")
	put(r.State.Goal, "goal")
	put(r.State.Plan, "plan")
	put(r.State.Internal, "internal")
	if len(state) > 0 {
		st.State = state
	}
	if len(labels) > 0 {
		st.StateLabels = labels
	}
	st.FinalResult = r.State.FinalResult
	st.Hash = r.Hash
	if len(r.StateTimestamps) > 0 {
		st.StateTimestamps = map[string]time.Time(r.StateTimestamps)
	}
	st.HiddenState = r.HiddenState
	st.History = r.History
	st.HistoryScope = r.HistoryScope
	st.Connectivity = r.ConnectivityMetadata
	for _, f := range r.ExposableFields {
		st.ExposableFields = append(st.ExposableFields, want_spec.StateFieldRef{Name: f.Name, Type: f.Type, SubType: f.SubType, Result: f.Result})
	}
	for _, f := range r.ImportableFields {
		st.ImportableFields = append(st.ImportableFields, want_spec.StateFieldRef{Name: f.Name, Type: f.Type, SubType: f.SubType})
	}
	return json.Marshal(struct {
		APIVersion string          `json:"apiVersion,omitempty"`
		Kind       string          `json:"kind,omitempty"`
		Metadata   apiMetadata     `json:"metadata"`
		Spec       mywant.WantSpec `json:"spec"`
		Status     docStatus       `json:"status"`
		Included   *wantIncluded   `json:"included,omitempty"`
	}{r.APIVersion, r.Kind, r.Metadata, r.Spec, docStatus{st, r.PollHash, r.ImportsRead}, r.Included})
}

// legacyWant turns one want document (a decoded JSON object) into the shape
// the engine once wrote: status its phase; state {final_result, current, goal,
// plan, internal}; state_timestamps, hidden_state, history, history_scope,
// connectivity_metadata, hash, exposable_fields, importable_fields at its top.
func legacyWant(w map[string]any) {
	st, ok := w["status"].(map[string]any)
	if !ok || w["metadata"] == nil {
		return
	}
	w["status"] = st["phase"]
	buckets := map[string]map[string]any{}
	labels, _ := st["stateLabels"].(map[string]any)
	if fields, ok := st["state"].(map[string]any); ok {
		for k, v := range fields {
			label, _ := labels[k].(string)
			if label == "" {
				label = "current"
			}
			if buckets[label] == nil {
				buckets[label] = map[string]any{}
			}
			buckets[label][k] = v
		}
	}
	state := map[string]any{}
	for label, m := range buckets {
		state[label] = m
	}
	if fr, ok := st["finalResult"]; ok {
		state["final_result"] = fr
	}
	w["state"] = state
	for from, to := range map[string]string{
		"stateTimestamps": "state_timestamps", "hiddenState": "hidden_state", "history": "history",
		"historyScope": "history_scope", "connectivity": "connectivity_metadata", "hash": "hash",
		"exposableFields": "exposable_fields", "importableFields": "importable_fields",
		"importsRead": "imports_read",
	} {
		if v, ok := st[from]; ok {
			w[to] = v
		}
	}
}

// legacyWantJSON is an answer of /api/v1/wants (one want, or a list of them)
// in the shape the engine once wrote (legacyWant); anything else as it is.
func legacyWantJSON(body []byte) []byte {
	var v any
	if json.Unmarshal(body, &v) != nil {
		return body
	}
	switch d := v.(type) {
	case map[string]any:
		legacyWant(d)
		for _, key := range []string{"wants", "items", "data"} {
			if list, ok := d[key].([]any); ok {
				for _, item := range list {
					if m, ok := item.(map[string]any); ok {
						legacyWant(m)
					}
				}
			}
		}
	case []any:
		for _, item := range d {
			if m, ok := item.(map[string]any); ok {
				legacyWant(m)
			}
		}
	}
	out, err := json.Marshal(v)
	if err != nil {
		return body
	}
	return out
}

// docStatus is want-spec's status with the hash a poll compares beside it
// (wantAPIResponse.PollHash): the GUI reads the board in this form, and seeds
// what it asks /wants/hashes against from it.
type docStatus struct {
	want_spec.WantStatus
	PollHash string `json:"pollHash,omitempty"`
	// ImportsRead: for each global key it imports, whether it has read the
	// value there now (core/import_reads.go).
	ImportsRead map[string]bool `json:"importsRead,omitempty"`
}
