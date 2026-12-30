package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"

	mywant "mywant/engine/core"

	"github.com/gorilla/mux"
	ws "github.com/onelittlenightmusic/want-spec"
	"gopkg.in/yaml.v3"
)

// applyKind is how one kind is applied (apply.go): where it lives, how the
// one there is read, and which of the kind's own handlers make and change it
// — so an apply checks and keeps what the kind's endpoints always have.
type applyKind struct {
	Kind string
	// Path is where the kind lives under /api/v1, Var its route variable.
	Path, Var string
	// NameField is the document's field that names it: "metadata.name", "name" or "id".
	NameField string
	// Derived are fields the server works out (ids, counts, what uses it):
	// written back as they are, they are passed over; written otherwise, the
	// apply is refused rather than ignoring them.
	Derived []string
	// find is the one there of this name or id: its document and the key
	// its endpoints know it by.
	find func(s *Server, key string) (doc any, id string, found bool, err error)
	// create makes one; replace puts merged in place of the one of id.
	create  func(s *Server, merged map[string]any) *httptest.ResponseRecorder
	replace func(s *Server, id string, merged, given map[string]any) *httptest.ResponseRecorder
	// match is the key of the one there a document is, when it says no id
	// or name that finds it (a thing: its catalog and value).
	match func(s *Server, given map[string]any) string
	// refuse says why the one there is not applied to (made from code, a custom's).
	refuse func(s *Server, id string) string
	// normalize is merged as the server would hold it — read as the kind's
	// own type, defaults and all — so a document applied twice is unchanged
	// the second time. Nil: as it is.
	normalize func(s *Server, merged map[string]any) (map[string]any, error)
}

// viaType normalizes through T: what T does not hold is not kept.
func viaType[T any]() func(*Server, map[string]any) (map[string]any, error) {
	return func(_ *Server, m map[string]any) (map[string]any, error) {
		var v T
		b, err := json.Marshal(m)
		if err == nil {
			err = json.Unmarshal(b, &v)
		}
		if err != nil {
			return nil, err
		}
		return jsonPlain(v)
	}
}

// immutableKinds are kinds made once and never changed: apply refuses them,
// naming what to use instead.
var immutableKinds = map[string]string{
	ws.MurmurKind: "a murmur is said once and not changed: mywant murmurs create -f",
	ws.ActKind:    "an act runs once and is not changed: mywant acts create -f (or acts run)",
	ws.PlanKind:   "a plan is named by the server and not changed once made: mywant plans create -f",
}

