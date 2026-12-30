package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"

	mywant "mywant/engine/core"

	"github.com/gorilla/mux"
	ws "github.com/onelittlenightmusic/want-spec"
)

// applyWant handles PATCH /api/v1/wants/{id} with an apply (apply.go): {id} is
// the want's id or its name. Its document — metadata and spec, never status —
// laid over the one there; made, when none is there.
//
// A want made by another (its ownerReferences: a recipe's, a coordinator's)
// is that one's to change, and is refused; so is a name two wants share.
func (s *Server) applyWant(w http.ResponseWriter, r *http.Request) {
	key := mux.Vars(r)["id"]
	given, err := readApplied(r, ws.WantKind)
	if err != nil {
		s.JSONError(w, r, http.StatusBadRequest, "not a Want document", err.Error())
		return
	}
	if name := metaName(given); name == "" {
		md, _ := given["metadata"].(map[string]any)
		if md == nil {
			md = map[string]any{}
			given["metadata"] = md
		}
		if !strings.HasPrefix(key, "want-") {
			md["name"] = key
		}
	}
	found, err := s.wantByKey(key)
	// An id this server does not have (written out on another): its name.
	if name := metaName(given); err == nil && found == nil && name != "" && name != key {
		found, err = s.wantByKey(name)
	}
	if err != nil {
		s.JSONError(w, r, http.StatusConflict, "which want", err.Error())
		return
	}
	if found == nil {
		if dryRun(r) {
			s.JSONResponse(w, http.StatusOK, applyResult{Kind: ws.WantKind, Name: metaName(given), Result: applyCreated})
			return
		}
		s.applyNewWant(w, r, given)
		return
	}
	if owners := found.Metadata.OwnerReferences; len(owners) > 0 {
		s.JSONError(w, r, http.StatusConflict, "made by another want",
			fmt.Sprintf("%s is %s's (ownerReferences): apply that one", found.Metadata.Name, owners[0].Name))
		return
	}
	on, err := jsonPlain(appliedWantDocument(found))
	if err != nil {
		s.JSONError(w, r, http.StatusInternalServerError, "reading the want", err.Error())
		return
	}
	merged, changed, err := laid(on, given)
	if err != nil {
		s.JSONError(w, r, http.StatusBadRequest, "laying the document", err.Error())
		return
	}
	res := applyResult{Kind: ws.WantKind, Name: found.Metadata.Name, ID: found.Metadata.ID, Result: applyUnchanged}
	if changed {
		// As the want it would be: a field the want does not hold is no change.
		changed = !same(heldWant(merged), on)
	}
	if !changed {
		s.JSONResponse(w, http.StatusOK, res)
		return
	}
	if dryRun(r) {
		res.Result = applyConfigured
		s.JSONResponse(w, http.StatusOK, res)
		return
	}
	var updated *mywant.Want
	b, _ := json.Marshal(merged)
	if err := json.Unmarshal(b, &updated); err != nil || updated == nil {
		s.JSONError(w, r, http.StatusBadRequest, "not a Want", fmt.Sprint(err))
		return
	}
	// Not given ownerReferences or an id of its own: it stays the want it is.
	updated.Metadata.ID = found.Metadata.ID
	if len(updated.Metadata.OwnerReferences) > 0 {
		s.JSONError(w, r, http.StatusBadRequest, "ownerReferences", "a want applied is nobody's child")
		return
	}
	if s.config.InteractionMode == "game" {
		at := found.GetAnnotations()
		if at[canvasLabelX] != updated.Metadata.Annotations[canvasLabelX] || at[canvasLabelY] != updated.Metadata.Annotations[canvasLabelY] {
			s.JSONError(w, r, http.StatusConflict, "Tile movement is disabled in game mode", "")
			return
		}
	}
	s.storyWantChangeBy(r, found, updated.Spec.Params, updated.Metadata.Name)
	// As PUT does once the want is settled — but with the document as laid:
	// a field written null is cleared here, where PUT would keep it.
	rec := httptest.NewRecorder()
	s.commitWantUpdate(rec, r, "APPLY", found.Metadata.ID, updated)
	if rec.Code >= 300 {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(rec.Code)
		_, _ = w.Write(rec.Body.Bytes())
		return
	}
	res.Name, res.Result = updated.Metadata.Name, applyConfigured
	s.JSONResponse(w, http.StatusOK, res)
}

// appliedWant is GET /wants/{id}?form=apply: by id or name, the document an
// apply is laid over.
func (s *Server) appliedWant(w http.ResponseWriter, r *http.Request) {
	key := mux.Vars(r)["id"]
	found, err := s.wantByKey(key)
	switch {
	case err != nil:
		s.JSONError(w, r, http.StatusConflict, "which want", err.Error())
	case found == nil:
		s.JSONError(w, r, http.StatusNotFound, "no Want "+key, "")
	default:
		s.writeDocument(w, r, http.StatusOK, appliedWantDocument(found))
	}
}

// heldWant is a want's document as the server would hold it, read from doc.
func heldWant(doc map[string]any) map[string]any {
	var w *mywant.Want
	b, _ := json.Marshal(doc)
	if json.Unmarshal(b, &w) != nil || w == nil {
		return doc
	}
	w.Metadata.ID, _ = getPath(doc, "metadata.id").(string)
	held, err := jsonPlain(appliedWantDocument(w))
	if err != nil {
		return doc
	}
	return held
}

// applyNewWant makes the applied want as POST /wants does.
func (s *Server) applyNewWant(w http.ResponseWriter, r *http.Request, given map[string]any) {
	md, _ := given["metadata"].(map[string]any)
	if refs, _ := md["ownerReferences"].([]any); len(refs) > 0 {
		s.JSONError(w, r, http.StatusBadRequest, "ownerReferences", "a want applied is nobody's child")
		return
	}
	delete(md, "id")
	b, _ := json.Marshal(given)
	rec := runHandler(s.createWant, http.MethodPost, "/api/v1/wants", nil, b, "application/json")
	if rec.Code >= 300 {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(rec.Code)
		_, _ = w.Write(rec.Body.Bytes())
		return
	}
	var made struct {
		WantIDs []string `json:"want_ids"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &made)
	res := applyResult{Kind: ws.WantKind, Name: metaName(given), Result: applyCreated}
	if len(made.WantIDs) > 0 {
		res.ID = made.WantIDs[0]
	}
	s.JSONResponse(w, http.StatusCreated, res)
}

// wantByKey is the want of this id, or else of this name: none, or an error
// when two share the name.
func (s *Server) wantByKey(key string) (*mywant.Want, error) {
	if s.globalBuilder == nil {
		return nil, nil
	}
	if want, _, ok := s.globalBuilder.FindWantByID(key); ok {
		return want, nil
	}
	var named []*mywant.Want
	for _, want := range s.globalBuilder.GetWants() {
		if want.Metadata.Name == key {
			named = append(named, want)
		}
	}
	switch len(named) {
	case 0:
		return nil, nil
	case 1:
		return named[0], nil
	}
	ids := make([]string, len(named))
	for i, want := range named {
		ids[i] = want.Metadata.ID
	}
	return nil, fmt.Errorf("%d wants are named %q (%s): apply by id", len(named), key, strings.Join(ids, ", "))
}

// appliedWantDocument is a want as apply lays a document over it, and as
// get -o yaml writes it to be applied again: metadata and spec, no status.
func appliedWantDocument(want *mywant.Want) ws.Want {
	doc := wantDocument(want)
	doc.Status = nil
	return doc
}
