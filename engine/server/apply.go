package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"

	"github.com/gorilla/mux"
	ws "github.com/onelittlenightmusic/want-spec"
	"gopkg.in/yaml.v3"
)

// Apply, as kubectl does it: the CLI reads each document's kind, finds where
// that kind lives (GET /api/v1/kinds), and sends the document to the one it
// names — PATCH /api/v1/<kind's path>/<name or id>, with the content type
// application/apply-patch+yaml. There is no endpoint that takes every kind.
//
// What is written is laid over what is there (JSON merge patch, as a
// character's document always was — character_documents.go): a field written
// is put, a field left out keeps its value, a field written null is cleared,
// a list is put whole. status is never touched. When nothing would change,
// nothing is written. One that is not there is made.

// ApplyPatchContentType is the content type that asks for an apply.
const ApplyPatchContentType = "application/apply-patch+yaml"

// isApply reports whether r asks for an apply.
func isApply(r *http.Request) bool {
	return strings.Contains(r.Header.Get("Content-Type"), "apply-patch")
}

// applyResult is what an apply says back, for the CLI's one line each.
type applyResult struct {
	Kind   string `json:"kind"`
	Name   string `json:"name"`
	ID     string `json:"id,omitempty"`
	Result string `json:"result"` // created, configured, unchanged
}

const (
	applyCreated    = "created"
	applyConfigured = "configured"
	applyUnchanged  = "unchanged"
)

// readApplied reads an applied document: as a plain JSON-typed map (numbers as
// JSON has them, so it compares with what is there), its kind checked, its
// status dropped.
func readApplied(r *http.Request, kind string) (map[string]any, error) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, err
	}
	var doc map[string]any
	if err := yaml.Unmarshal(body, &doc); err != nil {
		return nil, err
	}
	if doc == nil {
		return nil, errors.New("empty document")
	}
	apiVersion, _ := doc["apiVersion"].(string)
	docKind, _ := doc["kind"].(string)
	if err := ws.CheckKind(apiVersion, docKind, kind); err != nil {
		return nil, err
	}
	delete(doc, "status")
	return jsonPlain(doc)
}

// jsonPlain is v as JSON reads it back: maps of any, numbers float64.
func jsonPlain(v any) (map[string]any, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	return out, json.Unmarshal(b, &out)
}

// laid is given laid over a copy of on (mergePatch), and whether that changes it.
func laid(on, given map[string]any) (map[string]any, bool, error) {
	base, err := jsonPlain(on)
	if err != nil {
		return nil, false, err
	}
	merged := mergePatch(base, given)
	// Through JSON again: a null under a field that was not there is gone.
	merged, err = jsonPlain(merged)
	if err != nil {
		return nil, false, err
	}
	return merged, !same(merged, on), nil
}

// same reports whether two documents say the same: a field null, or an
// empty map, is a field not there (a document written out may say
// labels: null, or labels: {}, where none are).
func same(a, b map[string]any) bool {
	return reflect.DeepEqual(dropNulls(a), dropNulls(b))
}

func dropNulls(v any) any {
	switch v := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, x := range v {
			x = dropNulls(x)
			if m, isMap := x.(map[string]any); x == nil || (isMap && len(m) == 0) {
				continue
			}
			out[k] = x
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, x := range v {
			out[i] = dropNulls(x)
		}
		return out
	}
	return v
}

// metaName is a document's metadata.name.
func metaName(doc map[string]any) string {
	m, _ := doc["metadata"].(map[string]any)
	name, _ := m["name"].(string)
	return name
}

// runHandler runs one of the server's own handlers on body, as a request with
// these route variables would: an apply making or changing a thing does it
// the way the kind's own endpoint does, every check and hook included.
func runHandler(h http.HandlerFunc, method, path string, vars map[string]string, body []byte, contentType string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Accept", "application/json")
	if vars != nil {
		req = mux.SetURLVars(req, vars)
	}
	rec := httptest.NewRecorder()
	h(rec, req)
	return rec
}