// applyKinds are the kinds apply takes besides Want (apply_wants.go).
func applyKinds() []applyKind {
	return []applyKind{
		{
			Kind: ws.CharacterKind, Path: "characters", Var: "id", NameField: "metadata.name",
			normalize: viaType[mywant.CharacterDocument](),
			find: func(s *Server, key string) (any, string, bool, error) {
				c := characterNamed(key, "")
				if c == nil {
					c = characterNamed("", key)
				}
				if c == nil {
					return nil, "", false, nil
				}
				return c.Document(), c.ID, true, nil
			},
			// Its own apply, which lays the document over the one there by id.
			create: func(s *Server, m map[string]any) *httptest.ResponseRecorder {
				return runJSON(s.applyCharacter, http.MethodPost, "/api/v1/characters/apply", nil, m)
			},
			// What was written, not the merged whole: its apply lays it over
			// the one there itself, and only a null written clears.
			replace: func(s *Server, id string, _, given map[string]any) *httptest.ResponseRecorder {
				setPath(given, "metadata.id", id)
				return runJSON(s.applyCharacter, http.MethodPost, "/api/v1/characters/apply", nil, given)
			},
		},
		{
			Kind: ws.RecipeKind, Path: "recipes", Var: "id", NameField: "metadata.name",
			Derived:   []string{"metadata.id"},
			normalize: viaType[mywant.RecipeContent](),
			find: func(s *Server, key string) (any, string, bool, error) {
				id, err := s.recipeIDOf(key)
				if err != nil || id == "" {
					return nil, "", false, err
				}
				doc, err := s.recipeOnFile(id)
				return doc, id, err == nil, err
			},
			create: func(s *Server, m map[string]any) *httptest.ResponseRecorder {
				return runJSON(s.createRecipe, http.MethodPost, "/api/v1/recipes", nil, map[string]any{"recipe": m})
			},
			replace: func(s *Server, id string, m, _ map[string]any) *httptest.ResponseRecorder {
				return runJSON(s.updateRecipe, http.MethodPut, "/api/v1/recipes/"+id, map[string]string{"id": id}, map[string]any{"recipe": m})
			},
		},
		{
			Kind: ws.WantTypeKind, Path: "want-types", Var: "name", NameField: "metadata.name",
			// As the loader reads it: the state every type has, put in.
			normalize: func(s *Server, m map[string]any) (map[string]any, error) {
				b, err := yaml.Marshal(m)
				if err != nil {
					return nil, err
				}
				def, err := s.wantTypeLoader.HeldDefinition(b)
				if err != nil {
					return nil, err
				}
				def.APIVersion, def.Kind = ws.ResourceAPIVersion, ws.WantTypeKind
				return jsonPlain(def)
			},
			find: func(s *Server, key string) (any, string, bool, error) {
				def := s.wantTypeLoader.GetDefinition(key)
				if def == nil {
					return nil, "", false, nil
				}
				doc := *def
				doc.APIVersion, doc.Kind = ws.ResourceAPIVersion, ws.WantTypeKind
				return &doc, key, true, nil
			},
			refuse: func(s *Server, name string) string { return s.wantTypeNotReplaced(name) },
			// As YAML: a want type is kept as the YAML it was sent as.
			create: func(s *Server, m map[string]any) *httptest.ResponseRecorder {
				return runYAML(s.registerWantType, http.MethodPost, "/api/v1/want-types", nil, m)
			},
			replace: func(s *Server, name string, m, _ map[string]any) *httptest.ResponseRecorder {
				return runYAML(s.updateWantType, http.MethodPut, "/api/v1/want-types/"+name, map[string]string{"name": name}, m)
			},
		},
		{
			Kind: ws.ThingKind, Path: "things", Var: "id", NameField: "id",
			match: func(s *Server, given map[string]any) string {
				catalog, _ := given["catalog"].(string)
				value, _ := given["value"].(string)
				if _, isSubtype := DataTypeDefinitions()[catalog]; isSubtype {
					catalog = subtypeToKey(catalog)
					given["catalog"] = catalog
				}
				for _, t := range s.thingFulls() {
					if t.Catalog == catalog && t.Value == value {
						return t.ID
					}
				}
				return ""
			},
			Derived: []string{"id", "subtype", "addedOrder", "createdAt", "icon", "color", "background", "definitions", "stats", "wantIDs", "lists", "labels"},
			find: func(s *Server, key string) (any, string, bool, error) {
				for _, t := range s.thingFulls() {
					if t.ID == key {
						return typed(ws.ThingKind, t), t.ID, true, nil
					}
				}
				return nil, "", false, nil
			},
			create: func(s *Server, m map[string]any) *httptest.ResponseRecorder {
				return runJSON(s.createThing, http.MethodPost, "/api/v1/things", nil, m)
			},
			replace: func(s *Server, id string, m, _ map[string]any) *httptest.ResponseRecorder {
				return runJSON(s.patchThing, http.MethodPatch, "/api/v1/things/"+id, map[string]string{"id": id}, map[string]any{"catalog": m["catalog"], "value": m["value"]})
			},
		},
		{
			Kind: ws.ConstellationKind, Path: "constellations", Var: "name", NameField: "name",
			Derived: []string{"id", "memberKind", "memberKinds", "art"},
			find: func(s *Server, key string) (any, string, bool, error) {
				rec := runJSON(s.getConstellation, http.MethodGet, "/api/v1/constellations/"+key+"?form=spec", map[string]string{"name": key}, nil)
				if rec.Code == http.StatusNotFound {
					return nil, "", false, nil
				}
				var doc map[string]any
				if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil || rec.Code >= 300 {
					return nil, "", false, fmt.Errorf("reading constellation %s: %d %s", key, rec.Code, rec.Body)
				}
				return doc, key, true, nil
			},
			create: func(s *Server, m map[string]any) *httptest.ResponseRecorder {
				return runJSON(s.createConstellation, http.MethodPost, "/api/v1/constellations", nil, m)
			},
			replace: func(s *Server, name string, m, _ map[string]any) *httptest.ResponseRecorder {
				// Its labels and its colour, written out even when emptied: the
				// update keeps what it is not told.
				if _, ok := m["labels"]; !ok {
					m["labels"] = map[string]any{}
				}
				for _, k := range []string{"color", "capture", "captureAt"} {
					if _, ok := m[k]; !ok {
						m[k] = ""
					}
				}
				return runJSON(s.updateConstellation, http.MethodPut, "/api/v1/constellations/"+name, map[string]string{"name": name}, m)
			},
		},
		{
			Kind: ws.CharacterSkillKind, Path: "character-skills", Var: "name", NameField: "metadata.name",
			normalize: viaType[CharacterSkill](),
			find: func(s *Server, key string) (any, string, bool, error) {
				skills.load(s.skillsPath())
				sk, ok := skills.get(key)
				return sk, key, ok, nil
			},
			create: func(s *Server, m map[string]any) *httptest.ResponseRecorder {
				return runJSON(s.createSkill, http.MethodPost, "/api/v1/character-skills", nil, m)
			},
			replace: func(s *Server, name string, m, _ map[string]any) *httptest.ResponseRecorder {
				return runJSON(s.putSkill, http.MethodPut, "/api/v1/character-skills/"+name, map[string]string{"name": name}, m)
			},
		},
		{
			Kind: ws.AgentKind, Path: "agents", Var: "name", NameField: "name",
			find: func(s *Server, key string) (any, string, bool, error) {
				a, ok := s.agentRegistry.GetAgent(key)
				if !ok {
					return nil, "", false, nil
				}
				return typed(ws.AgentKind, map[string]any{"name": a.GetName(), "type": a.GetType(), "capabilities": a.GetCapabilities(), "labels": a.GetLabels()}), key, true, nil
			},
			refuse: func(s *Server, name string) string {
				if a, ok := s.agentRegistry.GetAgent(name); ok && agentHasCode(a) {
					return fmt.Sprintf("agent %s runs code (yaml/agents, a want type or Go): change it there", name)
				}
				return ""
			},
			create: func(s *Server, m map[string]any) *httptest.ResponseRecorder {
				return runJSON(s.createAgent, http.MethodPost, "/api/v1/agents", nil, m)
			},
			replace: func(s *Server, _ string, m, _ map[string]any) *httptest.ResponseRecorder {
				return runJSON(s.createAgent, http.MethodPost, "/api/v1/agents", nil, m)
			},
		},
		{
			Kind: ws.CapabilityKind, Path: "capabilities", Var: "name", NameField: "name",
			normalize: func(_ *Server, m map[string]any) (map[string]any, error) {
				out, err := viaType[mywant.Capability]()(nil, m)
				if out != nil {
					out["apiVersion"], out["kind"] = m["apiVersion"], m["kind"]
				}
				return out, err
			},
			find: func(s *Server, key string) (any, string, bool, error) {
				c, ok := s.agentRegistry.GetCapability(key)
				if !ok {
					return nil, "", false, nil
				}
				return typed(ws.CapabilityKind, c), key, true, nil
			},
			create: func(s *Server, m map[string]any) *httptest.ResponseRecorder {
				return runJSON(s.createCapability, http.MethodPost, "/api/v1/capabilities", nil, m)
			},
			replace: func(s *Server, _ string, m, _ map[string]any) *httptest.ResponseRecorder {
				return runJSON(s.createCapability, http.MethodPost, "/api/v1/capabilities", nil, m)
			},
		},
	}
}

