package server

// character_documents.go — a character as a document, want-spec's Character:
//
//	apiVersion: mywant.io/v1
//	kind: Character
//	metadata: {id, name, labels}
//	spec:     who they are and what is chosen for them
//	status:   what the server keeps of them (read; passed over when given)
//
//	POST /api/v1/characters         made (409 when its metadata.id is taken)
//	PUT  /api/v1/characters/{id}    put in place of theirs: what it leaves out
//	                                is left out
//	POST /api/v1/characters/apply   laid on the character it names (by id, else
//	                                by name), or made: what it leaves out is
//	                                left as it is, null takes away
//	POST /api/v1/characters/export  a CharacterList of them
//	POST /api/v1/characters/import  one read back in
//
// YAML or JSON. characters.yaml is a CharacterList too (core's
// character_document.go). POST and PUT read the form from before it (name,
// avatar, … at the top) as well, for the clients that still send it.

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"

	mywant "mywant/engine/core"

	"github.com/gorilla/mux"
	ws "github.com/onelittlenightmusic/want-spec"
	"gopkg.in/yaml.v3"
)

// isCharacterDocument says whether a body is a document, not the form from
// before: it has a metadata or a spec.
func isCharacterDocument(body []byte) bool {
	var at map[string]yaml.Node
	if yaml.Unmarshal(body, &at) != nil {
		return false
	}
	_, metadata := at["metadata"]
	_, spec := at["spec"]
	return metadata || spec
}

// readCharacterDocument lays a document on doc: a field it does not know is a
// fault, not passed over.
func readCharacterDocument(body []byte, doc *mywant.CharacterDocument) error {
	dec := yaml.NewDecoder(bytes.NewReader(body))
	dec.KnownFields(true)
	if err := dec.Decode(doc); err != nil {
		return err
	}
	return ws.CheckKind(doc.APIVersion, doc.Kind, ws.CharacterKind)
}

// layCharacterDocument is doc with body laid on it, as a JSON Merge Patch
// (RFC 7396) is: maps joined, lists replaced, null takes away.
func layCharacterDocument(doc mywant.CharacterDocument, body []byte) (out mywant.CharacterDocument, err error) {
	var on, given map[string]any
	b, err := yaml.Marshal(doc)
	if err == nil {
		err = errors.Join(yaml.Unmarshal(b, &on), yaml.Unmarshal(body, &given))
	}
	if err == nil {
		b, err = yaml.Marshal(mergePatch(on, given))
	}
	if err == nil {
		err = readCharacterDocument(b, &out)
	}
	return out, err
}

func mergePatch(on, given map[string]any) map[string]any {
	if on == nil {
		on = map[string]any{}
	}
	for k, v := range given {
		switch v := v.(type) {
		case nil:
			delete(on, k)
		case map[string]any:
			under, _ := on[k].(map[string]any)
			on[k] = mergePatch(under, v)
		default:
			on[k] = v
		}
	}
	return on
}

// checkCharacterDocument says what is wrong with a whole document.
func (s *Server) checkCharacterDocument(doc mywant.CharacterDocument) error {
	var errs []error
	if strings.TrimSpace(doc.Metadata.Name) == "" {
		errs = append(errs, errors.New("metadata.name is required"))
	}
	if doc.Spec.Watch != nil {
		if err := doc.Spec.Watch.Check(); err != nil {
			errs = append(errs, fmt.Errorf("spec.watch: %w", err))
		}
	}
	if m := doc.Spec.Mind; m != nil {
		switch {
		case !s.isMindAgent(m.Agent):
			errs = append(errs, fmt.Errorf("spec.mind: %q is no capability labelled mind (mywant characters minds)", m.Agent))
		case doc.Metadata.ID == robotCharacterID || doc.Metadata.Labels[mywant.LabelRobot] == "true":
			errs = append(errs, errors.New("spec.mind: one that acts as a robot is answered as the robot is"))
		}
	}
	return errors.Join(errs...)
}

// addCharacter makes a character, with a mouth to be talked to by and legs.
func (s *Server) addCharacter(c mywant.Character) mywant.Character {
	made := mywant.AddCharacter(c)
	// Made here rather than left for the next restart, so somebody can be
	// talked to the moment they exist.
	s.ensureCharacterChatWant(made.ID)
	// See character_motion_wants.go.
	s.ensureCharacterMotionWant(made.ID)
	go broadcastSSE("character_changed", made.ID)
	return made
}

// makeCharacterOf makes the character a document (checked) is of.
func (s *Server) makeCharacterOf(doc mywant.CharacterDocument) mywant.Character {
	doc.Status = nil
	return s.addCharacter(mywant.CharacterOf(doc))
}

