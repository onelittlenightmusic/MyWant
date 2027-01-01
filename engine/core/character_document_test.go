package mywant

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"mywant/engine/safefile"

	ws "github.com/onelittlenightmusic/want-spec"
	"gopkg.in/yaml.v3"
)

func fullCharacter() Character {
	yes, half, off := true, 0.5, false
	c := Character{
		ID: "chr-1", Name: "me", Avatar: "🐺", Color: "#84cc16", Shape: "star", About: "a person",
		CreatedAt: 1798508957999, AssignedDeviceIDs: []string{"mac-1"}, AuraCardWantID: "want-1",
		Labels: map[string]string{"theme": "x", LabelTileDesign: "cubic"}, AvatarImage: "data:image/png;base64,AA==",
		MoveSpeed: 2, Speed: 1.5,
		Display: CharacterDisplay{ColorMode: "dark", SoundEnabled: &yes, CardOpacity: &half, Language: "en",
			Ext: map[string]any{"canvas": map[string]any{"design": "forest"}}},
		Timings: []TimingDef{{Name: "uneasy", If: "mood_uneasy", Notify: true}},
		Mind:    &CharacterMind{Agent: "mind_x", Params: map[string]any{"cwd": "/tmp"}},
		Watch: &CharacterWatch{Hours: "9-12", PerDay: 1, Triggers: []ws.CharacterTrigger{{WantType: "w", Capability: "c", Enabled: &off,
			Actions: &ws.TriggerActions{Yes: []ws.TriggerAction{{Do: ws.TriggerDoRide}, {Do: ws.TriggerDoUse, Arg: "goto"}}}}}},
		Ride: &CharacterRide{Vehicle: ws.RideVehicleGolfCart},
		Hear: []CharacterHear{{Type: ws.CharacterHearAny}, {Type: "gmail", Timings: []string{"new"}, Range: ws.HearRangeAny, Nearest: 2}},
	}
	target := AuraTarget{Kind: "want-type", Name: "weather", Path: "params/at"}
	c.AuraDefaults = map[string]AuraMark{target.Key(): {Target: target, Value: "Tokyo", Mode: AuraModeSet, By: "chr-1"}}
	return c
}

// Every field of a character is in its document, and comes back out of it.
func TestCharacterDocumentRoundTrip(t *testing.T) {
	c := fullCharacter()
	v := reflect.ValueOf(c)
	for i := range v.NumField() {
		// The two only read from files of long ago (moveDesignToLabels).
		if name := v.Type().Field(i).Name; v.Field(i).IsZero() && name != "TileDesign" && name != "AuraDesign" {
			t.Errorf("%s is not tried here", name)
		}
	}
	if got := CharacterOf(c.Document()); !reflect.DeepEqual(got, c) {
		t.Errorf("came back\n%+v\nnot\n%+v", got, c)
	}
	doc := c.Document()
	doc.Metadata.Labels["theme"] = "other"
	if c.Labels["theme"] != "x" {
		t.Error("the document shares the character's labels")
	}
}

// A file from before is written as a CharacterList, kept as it was beside it,
// and read back the same.
func TestCharactersFileFromBefore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "characters.yaml")
	c := fullCharacter()
	asks := map[string][]CharacterAsk{c.ID: {{Want: "w1", Type: "transit", At: time.Date(2026, 11, 17, 21, 0, 0, 0, time.UTC),
		Places: []AskPlace{{Param: "to", Value: "中野", Kind: "station"}}}}}
	was, err := yaml.Marshal(characterFlatFile{Characters: []Character{c}, Homes: asks})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, was, 0o644); err != nil {
		t.Fatal(err)
	}
	// From before: read, written back as a CharacterList (still a file —
	// a flat one may hold marks a document has no place for), as it was kept.
	m := &characterManager{file: safefile.Kept{Path: path}}
	m.load()
	if !reflect.DeepEqual(m.store.Characters, []Character{c}) || !reflect.DeepEqual(m.store.Homes, asks) {
		t.Fatalf("from before: read %+v", m.store)
	}
	now, _ := os.ReadFile(path)
	if !strings.HasPrefix(string(now), "apiVersion: mywant.io/v1\nkind: CharacterList\nitems:\n") {
		t.Fatalf("from before: written\n%s", now)
	}
	if kept, _ := os.ReadFile(path + ".before-list"); string(kept) != string(was) {
		t.Fatalf("from before: not kept as it was")
	}
	// Next start: the list taken into resources.db beside it, the file
	// renamed .imported; and every start after, read from the rows.
	for _, turn := range []string{"taken in", "from the rows"} {
		m := &characterManager{file: safefile.Kept{Path: path}}
		m.load()
		if m.table == nil || !reflect.DeepEqual(m.store.Characters, []Character{c}) || !reflect.DeepEqual(m.store.Homes, asks) {
			t.Fatalf("%s: table %v, read %+v", turn, m.table != nil, m.store)
		}
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("%s: file still there", turn)
		}
		if _, err := os.Stat(path + ".imported"); err != nil {
			t.Fatalf("%s: not kept as .imported", turn)
		}
		if _, err := os.Stat(filepath.Join(filepath.Dir(path), ResourcesDBFile)); err != nil {
			t.Fatalf("%s: no resources.db beside it", turn)
		}
	}
}