// recipeIDOf is the registry's id of the recipe of this id or name.
func (s *Server) recipeIDOf(key string) (string, error) {
	if _, ok := s.recipeRegistry.GetRecipe(key); ok {
		return key, nil
	}
	var ids, mine []string
	for id, rec := range s.recipeRegistry.ListRecipes() {
		if rec.Recipe.Metadata.Name == key {
			ids = append(ids, id)
			if src, _ := recipeSourceOf(id); src == "" || strings.HasPrefix(src, mywant.UserRecipesDir()) {
				mine = append(mine, id)
			}
		}
	}
	switch {
	case len(ids) == 1:
		return ids[0], nil
	case len(ids) == 0:
		return "", nil
	case len(mine) == 1:
		// A bundled recipe changed once is kept as the person's own, and both
		// are loaded at the next start: theirs is the one.
		return mine[0], nil
	}
	sort.Strings(ids)
	return "", fmt.Errorf("%d recipes are named %q (%s): apply by id", len(ids), key, strings.Join(ids, ", "))
}

// recipeOnFile is a recipe whole, as its file has it. The registry keeps
// only a summary of one loaded from a file (each want's name and type, to
// keep the list small): laid over that, an apply would write the summary
// back, every want's params lost.
func (s *Server) recipeOnFile(id string) (mywant.RecipeContent, error) {
	rec, ok := s.recipeRegistry.GetRecipe(id)
	if !ok {
		return mywant.RecipeContent{}, fmt.Errorf("no recipe %s", id)
	}
	// Where a change is kept (createRecipe, updateRecipe): the person's own.
	fileBase := rec.Recipe.Metadata.CustomType
	if fileBase == "" {
		fileBase = rec.Recipe.Metadata.Name
	}
	data, err := os.ReadFile(filepath.Join(mywant.UserRecipesDir(), strings.ReplaceAll(fileBase, " ", "-")+".yaml"))
	if err != nil {
		_, read := recipeSourceOf(id)
		if read == nil {
			// Made through the API and kept nowhere else: the registry's is whole.
			return recipeDocument(rec), nil
		}
		if data, err = read(); err != nil {
			return mywant.RecipeContent{}, err
		}
	}
	var whole mywant.GenericRecipe
	if err := yaml.Unmarshal(data, &whole); err != nil {
		return mywant.RecipeContent{}, fmt.Errorf("recipe %s: %w", rec.Recipe.Metadata.Name, err)
	}
	whole.Recipe.Metadata.ID = id
	return recipeDocument(&whole), nil
}