// putCharacterDocument puts a document (checked) in place of a character's.
func (s *Server) putCharacterDocument(was mywant.Character, doc mywant.CharacterDocument) mywant.Character {
	now, ok := mywant.ReplaceCharacterSpec(was.ID, doc)
	if !ok {
		return was
	}
	if was.ID != robotCharacterID {
		if mywant.IsRobotCharacter(*now) != mywant.IsRobotCharacter(was) {
			s.ensureCharacterChatWant(was.ID) // a robot now, or a person again
		} else if !reflect.DeepEqual(was.Document().Spec.Mind, now.Document().Spec.Mind) {
			s.remakeCharacterMouth(was.ID)
		}
	}
	go broadcastSSE("character_changed", was.ID)
	return *now
}

func characterNamed(id, name string) *mywant.Character {
	if id != "" {
		c, _ := mywant.GetCharacter(id)
		return c
	}
	for _, c := range mywant.ListCharacters() {
		if c.Name == name {
			return &c
		}
	}
	return nil
}

// createCharacterDocument makes the character a document is of.
func (s *Server) createCharacterDocument(w http.ResponseWriter, r *http.Request, body []byte) {
	var doc mywant.CharacterDocument
	err := readCharacterDocument(body, &doc)
	if err == nil {
		err = s.checkCharacterDocument(doc)
	}
	if err != nil {
		s.JSONError(w, r, http.StatusBadRequest, "Invalid Character document", err.Error())
		return
	}
	if id := doc.Metadata.ID; id != "" && characterNamed(id, "") != nil {
		s.JSONError(w, r, http.StatusConflict, "Character exists already", id)
		return
	}
	s.writeDocument(w, r, http.StatusCreated, s.makeCharacterOf(doc).Document())
}

// replaceCharacterDocument puts a document in place of character id's.
func (s *Server) replaceCharacterDocument(w http.ResponseWriter, r *http.Request, id string, body []byte) {
	was, ok := mywant.GetCharacter(id)
	if !ok {
		s.JSONError(w, r, http.StatusNotFound, "Character not found", id)
		return
	}
	var doc mywant.CharacterDocument
	err := readCharacterDocument(body, &doc)
	if err == nil && doc.Metadata.ID != "" && doc.Metadata.ID != id {
		err = fmt.Errorf("metadata.id is %s, not %s", doc.Metadata.ID, id)
	}
	doc.Metadata.ID = id
	if err == nil {
		err = s.checkCharacterDocument(doc)
	}
	if err != nil {
		s.JSONError(w, r, http.StatusBadRequest, "Invalid Character document", err.Error())
		return
	}
	s.writeDocument(w, r, http.StatusOK, s.putCharacterDocument(*was, doc).Document())
}

// applyCharacter handles POST /api/v1/characters/apply: a Character document
// laid on the character it names (by id, else by name), or made
// (layCharacterDocument).
func (s *Server) applyCharacter(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		s.JSONError(w, r, http.StatusBadRequest, "Invalid request body", err.Error())
		return
	}
	var given mywant.CharacterDocument
	if err = readCharacterDocument(body, &given); err == nil && given.Metadata.ID == "" && given.Metadata.Name == "" {
		err = errors.New("metadata.id or metadata.name is required")
	}
	if err != nil {
		s.JSONError(w, r, http.StatusBadRequest, "Invalid Character document", err.Error())
		return
	}
	was := characterNamed(given.Metadata.ID, given.Metadata.Name)
	doc := given
	if was != nil {
		doc, err = layCharacterDocument(was.Document(), body)
		doc.Metadata.ID = was.ID
	}
	if err == nil {
		err = s.checkCharacterDocument(doc)
	}
	if err != nil {
		s.JSONError(w, r, http.StatusBadRequest, "Invalid Character document", err.Error())
		return
	}
	if was == nil {
		s.writeDocument(w, r, http.StatusCreated, s.makeCharacterOf(doc).Document())
		return
	}
	s.writeDocument(w, r, http.StatusOK, s.putCharacterDocument(*was, doc).Document())
}

// exportCharacters handles POST /api/v1/characters/export[?ids=a,b]: a
// CharacterList, in YAML.
func (s *Server) exportCharacters(w http.ResponseWriter, r *http.Request) {
	only := map[string]bool{}
	for _, id := range splitList(r.URL.Query().Get("ids")) {
		only[id] = true
	}
	docs := []mywant.CharacterDocument{}
	for _, c := range mywant.ListCharacters() {
		if len(only) == 0 || only[c.ID] {
			docs = append(docs, c.Document())
		}
	}
	writeYAML(w, map[string]any{"apiVersion": ws.ResourceAPIVersion, "kind": ws.ListKind(ws.CharacterKind), "items": docs})
}

