package mywant

import (
	"encoding/json"
	"sync"
	"sync/atomic"
)

// StateLabelSet: which state keys are goal/current/plan/internal, in a sync.Map (written once, read
// by many goroutines), replaced whole through an atomic pointer; JSON as a plain map, YAML via MarshalYAML.
type StateLabelSet struct {
	p atomic.Pointer[sync.Map]
}

func (s *StateLabelSet) load() *sync.Map { return s.p.Load() }

// writable is the map to write to, made on the first write.
func (s *StateLabelSet) writable() *sync.Map {
	if m := s.p.Load(); m != nil {
		return m
	}
	s.p.CompareAndSwap(nil, &sync.Map{})
	return s.p.Load()
}

// Get is the key's label, and whether it has one.
func (s *StateLabelSet) Get(key string) (StateLabel, bool) {
	m := s.load()
	if m == nil {
		return LabelNone, false
	}
	v, ok := m.Load(key)
	if !ok {
		return LabelNone, false
	}
	return v.(StateLabel), true
}

// Is: the key is labelled l.
func (s *StateLabelSet) Is(key string, l StateLabel) bool {
	got, ok := s.Get(key)
	return ok && got == l
}

// Has: the key has a label.
func (s *StateLabelSet) Has(key string) bool {
	_, ok := s.Get(key)
	return ok
}

// Set labels the key, seen at once.
func (s *StateLabelSet) Set(key string, l StateLabel) {
	s.writable().Store(key, l)
}

// SetIfAbsent labels the key unless it has a label; the label it has.
func (s *StateLabelSet) SetIfAbsent(key string, l StateLabel) StateLabel {
	v, _ := s.writable().LoadOrStore(key, l)
	return v.(StateLabel)
}

// Range calls fn for each key and its label until fn says false.
func (s *StateLabelSet) Range(fn func(key string, l StateLabel) bool) {
	m := s.load()
	if m == nil {
		return
	}
	m.Range(func(k, v any) bool { return fn(k.(string), v.(StateLabel)) })
}

// Replace puts these labels in place of all there were, in one step.
func (s *StateLabelSet) Replace(labels map[string]StateLabel) {
	m := &sync.Map{}
	for k, l := range labels {
		m.Store(k, l)
	}
	s.p.Store(m)
}

// Map is the labels as a plain map, a copy.
func (s *StateLabelSet) Map() map[string]StateLabel {
	out := map[string]StateLabel{}
	s.Range(func(k string, l StateLabel) bool { out[k] = l; return true })
	return out
}

// Len is how many keys have a label.
func (s *StateLabelSet) Len() int {
	n := 0
	s.Range(func(string, StateLabel) bool { n++; return true })
	return n
}

// IsZero: no labels (omitted from JSON — omitzero — as the empty map was).
func (s *StateLabelSet) IsZero() bool { return s == nil || s.Len() == 0 }

func (s *StateLabelSet) MarshalJSON() ([]byte, error) { return json.Marshal(s.Map()) }

func (s *StateLabelSet) UnmarshalJSON(data []byte) error {
	var m map[string]StateLabel
	if err := json.Unmarshal(data, &m); err != nil {
		return err
	}
	s.Replace(m)
	return nil
}