// recipeSources is where each recipe the registry loaded came from: id →
// its path ("" embedded) and a reader of its file.
var recipeSources sync.Map

type recipeSource struct {
	path string
	read func() ([]byte, error)
}

func keepRecipeSource(id, path string, read func() ([]byte, error)) {
	recipeSources.Store(id, recipeSource{path: path, read: read})
}

func recipeSourceOf(id string) (string, func() ([]byte, error)) {
	v, ok := recipeSources.Load(id)
	if !ok {
		return "", nil
	}
	src := v.(recipeSource)
	return src.path, src.read
}

// agentHasCode reports whether an agent does something of its own — one
// registered with only a name and capabilities is data, and may be applied.
func agentHasCode(a mywant.Agent) bool {
	switch a := a.(type) {
	case *mywant.DoAgent:
		return a.Action != nil
	case *mywant.MonitorAgent:
		return a.Monitor != nil
	}
	return true
}

// applyHandler is the PATCH apply of one kind.
func (s *Server) applyHandler(k applyKind) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		key := mux.Vars(r)[k.Var]
		given, err := readApplied(r, k.Kind)
		if err != nil {
			s.JSONError(w, r, http.StatusBadRequest, "not a "+k.Kind+" document", err.Error())
			return
		}
		doc, id, found, err := k.find(s, key)
		// Sent by an id this server does not have (written out on another,
		// or a recipe's, which is new each start): the one of its name.
		if name, _ := getPath(given, k.NameField).(string); err == nil && !found && name != "" && name != key {
			doc, id, found, err = k.find(s, name)
		}
		if err == nil && !found && k.match != nil {
			if m := k.match(s, given); m != "" {
				doc, id, found, err = k.find(s, m)
			}
		}
		if err != nil {
			s.JSONError(w, r, http.StatusConflict, "which "+k.Kind, err.Error())
			return
		}
		res := applyResult{Kind: k.Kind, Name: fmt.Sprint(nonNil(getPath(given, k.NameField), key))}
		if v, ok := given["value"].(string); ok && k.Kind == ws.ThingKind {
			res.Name = v
		}
		if !found {
			// Named by where it was sent, when it does not name itself.
			if k.NameField == "id" {
				delete(given, "id")
			} else if getPath(given, k.NameField) == nil {
				setPath(given, k.NameField, key)
				res.Name = key
			}
			for _, f := range k.Derived {
				delPath(given, f)
			}
			if dryRun(r) {
				res.Result = applyCreated
				s.JSONResponse(w, http.StatusOK, res)
				return
			}
			s.applyWrite(w, r, k.create(s, given), res, applyCreated, http.StatusCreated)
			return
		}
		res.ID = id
		on, err := jsonPlain(doc)
		if err != nil {
			s.JSONError(w, r, http.StatusInternalServerError, "reading the "+k.Kind, err.Error())
			return
		}
		delete(on, "status")
		// A field the server works out: as it is, passed over; else refused.
		for _, f := range k.Derived {
			if g := getPath(given, f); g != nil && !reflect.DeepEqual(g, getPath(on, f)) {
				s.JSONError(w, r, http.StatusBadRequest, f+" is not applied",
					fmt.Sprintf("%s is worked out by the server; leave it out", f))
				return
			}
			delPath(given, f)
		}
		merged, changed, err := laid(on, given)
		if err == nil && changed && k.normalize != nil {
			var held map[string]any
			if held, err = k.normalize(s, merged); err == nil {
				changed = !same(held, on)
			}
		}
		if err != nil {
			s.JSONError(w, r, http.StatusBadRequest, "not a "+k.Kind, err.Error())
			return
		}
		if n := getPath(merged, k.NameField); n != nil {
			res.Name = fmt.Sprint(n)
		}
		if !changed {
			res.Result = applyUnchanged
			s.JSONResponse(w, http.StatusOK, res)
			return
		}
		// Not to be changed through the API (made by code, a custom's): said
		// only when it would change — written back as it is, it is unchanged.
		if why := refuseOf(s, k, id); why != "" {
			s.JSONError(w, r, http.StatusConflict, "not applied", why)
			return
		}
		if dryRun(r) {
			res.Result = applyConfigured
			s.JSONResponse(w, http.StatusOK, res)
			return
		}
		s.applyWrite(w, r, k.replace(s, id, merged, given), res, applyConfigured, http.StatusOK)
	}
}

