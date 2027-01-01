package mywant

import (
	"encoding/json"
	"fmt"
	"time"

	ws "github.com/onelittlenightmusic/want-spec"
	"gopkg.in/yaml.v3"
)

// A character as a document — want-spec's Character (apiVersion, kind,
// metadata, spec, status), the one form it has: what the API takes and
// writes (server/character_documents.go), and what characters.yaml keeps, a
// CharacterList of them. Character is how it is held in memory.

type (
	CharacterDocument = ws.Character
	CharacterWatch    = ws.CharacterWatch
	CharacterRide     = ws.CharacterRide
	CharacterHear     = ws.CharacterHear
	CapabilityTell    = ws.CapabilityTell
)

// recast is v in another type of the same keys, nothing of v shared with it.
func recast[T any](v any) T {
	var out T
	if b, err := yaml.Marshal(v); err != nil {
		WarnLog("[CharacterStore] not written as a document: %v", err)
	} else if err := yaml.Unmarshal(b, &out); err != nil {
		WarnLog("[CharacterStore] not read as a document: %v", err)
	}
	return out
}

// Document is c as a document, nothing of c shared with it.
func (c Character) Document() CharacterDocument {
	tm := ws.TypeMetaOf(ws.CharacterKind)
	doc := CharacterDocument{
		APIVersion: tm.APIVersion, Kind: tm.Kind,
		Metadata: ws.CharacterMetadata{ID: c.ID, Name: c.Name, Labels: c.Labels},
		Spec: ws.CharacterSpec{
			Avatar: c.Avatar, Color: c.Color, Shape: c.Shape, About: c.About,
			Timings: c.Timings, Watch: c.Watch, Ride: c.Ride, AvatarImage: c.AvatarImage,
			MoveSpeed: c.MoveSpeed, Speed: c.Speed, Hear: c.Hear,
		},
		Status: &ws.CharacterStatus{AssignedDeviceIDs: c.AssignedDeviceIDs, AuraCardWantID: c.AuraCardWantID},
	}
	if c.CreatedAt != 0 {
		doc.Status.CreatedAt = time.UnixMilli(c.CreatedAt).UTC().Format(time.RFC3339Nano)
	}
	doc = recast[CharacterDocument](doc)
	if c.Mind != nil {
		mind := recast[ws.CharacterMind](c.Mind)
		doc.Spec.Mind = &mind
	}
	if d := recast[ws.CharacterDisplay](c.Display); !emptyYAML(d) {
		doc.Spec.Display = &d
	}
	if len(c.AuraDefaults) > 0 {
		doc.Spec.AuraDefaults = recast[map[string]ws.CharacterMark](c.AuraDefaults)
	}
	return doc
}

func emptyYAML(v any) bool {
	b, err := yaml.Marshal(v)
	return err == nil && string(b) == "{}\n"
}

// CharacterOf is the character a document is of.
func CharacterOf(doc CharacterDocument) Character {
	doc = recast[CharacterDocument](doc)
	c := Character{
		ID: doc.Metadata.ID, Name: doc.Metadata.Name, Labels: doc.Metadata.Labels,
		Avatar: doc.Spec.Avatar, Color: doc.Spec.Color, Shape: doc.Spec.Shape, About: doc.Spec.About,
		Timings: doc.Spec.Timings, Watch: doc.Spec.Watch, Ride: doc.Spec.Ride, AvatarImage: doc.Spec.AvatarImage,
		MoveSpeed: doc.Spec.MoveSpeed, Speed: doc.Spec.Speed, Hear: doc.Spec.Hear,
	}
	if doc.Spec.Mind != nil {
		mind := recast[CharacterMind](doc.Spec.Mind)
		c.Mind = &mind
	}
	if doc.Spec.Display != nil {
		c.Display = recast[CharacterDisplay](doc.Spec.Display)
	}
	if len(doc.Spec.AuraDefaults) > 0 {
		c.AuraDefaults = recast[map[string]AuraMark](doc.Spec.AuraDefaults)
	}
	if st := doc.Status; st != nil {
		c.AssignedDeviceIDs, c.AuraCardWantID = st.AssignedDeviceIDs, st.AuraCardWantID
		if at, err := time.Parse(time.RFC3339Nano, st.CreatedAt); err == nil {
			c.CreatedAt = at.UnixMilli()
		}
	}
	return c
}

// ReplaceSpec puts what a document says of a character — who they are and
// what is chosen for them, all of it — in place of what they had. What the
// server keeps of them (when made, their devices, their card, their asks)
// stays.
func (m *characterManager) ReplaceSpec(id string, doc CharacterDocument) (*Character, bool) {
	next := CharacterOf(doc)
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, c := range m.store.Characters {
		if c.ID == id {
			next.ID, next.CreatedAt = id, c.CreatedAt
			next.AssignedDeviceIDs, next.AuraCardWantID = c.AssignedDeviceIDs, c.AuraCardWantID
			m.store.Characters[i] = next
			m.save()
			cp := next
			return &cp, true
		}
	}
	return nil, false
}

