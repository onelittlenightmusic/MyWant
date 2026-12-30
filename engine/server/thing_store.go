package server

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"mywant/engine/safefile"
	"sync/atomic"
	"time"

	"log"
	mywant "mywant/engine/core"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/google/uuid"

	"gopkg.in/yaml.v3"
)

//go:embed datatypes.yaml
var datatypesYAML []byte

// The data type catalog: the embedded datatypes.yaml, then what installed
// customs bring, then the user's own file over both. It is built whole and
// swapped in (dataTypeCatalog), so a custom installed while requests read it
// changes it for the next reader, not under one; read it with dataTypes().
var dataTypeCatalog atomic.Pointer[map[string]DataTypeInfo]

// dataTypes is the current catalog. Never written to: build a new one.
func dataTypes() map[string]DataTypeInfo { return *dataTypeCatalog.Load() }

// userDataTypesFile is where a deployment adds subtypes of its own.
//
// The embedded catalog is a deliberately short list of kinds that mean
// something to everyone — a city, a person, a price. A want type shipped by
// somebody else brings kinds that mean something only in its own world, and
// until now had nowhere to say so: it could declare `subType: level` on a
// parameter, and a value typed into that parameter WOULD be filed under
// "levels", but the kind itself was unknown to the catalog — so it was missing
// from every list built from it, including the one the Add Thing form offers.
// A kind you can write and cannot choose is a kind that only half exists.
//
// Read, never written: this is a deployment's declaration, not state, and a
// registry that grows by itself at runtime is a registry nobody ever prunes.
const userDataTypesFile = "datatypes.yaml"

// customDataTypesFile is the same file at the root of an installed custom:
// the kinds its want types file things under (bio-body's food, blood), which
// come and go with the custom instead of being copied into the user's file.
const customDataTypesFile = "datatypes.yaml"

func init() {
	report := reloadDataTypes()
	// A malformed file complains from init(), on any command: that is a
	// problem somebody has to fix, and a CLI user who never starts a server
	// would otherwise never hear about it. What was added is the server's
	// to say, at startup (reportUserDataTypes).
	for _, w := range report.warnings {
		log.Printf("[WARN] %s", w)
	}
	lastDataTypesReport = report
}

// dataTypesReport is what a build of the catalog found, for the server to
// report at startup instead of from init().
//
// The load has to happen in init() — the catalog is read by anything that
// touches a thing — but init() runs in every binary that LINKS this package,
// before main() has even seen which command was asked for. So the line
// "[thing] 1 data type(s) added from ~/.mywant/datatypes.yaml" was printed by
// every `mywant` invocation there is: a config get, a wants list, a shell
// completion. It is a startup fact about a server, and a server says it at
// startup (see reportUserDataTypes).
type dataTypesReport struct {
	user     int
	userPath string
	customs  map[string]int // custom name → kinds it added
	warnings []string
}

var lastDataTypesReport dataTypesReport

// reportUserDataTypes logs what the embedded catalog was given, if anything.
// Called once from the server's startup.
func reportUserDataTypes() {
	r := lastDataTypesReport
	names := make([]string, 0, len(r.customs))
	for n := range r.customs {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		log.Printf("[thing] %d data type(s) added by custom %s", r.customs[n], n)
	}
	if r.user > 0 {
		log.Printf("[thing] %d data type(s) added from %s", r.user, r.userPath)
	}
}

// reloadDataTypes builds the catalog again and swaps it in: on startup, and
// when customs are installed, updated or removed (with the want types).
//
// Order and who wins:
//   - the embedded catalog;
//   - each installed custom's datatypes.yaml, by custom name. A custom only
//     ADDS kinds: one naming a kind already there (built in, or from a custom
//     before it) is skipped with a warning — a plugin does not recolour the
//     city on everybody's board;
//   - ~/.mywant/datatypes.yaml last, over all of them: the deployment's word,
//     which may recolour anything.
func reloadDataTypes() dataTypesReport {
	defs := make(map[string]DataTypeInfo)
	_ = yaml.Unmarshal(datatypesYAML, &defs)
	report := dataTypesReport{customs: map[string]int{}}

	if reg, err := mywant.LoadCustomRegistry(); err == nil {
		recs := append([]mywant.CustomRecord(nil), reg.Customs...)
		sort.Slice(recs, func(i, j int) bool { return recs[i].Name < recs[j].Name })
		for _, rec := range recs {
			path := filepath.Join(mywant.CustomStorePath(rec.Name), customDataTypesFile)
			extra, err := readDataTypesFile(path)
			if err != nil {
				report.warnings = append(report.warnings, err.Error())
				continue
			}
			for _, name := range sortedDataTypeNames(extra) {
				if _, taken := defs[name]; taken {
					report.warnings = append(report.warnings, fmt.Sprintf("custom %s: data type %q is already defined — skipped", rec.Name, name))
					continue
				}
				defs[name] = extra[name]
				report.customs[rec.Name]++
			}
		}
	}

	path := thingPath(userDataTypesFile)
	extra, err := readDataTypesFile(path)
	if err != nil {
		report.warnings = append(report.warnings, err.Error()+" — ignored")
	}
	for name, info := range extra {
		defs[name] = info
	}
	report.user, report.userPath = len(extra), path

	dataTypeCatalog.Store(&defs)
	return report
}

