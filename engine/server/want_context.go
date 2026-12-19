package server

// want_context.go — what a want remembers of each character: the bond between
// them, grown by every time the character came to it, looked at it, looked
// after it, or was moved by what it said.
//
// A character's story (story.go) says what the person did, a day at a time,
// and lets old days go. A bond is not let go: a want grown with someone stays
// grown. So every story event about a want is counted here too, as it is told,
// into that want's context — one file a want:
//
//	~/.mywant/want-contexts/<want-id>.json
//	  {"want", "name", "type", "characters": {<character>: <wantBond>}}
//
// Counted, per character:
//
//	visits          want.arrive       came to it (stepped onto its tile)
//	looks           want.open/expand  opened its card
//	cares           want.change       changed it (its parameters, labels)
//	notes           want.note         wrote something down about it
//	heard           memory.keep       was moved by what it said
//	time_together   arrive → leave    stood on it (a stay counts up to 2h)
//	parts           the part of the day each visit was in (朝・昼・夕方・夜)
//	shared          the last things it said that moved them
//
// From these, the bond (GET /api/v1/wants/{id}/context; a want's voice script
// is handed the one with whoever is standing on it, as "bond"): its stage —
// new, acquainted, friend, partner — which never goes down, since nothing
// counted ever does; how long since the visit before (days_away), and how many
// answers the want found meanwhile (missed); a milestone reached at this visit.
//
// Written with the story (every storyFlushEvery, and at shutdown), only the
// wants whose context changed. The first server to meet no want-contexts
// directory counts what the stories still hold, once.

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	mywant "mywant/engine/core"

	"github.com/gorilla/mux"
	ws "github.com/onelittlenightmusic/want-spec"
)

const (
	// wantContextStayMax: a stay longer than this counts as this long (a
	// cursor left on a tile overnight is not a night together).
	wantContextStayMax = 2 * time.Hour
	// wantContextSharedMax: how many moving words a bond keeps.
	wantContextSharedMax = 5
	// wantContextFromStories marks a directory the stories were counted into.
	wantContextFromStories = ".from-stories"
)

// The stages of a bond, from the first; a bond is at the last whose score it
// has reached.
var wantBondStages = []struct {
	Name  string
	Label string
	Score float64
}{
	{"new", "初対面", 0},
	// Set by six weeks of one person's board: a want looked at now and then
	// is acquainted; one used most days, friend; a partner takes weeks.
	{"acquainted", "顔見知り", 10},
	{"friend", "なかよし", 100},
	{"partner", "相棒", 500},
}

// wantBondVisitMilestones: a visit that is one of these is said to be.
var wantBondVisitMilestones = []int{10, 25, 50, 100, 200, 500, 1000}

// wantBondMoment is something the want said that moved the character.
type wantBondMoment struct {
	At   string `json:"at"`
	Say  string `json:"say"`
	Mood string `json:"mood,omitempty"`
}

// wantBond is a want and one character, as counted.
type wantBond struct {
	FirstMetAt      string           `json:"first_met_at,omitempty"`
	LastSeenAt      string           `json:"last_seen_at,omitempty"`
	Visits          int              `json:"visits,omitempty"`
	Looks           int              `json:"looks,omitempty"`
	Cares           int              `json:"cares,omitempty"`
	Notes           int              `json:"notes,omitempty"`
	Heard           int              `json:"heard,omitempty"`
	TimeTogetherSec int64            `json:"time_together_sec,omitempty"`
	Parts           map[string]int   `json:"parts,omitempty"`
	Shared          []wantBondMoment `json:"shared,omitempty"`
	// The latest visit and the one before it, for days_away and missed.
	ArriveAt           string `json:"arrive_at,omitempty"`
	PrevArriveAt       string `json:"prev_arrive_at,omitempty"`
	StandingSince      string `json:"standing_since,omitempty"` // on it now
	ExperienceAtArrive *int   `json:"experience_at_arrive,omitempty"`
	ExperienceAtPrev   *int   `json:"experience_at_prev_arrive,omitempty"`
	// The stage as the visit before ended, and as this one began: a stage
	// reached between them is this visit's milestone.
	StageAtPrevArrive string `json:"stage_at_prev_arrive,omitempty"`
	StageAtArrive     string `json:"stage_at_arrive,omitempty"`
	// Greetings: the words the want has for each occasion it may greet them
	// on (want_greeting.go), made ahead by a model; GreetTried, when making
	// one last failed, not to ask again at once.
	Greetings  map[string]string `json:"greetings,omitempty"`
	GreetTried map[string]string `json:"greet_tried,omitempty"`
}