// importedCharacters is what an import holds: a CharacterList, one Character,
// or the plain list an export was before.
func importedCharacters(body []byte) ([]mywant.CharacterDocument, error) {
	var flat []mywant.Character
	if yaml.Unmarshal(body, &flat) == nil {
		var docs []mywant.CharacterDocument
		for _, c := range flat {
			docs = append(docs, c.Document())
		}
		return docs, nil
	}
	if isCharacterDocument(body) {
		var doc mywant.CharacterDocument
		err := readCharacterDocument(body, &doc)
		return []mywant.CharacterDocument{doc}, err
	}
	var list struct {
		APIVersion string                     `yaml:"apiVersion"`
		Kind       string                     `yaml:"kind"`
		Items      []mywant.CharacterDocument `yaml:"items"`
	}
	dec := yaml.NewDecoder(bytes.NewReader(body))
	dec.KnownFields(true)
	if err := dec.Decode(&list); err != nil {
		return nil, err
	}
	for _, doc := range list.Items {
		if err := ws.CheckKind(doc.APIVersion, doc.Kind, ws.CharacterKind); err != nil {
			return nil, err
		}
	}
	return list.Items, ws.CheckKind(list.APIVersion, list.Kind, ws.ListKind(ws.CharacterKind))
}

// importCharacters handles POST /api/v1/characters/import: one of an id
// already here is put in place of theirs, any other made under its id. All of
// them, or — one of them not right — none.
func (s *Server) importCharacters(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		s.JSONError(w, r, http.StatusBadRequest, "Invalid request body", err.Error())
		return
	}
	docs, err := importedCharacters(body)
	if err == nil && len(docs) == 0 {
		err = errors.New("no characters in it")
	}
	for i, doc := range docs {
		if bad := s.checkCharacterDocument(doc); bad != nil {
			err = errors.Join(err, fmt.Errorf("items[%d]: %w", i, bad))
		}
	}
	if err != nil {
		s.JSONError(w, r, http.StatusBadRequest, "Invalid CharacterList", err.Error())
		return
	}
	var ids []string
	for _, doc := range docs {
		if was, ok := mywant.GetCharacter(doc.Metadata.ID); ok {
			ids = append(ids, s.putCharacterDocument(*was, doc).ID)
			continue
		}
		ids = append(ids, s.makeCharacterOf(doc).ID)
	}
	s.JSONResponse(w, http.StatusOK, map[string]any{"imported": ids})
}

// createCharacter handles POST /api/v1/characters: a Character document, made.
func (s *Server) createCharacter(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		s.JSONError(w, r, http.StatusBadRequest, "Invalid request body", err.Error())
		return
	}
	if isCharacterDocument(body) {
		s.createCharacterDocument(w, r, body)
		return
	}
	// The form from before.
	r.Body = io.NopCloser(bytes.NewReader(body))
	var c mywant.Character
	if !s.decodeBody(w, r, &c) {
		return
	}
	if err := s.checkCharacterDocument(c.Document()); err != nil {
		s.JSONError(w, r, http.StatusBadRequest, "Invalid character", err.Error())
		return
	}
	s.JSONResponse(w, http.StatusCreated, s.addCharacter(c))
}

// updateCharacter handles PUT /api/v1/characters/{id}: a Character document,
// put in place of theirs. In the form from before, only who they are (name,
// avatar, color, shape) is replaced.
func (s *Server) updateCharacter(w http.ResponseWriter, r *http.Request) {
	id := mux.Vars(r)["id"]
	body, err := io.ReadAll(r.Body)
	if err != nil {
		s.JSONError(w, r, http.StatusBadRequest, "Invalid request body", err.Error())
		return
	}
	if isCharacterDocument(body) {
		s.replaceCharacterDocument(w, r, id, body)
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	var updated mywant.Character
	if !s.decodeBody(w, r, &updated) {
		return
	}
	if strings.TrimSpace(updated.Name) == "" {
		s.JSONError(w, r, http.StatusBadRequest, "name is required", "")
		return
	}
	if !mywant.UpdateCharacter(id, updated) {
		s.JSONError(w, r, http.StatusNotFound, "Character not found", id)
		return
	}
	c, _ := mywant.GetCharacter(id)
	go broadcastSSE("character_changed", id)
	s.JSONResponse(w, http.StatusOK, c)
}
