package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log"
	mywant "mywant/engine/core"
	"path/filepath"
	"sort"
	"strconv"
	"sync"
	"time"

	"gopkg.in/yaml.v3"
)

// Memo event sources — how a value came to be recorded in the memo.
const (
	MemoSourceWantParam       = "want-param"      // a want parameter with a subType (ThingHook)
	ThingSourceAuraDefinition = "aura-definition" // a catalog definition named via aura-defaults
	MemoSourceCardName        = "card-name"       // pressing X on a card to name its final result
	// A name taken back. The ledger only ever grows, so un-naming something is
	// another line in it rather than the removal of an earlier one — which is
	// what lets the whole history stay readable after the fact.
	ThingSourceAuraDefinitionRemoved = "aura-definition-removed"
)

// definitionSources are the ways a name gets given. Both of them: naming a
// field and naming a card's result are one act reached from two places (X on a
// card goes through cardAuraName, a field through setCharacterAuraDefault), and
// the ledger has to recognise both or the one it does not know about has no
// history — no author, no want, and no time it happened.
var definitionSources = map[string]bool{
	ThingSourceAuraDefinition: true,
	MemoSourceCardName:        true,
}

// maxMemoEvents caps the on-disk event log. Oldest events are dropped first.
const maxMemoEvents = 2000

// ThingEvent is one provenance record: a named value entering (or re-entering)
// the memo, with when it happened and which want / character produced it.
type ThingEvent struct {
	At      string `json:"at"      yaml:"at"`      // RFC3339 timestamp
	Catalog string `json:"catalog" yaml:"catalog"` // memo.yaml section key, e.g. "places"
	Subtype string `json:"subtype" yaml:"subtype"` // data subtype/kind, e.g. "place"
	Value   string `json:"value"   yaml:"value"`   // the NAME given, e.g. "会社", "run"
	Source  string `json:"source"  yaml:"source"`  // one of MemoSource*

	// NamedValue is what the name was given TO — the image URL behind "run", the
	// coordinate behind "会社". Value above is only the name, so without this the
	// ledger cannot say what was actually remembered, and the value lives
	// nowhere but the character who signed the mark. A thing is meant to be the
	// record, not a label pointing at one.
	//
	// `any` because a named value is a coordinate object as often as it is a
	// string. Absent for sources that name a value with no separate subject
	// (a want parameter IS its own value).
	NamedValue any `json:"namedValue,omitempty" yaml:"namedValue,omitempty"`

	WantID   string `json:"wantId,omitempty"   yaml:"wantId,omitempty"`
	WantType string `json:"wantType,omitempty" yaml:"wantType,omitempty"`

	CharacterID   string `json:"characterId,omitempty"   yaml:"characterId,omitempty"`
	CharacterName string `json:"characterName,omitempty" yaml:"characterName,omitempty"`
}

// ThingEventStore appends provenance events (kept in resources.db, below).
// The memo itself (memo.yaml) only keeps the deduplicated value list; this store
// keeps the timeline of when/where each value was named. Thread-safe.
type ThingEventStore struct {
	path string
	mu   sync.Mutex

	// The parsed file, kept between reads. Every listing of things and every
	// resolution of a thing's name asks this store a question, and each of
	// those used to re-read and re-parse the whole timeline from disk — up to
	// maxMemoEvents of it. On a busy board that parse was the single largest
	// piece of the server's CPU, spent over and over on a file that changes
	// only when somebody names something.
	cached   []ThingEvent
	rowsRead bool // cached holds the rows
}

func newThingEventStore() *ThingEventStore {
	return &ThingEventStore{path: thingPath("thing-events.yaml")}
}

// load returns the timeline, parsing the file only when it has changed since
// last time. The mtime and size are taken from a stat, which is cheap next to
// the parse; the file is checked rather than assumed unchanged because this
// process is not guaranteed to be the only writer.
func (m *ThingEventStore) load() []ThingEvent {
	if m.rowsRead {
		return m.cached
	}
	t, err := m.table()
	if err != nil {
		log.Printf("[WARN] thing events: %v", err)
		return nil
	}
	var events []ThingEvent
	_ = t.Each(func(_ string, data []byte) error {
		var ev ThingEvent
		if json.Unmarshal(data, &ev) == nil {
			events = append(events, ev)
		}
		return nil
	})
	m.cached, m.rowsRead = events, true
	return m.cached
}

