package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	mywant "mywant/engine/core"
)

// applyGet reads path as JSON (the document get -o yaml writes).
func applyGet(t *testing.T, s *Server, path string) map[string]any {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("Accept", "application/json")
	rec := httptest.NewRecorder()
	s.router.ServeHTTP(rec, req)
	var doc map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("GET %s: %d %s", path, rec.Code, rec.Body)
	}
	return doc
}

// applyCase is one kind's walk: made, applied again (unchanged), a field
// changed (the rest kept), a field cleared, and what get writes applied back.
type applyCase struct {
	kind, path string
	create     string // the document that makes it
	key        string // its name, or "" when the server names it (id)
	change     string // a partial document
	changed    func(doc map[string]any) bool
	clear      string // a document that writes something null
	cleared    func(doc map[string]any) bool
	get        string // the GET of its document ({id} filled)
}

func TestApplyKinds(t *testing.T) {
	s := patchTestServer(t)
	s.config.ConfigPath = t.TempDir() + "/config.yaml" // skills kept beside it
	skills = &skillRegistry{}

	// A thing first: it is a constellation's member below.
	rec, made := applyDo(t, s, "/api/v1/things/-", "apiVersion: mywant.io/v1\nkind: Thing\ncatalog: landmarks\nvalue: ApplyTower\n")
	if rec.Code != http.StatusCreated || made.ID == "" {
		t.Fatalf("thing: %d %s", rec.Code, rec.Body)
	}
	thingID := made.ID

	cases := []applyCase{
		{
			kind: "Character", path: "characters", key: "apply-chr",
			create: "apiVersion: mywant.io/v1\nkind: Character\nmetadata: {name: apply-chr, labels: {theme: x, keep: k}}\nspec: {avatar: \"⛳\", color: \"#0b7a4b\"}\n",
			change: "apiVersion: mywant.io/v1\nkind: Character\nspec: {color: \"#111111\"}\n",
			changed: func(d map[string]any) bool {
				return getPath(d, "spec.color") == "#111111" && getPath(d, "spec.avatar") == "⛳"
			},
			clear: "apiVersion: mywant.io/v1\nkind: Character\nmetadata: {labels: {theme: null}}\n",
			cleared: func(d map[string]any) bool {
				return getPath(d, "metadata.labels.theme") == nil && getPath(d, "metadata.labels.keep") == "k"
			},
			get: "/api/v1/characters/{id}?form=spec",
		},
		{
			kind: "Recipe", path: "recipes", key: "apply-recipe",
			create: "apiVersion: mywant.io/v1\nkind: Recipe\nmetadata: {name: apply-recipe, description: first, version: \"1\"}\nwants:\n  - metadata: {name: a, type: queue}\n    spec: {params: {service_time: 0.1}}\n",
			change: "apiVersion: mywant.io/v1\nkind: Recipe\nmetadata: {description: second}\n",
			changed: func(d map[string]any) bool {
				return getPath(d, "metadata.description") == "second" && getPath(d, "metadata.version") == "1"
			},
			clear: "apiVersion: mywant.io/v1\nkind: Recipe\nmetadata: {version: null}\n",
			cleared: func(d map[string]any) bool {
				return nilOrEmpty(getPath(d, "metadata.version")) && getPath(d, "metadata.description") == "second" && getPath(d, "metadata.name") == "apply-recipe"
			},
			get: "/api/v1/recipes/{id}?form=spec",
		},
		{
			kind: "WantType", path: "want-types", key: "apply_type",
			create: "apiVersion: mywant.io/v1\nkind: WantType\nmetadata: {name: apply_type, title: First, description: for apply, version: \"1.0\", category: test, pattern: independent, labels: {a: \"1\", b: \"2\"}}\nparameters:\n  - {name: n, type: string, description: a word}\n",
			change: "apiVersion: mywant.io/v1\nkind: WantType\nmetadata: {title: Second}\n",
			changed: func(d map[string]any) bool {
				return getPath(d, "metadata.title") == "Second" && getPath(d, "metadata.category") == "test"
			},
			clear: "apiVersion: mywant.io/v1\nkind: WantType\nmetadata: {labels: {a: null}}\n",
			cleared: func(d map[string]any) bool {
				return getPath(d, "metadata.labels.a") == nil && getPath(d, "metadata.labels.b") == "2"
			},
			get: "/api/v1/want-types/{id}?form=spec",
		},
		{
			kind: "Thing", path: "things",
			create:  "apiVersion: mywant.io/v1\nkind: Thing\ncatalog: landmarks\nvalue: ApplyBridge\n",
			change:  "apiVersion: mywant.io/v1\nkind: Thing\nvalue: ApplyBridge2\n",
			changed: func(d map[string]any) bool { return d["value"] == "ApplyBridge2" && d["catalog"] == "landmarks" },
			get:     "/api/v1/things/{id}",
		},
		{
			kind: "Constellation", path: "constellations", key: "apply-group",
			create: "apiVersion: mywant.io/v1\nkind: Constellation\nname: apply-group\nmembers: [" + thingID + "]\ncolor: \"#ff0000\"\nlabels: {a: \"1\", b: \"2\"}\n",
			change: "apiVersion: mywant.io/v1\nkind: Constellation\ncolor: \"#00ff00\"\n",
			changed: func(d map[string]any) bool {
				m, _ := d["members"].([]any)
				return d["color"] == "#00ff00" && len(m) == 1
			},
			clear: "apiVersion: mywant.io/v1\nkind: Constellation\nlabels: {a: null}\n",
			cleared: func(d map[string]any) bool {
				return getPath(d, "labels.a") == nil && getPath(d, "labels.b") == "2" && d["color"] == "#00ff00"
			},
			get: "/api/v1/constellations/{id}?form=spec",
		},
		{
			kind: "CharacterSkill", path: "character-skills", key: "apply-skill",
			create: "apiVersion: mywant.io/v1\nkind: CharacterSkill\nmetadata: {name: apply-skill}\nspec: {label: 接続, digit: 2, description: つなぐ}\n",
			change: "apiVersion: mywant.io/v1\nkind: CharacterSkill\nspec: {label: つなぐ}\n",
			changed: func(d map[string]any) bool {
				return getPath(d, "spec.label") == "つなぐ" && getPath(d, "spec.description") == "つなぐ"
			},
			clear: "apiVersion: mywant.io/v1\nkind: CharacterSkill\nspec: {description: null}\n",
			cleared: func(d map[string]any) bool {
				return nilOrEmpty(getPath(d, "spec.description")) && getPath(d, "spec.label") == "つなぐ"
			},
			get: "/api/v1/character-skills/{id}",
		},
		{
			kind: "Agent", path: "agents", key: "apply_agent",
			create: "apiVersion: mywant.io/v1\nkind: Agent\nname: apply_agent\ntype: do\ncapabilities: [apply_cap]\nlabels: {a: \"1\", b: \"2\"}\n",
			change: "apiVersion: mywant.io/v1\nkind: Agent\ncapabilities: [apply_cap, other_cap]\n",
			changed: func(d map[string]any) bool {
				c, _ := d["capabilities"].([]any)
				return len(c) == 2 && d["type"] == "do"
			},
			clear:   "apiVersion: mywant.io/v1\nkind: Agent\nlabels: {a: null}\n",
			cleared: func(d map[string]any) bool { return getPath(d, "labels.a") == nil && getPath(d, "labels.b") == "2" },
			get:     "/api/v1/agents/{id}",
		},
		{
			kind: "Capability", path: "capabilities", key: "apply_cap",
			create: "apiVersion: mywant.io/v1\nkind: Capability\nname: apply_cap\ngives: [x]\ndescription: first\n",
			change: "apiVersion: mywant.io/v1\nkind: Capability\ndescription: second\n",
			changed: func(d map[string]any) bool {
				g, _ := d["gives"].([]any)
				return d["description"] == "second" && len(g) == 1
			},
			clear:   "apiVersion: mywant.io/v1\nkind: Capability\ndescription: null\n",
			cleared: func(d map[string]any) bool { _, has := d["description"]; return !has },
			get:     "/api/v1/capabilities/{id}",
		},
	}
	for _, c := range cases {
		t.Run(c.kind, func(t *testing.T) {
			at := "/api/v1/" + c.path + "/"
			key := c.key
			if key == "" {
				key = "-"
			}
			rec, res := applyDo(t, s, at+key, c.create)
			if rec.Code != http.StatusCreated || res.Result != applyCreated {
				t.Fatalf("create: %d %s", rec.Code, rec.Body)
			}
			id := res.ID
			if c.key != "" && c.kind != "Recipe" {
				id = c.key
			}
			if c.kind == "Character" {
				id = res.ID
			}
			if id == "" {
				t.Fatalf("no id: %s", rec.Body)
			}
			getPathOf := strings.ReplaceAll(c.get, "{id}", id)
			if rec, res = applyDo(t, s, at+id, c.create); res.Result != applyUnchanged {
				t.Fatalf("again: %d %s", rec.Code, rec.Body)
			}
			if rec, res = applyDo(t, s, at+id, c.change); res.Result != applyConfigured {
				t.Fatalf("change: %d %s", rec.Code, rec.Body)
			}
			if d := applyGet(t, s, getPathOf); !c.changed(d) {
				t.Errorf("after change: %v", d)
			}
			if rec, res = applyDo(t, s, at+id, c.change); res.Result != applyUnchanged {
				t.Errorf("change again: %d %s", rec.Code, rec.Body)
			}
			if c.clear != "" {
				if rec, res = applyDo(t, s, at+id, c.clear); res.Result != applyConfigured {
					t.Fatalf("clear: %d %s", rec.Code, rec.Body)
				}
				if d := applyGet(t, s, getPathOf); !c.cleared(d) {
					t.Errorf("after clear: %v", d)
				}
			}
			// What get writes, applied back as it is: nothing to change.
			doc := applyGet(t, s, getPathOf)
			b, _ := json.Marshal(doc)
			if rec, res = applyDo(t, s, at+id, string(b)); res.Result != applyUnchanged {
				t.Errorf("get applied back: %d %s", rec.Code, rec.Body)
			}
		})
	}
	// A thing that says no id is the one of its catalog and value.
	if rec, res := applyDo(t, s, "/api/v1/things/-", "apiVersion: mywant.io/v1\nkind: Thing\ncatalog: landmark\nvalue: ApplyTower\n"); res.Result != applyUnchanged || res.ID != thingID {
		t.Errorf("thing by its value: %d %s", rec.Code, rec.Body)
	}
	// Made by the server or another, a field the server works out is refused, not ignored.
	if rec, _ := applyDo(t, s, "/api/v1/things/"+thingID, "apiVersion: mywant.io/v1\nkind: Thing\nwantIDs: [want-x]\n"); rec.Code != http.StatusBadRequest {
		t.Errorf("derived field: %d %s", rec.Code, rec.Body)
	}
	// Another kind sent to a kind's path.
	if rec, _ := applyDo(t, s, "/api/v1/agents/x", "apiVersion: mywant.io/v1\nkind: Capability\nname: x\n"); rec.Code != http.StatusBadRequest {
		t.Errorf("another kind: %d", rec.Code)
	}
	// A want type sent through the API is kept where the next start reads it.
	if again := patchTestServer(t); again.wantTypeLoader.GetDefinition("apply_type") == nil {
		t.Error("want type not there at the next start")
	}
}