// readDataTypesFile reads one datatypes.yaml: same shape and keys as the
// embedded one. A missing file is the ordinary case: no kinds, no error.
func readDataTypesFile(path string) (map[string]DataTypeInfo, error) {
	body, err := os.ReadFile(path)
	if err != nil {
		return nil, nil
	}
	extra := map[string]DataTypeInfo{}
	if err := yaml.Unmarshal(body, &extra); err != nil {
		return nil, fmt.Errorf("%s: %v", path, err)
	}
	delete(extra, "")
	for name, info := range extra {
		// A subtype with no catalog key of its own is filed under its own
		// name pluralised, which is what every built-in one does and what the
		// write path already assumes.
		if info.Key == "" {
			info.Key = name + "s"
			extra[name] = info
		}
	}
	return extra, nil
}

func sortedDataTypeNames(m map[string]DataTypeInfo) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// ThingStore persists user-entered values to ~/.mywant/thing.yaml.
// Thread-safe; reads and writes are serialised via a mutex.
//
// What was last read or written is kept beside the file's stamp (fileStamp),
// so the many readers per request — every want in a list asks what its
// parameters stand for — parse the file once, not once each.
type ThingStore struct {
	path string
	mu   sync.Mutex

	cached []ThingEntry
	stamp  fileStamp
	// rowsRead: cached holds the rows of a world's path (core/thing_db.go).
	rowsRead bool
}

// thingData is the catalog VIEW of the store: catalog key → values, most
// recent first. It is what most callers want — suggestions for a subtype, the
// values a kata evaluates, the catalogs usage is derived against — and none of
// those questions are about identity, so they are still answered this way.
type thingData map[string][]string

// ThingEntry is a thing as stored: an identity, and what is currently true
// about it.
//
// The id used to be the catalog and the value joined, which made identity a
// consequence of two things that can both change. Everything that referred to
// a thing — where it sits on the board, which group it is in — hung off that
// id, so changing a thing's category silently destroyed one thing and created
// another, and every reference was left pointing at something that no longer
// existed. A tile simply vanished from the canvas and nothing said why.
//
// The id is now a UUID and means nothing at all, which is the point: nothing
// about a thing can change in a way that changes what it IS.
type ThingEntry struct {
	ID      string `yaml:"id"      json:"id"`
	Catalog string `yaml:"catalog" json:"catalog"`
	Value   string `yaml:"value"   json:"value"`
	// CreatedAt: when it was added, RFC 3339. Things added before it was kept
	// have none — their place in the file, which is the order they were added
	// in, still says which came after which (ThingFull.AddedOrder).
	CreatedAt string `yaml:"createdAt,omitempty" json:"createdAt,omitempty"`
}

// thingFile is the on-disk YAML schema. Version 1 was the bare catalog map and
// is migrated on first read — see migrateThingFile.
type thingFile struct {
	Version int          `yaml:"version"`
	Things  []ThingEntry `yaml:"things"`
}

const thingSchemaVersion = 2

func newThingStore() *ThingStore {
	return &ThingStore{path: thingPath("thing.yaml")}
}

// SetPath moves the store to another file. Every read and write goes through
// `path` at the moment it happens, so this is the whole of "things belong to a
// world": point it at the open world's file and the saves the store already
// performs are saves into that world. See world_things.go.
func (m *ThingStore) SetPath(p string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.path = p
	m.stamp = fileStamp{}
	m.rowsRead = false
}