// The timeline is kept in resources.db beside where its file was
// (core/resource_db.go), a row an event, oldest first. Adding one writes its
// row, and at the cap deletes the oldest: the 150KB file was written whole
// for each. The file from before is taken in and renamed .imported. Read
// once: this server is its only writer.

// table is the timeline's table, the file from before taken in.
func (m *ThingEventStore) table() (*mywant.KeptTable, error) {
	t, err := mywant.ResourceTableIn(filepath.Dir(m.path), "thing_events")
	if err != nil {
		return nil, err
	}
	if _, err := t.TakeIn(m.path, func(data []byte) ([]mywant.KeptRow, error) {
		var events []ThingEvent
		if err := yaml.Unmarshal(data, &events); err != nil {
			return nil, err
		}
		return thingEventRows(events)
	}); err != nil {
		log.Printf("[WARN] thing events: taking in %s: %v", m.path, err)
	}
	return t, nil
}

// thingEventRows: an event's id is its time and what it says, numbered when
// the same is said twice — the same for it each time the timeline is kept.
func thingEventRows(events []ThingEvent) ([]mywant.KeptRow, error) {
	rows := make([]mywant.KeptRow, 0, len(events))
	seen := map[string]int{}
	for _, ev := range events {
		b, err := json.Marshal(ev)
		if err != nil {
			return nil, err
		}
		sum := sha256.Sum256(b)
		key := ev.At + "-" + hex.EncodeToString(sum[:6])
		n := seen[key]
		seen[key] = n + 1
		if n > 0 {
			key += "-" + strconv.Itoa(n)
		}
		rows = append(rows, mywant.KeptRow{ID: key, Data: b})
	}
	return rows, nil
}

func (m *ThingEventStore) save(events []ThingEvent) error {
	t, err := m.table()
	if err != nil {
		return err
	}
	rows, err := thingEventRows(events)
	if err != nil {
		return err
	}
	return t.Sync(rows)
}

// Record appends one event, stamping the time if unset. Newest events are stored
// last on disk; readers reverse for most-recent-first.
func (m *ThingEventStore) Record(ev ThingEvent) error {
	if ev.Value == "" || ev.Catalog == "" {
		return nil
	}
	if ev.At == "" {
		ev.At = time.Now().Format(time.RFC3339)
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	// A copy, not an append onto what load() handed back: that slice is the
	// cache every reader is now being served from, and appending into spare
	// capacity would edit it underneath them.
	old := m.load()
	events := make([]ThingEvent, 0, len(old)+1)
	events = append(append(events, old...), ev)
	if len(events) > maxMemoEvents {
		events = events[len(events)-maxMemoEvents:]
	}
	if err := m.save(events); err != nil {
		m.cached, m.rowsRead = nil, false
		return err
	}
	m.cached = events
	return nil
}

// All returns every event, most-recent first, capped at limit (0 = no cap).
func (m *ThingEventStore) All(limit int) []ThingEvent {
	m.mu.Lock()
	defer m.mu.Unlock()
	return reverseCap(m.load(), limit)
}

// ForValue returns events for one (catalog, value) pair, most-recent first,
// capped at limit (0 = no cap).
func (m *ThingEventStore) ForValue(catalog, value string, limit int) []ThingEvent {
	m.mu.Lock()
	defer m.mu.Unlock()
	all := m.load()
	filtered := make([]ThingEvent, 0)
	for _, ev := range all {
		if ev.Catalog == catalog && ev.Value == value {
			filtered = append(filtered, ev)
		}
	}
	return reverseCap(filtered, limit)
}

// WantTypeCount is a want type and how many times a value was used with it.
type WantTypeCount struct {
	Type  string `json:"type"`
	Count int    `json:"count"`
}

// MemoStat is the per-value usage summary derived from the event log.
type MemoStat struct {
	Count        int             `json:"count"`        // number of recorded uses
	LastUsed     string          `json:"lastUsed"`     // RFC3339 timestamp of the most recent use
	TopWantTypes []WantTypeCount `json:"topWantTypes"` // most-used want types, desc (up to 3)
	// When a want last read it (a parameter of a want whose Progress ran),
	// and the last time as each "<want type>.<parameter>" — thing_reads.go.
	LastRead string            `json:"lastRead,omitempty"`
	ReadAs   map[string]string `json:"readAs,omitempty"`
}

// Stats aggregates the event log into per-(catalog,value) usage counts, last use
// time, and the top want types the value was used with. RFC3339 timestamps (same
// local zone) sort lexicographically, so a string max gives the most recent.
func (m *ThingEventStore) Stats() map[string]map[string]MemoStat {
	m.mu.Lock()
	defer m.mu.Unlock()

	type acc struct {
		count  int
		last   string
		byType map[string]int
	}
	agg := make(map[string]map[string]*acc)
	for _, ev := range m.load() {
		if ev.Catalog == "" || ev.Value == "" {
			continue
		}
		byVal := agg[ev.Catalog]
		if byVal == nil {
			byVal = make(map[string]*acc)
			agg[ev.Catalog] = byVal
		}
		a := byVal[ev.Value]
		if a == nil {
			a = &acc{byType: make(map[string]int)}
			byVal[ev.Value] = a
		}
		a.count++
		if ev.At > a.last {
			a.last = ev.At
		}
		if ev.WantType != "" {
			a.byType[ev.WantType]++
		}
	}

	out := make(map[string]map[string]MemoStat, len(agg))
	for cat, byVal := range agg {
		out[cat] = make(map[string]MemoStat, len(byVal))
		for val, a := range byVal {
			out[cat][val] = MemoStat{Count: a.count, LastUsed: a.last, TopWantTypes: topWantTypes(a.byType, 3)}
		}
	}
	return out
}

// topWantTypes returns the n most-used want types, count desc then name asc.
func topWantTypes(byType map[string]int, n int) []WantTypeCount {
	list := make([]WantTypeCount, 0, len(byType))
	for t, c := range byType {
		list = append(list, WantTypeCount{Type: t, Count: c})
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].Count != list[j].Count {
			return list[i].Count > list[j].Count
		}
		return list[i].Type < list[j].Type
	})
	if len(list) > n {
		list = list[:n]
	}
	return list
}