// An agent that runs code is not applied to; nor is a custom's want type.
func TestApplyRefusesCode(t *testing.T) {
	s := patchTestServer(t)
	s.agentRegistry.RegisterAgent(&mywant.DoAgent{BaseAgent: mywant.BaseAgent{Name: "coded", Type: "do"}, Action: func(_ context.Context, _ *mywant.Want) error { return nil }})
	if rec, _ := applyDo(t, s, "/api/v1/agents/coded", "apiVersion: mywant.io/v1\nkind: Agent\nname: coded\ntype: do\ncapabilities: [z]\n"); rec.Code != http.StatusConflict {
		t.Errorf("coded agent: %d %s", rec.Code, rec.Body)
	}
	for _, kind := range []string{"Murmur", "Act", "Plan"} {
		if _, ok := immutableKinds[kind]; !ok {
			t.Errorf("%s is not refused", kind)
		}
	}
	rec := httptest.NewRecorder()
	s.router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/kinds", nil))
	if !strings.Contains(rec.Body.String(), `"kind":"Murmur"`) || !strings.Contains(rec.Body.String(), `"path":"want-types"`) {
		t.Errorf("kinds: %s", rec.Body)
	}
}

// nilOrEmpty: a field cleared is gone, or — one its type always writes — empty.
func nilOrEmpty(v any) bool { return v == nil || v == "" }

