package mywant

import (
	"crypto/md5"
	"fmt"
	"io/fs"
	"log"
	"mywant/engine/safefile"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"
)

// Kata (型) is the unit of achievement: a named combination of 所作 (waza) that
// becomes "極まる" when every waza is satisfied within one 稽古 (window).
//
// Two axes, deliberately orthogonal:
//   - 幅: levels (帯).極めた型が promotion.requiredKata に達すると次の帯が開く.
//   - 深さ: mastery (練度). 同じ型を繰り返すほど 初伝 → 中伝 → 皆伝 と深まる.
//
// Definitions are always read from YAML seeds (engine/bundled/kata/) so they can
// be edited freely; only the practice records — the evidence that a kata was
// 極まった — are persisted to ~/.mywant/kata-records.yaml.

// Mastery rank names. Two ranks only: holding a kata once, and holding it
// often enough that the system can take it over.
const (
	MasteryNone   = ""
	MasteryShoden = "shoden" // 初伝
	MasteryKaiden = "kaiden" // 皆伝
)

// Waza (所作) is one condition parcel inside a kata.
//
// Kind determines which fields matter:
//   - want_type: Type (+ Status, Count) — that many wants of this type reached Status
//   - thing:     Subtype (+ MinCount)   — remembered things of this subtype
//   - repeat:    Kata (+ MinCount)      — another kata was 極まった that many times
type Waza struct {
	Kind string `yaml:"kind" json:"kind"`

	// want_type
	Type   string `yaml:"type,omitempty"   json:"type,omitempty"`
	Status string `yaml:"status,omitempty" json:"status,omitempty"`
	Count  int    `yaml:"count,omitempty"  json:"count,omitempty"`

	// thing
	Subtype string `yaml:"subtype,omitempty" json:"subtype,omitempty"`

	// repeat
	Kata string `yaml:"kata,omitempty" json:"kata,omitempty"`

	// memo / repeat
	MinCount int `yaml:"minCount,omitempty" json:"minCount,omitempty"`

	// Join names the parameter whose value must be a member of the kata's
	// joined memo group. Only meaningful on want_type waza inside a kata that
	// declares a join — it is what makes two wants be about the same thing.
	Join string `yaml:"join,omitempty" json:"join,omitempty"`

	// ImportFrom requires this want to be WIRED to another one.
	//
	// Join says two wants are about the same value. This says something
	// stronger and much rarer: that one of them is FED BY the other — its
	// parameter is not typed in, it arrives from the other want's state.
	//
	// 刻 is the form that needed it. "A departure time worked backwards from
	// when you want to arrive" is not a route and an alarm that happen to be
	// on the board together; it is the route's own departure landing in the
	// alarm's event_time. Written without this, the form was satisfied by any
	// alarm anywhere and said nothing about the thing it is named for.
	ImportFrom *WazaImport `yaml:"importFrom,omitempty" json:"importFrom,omitempty"`

	// ParamFrom is ImportFrom for the wants whose inlet is a PARAMETER.
	//
	// The board has two kinds of inlet and they are fed by two different
	// mechanisms. A state field is fed by `imports` — global state key in, live
	// and read-only. A parameter is fed by `{fromGlobalParam: key}` — resolved
	// into the want's effective parameters, which is what its code reads.
	//
	// 刻 is the second kind and it took a while to notice: a reminder reads
	// `event_time` with GetStringParam, so an import into the state of the same
	// name draws a line on the board and changes nothing about when the alarm
	// goes off. Two notations because there are genuinely two wires; the
	// declaration is otherwise identical.
	ParamFrom *WazaImport `yaml:"paramFrom,omitempty" json:"paramFrom,omitempty"`

	// Owns requires this want to be the PARENT of another.
	//
	// The other half of "fed by", for the wants that are fed a different way.
	// A budget does not import a fare from anywhere — it adds up what the
	// wants under it report, so what makes 銭 true is not a budget beside the
	// route but a budget the route is under. Same idea as ImportFrom, spelled
	// in the relation the engine actually uses for it (OwnerReferences).
	Owns *WazaOwns `yaml:"owns,omitempty" json:"owns,omitempty"`
}

// WazaOwns is a want this one must be the parent of.
type WazaOwns struct {
	Type string `yaml:"type" json:"type"`
}

// WazaImport is one wire a waza requires: a value this want takes in, and
// where it has to come from. Shared by ImportFrom and ParamFrom, which differ
// only in which inlet they land in.
type WazaImport struct {
	// The want type on the other end.
	Type string `yaml:"type" json:"type"`
	// The state field it publishes — what actually travels down the wire.
	State string `yaml:"state" json:"state"`
	// Which inlet here receives it — a state key for ImportFrom, a parameter
	// name for ParamFrom. Optional: without it any inlet will do, which is the
	// right default for a want with one obvious one.
	Into string `yaml:"into,omitempty" json:"into,omitempty"`
}

