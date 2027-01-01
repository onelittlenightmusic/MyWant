package mywant

import (
	"encoding/json"
	"log"
	"mywant/engine/safefile"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"mywant/engine/ext"
	"mywant/engine/labels"

	"github.com/google/uuid"
)

// Character represents a named persona that can be assigned to one or more browser devices.
type Character struct {
	ID     string `yaml:"id"                json:"id"`
	Name   string `yaml:"name"              json:"name"`
	Avatar string `yaml:"avatar"            json:"avatar"` // emoji e.g. "🧙"
	Color  string `yaml:"color"             json:"color"`  // hex e.g. "#6366f1"
	// About is who they are, in their own words — what their mouth's
	// capability "about" answers with, first. Owned by SetAbout
	// (PUT /characters/{id}/about).
	About             string   `yaml:"about,omitempty" json:"about,omitempty"`
	CreatedAt         int64    `yaml:"createdAt"         json:"createdAt"` // Unix ms
	AssignedDeviceIDs []string `yaml:"assignedDeviceIds" json:"assignedDeviceIds"`
	// AuraDefaults maps an AuraTarget key (see AuraTarget.Key) to the aura-default
	// mark this character has set for it — shown as an aura-colored dog-ear
	// flag/star on the marked option/state in that want's card UI, toggled via
	// the X key/button. Keyed by target rather than by want instance so a mark is
	// a shareable asset: it survives redeploys and means the same thing in
	// another install, where the instance UUIDs it used to name do not exist.
	AuraDefaults map[string]AuraMark `yaml:"auraDefaults,omitempty" json:"auraDefaults,omitempty"`
	// AuraCardWantID is the want this character has bookmarked as their "aura
	// card" — an ordinary want whose tile/card visually represents this
	// character wherever it appears (dashboard grid or canvas), toggled via
	// the ★ button on any want card. One want per character; distinct from
	// AuraDefaults, which marks a single value within a specific want's
	// controls rather than the whole want. Empty = no aura card set.
	AuraCardWantID string `yaml:"auraCardWantId,omitempty" json:"auraCardWantId,omitempty"`
	// TileDesign / AuraDesign are the design-plugin ids this character picks for
	// the want tiles and aura they own on the canvas (e.g. "cubic", "forest").
	// Empty = inherit the board's design (display ext.canvas.design).
	//
	// Kept as the labels tile-design / aura-design (LabelTileDesign,
	// LabelAuraDesign): a pick of one string is what a label is for, the way a
	// want type's form-type is one. These two fields are only the old shape —
	// read from a file written before the move (see load, which moves them into
	// labels) and filled from the labels on the way out (MarshalJSON), so the
	// API still answers tile_design / aura_design. Never written to disk again.
	TileDesign string `yaml:"tileDesign,omitempty" json:"tile_design,omitempty"`
	AuraDesign string `yaml:"auraDesign,omitempty" json:"aura_design,omitempty"`
	// MoveSpeed multiplies how fast this character's movement is ANIMATED on the
	// canvas — the step glide, the hop onto a tile, the walk cycle and the
	// free-drag speed. 0 or 1 is the normal pace; 2 and 3 are the same motion
	// played at double and treble speed. It changes nothing about what a step
	// does or where it lands, so two people walking side by side at different
	// speeds still agree about the board.
	MoveSpeed int `yaml:"moveSpeed,omitempty" json:"move_speed,omitempty"`
	// Speed is how fast this character ACTUALLY moves when driven (e.g. by a
	// "going" button they're standing on), in canvas grid cells per second.
	// Unlike MoveSpeed, this changes where a step lands and how far a tick of
	// automatic movement carries them — it's a real physical rate, not an
	// animation multiplier. 0 (unset) falls back to the engine's default pace
	// (baseSpeedCellsPerSec), so an existing character with no opinion here
	// moves exactly as it always did.
	Speed float64 `yaml:"speed,omitempty" json:"speed,omitempty"`
	// Display is how this character likes the app to look and sound: the
	// settings that used to live in the global config and are now chosen per
	// person, because a character IS a person here and two of them share a
	// server. Everything in it is optional — an empty field means "the built-in
	// default", so a character created before any of this looks exactly as it
	// always did.
	Display CharacterDisplay `yaml:"display,omitempty" json:"display,omitempty"`

	// Labels are the character's own labels, as a want or a thing carries
	// them. Owned by the labels endpoint (SetLabel / DeleteLabel), which
	// replaces the map rather than writing into it: characters are handed out
	// by copy (List, Get), and a copy shares this map — see labels.With.
	Labels map[string]string `yaml:"labels,omitempty" json:"labels,omitempty"`
	// Shape is the outline this character is drawn inside wherever they appear:
	// standing on the canvas, on somebody else's screen, in the minimap. One of
	// the ids the frontend's shape catalog offers ("circle", "star", "ship",
	// "airplane", …); empty means the circle everybody was before shapes
	// existed, so no stored character needs migrating.
	//
	// Identity, alongside Name/Avatar/Color, rather than one of the Display
	// preferences above: everyone sharing the board sees a person in the shape
	// that person chose. That is the whole reason a shape is worth having on
	// top of a colour — it still tells two people apart at minimap size, under
	// a glow, or for someone who does not separate those two hues.
	//
	// Deliberately not validated against a list here: the catalog is the
	// frontend's, it grows there, and an id this server has never heard of
	// draws the default circle rather than nothing (see characterShapePath).
	Shape string `yaml:"shape,omitempty" json:"shape,omitempty"`
	// AvatarImage is the character's own picture, drawn in place of the Avatar
	// emoji wherever a face is drawn (the emoji stays, for what cannot draw a
	// picture). A small square image as a data: URL (data:image/jpeg;base64,…)
	// rather than a file the server serves: it travels with the character, so
	// a page behind the GUI's password, the extension on another site and the
	// iPhone app all draw it without fetching anything. Owned by
	// SetAvatarImage (PUT /characters/{id}/avatar-image); empty = the emoji.
	AvatarImage string `yaml:"avatarImage,omitempty" json:"avatarImage,omitempty"`
	// Timings are the moments worth telling of what happens to this
	// character, as a want type's are (want-spec's Character): read off their
	// state when they hear something, come back from an errand or move.
	// Every character has the standard ones (want-spec's
	// CharacterStandardTimings) unless one here is named the same. Owned by
	// SetTimings (POST /characters/apply).
	Timings []TimingDef `yaml:"timings,omitempty" json:"timings,omitempty"`
	// Watch is what this character looks after, and comes to tell a person of
	// (want-spec's CharacterWatch). Owned by the character's document.
	Watch *CharacterWatch `yaml:"watch,omitempty" json:"watch,omitempty"`
	// Hear is what reaches this character of what the wants say (want-spec's
	// CharacterHear); left out, every want within the neighborhood
	// (HearOf). Owned by the character's document.
	Hear []CharacterHear `yaml:"hear,omitempty" json:"hear,omitempty"`
	// Ride is how a person rides with them — the vehicle drawn (want-spec's
	// CharacterRide). Owned by the character's document.
	Ride *CharacterRide `yaml:"ride,omitempty" json:"ride,omitempty"`
	// Mind is what answers what is said to this character: an agent its mouth
	// (its chat want) requires, chosen when the character is made. None: a
	// person — the plain chat, answering nothing. The robot's is the robot
	// want, whatever this says.
	Mind *CharacterMind `yaml:"mind,omitempty" json:"mind,omitempty"`
}