// get ?form=apply, by name or id, and a dry run that writes nothing.
func TestApplyGetAndDryRun(t *testing.T) {
	s := patchTestServer(t)
	applyDo(t, s, "/api/v1/wants/apply-me", applyBase)
	w := applyWaitWant(t, s, "apply-me")
	for _, key := range []string{"apply-me", w.Metadata.ID} {
		d := applyGet(t, s, "/api/v1/wants/"+key+"?form=apply")
		if getPath(d, "metadata.name") != "apply-me" || d["status"] != nil {
			t.Errorf("get %s: %v", key, d)
		}
	}
	if rec, res := applyDo(t, s, "/api/v1/wants/apply-me?dryRun=true", strings.Replace(applyBase, "0.1", "0.9", 1)); res.Result != applyConfigured {
		t.Fatalf("dry run: %d %s", rec.Code, rec.Body)
	}
	if rec, res := applyDo(t, s, "/api/v1/capabilities/dry_cap?dryRun=true", "apiVersion: mywant.io/v1\nkind: Capability\nname: dry_cap\ngives: [x]\n"); res.Result != applyCreated {
		t.Fatalf("dry create: %d %s", rec.Code, rec.Body)
	}
	if _, ok := s.agentRegistry.GetCapability("dry_cap"); ok {
		t.Error("dry run made it")
	}
	if p := w.GetSpec().Params["service_time"]; p != 0.1 {
		t.Errorf("dry run wrote: %v", p)
	}
	d := applyGet(t, s, "/api/v1/capabilities/flight_agency?form=apply")
	if d["kind"] != "Capability" || d["name"] != "flight_agency" {
		t.Errorf("capability: %v", d)
	}
}