func refuseOf(s *Server, k applyKind, id string) string {
	if k.refuse == nil {
		return ""
	}
	return k.refuse(s, id)
}

// applyWrite answers with what the kind's handler said: its error as it is,
// else the result.
func (s *Server) applyWrite(w http.ResponseWriter, r *http.Request, rec *httptest.ResponseRecorder, res applyResult, result string, code int) {
	if rec.Code >= 300 {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(rec.Code)
		_, _ = w.Write(rec.Body.Bytes())
		return
	}
	if res.ID == "" {
		var made struct {
			ID       string `json:"id"`
			Metadata struct {
				ID string `json:"id"`
			} `json:"metadata"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &made)
		res.ID = made.ID
		if res.ID == "" {
			res.ID = made.Metadata.ID
		}
	}
	res.Result = result
	s.JSONResponse(w, code, res)
}

// runJSON runs h with body as JSON.
func runJSON(h http.HandlerFunc, method, path string, vars map[string]string, body any) *httptest.ResponseRecorder {
	var b []byte
	if body != nil {
		b, _ = json.Marshal(body)
	}
	return runHandler(h, method, path, vars, b, "application/json")
}

// runYAML runs h with body as YAML.
func runYAML(h http.HandlerFunc, method, path string, vars map[string]string, body any) *httptest.ResponseRecorder {
	b, _ := yaml.Marshal(body)
	return runHandler(h, method, path, vars, b, "application/yaml")
}

// getPath is the value at a dotted path of doc, or nil.
func getPath(doc map[string]any, path string) any {
	var cur any = doc
	for _, p := range strings.Split(path, ".") {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = m[p]
	}
	return cur
}

// setPath puts v at a dotted path of doc, making the maps on the way.
func setPath(doc map[string]any, path string, v any) {
	parts := strings.Split(path, ".")
	m := doc
	for _, p := range parts[:len(parts)-1] {
		next, ok := m[p].(map[string]any)
		if !ok {
			next = map[string]any{}
			m[p] = next
		}
		m = next
	}
	m[parts[len(parts)-1]] = v
}

// delPath takes away the value at a dotted path of doc.
func delPath(doc map[string]any, path string) {
	parts := strings.Split(path, ".")
	m := doc
	for _, p := range parts[:len(parts)-1] {
		next, ok := m[p].(map[string]any)
		if !ok {
			return
		}
		m = next
	}
	delete(m, parts[len(parts)-1])
}

func nonNil(v any, or string) any {
	if v == nil {
		return or
	}
	return v
}

// kindsDiscovery is GET /api/v1/kinds: each kind, where it lives, and whether
// apply takes it — what the CLI reads to send each document where it goes.
type kindInfo struct {
	Kind      string `json:"kind"`
	Path      string `json:"path"`
	Applyable bool   `json:"applyable"`
	// Why it is not, and what to use instead.
	Instead string `json:"instead,omitempty"`
	// NameField is the field of its document that names it.
	NameField string `json:"nameField,omitempty"`
}

func (s *Server) listKinds(w http.ResponseWriter, r *http.Request) {
	out := []kindInfo{{Kind: ws.WantKind, Path: "wants", Applyable: true, NameField: "metadata.name"}}
	for _, k := range applyKinds() {
		out = append(out, kindInfo{Kind: k.Kind, Path: k.Path, Applyable: true, NameField: k.NameField})
	}
	paths := map[string]string{ws.MurmurKind: "murmurs", ws.ActKind: "acts", ws.PlanKind: "plans"}
	for _, kind := range []string{ws.PlanKind, ws.ActKind, ws.MurmurKind} {
		out = append(out, kindInfo{Kind: kind, Path: paths[kind], Instead: immutableKinds[kind], NameField: "metadata.name"})
	}
	s.JSONResponse(w, http.StatusOK, map[string]any{"apiVersion": ws.ResourceAPIVersion, "kinds": out})
}

// routeApply puts each kind's apply on its PATCH, ahead of whatever else
// that path's PATCH does.
//
// GET <path>/<name or id>?form=apply is the document an apply is laid over —
// what mywant get writes, to be changed and applied again: no status.
func (s *Server) routeApply(api *mux.Router) {
	api.HandleFunc("/kinds", s.listKinds).Methods("GET", "OPTIONS")
	api.HandleFunc("/wants/{id}", s.appliedWant).Methods("GET").Queries("form", "apply")
	for _, k := range applyKinds() {
		at := "/" + k.Path + "/{" + k.Var + "}"
		api.HandleFunc(at, s.applyHandler(k)).Methods("PATCH").HeadersRegexp("Content-Type", "apply-patch")
		api.HandleFunc(at, s.appliedDocument(k)).Methods("GET").Queries("form", "apply")
	}
}

// appliedDocument is GET ?form=apply of one kind.
func (s *Server) appliedDocument(k applyKind) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		key := mux.Vars(r)[k.Var]
		doc, _, found, err := k.find(s, key)
		switch {
		case err != nil:
			s.JSONError(w, r, http.StatusConflict, "which "+k.Kind, err.Error())
		case !found:
			s.JSONError(w, r, http.StatusNotFound, "no "+k.Kind+" "+key, "")
		default:
			out, err := jsonPlain(doc)
			if err != nil {
				s.JSONError(w, r, http.StatusInternalServerError, "reading the "+k.Kind, err.Error())
				return
			}
			delete(out, "status")
			s.writeDocument(w, r, http.StatusOK, out)
		}
	}
}

// dryRun: the apply says what it would do, and does nothing.
func dryRun(r *http.Request) bool {
	v := r.URL.Query().Get("dryRun")
	return v == "true" || v == "All" || v == "1"
}