// Need returns how many occurrences this waza requires (always >= 1).
func (w Waza) Need() int {
	switch {
	case w.MinCount > 0:
		return w.MinCount
	case w.Count > 0:
		return w.Count
	default:
		return 1
	}
}

// Henka (変化) is an alternative way into the same kata — the OR branch.
// A kata with no henka has a single implicit variation built from its Waza.
type Henka struct {
	ID    string `yaml:"id"    json:"id"`
	Label string `yaml:"label" json:"label"`
	Waza  []Waza `yaml:"waza"  json:"waza"`
}

// KataJoin ties a kata's 所作 to one shared thing.
//
// A kata is never a schedule and never an order — it is a set of wants that are
// about the SAME thing, and the memo group is what says so. "渋谷" as a station
// and "渋谷" as a city are different memo values; putting both in one group is
// the user declaring they are one place. A route searched to the station and a
// forecast fetched for the city then join, and the pair can say something
// neither said alone.
//
//	kind: memo_group — every joined 所作 must resolve inside one memo group
type KataJoin struct {
	Kind string `yaml:"kind" json:"kind"`
}

// KataUnlocks is what deepening a kata grants. Three axes, never a feature gate:
// every want type stays usable from day one — only the shorthand, the delegation
// and the vocabulary are earned.
type KataUnlocks struct {
	Shortcuts  []string `yaml:"shortcuts,omitempty"  json:"shortcuts,omitempty"`  // 手数
	Autonomy   []string `yaml:"autonomy,omitempty"   json:"autonomy,omitempty"`   // 権限
	Vocabulary []string `yaml:"vocabulary,omitempty" json:"vocabulary,omitempty"` // 語彙
}

// KataMark is what a 極まった kata leaves where it was found, as something
// that can be drawn.
type KataMark struct {
	// What the combination is called — the word you now have for it.
	Label string `yaml:"label,omitempty" json:"label,omitempty"`
	// A lucide icon name, drawn on the constellation line's own dot once the
	// form has been found. A line between two things that says what they turn
	// out to be together.
	Icon string `yaml:"icon,omitempty" json:"icon,omitempty"`
	// Form is how the constellation's own LINE is drawn once this form stands
	// on it — a form-type id the GUI resolves in its plugin registry, the way a
	// want type's `form-type` label is resolved.
	//
	// The icon says what a pair turned out to be; this says it in the line
	// itself. Two stations are a railway, so the line between them stops being
	// a plain segment and becomes track: 線 sets `form: rail`. Empty leaves the
	// ordinary line, which is what every form that is not about a shape does.
	Form string `yaml:"form,omitempty" json:"form,omitempty"`
}

// MasteryThresholds maps rank → number of times the kata must be 極まった.
type MasteryThresholds struct {
	Shoden int `yaml:"shoden" json:"shoden"`
	Kaiden int `yaml:"kaiden" json:"kaiden"`
}