// CharacterDisplay carries one person's look-and-feel choices.
//
// Deliberately a struct of named fields rather than a free map: each one has a
// small set of legal values that the UI offers as pills, and a typo in a map
// key is a setting that silently does nothing. Pointers where the zero value is
// a real choice — false is a real answer for sound, and 0 a real opacity — so
// "unset" stays distinguishable from "set to the zero value".
type CharacterDisplay struct {
	// Where the app's header sits: "top" (default) or "bottom".
	HeaderPosition string `yaml:"headerPosition,omitempty" json:"header_position,omitempty"`
	// "light", "dark" or "system" (default).
	ColorMode string `yaml:"colorMode,omitempty" json:"color_mode,omitempty"`
	// Card grid row height: "sm", "md" or "lg".
	CardHeight string `yaml:"cardHeight,omitempty" json:"card_height,omitempty"`
	// Card-face name and menu scale: "small", "medium" or "large".
	SystemFontSize string `yaml:"systemFontSize,omitempty" json:"system_font_size,omitempty"`
	// Whether this person hears the interface.
	SoundEnabled *bool `yaml:"soundEnabled,omitempty" json:"sound_enabled,omitempty"`
	// How opaque a card's painted surface is, 0.0–1.0.
	CardOpacity *float64 `yaml:"cardOpacity,omitempty" json:"card_opacity,omitempty"`
	// Icon family for category/type icons ("lucide", "heroicons-solid", …).
	IconFont string `yaml:"iconFont,omitempty" json:"icon_font,omitempty"`
	// The language this person reads the board in: "ja" (default) or "en".
	// What a want says is written in Japanese; a line said in another
	// language is its translation, made ahead (server/translate.go).
	Language string `yaml:"language,omitempty" json:"language,omitempty"`
	// LegacyCanvasDesign is the canvas skin id from before Ext; it lives at
	// ext.canvas.design now. Read from old files and old clients, moved by
	// moveToExt, never written again.
	LegacyCanvasDesign string `yaml:"canvasDesign,omitempty" json:"canvas_design,omitempty"`
	// Solid canvas ground colour, and the background image URL. Both are what
	// THIS person sees; the board underneath is the same board.
	CanvasBgColor string `yaml:"canvasBgColor,omitempty" json:"canvas_bg_color,omitempty"`
	CanvasBgURL   string `yaml:"canvasBgUrl,omitempty" json:"canvas_bg_url,omitempty"`
	// Ext is the GUI extensions' own choices for this person, keyed by
	// extension name — the canvas skin is ext.canvas.design. The one free-form
	// corner of a struct that is otherwise named fields on purpose: these are
	// settings the engine never reads, so it has no values to check them
	// against. See package ext.
	Ext map[string]any `yaml:"ext,omitempty" json:"ext,omitempty"`
}

// moveToExt carries the canvas skin from before Ext into it. A value already
// under ext wins.
func (d *CharacterDisplay) moveToExt() {
	if d.LegacyCanvasDesign != "" && ext.Get(d.Ext, "canvas", "design") == nil {
		d.Ext = ext.Set(d.Ext, d.LegacyCanvasDesign, "canvas", "design")
	}
	d.LegacyCanvasDesign = ""
}