func ReplaceCharacterSpec(id string, doc CharacterDocument) (*Character, bool) {
	return GetCharacterManager().ReplaceSpec(id, doc)
}

// ── characters.yaml ──────────────────────────────────────────────────────────

type characterListFile struct {
	APIVersion string              `yaml:"apiVersion"`
	Kind       string              `yaml:"kind"`
	Items      []CharacterDocument `yaml:"items"`
}

// characterFlatFile is the file as it was before it was a CharacterList.
type characterFlatFile struct {
	Characters []Character               `yaml:"characters"`
	Homes      map[string][]CharacterAsk `yaml:"homes,omitempty"`
}

// MarshalYAML writes the file as a CharacterList, each one's asks in its
// status. Marks still in the shape before targets have no place in a
// document: until they are moved (MigrateAuraDefaults), as it was. So too
// while the file from before could not be kept (writeAsList).
func (f characterStoreFile) MarshalYAML() (any, error) {
	if f.flat {
		return characterFlatFile{Characters: f.Characters, Homes: f.Homes}, nil
	}
	for _, c := range f.Characters {
		for _, mark := range c.AuraDefaults {
			if mark.LegacyKey != "" || mark.LegacySection != "" {
				return characterFlatFile{Characters: f.Characters, Homes: f.Homes}, nil
			}
		}
	}
	out := characterListFile{APIVersion: ws.ResourceAPIVersion, Kind: ws.ListKind(ws.CharacterKind), Items: []CharacterDocument{}}
	for _, c := range f.Characters {
		doc := c.Document()
		if asks := f.Homes[c.ID]; len(asks) > 0 {
			doc.Status.Asks = recast[[]ws.CharacterAsk](asks)
		}
		out.Items = append(out.Items, doc)
	}
	return out, nil
}

// hasLegacyMarks: marks in the shape from before targets, which a document
// has no place for (MigrateAuraDefaults moves them).
func (f characterStoreFile) hasLegacyMarks() bool {
	for _, c := range f.Characters {
		for _, mark := range c.AuraDefaults {
			if mark.LegacyKey != "" || mark.LegacySection != "" {
				return true
			}
		}
	}
	return false
}

// rows are the characters as their table keeps them: each its document,
// its asks in its status, as the file's list held them.
func (f characterStoreFile) rows() ([]KeptRow, error) {
	rows := make([]KeptRow, 0, len(f.Characters))
	for _, c := range f.Characters {
		doc := c.Document()
		if asks := f.Homes[c.ID]; len(asks) > 0 {
			doc.Status.Asks = recast[[]ws.CharacterAsk](asks)
		}
		b, err := json.Marshal(doc)
		if err != nil {
			return nil, fmt.Errorf("character %s: %w", c.ID, err)
		}
		rows = append(rows, KeptRow{ID: c.ID, Data: b})
	}
	return rows, nil
}

// readRows reads the characters from their table; how many.
func (f *characterStoreFile) readRows(t *KeptTable) (int, error) {
	n := 0
	err := t.Each(func(id string, data []byte) error {
		var doc CharacterDocument
		if err := json.Unmarshal(data, &doc); err != nil {
			return fmt.Errorf("character %s: %w", id, err)
		}
		c := CharacterOf(doc)
		f.Characters = append(f.Characters, c)
		if doc.Status != nil && len(doc.Status.Asks) > 0 {
			if f.Homes == nil {
				f.Homes = map[string][]CharacterAsk{}
			}
			f.Homes[c.ID] = recast[[]CharacterAsk](doc.Status.Asks)
		}
		n++
		return nil
	})
	return n, err
}

// UnmarshalYAML reads the file, a CharacterList or as it was before.
func (f *characterStoreFile) UnmarshalYAML(node *yaml.Node) error {
	var list characterListFile
	if err := node.Decode(&list); err != nil {
		return err
	}
	if list.Kind == "" {
		var flat characterFlatFile
		if err := node.Decode(&flat); err != nil {
			return err
		}
		f.Characters, f.Homes, f.flat = flat.Characters, flat.Homes, true
		return nil
	}
	if err := ws.CheckKind(list.APIVersion, list.Kind, ws.ListKind(ws.CharacterKind)); err != nil {
		return err
	}
	for _, doc := range list.Items {
		c := CharacterOf(doc)
		f.Characters = append(f.Characters, c)
		if doc.Status != nil && len(doc.Status.Asks) > 0 {
			if f.Homes == nil {
				f.Homes = map[string][]CharacterAsk{}
			}
			f.Homes[c.ID] = recast[[]CharacterAsk](doc.Status.Asks)
		}
	}
	return nil
}

// HearOf is what c hears: its Hear, else every want within the neighborhood
// (want-spec's DefaultCharacterHear).
func HearOf(c Character) []CharacterHear {
	if len(c.Hear) > 0 {
		return c.Hear
	}
	return ws.DefaultCharacterHear()
}