type wantContext struct {
	Want       string               `json:"want"`
	Name       string               `json:"name,omitempty"`
	Type       string               `json:"type,omitempty"`
	Characters map[string]*wantBond `json:"characters"`
}

type wantContextStore struct {
	mu     sync.Mutex
	dir    string // "" is ~/.mywant/want-contexts
	now    func() time.Time
	byWant map[string]*wantContext
	dirty  map[string]bool
	loaded bool
	// onLeave is told a character stepped off a want (c.mu held: it must
	// not block, nor come back into the store).
	onLeave func(wantID, character string)
}

var wantContexts = &wantContextStore{now: time.Now}

func (c *wantContextStore) root() string {
	if c.dir != "" {
		return c.dir
	}
	return filepath.Join(mywant.MyWantHomeDir(), "want-contexts")
}

// loadLocked reads every want's context once (c.mu held).
func (c *wantContextStore) loadLocked() {
	if c.loaded {
		return
	}
	c.loaded = true
	c.byWant = map[string]*wantContext{}
	c.dirty = map[string]bool{}
	files, _ := filepath.Glob(filepath.Join(c.root(), "*.json"))
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		var wc wantContext
		if json.Unmarshal(data, &wc) != nil || wc.Want == "" {
			continue
		}
		if wc.Characters == nil {
			wc.Characters = map[string]*wantBond{}
		}
		c.byWant[wc.Want] = &wc
	}
}

func (c *wantContextStore) bondLocked(want *ws.StoryPlace, character string) (*wantContext, *wantBond) {
	wc := c.byWant[want.ID]
	if wc == nil {
		wc = &wantContext{Want: want.ID, Characters: map[string]*wantBond{}}
		c.byWant[want.ID] = wc
	}
	if want.Name != "" {
		wc.Name = want.Name
	}
	if want.Type != "" {
		wc.Type = want.Type
	}
	b := wc.Characters[character]
	if b == nil {
		b = &wantBond{}
		wc.Characters[character] = b
	}
	return wc, b
}

// wantContextPlace is the want an event is about, if it counts toward a bond.
func wantContextPlace(ev ws.StoryEvent) *ws.StoryPlace {
	var p *ws.StoryPlace
	switch ev.Kind {
	case ws.StoryKindWantArrive, ws.StoryKindWantOpen, ws.StoryKindWantExpand,
		storyKindWantChange, storyKindWantNote, storyKindMemoryKeep:
		p = ev.To
	case ws.StoryKindWantLeave:
		p = ev.From
	default:
		return nil
	}
	if p == nil || p.Kind != "want" || !storyCharacterOK.MatchString(p.ID) || storyCharacterPlace(p) {
		return nil
	}
	return p
}