// AuraTarget addresses what an aura mark is about. Scope (Kind+Name) names
// something that exists identically in any install — never an instance UUID,
// which is what makes a mark portable. Path locates a point within that scope,
// and its grammar belongs to the Kind: only the resolver for a Kind parses it,
// so a new Kind adds a resolver rather than changing this struct.
//
// A mark's Kind also says what the mark *does* (see AuraMark.Role):
//   - "wantType" is a BINDING target. Name is the want type name, Path is
//     "<section>/<key>" (section: current/goal/plan/internal, or "parameter"
//     for a spec param). The mark's value is applied to that field.
//   - a CATALOG kind (e.g. "place", "site") is a DEFINITION target. Name is the
//     name being defined, Path is empty (the whole object) or a sub-field. The
//     mark's value *is* the definition that name resolves to — nothing is
//     "applied"; other things reference it by name.
type AuraTarget struct {
	Kind string `yaml:"kind" json:"kind"`
	Name string `yaml:"name" json:"name"`
	Path string `yaml:"path" json:"path"`
}

// AuraTargetKindWantType is the binding kind — marks on want-type fields.
const AuraTargetKindWantType = "wantType"

// Key is the AuraTarget's canonical string form, used as the AuraDefaults map
// key. "|" separates scope from path because a Path may itself contain "/".
func (t AuraTarget) Key() string { return t.Kind + ":" + t.Name + "|" + t.Path }

// Valid reports whether the target names a scope. Path is required for binding
// targets (which field) but optional for definition targets (empty Path defines
// the whole named object), so it is not checked here.
func (t AuraTarget) Valid() bool { return t.Kind != "" && t.Name != "" }

// IsBinding reports whether this target addresses a want field (so a mark on it
// applies its value), as opposed to defining a catalog entry.
func (t AuraTarget) IsBinding() bool { return t.Kind == AuraTargetKindWantType }

// SectionKey splits a binding Path into its section and key halves.
func (t AuraTarget) SectionKey() (string, string) {
	if i := strings.Index(t.Path, "/"); i >= 0 {
		return t.Path[:i], t.Path[i+1:]
	}
	return t.Path, ""
}

// AuraMark is one character's mark on a target. It does one of two things,
// decided by whether its target is a binding or a definition:
//
//   - BINDING (Target.IsBinding): Value is a scalar applied to a want field
//     when an aura covering that want activates. Mode set/endorse governs
//     whether it is written back at all.
//   - DEFINITION (catalog target): Value is the object the target's name
//     resolves to — e.g. place "会社" → {lat, lng, radius}. It is stored and
//     read by name; nothing applies it to a want.
//
// Value is `any` precisely so it can hold both a scalar and a structured
// definition. A pre-existing mark whose value was a plain string simply
// unmarshals as a string here — no migration needed for the widening.
type AuraMark struct {
	Target AuraTarget `yaml:"target" json:"target"`
	Value  any        `yaml:"value"  json:"value"`
	// Mode distinguishes a binding that should be applied to its field
	// (AuraModeSet, the default) from one that only records "this observed
	// value is the good one" (AuraModeEndorse) and is never written back.
	// Ignored for definition marks.
	Mode string `yaml:"mode,omitempty" json:"mode,omitempty"`
	// By is the ID of the character who signed this mark — an aura is a shared
	// asset, so it carries its author rather than being owned by the record it
	// currently sits in.
	By string `yaml:"by,omitempty" json:"by,omitempty"`

	// legacySection/legacyKey are only ever populated by unmarshalling a
	// pre-target characters.yaml, where a mark was keyed by want instance ID and
	// carried a flat section/key pair. MigrateAuraDefaults consumes and clears
	// them; they are never written back (omitempty + always empty after
	// migration) and are invisible to the API.
	LegacySection string `yaml:"section,omitempty" json:"-"`
	LegacyKey     string `yaml:"key,omitempty"     json:"-"`
}

// Aura mark modes (binding marks only).
const (
	AuraModeSet     = "set"
	AuraModeEndorse = "endorse"
)

// IsEmpty reports whether the mark carries no value — the signal to clear it.
// Covers both a nil/absent value and the empty string a binding clear sends.
func (m AuraMark) IsEmpty() bool {
	if m.Value == nil {
		return true
	}
	s, ok := m.Value.(string)
	return ok && s == ""
}

// characterStoreFile is the root document persisted to ~/.mywant/characters.yaml,
// as a CharacterList (character_document.go).
type characterStoreFile struct {
	Characters []Character
	// Homes is each character's ask ledger (character_homes.go): held beside
	// the characters, not in them, so no character API returns it and no
	// settings save replaces it.
	Homes map[string][]CharacterAsk
	// flat: read from a file from before it was a CharacterList.
	flat bool
}

var (
	globalCharacterStore     *characterManager
	globalCharacterStoreOnce sync.Once
)

type characterManager struct {
	mu   sync.RWMutex
	file safefile.Kept
	// table is where they are kept (resources.db, one row a character, its
	// document): nil while a file from before still holds marks a document
	// has no place for, which is written as it was until they are moved.
	table *KeptTable
	store characterStoreFile
	// homesVersion counts changes to the ledgers (character_homes.go).
	homesVersion uint64
}