// Kata is one named form.
type Kata struct {
	ID      string `yaml:"id"                json:"id"`
	Name    string `yaml:"name"              json:"name"`
	Reading string `yaml:"reading,omitempty" json:"reading,omitempty"`
	Level   string `yaml:"level"             json:"level"`
	Order   int    `yaml:"order,omitempty"   json:"order,omitempty"`
	Intent  string `yaml:"intent,omitempty"  json:"intent,omitempty"`

	// Yields is what the combination hands the user — the answer that none of
	// its 所作 produces alone. This is the whole reason the kata exists, and it
	// is available the moment the 所作 line up; 練度 only makes it cheaper to
	// reach, never gates it.
	Yields string `yaml:"yields,omitempty" json:"yields,omitempty"`

	// Mark is what this kata leaves on the board where it was 極まった —
	// drawn, where `yields` is said.
	//
	// It is not a product. Nothing is made by holding a form; what the mark
	// records is that this combination WAS found here, on this constellation,
	// which is why it is drawn on the line between the two 所作 that found it.
	//
	// Alongside `yields` rather than replacing it: a kata whose answer is an
	// insight has nothing to draw, and one whose answer is a name has little
	// to say in prose.
	Mark *KataMark `yaml:"mark,omitempty" json:"mark,omitempty"`

	// Labels are the kata's own labels, as a want or a thing carries them —
	// written in its definition. Labels set at runtime are kept apart (a
	// bundled definition is not the user's to edit; see the server's
	// kataLabels) and layered over these, so a definition gives defaults and
	// the user has the last word.
	//
	// What a form looks like rides here, the way a want type's form-type does:
	//
	//   color  the form's own colour — one stop for a flat colour, several
	//          comma-separated for a gradient, in order ("#059669,#2563eb").
	//          What the form is ABOUT, so usually the colours of the kinds it
	//          joins: 近 is station green running into city blue. Not the
	//          belt's colour, which says how far along the ladder it sits. The
	//          board paints a folded group the form stands on with it, and the
	//          catalogue paints its card.
	Labels map[string]string `yaml:"labels,omitempty" json:"labels,omitempty"`

	// Veiled: the kata is LISTED, with the right number of blanks, and only
	// what goes in them is withheld — a form you are told exists and have to
	// find the 所作 of.
	//
	// Not the same secret as Hidden, and the difference is the whole point of
	// having both. A 口伝 hides that it exists at all — you cannot grind for
	// what you have never heard of. A veiled form is the opposite kind of
	// mystery: "there is a form of two 所作 here" is exactly what should be on
	// the shelf, because that is the invitation to go and find which two.
	// Hiding the arity as well would leave nothing to be curious about.
	//
	// So a veiled kata sends its 所作 as blanks rather than not at all, and the
	// board draws `? + ?`.
	Veiled bool `yaml:"veiled,omitempty" json:"veiled,omitempty"`

	// Hidden marks a 口伝 — it is not listed in advance. It only reveals itself
	// once it is one waza away, so it can never be ground for, only discovered.
	Hidden bool `yaml:"hidden,omitempty" json:"hidden,omitempty"`

	// Contains names the lower kata whose 所作 this form subsumes. Upper forms
	// inherit the basics, exactly like an advanced kata in a martial art.
	Contains []string `yaml:"contains,omitempty" json:"contains,omitempty"`

	Join    KataJoin               `yaml:"join,omitempty"    json:"join"`
	Waza    []Waza                 `yaml:"waza,omitempty"    json:"waza,omitempty"`
	Henka   []Henka                `yaml:"henka,omitempty"   json:"henka,omitempty"`
	Mastery MasteryThresholds      `yaml:"mastery,omitempty" json:"mastery"`
	Unlocks map[string]KataUnlocks `yaml:"unlocks,omitempty" json:"unlocks,omitempty"`
}

// Variations returns the kata's OR branches, wrapping a bare Waza list in a
// single implicit variation so callers never special-case it.
func (k Kata) Variations() []Henka {
	if len(k.Henka) > 0 {
		return k.Henka
	}
	return []Henka{{ID: "default", Waza: k.Waza}}
}

// RankFor returns the mastery rank earned at n completions.
func (k Kata) RankFor(n int) string {
	switch {
	case k.Mastery.Kaiden > 0 && n >= k.Mastery.Kaiden:
		return MasteryKaiden
	case k.Mastery.Shoden > 0 && n >= k.Mastery.Shoden:
		return MasteryShoden
	case n > 0:
		return MasteryShoden
	default:
		return MasteryNone
	}
}

// KataPromotion is the bar for opening the next level.
type KataPromotion struct {
	RequiredKata int `yaml:"requiredKata" json:"requiredKata"`
}

// KataLevel (帯) groups kata. Clearing RequiredKata of them opens the next belt.
type KataLevel struct {
	ID       string `yaml:"id"                 json:"id"`
	Name     string `yaml:"name"               json:"name"`
	Grade    string `yaml:"grade,omitempty"    json:"grade,omitempty"`
	Order    int    `yaml:"order"              json:"order"`
	Theme    string `yaml:"theme,omitempty"    json:"theme,omitempty"`
	Subtitle string `yaml:"subtitle,omitempty" json:"subtitle,omitempty"`
	// Color is the belt's own colour, drawn as the belt bar. Accent is the ink
	// used for dots, markers and borders — a white belt's colour is unusable
	// as ink, so the two must be separate.
	Color    string        `yaml:"color,omitempty"    json:"color,omitempty"`
	Accent   string        `yaml:"accent,omitempty"   json:"accent,omitempty"`
	Unlocked bool          `yaml:"unlocked,omitempty" json:"unlocked,omitempty"` // seed value: the first belt is open
	Kata     []string      `yaml:"kata"               json:"kata"`
	Promote  KataPromotion `yaml:"promotion"          json:"promotion"`
}