// note counts a story event toward its want's bond with its character.
func (c *wantContextStore) note(ev ws.StoryEvent) {
	p := wantContextPlace(ev)
	if p == nil || ev.Character == "" || ev.Character == storyUnknown || !storyCharacterOK.MatchString(ev.Character) {
		return
	}
	at, err := time.Parse(time.RFC3339, ev.At)
	if err != nil {
		at = c.now()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.loadLocked()
	c.noteLocked(ev, p, at)
}

func (c *wantContextStore) noteLocked(ev ws.StoryEvent, p *ws.StoryPlace, at time.Time) {
	_, b := c.bondLocked(p, ev.Character)
	// Kept in this machine's zone, and compared as times: the stories hold
	// days told in more than one zone.
	stamp := at.In(time.Local).Format(time.RFC3339)
	if t, err := time.Parse(time.RFC3339, b.FirstMetAt); err != nil || at.Before(t) {
		b.FirstMetAt = stamp
	}
	if t, err := time.Parse(time.RFC3339, b.LastSeenAt); err != nil || at.After(t) {
		b.LastSeenAt = stamp
	}
	switch ev.Kind {
	case ws.StoryKindWantArrive:
		b.Visits++
		b.StageAtPrevArrive, b.StageAtArrive = b.StageAtArrive, b.stage().Name
		b.PrevArriveAt, b.ArriveAt = b.ArriveAt, stamp
		b.ExperienceAtPrev, b.ExperienceAtArrive = b.ExperienceAtArrive, nil
		b.StandingSince = stamp
		if b.Parts == nil {
			b.Parts = map[string]int{}
		}
		b.Parts[dayPart(at.In(time.Local))]++
	case ws.StoryKindWantLeave:
		if since, err := time.Parse(time.RFC3339, b.StandingSince); err == nil && b.StandingSince != "" {
			stay := at.Sub(since)
			if stay > wantContextStayMax {
				stay = wantContextStayMax
			}
			if stay > 0 {
				b.TimeTogetherSec += int64(stay / time.Second)
			}
		}
		b.StandingSince = ""
		// What it will greet them with next time, made while they are away.
		if c.onLeave != nil {
			c.onLeave(p.ID, ev.Character)
		}
	case ws.StoryKindWantOpen, ws.StoryKindWantExpand:
		b.Looks++
	case storyKindWantChange:
		b.Cares++
	case storyKindWantNote:
		b.Notes++
	case storyKindMemoryKeep:
		b.Heard++
		say := strings.TrimSpace(ev.Detail["say"])
		if say != "" && (len(b.Shared) == 0 || b.Shared[len(b.Shared)-1].Say != say) {
			b.Shared = append(b.Shared, wantBondMoment{At: stamp, Say: say, Mood: ev.Detail["mood"]})
			if len(b.Shared) > wantContextSharedMax {
				b.Shared = b.Shared[len(b.Shared)-wantContextSharedMax:]
			}
		}
	}
	c.dirty[p.ID] = true
}

// noteExperience is how many answers the want had as character arrived on
// it — the visit just counted (storyRule).
func (c *wantContextStore) noteExperience(wantID, character string, n int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.loadLocked()
	wc := c.byWant[wantID]
	if wc == nil || wc.Characters[character] == nil {
		return
	}
	wc.Characters[character].ExperienceAtArrive = &n
	c.dirty[wantID] = true
}

// flush writes the contexts that changed.
func (c *wantContextStore) flush() error {
	c.mu.Lock()
	if !c.loaded || len(c.dirty) == 0 {
		c.mu.Unlock()
		return nil
	}
	out := map[string][]byte{}
	for id := range c.dirty {
		if data, err := json.MarshalIndent(c.byWant[id], "", "  "); err == nil {
			out[id] = data
		}
	}
	c.dirty = map[string]bool{}
	c.mu.Unlock()
	if err := os.MkdirAll(c.root(), 0755); err != nil {
		return err
	}
	var firstErr error
	for id, data := range out {
		path := filepath.Join(c.root(), id+".json")
		tmp := path + ".tmp"
		if err := os.WriteFile(tmp, data, 0644); err != nil {
			firstErr = err
			continue
		}
		if err := os.Rename(tmp, path); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// fromStories counts what the stories hold into a store that has never had
// them counted — once, at start, before the story records anything new.
func (c *wantContextStore) fromStories(storiesRoot string) error {
	if _, err := os.Stat(filepath.Join(c.root(), wantContextFromStories)); err == nil {
		return nil
	}
	var events []ws.StoryEvent
	dirs, _ := os.ReadDir(storiesRoot)
	for _, d := range dirs {
		if !d.IsDir() || d.Name() == storyUnknown || !storyCharacterOK.MatchString(d.Name()) {
			continue
		}
		for _, pat := range []string{"*.jsonl", "*.jsonl.gz"} {
			files, _ := filepath.Glob(filepath.Join(storiesRoot, d.Name(), pat))
			for _, f := range files {
				_ = readStoryFile(f, func(ev ws.StoryEvent) {
					if wantContextPlace(ev) != nil {
						events = append(events, ev)
					}
				})
			}
		}
	}
	at := func(ev ws.StoryEvent) time.Time { t, _ := time.Parse(time.RFC3339, ev.At); return t }
	sort.SliceStable(events, func(i, j int) bool { return at(events[i]).Before(at(events[j])) })
	c.mu.Lock()
	c.loadLocked()
	for _, ev := range events {
		if ev.Character == "" || ev.Character == storyUnknown {
			continue
		}
		at, err := time.Parse(time.RFC3339, ev.At)
		if err != nil {
			continue
		}
		c.noteLocked(ev, wantContextPlace(ev), at)
	}
	// What the stories left standing is not a stay now.
	for _, wc := range c.byWant {
		for _, b := range wc.Characters {
			b.StandingSince = ""
		}
	}
	c.mu.Unlock()
	if err := c.flush(); err != nil {
		return err
	}
	if err := os.MkdirAll(c.root(), 0755); err != nil {
		return err
	}
	log.Printf("[want-contexts] counted %d story events into the wants' contexts", len(events))
	return os.WriteFile(filepath.Join(c.root(), wantContextFromStories), []byte(c.now().Format(time.RFC3339)+"\n"), 0644)
}

// ── the bond, as it is told ────────────────────────────────────────────────

func (b *wantBond) score() float64 {
	return float64(b.Visits) + 2*float64(b.Looks) + 3*float64(b.Cares) + 3*float64(b.Notes) +
		float64(b.Heard) + float64(b.TimeTogetherSec)/300
}

func (b *wantBond) stage() struct {
	Name  string
	Label string
	Score float64
} {
	s := b.score()
	st := wantBondStages[0]
	for _, x := range wantBondStages {
		if s >= x.Score {
			st = x
		}
	}
	return st
}

// wantBondAwayBucket is days_away as the voice's cache tells it apart.
func wantBondAwayBucket(days int) string {
	switch {
	case days < 1:
		return "0"
	case days < 3:
		return "1"
	case days < 7:
		return "3"
	case days < 30:
		return "7"
	}
	return "30"
}

// view is the bond as it is told (the API, a voice script), and the key a
// voice tells it apart by: what changes the words, not every count.
func (b *wantBond) view(character string, now time.Time) (map[string]any, string) {
	st := b.stage()
	out := map[string]any{
		"character":         character,
		"stage":             st.Name,
		"stage_label":       st.Label,
		"score":             int(b.score()),
		"visits":            b.Visits,
		"looks":             b.Looks,
		"cares":             b.Cares,
		"notes":             b.Notes,
		"heard":             b.Heard,
		"time_together_min": b.TimeTogetherSec / 60,
		"first_met_at":      b.FirstMetAt,
		"last_seen_at":      b.LastSeenAt,
		"standing":          b.StandingSince != "",
	}
	if ch, ok := mywant.GetCharacter(character); ok && ch != nil {
		out["name"] = ch.Name
	}
	if t, err := time.Parse(time.RFC3339, b.FirstMetAt); err == nil {
		out["days_known"] = int(now.Sub(t).Hours() / 24)
	}
	// Away: before the visit now, when on it; else since last seen.
	away := -1
	if b.StandingSince != "" {
		if a, err := time.Parse(time.RFC3339, b.ArriveAt); err == nil {
			if p, err := time.Parse(time.RFC3339, b.PrevArriveAt); err == nil {
				away = int(a.Sub(p).Hours() / 24)
			}
		}
		if b.ExperienceAtArrive != nil && b.ExperienceAtPrev != nil && *b.ExperienceAtArrive >= *b.ExperienceAtPrev {
			out["missed"] = *b.ExperienceAtArrive - *b.ExperienceAtPrev
		}
	} else if t, err := time.Parse(time.RFC3339, b.LastSeenAt); err == nil {
		away = int(now.Sub(t).Hours() / 24)
	}
	if away >= 0 {
		out["days_away"] = away
	}
	if len(b.Parts) > 0 {
		best, n := "", 0
		for _, p := range dayParts {
			if b.Parts[p.Name] > n {
				best, n = p.Name, b.Parts[p.Name]
			}
		}
		out["usual_part"] = best
		out["here_usual"] = dayPart(now.In(time.Local)) == best
	}
	milestone := ""
	if b.StandingSince != "" {
		if b.StageAtPrevArrive != "" && b.StageAtPrevArrive != b.StageAtArrive {
			milestone = "stage_" + b.StageAtArrive
		} else {
			for _, m := range wantBondVisitMilestones {
				if b.Visits == m {
					milestone = fmt.Sprintf("visits_%d", m)
				}
			}
		}
	}
	if milestone != "" {
		out["milestone"] = milestone
	}
	if len(b.Shared) > 0 {
		shared := make([]map[string]any, 0, len(b.Shared))
		for i := len(b.Shared) - 1; i >= 0; i-- {
			m := b.Shared[i]
			e := map[string]any{"say": m.Say}
			if m.Mood != "" {
				e["mood"] = m.Mood
			}
			if t, err := time.Parse(time.RFC3339, m.At); err == nil {
				e["days_ago"] = int(now.Sub(t).Hours() / 24)
			}
			shared = append(shared, e)
		}
		out["shared"] = shared
	}
	awayKey := "-"
	if away >= 0 {
		awayKey = wantBondAwayBucket(away)
	}
	return out, strings.Join([]string{st.Name, awayKey, milestone, fmt.Sprint(out["here_usual"])}, "|")
}

// bond is want's bond with character as told (nil when they never met), and
// its voice key.
func (c *wantContextStore) bond(wantID, character string) (map[string]any, string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.loadLocked()
	wc := c.byWant[wantID]
	if wc == nil || wc.Characters[character] == nil {
		return nil, ""
	}
	return wc.Characters[character].view(character, c.now())
}

// context is want's whole context as told: every character's bond.
func (c *wantContextStore) context(wantID string) map[string]any {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.loadLocked()
	out := map[string]any{"want": wantID, "characters": map[string]any{}}
	wc := c.byWant[wantID]
	if wc == nil {
		return out
	}
	out["name"], out["type"] = wc.Name, wc.Type
	now := c.now()
	chars := map[string]any{}
	for id, b := range wc.Characters {
		v, _ := b.view(id, now)
		chars[id] = v
	}
	out["characters"] = chars
	return out
}

// wantBondFor is the bond a want's voice script is handed (mywant.WantBondOf).
func wantBondFor(w *mywant.Want, character string) (map[string]any, string) {
	if w == nil || character == "" {
		return nil, ""
	}
	return wantContexts.bond(w.Metadata.ID, character)
}

// getWantContext is GET /api/v1/wants/{id}/context[?character=]: what the
// want remembers of each character (or of one).
func (s *Server) getWantContext(w http.ResponseWriter, r *http.Request) {
	id := mux.Vars(r)["id"]
	// A want's name will do (an archived or deleted one's id still finds
	// what it remembers).
	if want := s.findWantByIDOrName(id); want != nil {
		id = want.Metadata.ID
	}
	if character := r.URL.Query().Get("character"); character != "" {
		bond, _ := wantContexts.bond(id, character)
		if bond == nil {
			s.JSONError(w, r, http.StatusNotFound, "they have not met", "")
			return
		}
		s.JSONResponse(w, http.StatusOK, bond)
		return
	}
	s.JSONResponse(w, http.StatusOK, wantContexts.context(id))
}
