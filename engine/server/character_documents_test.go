package server

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	mywant "mywant/engine/core"

	"github.com/gorilla/mux"
)

// One document made, read, laid on, put in place and refused — the same form
// all the way; and the form from before, still read.
func TestCharacterDocuments(t *testing.T) {
	s := &Server{agentRegistry: mywant.NewAgentRegistry(), globalBuilder: mywant.NewChainBuilder(nil)}
	r := mux.NewRouter()
	r.HandleFunc("/characters", s.createCharacter).Methods("POST")
	r.HandleFunc("/characters/apply", s.applyCharacter).Methods("POST")
	r.HandleFunc("/characters/export", s.exportCharacters).Methods("POST")
	r.HandleFunc("/characters/import", s.importCharacters).Methods("POST")
	r.HandleFunc("/characters/{id}", s.updateCharacter).Methods("PUT")
	r.HandleFunc("/characters/{id}", s.getCharacter).Methods("GET")
	do := func(method, path, body string, code int) string {
		t.Helper()
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
		if w.Code != code {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body)
		}
		return w.Body.String()
	}
	doc := func(body string) (d mywant.CharacterDocument) {
		t.Helper()
		if err := json.Unmarshal([]byte(body), &d); err != nil || d.Kind != "Character" || d.APIVersion != "mywant.io/v1" {
			t.Fatalf("not a document (%v): %s", err, body)
		}
		return d
	}
	const caddie = `
apiVersion: mywant.io/v1
kind: Character
metadata: {id: chr-doc-test, name: doc-test, labels: {theme: x}}
spec:
  avatar: "⛳"
  color: "#0b7a4b"
  display: {colorMode: dark}
  watch:
    hours: 9-12
    triggers: [{wantType: booking, capability: soon}, {wantType: slots, capability: usual}]
`
	made := doc(do("POST", "/characters", caddie, 201))
	defer mywant.DeleteCharacter("chr-doc-test")
	if made.Metadata.ID != "chr-doc-test" || made.Spec.Avatar != "⛳" || len(made.Spec.Watch.Triggers) != 2 || made.Status.CreatedAt == "" {
		t.Fatalf("made %+v", made)
	}
	do("POST", "/characters", caddie, 409)
	if got := doc(do("GET", "/characters/chr-doc-test?form=spec", "", 200)); got.Status.CreatedAt != made.Status.CreatedAt || got.Spec.Display.ColorMode != "dark" {
		t.Errorf("read %+v", got)
	}

	// Laid on: what is left out is left, a list replaced, null taken away.
	got := doc(do("POST", "/characters/apply", `{"kind":"Character","metadata":{"name":"doc-test","labels":{"b":"1"}},"spec":{"color":null,"watch":{"triggers":[{"wantType":"slots","capability":"usual","enabled":false}]}}}`, 200))
	if got.Spec.Avatar != "⛳" || got.Spec.Color != "" || got.Metadata.Labels["theme"] != "x" || got.Metadata.Labels["b"] != "1" ||
		got.Spec.Watch.Hours != "9-12" || len(got.Spec.Watch.Triggers) != 1 || got.Spec.Watch.Triggers[0].On() {
		t.Errorf("laid on %+v %+v", got, got.Spec.Watch)
	}
	if got := doc(do("POST", "/characters/apply", "metadata: {id: chr-doc-test}\nspec:\n  watch:\n", 200)); got.Spec.Watch != nil || got.Spec.Avatar != "⛳" {
		t.Errorf("taken away %+v", got.Spec)
	}

	// The form from before: who they are, the rest as it is.
	do("PUT", "/characters/chr-doc-test", `{"name":"doc-test","avatar":"🏌️","color":"#111111"}`, 200)
	if got := doc(do("GET", "/characters/chr-doc-test?form=spec", "", 200)); got.Spec.Avatar != "🏌️" || got.Spec.Display.ColorMode != "dark" {
		t.Errorf("from before %+v", got.Spec)
	}

	// Put in place: what is left out is left out, the server's own kept.
	got = doc(do("PUT", "/characters/chr-doc-test", "kind: Character\nmetadata: {name: doc-test}\nspec: {avatar: x}\nstatus: {createdAt: \"2001-01-01T00:00:00Z\"}\n", 200))
	if got.Spec.Avatar != "x" || got.Spec.Display != nil || len(got.Metadata.Labels) != 0 || got.Status.CreatedAt != made.Status.CreatedAt {
		t.Errorf("put in place %+v", got)
	}

	for name, body := range map[string]string{
		"misspelt":     "metadata: {name: doc-test}\nspec: {avatr: x}",
		"other kind":   "kind: Want\nmetadata: {name: doc-test}\nspec: {}",
		"no name":      "kind: Character\nspec: {avatar: x}",
		"other id":     "metadata: {id: chr-other, name: doc-test}\nspec: {}",
		"watch":        "metadata: {name: doc-test}\nspec: {watch: {hours: 22-7}}",
		"no mind":      "metadata: {name: doc-test}\nspec: {mind: {agent: nobody}}",
		"nothing":      "{}",
		"before, bare": `{"avatar":"x"}`,
	} {
		t.Run(name, func(t *testing.T) { do("PUT", "/characters/chr-doc-test", body, 400) })
	}

	// Written out and read back.
	list := do("POST", "/characters/export?ids=chr-doc-test", "", 200)
	if !strings.Contains(list, "kind: CharacterList") {
		t.Errorf("export %s", list)
	}
	mywant.DeleteCharacter("chr-doc-test")
	do("POST", "/characters/import", list, 200)
	if c, ok := mywant.GetCharacter("chr-doc-test"); !ok || c.Avatar != "x" {
		t.Errorf("import %+v", c)
	}
	do("POST", "/characters/import", "- {id: chr-doc-test, name: doc-test, avatar: y}", 200)
	if c, _ := mywant.GetCharacter("chr-doc-test"); c.Avatar != "y" {
		t.Errorf("import of before %+v", c)
	}
}