// reverseCap returns src reversed (newest first) and truncated to limit.
func reverseCap(src []ThingEvent, limit int) []ThingEvent {
	out := make([]ThingEvent, 0, len(src))
	for i := len(src) - 1; i >= 0; i-- {
		out = append(out, src[i])
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out
}

// ── Definitions: the named values, read back out of the ledger ───────────────

// ThingDefinition is one name currently in force: what it is called, what it
// was given to, and who signed it.
//
// Derived from the ledger rather than stored: the ledger is the record, and a
// definition is just its latest word on one (character, kind, name). That also
// means the whole history behind a name stays available — the same events, read
// without the collapsing.
type ThingDefinition struct {
	Catalog string `json:"catalog"`
	Subtype string `json:"subtype"`
	Name    string `json:"name"`
	Value   any    `json:"value,omitempty"`
	At      string `json:"at"`

	CharacterID   string `json:"characterId,omitempty"`
	CharacterName string `json:"characterName,omitempty"`

	WantID   string `json:"wantId,omitempty"`
	WantType string `json:"wantType,omitempty"`
}

// Definitions collapses the ledger to the names in force right now.
//
// Last line wins, per (character, subtype, name): a rename writes a new line,
// and taking a name back writes a removal that simply leaves nothing behind.
// Events are stored oldest-first, so a forward pass gets this for free.
func (m *ThingEventStore) Definitions() []ThingDefinition {
	m.mu.Lock()
	defer m.mu.Unlock()

	type key struct{ char, subtype, name string }
	latest := map[key]ThingDefinition{}
	order := []key{}

	for _, ev := range m.load() {
		if !definitionSources[ev.Source] && ev.Source != ThingSourceAuraDefinitionRemoved {
			continue
		}
		k := key{ev.CharacterID, ev.Subtype, ev.Value}
		if _, seen := latest[k]; !seen {
			order = append(order, k)
		}
		if ev.Source == ThingSourceAuraDefinitionRemoved {
			delete(latest, k)
			continue
		}
		latest[k] = ThingDefinition{
			Catalog:       ev.Catalog,
			Subtype:       ev.Subtype,
			Name:          ev.Value,
			Value:         ev.NamedValue,
			At:            ev.At,
			CharacterID:   ev.CharacterID,
			CharacterName: ev.CharacterName,
			WantID:        ev.WantID,
			WantType:      ev.WantType,
		}
	}

	out := make([]ThingDefinition, 0, len(latest))
	for _, k := range order {
		if d, ok := latest[k]; ok {
			out = append(out, d)
		}
	}
	return out
}