// GetCharacterManager returns the singleton character manager.
func GetCharacterManager() *characterManager {
	globalCharacterStoreOnce.Do(func() {
		m := &characterManager{file: safefile.Kept{Path: filepath.Join(MyWantHomeDir(), "characters.yaml")}}
		m.load()
		m.ensureDefaultCharacters()
		globalCharacterStore = m
	})
	return globalCharacterStore
}

func (m *characterManager) load() {
	var s characterStoreFile
	t, err := ResourceTableIn(filepath.Dir(m.file.Path), "characters")
	if err != nil {
		log.Printf("[WARN] characters: resources.db: %v — kept in %s", err, m.file.Path)
		if !m.file.Load(&s) {
			return
		}
	} else if m.file.Load(&s) {
		// A file there is newer than the rows: one from before the table,
		// or put back from a backup. Taken in — rows written, the file
		// renamed .imported — unless it holds what a document cannot.
		if !s.flat && !s.hasLegacyMarks() {
			m.table = t
			m.store = s
			m.save()
			if err := os.Rename(m.file.Path, m.file.Path+".imported"); err != nil {
				log.Printf("[WARN] %s not renamed after taking it in: %v", m.file.Path, err)
			}
			log.Printf("[CharacterStore] took %d characters into resources.db from %s", len(s.Characters), m.file.Path)
		}
	} else {
		m.table = t
		if _, err := s.readRows(t); err != nil {
			log.Printf("[WARN] characters: reading resources.db: %v", err)
		}
	}
	for i := range s.Characters {
		if s.Characters[i].AssignedDeviceIDs == nil {
			s.Characters[i].AssignedDeviceIDs = []string{}
		}
		s.Characters[i].moveDesignToLabels()
		s.Characters[i].Display.moveToExt()
	}
	m.store = s
	if s.flat {
		m.writeAsList()
	}
	log.Printf("[CharacterStore] Loaded %d characters from %s", len(s.Characters), m.file.Path)
}

// writeAsList writes a file from before as a CharacterList; as it was is kept
// beside it, for a server from before, which cannot read the list. Not kept,
// it is left alone.
func (m *characterManager) writeAsList() {
	before := m.file.Path + ".before-list"
	if _, err := os.Stat(before); os.IsNotExist(err) {
		data, err := os.ReadFile(m.file.Path)
		if err == nil {
			err = safefile.Write(before, data, 0o600)
		}
		if err != nil {
			log.Printf("[WARN] %s not kept as it was, left so: %v", m.file.Path, err)
			return
		}
	}
	m.store.flat = false
	m.save()
	log.Printf("[CharacterStore] %s written as a CharacterList; as it was: %s", m.file.Path, before)
}

// save keeps them: in their table, only the rows that changed; else (a
// file from before not yet moved) the file.
func (m *characterManager) save() {
	if m.table == nil || m.store.flat || m.store.hasLegacyMarks() {
		m.file.Save(&m.store)
		return
	}
	rows, err := m.store.rows()
	if err == nil {
		err = m.table.Sync(rows)
	}
	if err != nil {
		log.Printf("[WARN] characters: keeping in resources.db: %v", err)
	}
}

func (m *characterManager) List() []Character {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]Character, len(m.store.Characters))
	copy(out, m.store.Characters)
	return out
}

func (m *characterManager) Get(id string) (*Character, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, c := range m.store.Characters {
		if c.ID == id {
			cp := c
			return &cp, true
		}
	}
	return nil, false
}

func (m *characterManager) Add(c Character) Character {
	m.mu.Lock()
	defer m.mu.Unlock()
	if c.ID == "" {
		c.ID = "chr-" + uuid.New().String()[:8]
	}
	if c.CreatedAt == 0 {
		c.CreatedAt = time.Now().UnixMilli()
	}
	if c.AssignedDeviceIDs == nil {
		c.AssignedDeviceIDs = []string{}
	}
	m.store.Characters = append(m.store.Characters, c)
	m.save()
	log.Printf("[CharacterStore] Added character %s (%s)", c.ID, c.Name)
	return c
}

func (m *characterManager) Update(id string, updated Character) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, c := range m.store.Characters {
		if c.ID == id {
			updated.ID = id
			updated.CreatedAt = c.CreatedAt
			updated.AssignedDeviceIDs = c.AssignedDeviceIDs // preserve assignments
			if updated.AssignedDeviceIDs == nil {
				updated.AssignedDeviceIDs = []string{}
			}
			updated.AuraDefaults = c.AuraDefaults     // preserve aura-default marks
			updated.AuraCardWantID = c.AuraCardWantID // preserve aura-card pick
			// Design picks ride in Labels (set via /design), preserved below
			// with the rest of them; the old fields are never kept.
			updated.TileDesign, updated.AuraDesign = "", ""
			// The rest of what /design and /display own. Same rule as the two
			// above, and it was missing: this endpoint's callers send identity
			// (name, avatar, colour, shape) and nothing else, so picking a
			// colour erased how fast that character walks and every
			// look-and-feel choice they had made. A field belongs to exactly
			// one endpoint; every other endpoint preserves it.
			updated.MoveSpeed = c.MoveSpeed
			updated.Speed = c.Speed
			updated.Display = c.Display
			updated.Labels = c.Labels           // owned by SetLabel / DeleteLabel
			updated.AvatarImage = c.AvatarImage // owned by SetAvatarImage
			updated.Timings = c.Timings         // owned by SetTimings
			updated.Watch = c.Watch             // the document's (ReplaceSpec)
			updated.Hear = c.Hear               // the document's (ReplaceSpec)
			updated.Ride = c.Ride               // owned by SetRide (PUT /characters/{id}/ride)
			updated.About = c.About             // owned by SetAbout
			updated.Mind = c.Mind               // changed only by SetMind (PUT /characters/{id}/mind)
			m.store.Characters[i] = updated
			m.save()
			return true
		}
	}
	return false
}

