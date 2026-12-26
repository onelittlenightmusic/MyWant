package mywant

import (
	"log"
	"mywant/engine/safefile"
	"path/filepath"
	"sync"
)

// WebElementMark records one character's mark on a DOM element found by the
// web inspector overlay, attributed by CharacterID/Color (resolved server-side
// from the character record, never trusted from the client) so the same
// hostname can accumulate marks from multiple characters across sessions.
type WebElementMark struct {
	Role        string `yaml:"role"                json:"role"`
	Name        string `yaml:"name"                json:"name"`
	Selector    string `yaml:"selector"             json:"selector"`
	FieldKey    string `yaml:"fieldKey,omitempty"   json:"fieldKey,omitempty"`
	HtmlName    string `yaml:"htmlName,omitempty"   json:"htmlName,omitempty"`
	CharacterID string `yaml:"characterId"          json:"characterId"`
	Color       string `yaml:"color"                json:"color"`
}

// webMarkStoreFile is the root document persisted to ~/.mywant/web_marks.yaml.
type webMarkStoreFile struct {
	Marks map[string][]WebElementMark `yaml:"marks"` // hostname -> marks, all characters merged
}

var (
	globalWebMarkStore     *webMarkManager
	globalWebMarkStoreOnce sync.Once
)

type webMarkManager struct {
	mu    sync.RWMutex
	file  safefile.Kept
	store webMarkStoreFile
}

// GetWebMarkManager returns the singleton web-mark manager.
func GetWebMarkManager() *webMarkManager {
	globalWebMarkStoreOnce.Do(func() {
		m := &webMarkManager{file: safefile.Kept{Path: filepath.Join(MyWantHomeDir(), "web_marks.yaml")}}
		m.load()
		globalWebMarkStore = m
	})
	return globalWebMarkStore
}

func (m *webMarkManager) load() {
	var s webMarkStoreFile
	if !m.file.Load(&s) {
		return
	}
	m.store = s
	log.Printf("[WebMarkStore] Loaded marks for %d hostname(s) from %s", len(s.Marks), m.file.Path)
}

// Get returns every mark (from every character) recorded for the given hostname.
func (m *webMarkManager) Get(hostname string) []WebElementMark {
	m.mu.RLock()
	defer m.mu.RUnlock()
	src := m.store.Marks[hostname]
	out := make([]WebElementMark, len(src))
	copy(out, src)
	return out
}

// Package-level functions
func GetWebMarks(hostname string) []WebElementMark { return GetWebMarkManager().Get(hostname) }