// loadEntries reads the store as it is stored: a list of identified things.
// A copy each time: callers edit what they get and save it back.
func (m *ThingStore) loadEntries() ([]ThingEntry, error) {
	if mywant.IsWorldThingPath(m.path) {
		return m.loadRows()
	}
	if m.stamp.matches(m.path) {
		return append([]ThingEntry(nil), m.cached...), nil
	}
	// Stamped before reading, so a write landing in between makes the next
	// read see a different stamp and read again.
	stamp := stampOf(m.path)
	entries, err := m.readEntries()
	if err != nil {
		m.stamp = fileStamp{}
		return nil, err
	}
	m.cached, m.stamp = entries, stamp
	return append([]ThingEntry(nil), entries...), nil
}

// readEntries parses the file as it is on disk.
func (m *ThingStore) readEntries() ([]ThingEntry, error) {
	bytes, err := os.ReadFile(m.path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return thingEntriesOf(bytes)
}

// thingEntriesOf reads a things file, either version.
func thingEntriesOf(bytes []byte) ([]ThingEntry, error) {
	var file thingFile
	if err := yaml.Unmarshal(bytes, &file); err == nil && file.Version >= thingSchemaVersion {
		return file.Things, nil
	}
	// Version 1: the bare catalog map. Read it as such and mint identities.
	// Not written back here — migrateThingStore does that once, at startup,
	// together with the label remap that has to happen in the same breath.
	var legacy thingData
	if err := yaml.Unmarshal(bytes, &legacy); err != nil {
		return nil, err
	}
	return entriesFromCatalogs(legacy), nil
}

// load returns the catalog view, most-recent-first within each catalog, which
// is the order the list form preserves.
func (m *ThingStore) load() (thingData, error) {
	entries, err := m.loadEntries()
	if err != nil {
		return make(thingData), err
	}
	return catalogsFromEntries(entries), nil
}

func (m *ThingStore) saveEntries(entries []ThingEntry) error {
	if mywant.IsWorldThingPath(m.path) {
		return m.saveRows(entries)
	}
	m.stamp = fileStamp{}
	if err := safefile.WriteYAML(m.path, thingFile{Version: thingSchemaVersion, Things: entries}); err != nil {
		return err
	}
	m.cached, m.stamp = append([]ThingEntry(nil), entries...), stampOf(m.path)
	return nil
}

// A world's things are rows of its database (core/thing_db.go), one a
// thing, in the order of the list; only the rows that changed are written.
// Read once a path: this server is their only writer.

// thingRowsOf reads a things file (taken in) as rows.
func thingRowsOf(data []byte) ([]mywant.KeptRow, error) {
	entries, err := thingEntriesOf(data)
	if err != nil {
		return nil, err
	}
	return thingRows(entries)
}

func thingRows(entries []ThingEntry) ([]mywant.KeptRow, error) {
	rows := make([]mywant.KeptRow, 0, len(entries))
	for _, e := range entries {
		b, err := json.Marshal(e)
		if err != nil {
			return nil, err
		}
		rows = append(rows, mywant.KeptRow{ID: e.ID, Data: b})
	}
	return rows, nil
}

// readThingTable is the things of a world's path, in order.
func readThingTable(path string) ([]ThingEntry, error) {
	t, err := mywant.WorldThingTable(path, thingRowsOf)
	if err != nil {
		return nil, err
	}
	var entries []ThingEntry
	err = t.Each(func(_ string, data []byte) error {
		var e ThingEntry
		if json.Unmarshal(data, &e) == nil && e.ID != "" {
			entries = append(entries, e)
		}
		return nil
	})
	return entries, err
}

// writeThingTable makes a world's things these.
func writeThingTable(path string, entries []ThingEntry) error {
	t, err := mywant.WorldThingTable(path, thingRowsOf)
	if err != nil {
		return err
	}
	rows, err := thingRows(entries)
	if err != nil {
		return err
	}
	return t.Sync(rows)
}

func (m *ThingStore) loadRows() ([]ThingEntry, error) {
	if !m.rowsRead {
		entries, err := readThingTable(m.path)
		if err != nil {
			return nil, err
		}
		m.cached, m.rowsRead = entries, true
	}
	return append([]ThingEntry(nil), m.cached...), nil
}

func (m *ThingStore) saveRows(entries []ThingEntry) error {
	if err := writeThingTable(m.path, entries); err != nil {
		m.rowsRead = false
		return err
	}
	m.cached, m.rowsRead = append([]ThingEntry(nil), entries...), true
	return nil
}

// save takes the catalog view and writes it back, keeping the id of anything
// already stored under the same catalog and value. Callers that work in the
// catalog view are saying what exists, not who it is, so identity is preserved
// here rather than being quietly reissued.
func (m *ThingStore) save(data thingData) error {
	existing, _ := m.loadEntries()
	byPair := make(map[string]string, len(existing))
	for _, e := range existing {
		byPair[e.Catalog+"\x00"+e.Value] = e.ID
	}
	var out []ThingEntry
	for _, catalog := range sortedKeys(data) {
		for _, v := range data[catalog] {
			if v == "" {
				continue
			}
			id := byPair[catalog+"\x00"+v]
			if id == "" {
				id = newThingID()
			}
			out = append(out, ThingEntry{ID: id, Catalog: catalog, Value: v})
		}
	}
	return m.saveEntries(out)
}

// ── entries ↔ catalogs ───────────────────────────────────────────────────────

func newThingID() string {
	return "thg-" + uuid.NewString()
}

func sortedKeys(data thingData) []string {
	keys := make([]string, 0, len(data))
	for k := range data {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// entriesFromCatalogs mints an identity for every value in the catalog map,
// preserving the order within each catalog (which is most-recent-first).
func entriesFromCatalogs(data thingData) []ThingEntry {
	var out []ThingEntry
	for _, catalog := range sortedKeys(data) {
		for _, v := range data[catalog] {
			if v == "" {
				continue
			}
			out = append(out, ThingEntry{ID: newThingID(), Catalog: catalog, Value: v})
		}
	}
	return out
}

func catalogsFromEntries(entries []ThingEntry) thingData {
	data := make(thingData)
	for _, e := range entries {
		if e.Value == "" {
			continue
		}
		data[e.Catalog] = append(data[e.Catalog], e.Value)
	}
	return data
}

// Entries returns every thing as stored, identity included.
func (m *ThingStore) Entries() []ThingEntry {
	m.mu.Lock()
	defer m.mu.Unlock()
	entries, _ := m.loadEntries()
	out := make([]ThingEntry, len(entries))
	copy(out, entries)
	return out
}

// Update changes a thing's catalog and/or value, keeping its identity — the
// whole point of the identity being a UUID. Empty fields mean "leave alone".
// Returns the entry as it now stands.
func (m *ThingStore) Update(id, catalog, value string) (ThingEntry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	entries, err := m.loadEntries()
	if err != nil {
		return ThingEntry{}, err
	}
	var updated ThingEntry
	found := false
	for i, e := range entries {
		if e.ID != id {
			continue
		}
		if catalog != "" {
			entries[i].Catalog = catalog
		}
		if value != "" {
			entries[i].Value = value
		}
		updated, found = entries[i], true
		break
	}
	if !found {
		return ThingEntry{}, os.ErrNotExist
	}
	// A move onto a pair that already exists would leave two things claiming to
	// be the same value in the same catalog, which every catalog-view caller
	// would then see twice.
	for _, e := range entries {
		if e.ID != updated.ID && e.Catalog == updated.Catalog && e.Value == updated.Value {
			return ThingEntry{}, os.ErrExist
		}
	}
	return updated, m.saveEntries(entries)
}

// Delete removes one thing by identity.
func (m *ThingStore) Delete(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	entries, err := m.loadEntries()
	if err != nil {
		return err
	}
	out := entries[:0]
	for _, e := range entries {
		if e.ID != id {
			out = append(out, e)
		}
	}
	return m.saveEntries(out)
}

// Add remembers a value under a catalog and returns its identity, reusing the
// existing one when the pair is already stored.
func (m *ThingStore) Add(catalog, value string) (ThingEntry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	entries, err := m.loadEntries()
	if err != nil {
		return ThingEntry{}, err
	}
	for _, e := range entries {
		if e.Catalog == catalog && e.Value == value {
			return e, nil
		}
	}
	entry := ThingEntry{ID: newThingID(), Catalog: catalog, Value: value, CreatedAt: time.Now().Format(time.RFC3339)}
	return entry, m.saveEntries(append(entries, entry))
}

// AddWithID is Add keeping the id it is given, as an import does: a thing
// brought back from an export keeps the id its constellations and labels name.
// The same catalog and value already there is that thing; an id already taken
// by another, or none, gets a new one.
func (m *ThingStore) AddWithID(id, catalog, value string) (ThingEntry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	entries, err := m.loadEntries()
	if err != nil {
		return ThingEntry{}, err
	}
	taken := false
	for _, e := range entries {
		if e.Catalog == catalog && e.Value == value {
			return e, nil
		}
		if e.ID == id {
			taken = true
		}
	}
	if id == "" || taken {
		id = newThingID()
	}
	entry := ThingEntry{ID: id, Catalog: catalog, Value: value, CreatedAt: time.Now().Format(time.RFC3339)}
	return entry, m.saveEntries(append(entries, entry))
}

// Record adds value to the list for subtype, deduplicating and capping at 100 entries.
func (m *ThingStore) Record(subtype, value string) error {
	if subtype == "" || value == "" {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	data, err := m.load()
	if err != nil {
		return err
	}

	key := subtypeToKey(subtype)
	existing := data[key]
	// Deduplicate: remove old occurrence, prepend new value.
	filtered := make([]string, 0, len(existing))
	for _, v := range existing {
		if v != value {
			filtered = append(filtered, v)
		}
	}
	updated := append([]string{value}, filtered...)
	if len(updated) > 100 {
		updated = updated[:100]
	}
	data[key] = updated
	return m.save(data)
}

// KnownAs reports which of `subtypes` already has this value recorded, or ""
// when none of them does.
//
// Asked before a want parameter records what was typed into it: a value that
// is already named somewhere does not want naming again under a second heading
// (see ThingHook). The subtypes are tried in the order given, so a caller that
// puts the parameter's own SubType first gets that answer when both are true.
func (m *ThingStore) KnownAs(subtypes []string, value string) string {
	if value == "" || len(subtypes) == 0 {
		return ""
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	data, err := m.load()
	if err != nil {
		return ""
	}
	for _, subtype := range subtypes {
		if subtype == "" {
			continue
		}
		for _, v := range data[subtypeToKey(subtype)] {
			if v == value {
				return subtype
			}
		}
	}
	return ""
}

// Suggestions returns up to limit recorded values for subtype, most-recent first.
func (m *ThingStore) Suggestions(subtype string, limit int) []string {
	if subtype == "" {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	data, err := m.load()
	if err != nil {
		return nil
	}
	vals := data[subtypeToKey(subtype)]
	if limit > 0 && len(vals) > limit {
		vals = vals[:limit]
	}
	return vals
}

// Replace overwrites the entire memo with the provided data.
func (m *ThingStore) Replace(data thingData) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.save(data)
}

// GetCategory returns all values stored under the given category key directly
// (no subtype mapping applied). Implements core.MemoReader.
func (m *ThingStore) GetCategory(key string) []string {
	if key == "" {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	data, err := m.load()
	if err != nil {
		return nil
	}
	vals := data[key]
	out := make([]string, len(vals))
	copy(out, vals)
	return out
}

// All returns the full memo data as-is from disk.
func (m *ThingStore) All() thingData {
	m.mu.Lock()
	defer m.mu.Unlock()
	data, _ := m.load()
	return data
}

// AllSubtypes returns all known subtype keys sorted alphabetically.
func (m *ThingStore) AllSubtypes() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	data, _ := m.load()
	keys := make([]string, 0, len(data))
	for k := range data {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// DataTypeInfo holds display metadata for a data type (primitive or subtype).
type DataTypeInfo struct {
	Key      string `yaml:"key"       json:"memoKey"`            // memo.yaml section key (e.g. "cities")
	Icon     string `yaml:"icon"      json:"icon"`               // Lucide icon component name
	Color    string `yaml:"color"     json:"color"`              // hex color for UI
	BaseType string `yaml:"base_type" json:"baseType,omitempty"` // parent primitive type; empty = primitive
	// Catalog is the catalog kind a value of this subtype is NAMED into. Usually
	// the subtype itself; set it when the data subtype and the catalog it names
	// into differ — e.g. a location_coordinate value is named as a "place".
	Catalog string `yaml:"catalog" json:"catalog,omitempty"`
	// Background names where the cards of this subtype get their picture. Two
	// forms, because there are two genuinely different kinds of picture:
	//
	//   background: station          a file every station shares, shipped with
	//                                the GUI at /resources/station.png
	//   background: "@album_art_url" THIS thing's own picture, whose URL is
	//                                kept as a label on the thing itself
	//
	// The first is a property of the KIND: every station is a station, and one
	// picture serves all of them. The second is for a kind whose picture is per
	// instance — an album's cover, a page's screenshot — where a label is the
	// right home because a thing's labels are already its own durable notes
	// (thing-labels.yaml) and reach the card with the thing.
	//
	// Either way it says a NAME and never a path: the catalog does not encode
	// where the GUI keeps its files, and holds no URL of its own. Empty — which
	// is most kinds — means the card keeps the flat tint it gets from Color.
	Background string `yaml:"background" json:"background,omitempty"`
	// IconField and Icons pick a kind's icon per value, for a kind whose one
	// icon would say less than its values do. A weather answer is free text
	// ("曇り 22°C …") but always arrives beside a canonical condition, so:
	//
	//   icon_field: weather_condition
	//   icons: { sunny: Sun, rain: CloudRain, … }
	//
	// IconField names a field of the same answer (an Output's fields); its
	// value is looked up in Icons, and Icon stands whenever the field is absent
	// or its value is not listed.
	IconField string            `yaml:"icon_field" json:"iconField,omitempty"`
	Icons     map[string]string `yaml:"icons"      json:"icons,omitempty"`
}

// DataTypeDefinitions returns a copy of all known data type definitions.
func DataTypeDefinitions() map[string]DataTypeInfo {
	defs := dataTypes()
	out := make(map[string]DataTypeInfo, len(defs))
	for k, v := range defs {
		out[k] = v
	}
	return out
}

// baseTypeOf is what a subtype ultimately IS — "station" and "location" are
// both strings, "percentage" is a number. Primitives are their own base.
func baseTypeOf(subtype string) string {
	info, ok := dataTypes()[subtype]
	if !ok {
		return ""
	}
	if info.BaseType == "" {
		return subtype // a primitive
	}
	return info.BaseType
}

// subtypesInterchangeable reports whether a value of one subtype may be offered
// for a field declaring the other.
//
// A route's `from` is declared as a station, but a place, a landmark or a city
// is just as good a thing to leave from — they are all strings, and the field
// only ever wanted a string with a meaning attached. Requiring the exact
// subtype meant a thing you had already named was invisible to a field that
// could plainly use it.
//
// Deliberately permissive: an exact match still ranks above this wherever the
// two are ordered, so widening what is ACCEPTED does not change what is
// SUGGESTED FIRST.
func subtypesInterchangeable(a, b string) bool {
	if a == b {
		return true
	}
	if a == "" || b == "" {
		return false
	}
	base := baseTypeOf(a)
	return base != "" && base == baseTypeOf(b)
}

// orderedInterchangeable lists the subtypes a field declaring `subtype` will
// take: itself first, then the others sharing its base type, alphabetically so
// the order is the same from one call to the next.
func orderedInterchangeable(subtype string) []string {
	if subtype == "" {
		return nil
	}
	base := baseTypeOf(subtype)
	if base == "" {
		return []string{subtype}
	}
	out := []string{subtype}
	var rest []string
	for name, info := range dataTypes() {
		if name == subtype || info.BaseType == "" {
			continue // itself, or a primitive: a bare "string" names nothing
		}
		if info.BaseType == base {
			rest = append(rest, name)
		}
	}
	sort.Strings(rest)
	return append(out, rest...)
}

func subtypeToKey(subtype string) string {
	if info, ok := dataTypes()[subtype]; ok {
		return info.Key
	}
	// Default: append "s"
	return subtype + "s"
}

// keyToSubtype is subtypeToKey read backwards: thing.yaml is keyed by catalog
// ("artists") while the data type catalog is keyed by type name ("artist"), so
// anything holding a catalog needs this to name the type again. A real subtype
// wins over a primitive sharing the same key, matching the frontend's
// buildKeyToType.
func keyToSubtype(key string) string {
	best := ""
	defs := dataTypes()
	for name, info := range defs {
		if info.Key != key {
			continue
		}
		if best == "" || (defs[best].BaseType == "" && info.BaseType != "") {
			best = name
		}
	}
	if best != "" {
		return best
	}
	// Default: undo the "s" subtypeToKey appends.
	return strings.TrimSuffix(key, "s")
}