// KataRecord is the evidence that a kata was 極まった once.
// SessionKey deduplicates: the same set of wants must not count twice.
type KataRecord struct {
	KataID     string    `yaml:"kataID"            json:"kataID"`
	At         time.Time `yaml:"at"                json:"at"`
	SessionKey string    `yaml:"sessionKey"        json:"sessionKey"`
	WantIDs    []string  `yaml:"wantIDs,omitempty" json:"wantIDs,omitempty"`
	Variation  string    `yaml:"variation,omitempty" json:"variation,omitempty"`
}

// kataConfigFile is the YAML seed format (engine/bundled/kata/*.yaml).
type kataConfigFile struct {
	Levels []KataLevel `yaml:"levels"`
	Kata   []Kata      `yaml:"kata"`
}

// kataRecordFile is the on-disk shape of ~/.mywant/kata-records.yaml.
type kataRecordFile struct {
	Records []KataRecord `yaml:"records"`
}

var (
	globalKataManager     *kataManager
	globalKataManagerOnce sync.Once
)

type kataManager struct {
	mu       sync.RWMutex
	path     string
	lastHash string
	levels   []KataLevel
	kata     []Kata
	records  []KataRecord
}

// GetKataManager returns the singleton kata manager.
func GetKataManager() *kataManager {
	globalKataManagerOnce.Do(func() {
		home, err := os.UserHomeDir()
		if err != nil {
			log.Printf("[WARN] kata_store: cannot determine home dir: %v", err)
			home = "."
		}
		m := &kataManager{path: filepath.Join(home, ".mywant", "kata-records.yaml")}
		m.loadRecords()
		globalKataManager = m
	})
	return globalKataManager
}

func (m *kataManager) loadRecords() {
	data, err := os.ReadFile(m.path)
	if err != nil {
		if !os.IsNotExist(err) {
			log.Printf("[WARN] kata_store: failed to read %s: %v", m.path, err)
		}
		return
	}
	var f kataRecordFile
	if err := yaml.Unmarshal(data, &f); err != nil {
		log.Printf("[WARN] kata_store: failed to unmarshal %s: %v", m.path, err)
		return
	}
	m.records = f.Records
	m.lastHash = fmt.Sprintf("%x", md5.Sum(data))
	log.Printf("[KataStore] Loaded %d practice records from %s", len(f.Records), m.path)
}

// saveRecords persists records. Caller must hold the write lock.
func (m *kataManager) saveRecords() {
	data, err := yaml.Marshal(&kataRecordFile{Records: m.records})
	if err != nil {
		log.Printf("[WARN] kata_store: marshal failed: %v", err)
		return
	}
	newHash := fmt.Sprintf("%x", md5.Sum(data))
	if newHash == m.lastHash {
		return
	}
	if err := os.MkdirAll(filepath.Dir(m.path), 0755); err != nil {
		log.Printf("[WARN] kata_store: mkdir failed: %v", err)
		return
	}
	if err := safefile.Write(m.path, data, 0644); err != nil {
		log.Printf("[WARN] kata_store: write failed: %v", err)
		return
	}
	m.lastHash = newHash
}

// ── Definitions ───────────────────────────────────────────────────────────────

// normalizeWazaKinds accepts the pre-rename name for a 所作 that asks for a
// remembered value. A kata file written by hand — or one that predates Things
// being called Things — still says `kind: memo`, and it means the same form.
func normalizeWazaKinds(kata []Kata) {
	fix := func(waza []Waza) {
		for i := range waza {
			if waza[i].Kind == "memo" {
				waza[i].Kind = "thing"
			}
		}
	}
	for i := range kata {
		fix(kata[i].Waza)
		for j := range kata[i].Henka {
			fix(kata[i].Henka[j].Waza)
		}
	}
}

// addDefinitions merges one parsed seed file, replacing same-ID entries so an
// edited YAML always wins over what a previous file declared.
func (m *kataManager) addDefinitions(cfg kataConfigFile) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	normalizeWazaKinds(cfg.Kata)
	n := 0
	for _, lv := range cfg.Levels {
		replaced := false
		for i, existing := range m.levels {
			if existing.ID == lv.ID {
				m.levels[i] = lv
				replaced = true
				break
			}
		}
		if !replaced {
			m.levels = append(m.levels, lv)
		}
		n++
	}
	for _, k := range cfg.Kata {
		replaced := false
		for i, existing := range m.kata {
			if existing.ID == k.ID {
				m.kata[i] = k
				replaced = true
				break
			}
		}
		if !replaced {
			m.kata = append(m.kata, k)
		}
		n++
	}
	sort.SliceStable(m.levels, func(i, j int) bool { return m.levels[i].Order < m.levels[j].Order })
	// Kata sort by belt first, then by their order within it, so a flat list
	// still reads as a curriculum.
	levelOrder := make(map[string]int, len(m.levels))
	for _, lv := range m.levels {
		levelOrder[lv.ID] = lv.Order
	}
	sort.SliceStable(m.kata, func(i, j int) bool {
		li, lj := levelOrder[m.kata[i].Level], levelOrder[m.kata[j].Level]
		if li != lj {
			return li < lj
		}
		return m.kata[i].Order < m.kata[j].Order
	})
	return n
}