func (m *characterManager) Delete(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, c := range m.store.Characters {
		if c.ID == id {
			m.store.Characters = append(m.store.Characters[:i], m.store.Characters[i+1:]...)
			delete(m.store.Homes, id) // their habits go with them
			m.homesVersion++
			m.save()
			log.Printf("[CharacterStore] Deleted character %s", c.Name)
			return true
		}
	}
	return false
}

// AssignDevices sets the assignedDeviceIds for the given character, atomically removing
// each device ID from any other character it was previously assigned to.
func (m *characterManager) AssignDevices(characterID string, deviceIDs []string) (*Character, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()

	// Ensure target exists.
	targetIdx := -1
	for i, c := range m.store.Characters {
		if c.ID == characterID {
			targetIdx = i
			break
		}
	}
	if targetIdx < 0 {
		return nil, false
	}

	incoming := make(map[string]bool, len(deviceIDs))
	for _, d := range deviceIDs {
		incoming[d] = true
	}

	// Remove these device IDs from every other character.
	for i := range m.store.Characters {
		if m.store.Characters[i].ID == characterID {
			continue
		}
		filtered := m.store.Characters[i].AssignedDeviceIDs[:0]
		for _, d := range m.store.Characters[i].AssignedDeviceIDs {
			if !incoming[d] {
				filtered = append(filtered, d)
			}
		}
		m.store.Characters[i].AssignedDeviceIDs = filtered
		if m.store.Characters[i].AssignedDeviceIDs == nil {
			m.store.Characters[i].AssignedDeviceIDs = []string{}
		}
	}

	// Set the new assignment.
	safe := make([]string, len(deviceIDs))
	copy(safe, deviceIDs)
	m.store.Characters[targetIdx].AssignedDeviceIDs = safe
	m.save()

	cp := m.store.Characters[targetIdx]
	log.Printf("[CharacterStore] Assigned %d device(s) to character %s", len(deviceIDs), cp.Name)
	return &cp, true
}