// A recipe of the person's own: its file in ~/.mywant/recipes taken into
// resources.db, registered as a summary (each want's name and type); applied,
// it is laid over the whole recipe — its wants' params kept — and the change
// kept in its row. A custom's link stays a file.
func TestApplyRecipeFromFile(t *testing.T) {
	s := patchTestServer(t)
	dir := mywant.UserRecipesDir()
	_ = os.MkdirAll(dir, 0755)
	file := dir + "/file-recipe.yaml"
	if err := os.WriteFile(file, []byte("recipe:\n  metadata: {name: file-recipe, description: first}\n  wants:\n    - metadata: {name: a, type: queue}\n      spec: {params: {service_time: 0.3}}\n"), 0644); err != nil {
		t.Fatal(err)
	}
	target := t.TempDir() + "/custom-recipe.yaml"
	_ = os.WriteFile(target, []byte("recipe:\n  metadata: {name: custom-recipe}\n  wants: []\n"), 0644)
	_ = os.Symlink(target, dir+"/custom-recipe.yaml")
	defer os.Remove(dir + "/custom-recipe.yaml")
	defer mywant.ForgetRecipe("file-recipe")
	if n, err := mywant.TakeInUserRecipes(dir); err != nil || n != 1 {
		t.Fatalf("taken in: %d %v", n, err)
	}
	if _, err := os.Stat(file + ".imported"); err != nil {
		t.Fatal("not .imported")
	}
	if _, err := os.Lstat(dir + "/custom-recipe.yaml"); err != nil {
		t.Fatal("a custom's link was taken")
	}
	loadKeptRecipes(s.recipeRegistry)
	d := applyGet(t, s, "/api/v1/recipes/file-recipe?form=apply")
	if !strings.Contains(mustJSON(d), `"service_time":0.3`) {
		t.Fatalf("get is not the whole recipe: %v", d)
	}
	if rec, res := applyDo(t, s, "/api/v1/recipes/file-recipe", mustJSON(d)); res.Result != applyUnchanged {
		t.Fatalf("applied back: %d %s", rec.Code, rec.Body)
	}
	if rec, res := applyDo(t, s, "/api/v1/recipes/file-recipe", "apiVersion: mywant.io/v1\nkind: Recipe\nmetadata: {description: second}\n"); res.Result != applyConfigured {
		t.Fatalf("change: %d %s", rec.Code, rec.Body)
	}
	b, err := mywant.NewGenericRecipeLoader("").ReadFile(mywant.KeptRecipePath("file-recipe"))
	if err != nil || !strings.Contains(string(b), "service_time: 0.3") || !strings.Contains(string(b), "second") {
		t.Errorf("kept after apply (%v):\n%s", err, b)
	}
	// The next start (which registers the kept ones): from the row, whole.
	again := patchTestServer(t)
	if d := applyGet(t, again, "/api/v1/recipes/file-recipe?form=apply"); getPath(d, "metadata.description") != "second" {
		t.Errorf("after start: %v", d)
	}
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