func (m *kataManager) ListLevels() []KataLevel {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]KataLevel, len(m.levels))
	copy(out, m.levels)
	return out
}

func (m *kataManager) ListKata() []Kata {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]Kata, len(m.kata))
	copy(out, m.kata)
	return out
}

func (m *kataManager) GetKata(id string) (*Kata, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, k := range m.kata {
		if k.ID == id {
			cp := k
			return &cp, true
		}
	}
	return nil, false
}

// ── Records ───────────────────────────────────────────────────────────────────

func (m *kataManager) ListRecords() []KataRecord {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]KataRecord, len(m.records))
	copy(out, m.records)
	return out
}

// MasteryCount returns how many times the kata has been 極まった.
func (m *kataManager) MasteryCount(kataID string) int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	n := 0
	for _, r := range m.records {
		if r.KataID == kataID {
			n++
		}
	}
	return n
}

// RecordPractice stores one completion, ignoring a repeat of the same session.
// Returns true when this is a newly counted practice.
func (m *kataManager) RecordPractice(rec KataRecord) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range m.records {
		if r.KataID == rec.KataID && r.SessionKey == rec.SessionKey {
			return false
		}
	}
	if rec.At.IsZero() {
		rec.At = time.Now()
	}
	m.records = append(m.records, rec)
	m.saveRecords()
	log.Printf("[KataStore] 極まった: %s (session %s)", rec.KataID, rec.SessionKey)
	return true
}

// SessionKeyFor builds a stable dedup key from the want IDs that satisfied a kata.
// Same wants → same key → counted once, however often evaluation runs.
func SessionKeyFor(wantIDs []string) string {
	ids := make([]string, len(wantIDs))
	copy(ids, wantIDs)
	sort.Strings(ids)
	return fmt.Sprintf("%x", md5.Sum([]byte(strings.Join(ids, "|"))))[:12]
}

// ── Package-level helpers ─────────────────────────────────────────────────────

func ListKataLevels() []KataLevel          { return GetKataManager().ListLevels() }
func ListKata() []Kata                     { return GetKataManager().ListKata() }
func GetKata(id string) (*Kata, bool)      { return GetKataManager().GetKata(id) }
func ListKataRecords() []KataRecord        { return GetKataManager().ListRecords() }
func KataMasteryCount(id string) int       { return GetKataManager().MasteryCount(id) }
func RecordKataPractice(r KataRecord) bool { return GetKataManager().RecordPractice(r) }

// ── Seed loading ──────────────────────────────────────────────────────────────

// LoadKataConfigs reads all *.yaml files from dir as kata definitions.
func LoadKataConfigs(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	m := GetKataManager()
	loaded := 0
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".yaml" {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		data, err := os.ReadFile(path)
		if err != nil {
			log.Printf("[KataStore] failed to read %s: %v", path, err)
			continue
		}
		var cfg kataConfigFile
		if err := yaml.Unmarshal(data, &cfg); err != nil {
			log.Printf("[KataStore] failed to parse %s: %v", path, err)
			continue
		}
		loaded += m.addDefinitions(cfg)
	}
	if loaded > 0 {
		log.Printf("[KataStore] Loaded %d definitions from %s", loaded, dir)
	}
	return nil
}

// LoadKataConfigsFromFS loads kata definitions from an embedded fs.FS.
func LoadKataConfigsFromFS(fsys fs.FS, fsRoot string) error {
	m := GetKataManager()
	loaded := 0
	err := fs.WalkDir(fsys, fsRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if filepath.Ext(d.Name()) != ".yaml" {
			return nil
		}
		data, readErr := fs.ReadFile(fsys, path)
		if readErr != nil {
			log.Printf("[KataStore] failed to read embedded %s: %v", path, readErr)
			return nil
		}
		var cfg kataConfigFile
		if yamlErr := yaml.Unmarshal(data, &cfg); yamlErr != nil {
			log.Printf("[KataStore] failed to parse embedded %s: %v", path, yamlErr)
			return nil
		}
		loaded += m.addDefinitions(cfg)
		return nil
	})
	if loaded > 0 {
		log.Printf("[KataStore] Loaded %d definitions from embedded FS", loaded)
	}
	return err
}