// SetAuraDefault pins mark.Value at mark.Target for a character, or clears the
// mark on that target when the value is empty (see AuraMark.IsEmpty).
func (m *characterManager) SetAuraDefault(characterID string, mark AuraMark) (*Character, bool) {
	if !mark.Target.Valid() {
		return nil, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, c := range m.store.Characters {
		if c.ID != characterID {
			continue
		}
		key := mark.Target.Key()
		if mark.IsEmpty() {
			delete(m.store.Characters[i].AuraDefaults, key)
		} else {
			// Mode is meaningful only for bindings; definition marks leave it
			// empty so nothing tries to "apply" them.
			if mark.Mode == "" && mark.Target.IsBinding() {
				mark.Mode = AuraModeSet
			}
			mark.By = characterID
			if m.store.Characters[i].AuraDefaults == nil {
				m.store.Characters[i].AuraDefaults = map[string]AuraMark{}
			}
			m.store.Characters[i].AuraDefaults[key] = mark
		}
		m.save()
		cp := m.store.Characters[i]
		return &cp, true
	}
	return nil, false
}

// MigrateAuraDefaults rewrites pre-target aura marks — keyed by want instance
// UUID, carrying a flat section/key pair — into target-keyed form, using
// resolveWantType to turn each stored want ID into the want type the mark
// should from now on belong to. Marks whose want no longer exists cannot be
// re-addressed and are dropped. Idempotent: already-migrated marks are left
// alone, so it is safe to call on every startup.
func (m *characterManager) MigrateAuraDefaults(resolveWantType func(wantID string) (string, bool)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	migrated, dropped := 0, 0
	for i := range m.store.Characters {
		old := m.store.Characters[i].AuraDefaults
		if len(old) == 0 {
			continue
		}
		next := make(map[string]AuraMark, len(old))
		for key, mark := range old {
			if mark.Target.Valid() {
				next[key] = mark // already target-keyed
				continue
			}
			wantType, ok := resolveWantType(key)
			if !ok {
				log.Printf("[CharacterStore] Dropping aura mark for unknown want %s (character %s)",
					key, m.store.Characters[i].Name)
				dropped++
				continue
			}
			mark.Target = AuraTarget{
				Kind: AuraTargetKindWantType,
				Name: wantType,
				Path: mark.LegacySection + "/" + mark.LegacyKey,
			}
			mark.LegacySection, mark.LegacyKey = "", ""
			if mark.Mode == "" {
				mark.Mode = AuraModeSet
			}
			if mark.By == "" {
				mark.By = m.store.Characters[i].ID
			}
			next[mark.Target.Key()] = mark
			migrated++
		}
		m.store.Characters[i].AuraDefaults = next
	}
	if migrated > 0 || dropped > 0 {
		m.save()
		log.Printf("[CharacterStore] Migrated %d aura mark(s) to target keys, dropped %d", migrated, dropped)
	}
}

// SetAuraCardWant sets (or clears, with wantID == "") the want this character
// has bookmarked as their aura card. One want per character — setting a new
// one replaces any previous pick.
func (m *characterManager) SetAuraCardWant(characterID, wantID string) (*Character, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, c := range m.store.Characters {
		if c.ID != characterID {
			continue
		}
		m.store.Characters[i].AuraCardWantID = wantID
		m.save()
		cp := m.store.Characters[i]
		return &cp, true
	}
	return nil, false
}

// ensureDefaultCharacters seeds characters that must always exist, run once
// after loading from disk. Currently just "robot" — the always-on chat
// companion — pre-bound to the "robot" system want (same fixed ID) as its
// aura card, so it shows the right avatar/color without a manual ★ press.
// Guarded on ID so a user's later changes (rename, re-picked aura card, ...)
// are never overwritten on subsequent restarts.
func (m *characterManager) ensureDefaultCharacters() {
	m.mu.Lock()
	for _, c := range m.store.Characters {
		if c.ID == "robot" {
			m.mu.Unlock()
			return
		}
	}
	m.store.Characters = append(m.store.Characters, Character{
		ID:                "robot",
		Name:              "robot",
		Avatar:            "🤖",
		Color:             "#8b5cf6",
		CreatedAt:         time.Now().UnixMilli(),
		AssignedDeviceIDs: []string{},
		AuraCardWantID:    "robot",
	})
	m.save()
	m.mu.Unlock()
	log.Printf("[CharacterStore] Seeded default 'robot' character")
}

// SetDesign sets the canvas preferences a character owns: the tile/aura
// design-plugin ids (empty string = inherit the canvas-level design) and how
// fast their movement is animated (see Character.MoveSpeed).
func (m *characterManager) SetDesign(characterID, tileDesign, auraDesign string, moveSpeed int, speed float64) (*Character, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, c := range m.store.Characters {
		if c.ID != characterID {
			continue
		}
		m.store.Characters[i].Labels = withDesignLabels(m.store.Characters[i].Labels, tileDesign, auraDesign)
		m.store.Characters[i].MoveSpeed = moveSpeed
		m.store.Characters[i].Speed = speed
		m.save()
		cp := m.store.Characters[i]
		return &cp, true
	}
	return nil, false
}

// SetDisplay replaces this character's look-and-feel choices wholesale.
//
// Replace rather than merge: the editor sends the complete set it is showing,
// and a merge would make "clear this back to the default" impossible to express
// — an omitted field would mean "leave it" rather than "unset it".
func (m *characterManager) SetDisplay(characterID string, d CharacterDisplay) (*Character, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, c := range m.store.Characters {
		if c.ID != characterID {
			continue
		}
		d.moveToExt()
		d.Ext = ext.Clone(d.Ext)
		m.store.Characters[i].Display = d
		m.save()
		cp := m.store.Characters[i]
		return &cp, true
	}
	return nil, false
}

// The labels a character's design picks are kept under — see
// Character.TileDesign.
const (
	LabelTileDesign = "tile-design"
	LabelAuraDesign = "aura-design"
	// LabelRobot: "true" makes the character act as a robot — answered by
	// the robot's model with the robot's tools, standing where the server
	// puts it (the server's robot_body.go). Any other value, or none: a
	// person, moved by their device.
	LabelRobot = "robot"
	// LabelAskBeforeChange: "false" lets a character's mind change a want
	// without asking first. Any other value, or none: it asks the person
	// (in its mouth's mind_waiting) before each change it makes.
	LabelAskBeforeChange = "ask-before-change"
)

// MindAsksBeforeChange: the character has a mind, and that mind asks the
// person before it changes a want. A person's own character never asks.
func MindAsksBeforeChange(c Character) bool {
	return c.Mind != nil && c.Labels[LabelAskBeforeChange] != "false"
}

// IsRobotCharacter: the character is labelled to act as a robot.
func IsRobotCharacter(c Character) bool {
	return c.Labels[LabelRobot] == "true"
}

// withDesignLabels returns labels with the two design picks set, an empty pick
// removing its label (empty = inherit the canvas's design). Copy-on-write,
// like every write to a character's labels.
func withDesignLabels(l map[string]string, tile, aura string) map[string]string {
	out := labels.Clone(l)
	for key, v := range map[string]string{LabelTileDesign: tile, LabelAuraDesign: aura} {
		if v == "" {
			delete(out, key)
		} else {
			out[key] = v
		}
	}
	return out
}

// moveDesignToLabels carries picks from a file written before they were
// labels into the labels, once, and clears the old fields so they are not
// written again. A label already there wins.
func (c *Character) moveDesignToLabels() {
	if c.TileDesign == "" && c.AuraDesign == "" {
		return
	}
	l := labels.Clone(c.Labels)
	if _, ok := l[LabelTileDesign]; !ok && c.TileDesign != "" {
		l[LabelTileDesign] = c.TileDesign
	}
	if _, ok := l[LabelAuraDesign]; !ok && c.AuraDesign != "" {
		l[LabelAuraDesign] = c.AuraDesign
	}
	c.Labels = l
	c.TileDesign, c.AuraDesign = "", ""
}

// MarshalJSON answers tile_design / aura_design from the labels, so the API
// keeps the shape it has always had — see Character.TileDesign.
func (c Character) MarshalJSON() ([]byte, error) {
	type plain Character
	p := plain(c)
	p.TileDesign = c.Labels[LabelTileDesign]
	p.AuraDesign = c.Labels[LabelAuraDesign]
	return json.Marshal(p)
}

// SetLabel sets one label on a character. The map is replaced, not written
// into — see Character.Labels.
func (m *characterManager) SetLabel(characterID, key, value string) (*Character, bool) {
	return m.editLabels(characterID, func(l map[string]string) map[string]string {
		return labels.With(l, key, value)
	})
}

// SetAbout sets (or, with "", clears) who a character says they are.
func (m *characterManager) SetAbout(characterID, about string) (*Character, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, c := range m.store.Characters {
		if c.ID != characterID {
			continue
		}
		m.store.Characters[i].About = about
		m.save()
		cp := m.store.Characters[i]
		return &cp, true
	}
	return nil, false
}

// SetMind changes a character's mind (nil: none): the model that answers
// for it. Its context — what it answered, what it was taught — is the
// character's, kept by the server, so it goes on with the new mind.
func (m *characterManager) SetMind(characterID string, mind *CharacterMind) (*Character, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, c := range m.store.Characters {
		if c.ID != characterID {
			continue
		}
		m.store.Characters[i].Mind = mind
		m.save()
		cp := m.store.Characters[i]
		return &cp, true
	}
	return nil, false
}

// SetRide changes the vehicle a person rides with them in (nil: on their
// shoulders).
func (m *characterManager) SetRide(characterID string, ride *CharacterRide) (*Character, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, c := range m.store.Characters {
		if c.ID != characterID {
			continue
		}
		m.store.Characters[i].Ride = ride
		m.save()
		cp := m.store.Characters[i]
		return &cp, true
	}
	return nil, false
}

// SetCharacterRide changes a character's vehicle (characterManager.SetRide).
func SetCharacterRide(characterID string, ride *CharacterRide) (*Character, bool) {
	return GetCharacterManager().SetRide(characterID, ride)
}

// SetCharacterMind changes a character's mind (characterManager.SetMind).
func SetCharacterMind(characterID string, mind *CharacterMind) (*Character, bool) {
	return GetCharacterManager().SetMind(characterID, mind)
}

// SetCharacterAbout sets who a character says they are.
func SetCharacterAbout(characterID, about string) (*Character, bool) {
	return GetCharacterManager().SetAbout(characterID, about)
}

// SetAvatarImage sets (or, with "", clears) a character's picture.
func (m *characterManager) SetAvatarImage(characterID, image string) (*Character, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, c := range m.store.Characters {
		if c.ID != characterID {
			continue
		}
		m.store.Characters[i].AvatarImage = image
		m.save()
		cp := m.store.Characters[i]
		return &cp, true
	}
	return nil, false
}

// SetTimings replaces a character's timings (nil: none of their own).
func (m *characterManager) SetTimings(characterID string, timings []TimingDef) (*Character, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, c := range m.store.Characters {
		if c.ID != characterID {
			continue
		}
		m.store.Characters[i].Timings = timings
		m.save()
		cp := m.store.Characters[i]
		return &cp, true
	}
	return nil, false
}

// DeleteLabel removes one label from a character.
func (m *characterManager) DeleteLabel(characterID, key string) (*Character, bool) {
	return m.editLabels(characterID, func(l map[string]string) map[string]string {
		return labels.Without(l, key)
	})
}

func (m *characterManager) editLabels(characterID string, edit func(map[string]string) map[string]string) (*Character, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, c := range m.store.Characters {
		if c.ID != characterID {
			continue
		}
		m.store.Characters[i].Labels = edit(c.Labels)
		m.save()
		cp := m.store.Characters[i]
		return &cp, true
	}
	return nil, false
}

// PruneDevices removes the given device IDs from all characters (called when devices go offline).
func (m *characterManager) PruneDevices(deviceIDs []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	stale := make(map[string]bool, len(deviceIDs))
	for _, d := range deviceIDs {
		stale[d] = true
	}
	changed := false
	for i := range m.store.Characters {
		filtered := m.store.Characters[i].AssignedDeviceIDs[:0]
		for _, d := range m.store.Characters[i].AssignedDeviceIDs {
			if !stale[d] {
				filtered = append(filtered, d)
			}
		}
		if len(filtered) != len(m.store.Characters[i].AssignedDeviceIDs) {
			m.store.Characters[i].AssignedDeviceIDs = filtered
			if m.store.Characters[i].AssignedDeviceIDs == nil {
				m.store.Characters[i].AssignedDeviceIDs = []string{}
			}
			changed = true
		}
	}
	if changed {
		m.save()
	}
}

// ResolveAuraDefinition returns the definition value any character has set for
// the catalog entry (kind, name) — the payload a definition mark carries, e.g.
// place "会社" → {lat, lng, radius}. Consumers resolve a catalog name to its
// object through this without knowing which character authored it. Binding
// marks (want-type targets) are never returned. Whole-object definitions use an
// empty path; ok is false when no such definition exists.
func (m *characterManager) ResolveAuraDefinition(kind, name, path string) (any, bool) {
	key := AuraTarget{Kind: kind, Name: name, Path: path}.Key()
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, c := range m.store.Characters {
		if mark, ok := c.AuraDefaults[key]; ok && !mark.Target.IsBinding() {
			return mark.Value, true
		}
	}
	return nil, false
}

// AuraDefinitions returns every definition mark of the given catalog kind
// across all characters, keyed by the entry name — the readable catalog for
// that kind (e.g. all known places). Binding marks are excluded.
func (m *characterManager) AuraDefinitions(kind string) map[string]AuraMark {
	out := map[string]AuraMark{}
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, c := range m.store.Characters {
		for _, mark := range c.AuraDefaults {
			if mark.Target.Kind == kind && !mark.Target.IsBinding() {
				out[mark.Target.Name] = mark
			}
		}
	}
	return out
}

// AllAuraDefinitions returns every definition mark across all characters and
// kinds — the whole named vocabulary someone has built. Binding marks are
// excluded. Used as raw material for generating riffs.
func (m *characterManager) AllAuraDefinitions() []AuraMark {
	out := []AuraMark{}
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, c := range m.store.Characters {
		for _, mark := range c.AuraDefaults {
			if !mark.Target.IsBinding() {
				out = append(out, mark)
			}
		}
	}
	return out
}

// Package-level functions
func ListCharacters() []Character { return GetCharacterManager().List() }
func ResolveAuraDefinition(kind, name, path string) (any, bool) {
	return GetCharacterManager().ResolveAuraDefinition(kind, name, path)
}
func AuraDefinitions(kind string) map[string]AuraMark {
	return GetCharacterManager().AuraDefinitions(kind)
}
func AllAuraDefinitions() []AuraMark              { return GetCharacterManager().AllAuraDefinitions() }
func GetCharacter(id string) (*Character, bool)   { return GetCharacterManager().Get(id) }
func AddCharacter(c Character) Character          { return GetCharacterManager().Add(c) }
func UpdateCharacter(id string, c Character) bool { return GetCharacterManager().Update(id, c) }
func DeleteCharacter(id string) bool              { return GetCharacterManager().Delete(id) }
func SetCharacterLabel(id, key, value string) (*Character, bool) {
	return GetCharacterManager().SetLabel(id, key, value)
}
func SetCharacterAvatarImage(id, image string) (*Character, bool) {
	return GetCharacterManager().SetAvatarImage(id, image)
}
func SetCharacterTimings(id string, timings []TimingDef) (*Character, bool) {
	return GetCharacterManager().SetTimings(id, timings)
}
func DeleteCharacterLabel(id, key string) (*Character, bool) {
	return GetCharacterManager().DeleteLabel(id, key)
}
func AssignDevicesToCharacter(charID string, deviceIDs []string) (*Character, bool) {
	return GetCharacterManager().AssignDevices(charID, deviceIDs)
}
func PruneCharacterDevices(deviceIDs []string) { GetCharacterManager().PruneDevices(deviceIDs) }
func SetCharacterAuraDefault(characterID string, mark AuraMark) (*Character, bool) {
	return GetCharacterManager().SetAuraDefault(characterID, mark)
}
func MigrateCharacterAuraDefaults(resolveWantType func(wantID string) (string, bool)) {
	GetCharacterManager().MigrateAuraDefaults(resolveWantType)
}
func SetCharacterAuraCardWant(characterID, wantID string) (*Character, bool) {
	return GetCharacterManager().SetAuraCardWant(characterID, wantID)
}
func SetCharacterDesign(characterID, tileDesign, auraDesign string, moveSpeed int, speed float64) (*Character, bool) {
	return GetCharacterManager().SetDesign(characterID, tileDesign, auraDesign, moveSpeed, speed)
}

// SetCharacterCanvasBg gives one character a canvas background picture,
// leaving the rest of how they like the app untouched.
//
// SetDisplay replaces the whole block, which is right for a settings sheet
// sending everything it knows and wrong for a want that knows one field: a
// dynamic_background applying an album cover would otherwise reset that
// character's theme, card height and sound along with it.
func SetCharacterCanvasBg(characterID, url string) bool {
	m := GetCharacterManager()
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, c := range m.store.Characters {
		if c.ID != characterID {
			continue
		}
		m.store.Characters[i].Display.CanvasBgURL = url
		m.save()
		return true
	}
	return false
}

// CharacterMind is a character's mind: the capability its mouth requires —
// one an agent gives (mind_claude_code: Claude Code over ACP) — and what that
// agent is to be started with (its cwd, its mode, …), read by the agent.
type CharacterMind struct {
	Agent  string         `yaml:"agent" json:"agent"`
	Params map[string]any `yaml:"params,omitempty" json:"params,omitempty"`
}

func SetCharacterDisplay(characterID string, d CharacterDisplay) (*Character, bool) {
	return GetCharacterManager().SetDisplay(characterID, d)
}

// RenameDevice puts device to where device from was assigned (a device whose
// id changed: the Mac app's ios- id to mac-).
func (m *characterManager) RenameDevice(from, to string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	changed := false
	for i := range m.store.Characters {
		ids := m.store.Characters[i].AssignedDeviceIDs
		if !slices.Contains(ids, from) {
			continue
		}
		var out []string
		for _, d := range ids {
			if d == from {
				d = to
			}
			if !slices.Contains(out, d) {
				out = append(out, d)
			}
		}
		m.store.Characters[i].AssignedDeviceIDs = out
		changed = true
	}
	if changed {
		m.save()
	}
	return changed
}

