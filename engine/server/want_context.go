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
//	looks           want.open/expand  opened its card (once a visit; away
//	                                  from it, once a wantVisitGap)
//	cares           want.change       changed it (its parameters, labels)
//	notes           want.note         wrote something down about it
//	heard           memory.keep       was moved by what it said
//	time_together   arrive → leave    stood on it (a stay counts up to 2h)
//	parts           the part of the day each visit was in (朝・昼・夕方・夜)
//	shared          the last things it said that moved them
//	moments         what happened between them, kept for good (wantBondRules)
//	unanswered      what they asked it again, until it is answered
//	asked           what they ask it about (by capability), often enough
//	told            what it told them while they were away, until they come
//	prefs           a value they set it to, again and again
//	next            the want they go to after it, often enough
//
// A visit is one stay, however the tile is stepped on: stepping back on
// within wantVisitGap of stepping off is the same visit, and passing over a
// tile (off again within wantVisitPass) is no visit at all.
//
// What is kept beyond counts is kept by a rule (wantBondRules), never by a
// model's judgement, so why each thing is there can always be told: each
// moment names the rule that kept it.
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
	"maps"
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
	// (v2: visits counted as stays, wantVisitGap; the counts of v1 are
	// counted again, the greetings made are kept.)
	// v3: looks counted once a visit.
	wantContextFromStories = ".from-stories-v3"
	// wantVisitGap: stepping back on this soon after stepping off is the
	// same visit.
	wantVisitGap = 30 * time.Minute
	// wantVisitPass: off again this soon is passing over, not a visit.
	wantVisitPass = 3 * time.Second
	// wantBondMomentsMax: how many moments a bond keeps.
	wantBondMomentsMax = 10
	// wantBondOften: asked about this many times (asked_often), set to the
	// same value (preference), or gone on from it to the same want
	// (usual_next) — kept as theirs.
	wantBondAskedOften = 3
	wantBondPrefOften  = 3
	wantBondNextOften  = 5
	// wantBondNextWithin: a visit this soon after this want's is next to it.
	wantBondNextWithin = 10 * time.Minute
	// wantBondForgetAfter: what is not asked again, or gone on to again,
	// within this is let go.
	wantBondForgetAfter = 30 * 24 * time.Hour
	// wantBondToldFor: what it told them is said when they come, within this.
	wantBondToldFor = 24 * time.Hour
)

// wantBondRules: what is kept of a bond besides its counts, and why — the
// rule a moment or an unanswered question names.
var wantBondRules = map[string]string{
	"made":          "ロボットに頼んで、この want を作った（act.done action=new）",
	"named":         "この want に名前を付けた（want.change name、?by= で本人が変えたとき）",
	"first_answer":  "頼んだことに、この want が初めて答えた（act.done action=existing の最初の1回）",
	"reask":         "答えたあと、ほぼ同じことを聞き直された（turn.outcome reask）。同じことに答えて、そこへ行ってもらえたら消す",
	"asked_often":   "同じことを3回以上聞かれた（turn.outcome の plan.capability。ロボットやキャラクターには、頼まれてした能力 robot.tool・character.tool も）。30日聞かれなければ消す。聞かれた言葉は残さない",
	"told":          "来ていないあいだに、この want のことでキャラクターが知らせた（character.timing notify）。次に来たら言って消す。24時間で消す",
	"preference":    "同じ設定を同じ値に3回以上した（want.change）。違う値にしたら数え直す",
	"suggest_quiet": "長居したときにすすめたことに、続けて反応がなかった回数（数えるだけ。控えるのは今は止めている：want_suggest.go の suggestQuiet）。反応が1回あれば0に戻す",
	"usual_next":    "この want のあと10分以内に同じ want へ行ったことが5回以上ある。30日行かなければ消す",
}

// wantBondTally counts something again and again: how often, last when, and
// (a preference) the value.
type wantBondTally struct {
	Count  int    `json:"count"`
	LastAt string `json:"last_at"`
	Value  string `json:"value,omitempty"`
	Name   string `json:"name,omitempty"` // usual_next: the want's name
}

// wantBondEvent is a moment between them: what happened (Rule, a key of
// wantBondRules) and when.
type wantBondEvent struct {
	Rule   string            `json:"rule"`
	At     string            `json:"at"`
	Detail map[string]string `json:"detail,omitempty"`
}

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
	// LookAt: when a look was last counted.
	LookAt string `json:"look_at,omitempty"`
	// VisitEndAt: when the latest visit ended (a pass over a tile is none).
	VisitEndAt string `json:"visit_end_at,omitempty"`
	// Moments: what happened between them, once each rule, kept for good.
	Moments []wantBondEvent `json:"moments,omitempty"`
	// Unanswered: what they asked it again (by capability), not yet answered.
	Unanswered map[string]wantBondEvent `json:"unanswered,omitempty"`
	// Asked: by capability; Prefs: by parameter; Next: by want id.
	Asked map[string]*wantBondTally `json:"asked,omitempty"`
	Prefs map[string]*wantBondTally `json:"prefs,omitempty"`
	Next  map[string]*wantBondTally `json:"next,omitempty"`
	// What it offered them while they stayed (want_suggest.go): taken up
	// not, so many times in a row, and quiet until.
	SuggestUnanswered int    `json:"suggest_unanswered,omitempty"`
	SuggestQuietUntil string `json:"suggest_quiet_until,omitempty"`
	// Told: what was told them of it while away (character.timing notify).
	Told *wantBondEvent `json:"told,omitempty"`
	// visitUndo: the bond before the visit just begun, to take it back if
	// it turns out a pass (not kept: a pass spans seconds).
	visitUndo *wantBond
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
	// lastVisit: each character's latest visit (want, place, when) — for
	// what they go on to next.
	lastVisit map[string]wantVisitSeen
	// onLeave is told a character stepped off a want (c.mu held: it must
	// not block, nor come back into the store).
	onLeave func(wantID, character string)
}

type wantVisitSeen struct {
	want string
	at   time.Time
}

var wantContexts = &wantContextStore{now: time.Now}

func (c *wantContextStore) root() string {
	if c.dir != "" {
		return c.dir
	}
	return filepath.Join(mywant.MyWantHomeDir(), "want-contexts")
}

// The wants' contexts are kept in state.db (they change with use), a row a
// want: table want_bonds, its JSON. The files from before (want-contexts/
// <want>.json) are taken in when first read, renamed .imported. A test's
// store (dir set) keeps its own state.db there.

// dbDir is where the state.db they are kept in is.
func (c *wantContextStore) dbDir() string {
	if c.dir != "" {
		return c.dir
	}
	return mywant.MyWantHomeDir()
}

func (c *wantContextStore) table(name string) (*mywant.KeptTable, error) {
	return mywant.StateTableIn(c.dbDir(), name)
}

// loadLocked reads every want's context once (c.mu held).
func (c *wantContextStore) loadLocked() {
	if c.loaded {
		return
	}
	c.loaded = true
	c.byWant = map[string]*wantContext{}
	c.dirty = map[string]bool{}
	t, err := c.table("want_bonds")
	if err != nil {
		log.Printf("[WARN] want-contexts: %v", err)
		return
	}
	c.takeInFiles(t)
	_ = t.Each(func(_ string, data []byte) error {
		var wc wantContext
		if json.Unmarshal(data, &wc) != nil || wc.Want == "" {
			return nil
		}
		if wc.Characters == nil {
			wc.Characters = map[string]*wantBond{}
		}
		c.byWant[wc.Want] = &wc
		return nil
	})
}

// takeInFiles keeps each want's context file from before as its row.
func (c *wantContextStore) takeInFiles(t *mywant.KeptTable) {
	files, _ := filepath.Glob(filepath.Join(c.root(), "*.json"))
	var rows []mywant.KeptRow
	var taken []string
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		var wc wantContext
		if json.Unmarshal(data, &wc) != nil || wc.Want == "" {
			continue
		}
		b, err := json.Marshal(&wc)
		if err != nil {
			continue
		}
		rows = append(rows, mywant.KeptRow{ID: wc.Want, Data: b})
		taken = append(taken, f)
	}
	if len(rows) == 0 {
		return
	}
	if err := t.PutMany(rows); err != nil {
		log.Printf("[WARN] want-contexts: taking in: %v", err)
		return
	}
	for _, f := range taken {
		_ = os.Rename(f, f+".imported")
	}
	log.Printf("[want-contexts] took %d wants' contexts into state.db (kept as .imported)", len(rows))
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
	case ws.StoryKindActDone, storyKindCharacterTiming, storyKindRobotTool, storyKindCharacterTool:
		p = ev.To
	case ws.StoryKindTurnOutcome:
		// The want the answer showed.
		p = ev.To
		if p == nil && ev.Detail["shown"] != "" {
			p = &ws.StoryPlace{Kind: "want", ID: ev.Detail["shown"]}
		}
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
	switch ev.Kind {
	case storyKindCharacterTiming:
		// Told of it while away.
		if ev.Detail["notify"] == "true" && b.StandingSince == "" {
			b.Told = &wantBondEvent{Rule: "told", At: stamp, Detail: map[string]string{
				"timing": ev.Detail["timing"], "said": ev.Detail["said"]}}
			c.dirty[p.ID] = true
			// Its greeting made now, for when they come.
			if c.onLeave != nil {
				c.onLeave(p.ID, ev.Character)
			}
		}
		return
	case ws.StoryKindActDone, ws.StoryKindTurnOutcome, storyKindRobotTool, storyKindCharacterTool:
		// Asked from afar: not being with it.
		if c.keepLocked(b, ev, stamp) {
			c.dirty[p.ID] = true
		}
		return
	}
	continuing := b.continuing(at)
	if t, err := time.Parse(time.RFC3339, b.FirstMetAt); err != nil || at.Before(t) {
		b.FirstMetAt = stamp
	}
	if t, err := time.Parse(time.RFC3339, b.LastSeenAt); err != nil || at.After(t) {
		b.LastSeenAt = stamp
	}
	switch ev.Kind {
	case ws.StoryKindWantArrive:
		if continuing {
			// The same visit: back on after a moment, or on it already.
			if b.StandingSince == "" {
				b.StandingSince = stamp
			}
			b.visitUndo = nil
			break
		}
		undo := *b
		undo.Parts = maps.Clone(b.Parts)
		b.visitUndo = &undo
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
			if u := b.visitUndo; u != nil && stay < wantVisitPass {
				// Passed over it: no visit after all.
				b.Visits, b.Parts = u.Visits, u.Parts
				b.Looks, b.LookAt = u.Looks, u.LookAt
				b.StageAtPrevArrive, b.StageAtArrive = u.StageAtPrevArrive, u.StageAtArrive
				b.PrevArriveAt, b.ArriveAt = u.PrevArriveAt, u.ArriveAt
				b.ExperienceAtPrev, b.ExperienceAtArrive = u.ExperienceAtPrev, u.ExperienceAtArrive
				b.StandingSince, b.visitUndo = "", nil
				c.dirty[p.ID] = true
				return
			}
			b.VisitEndAt = stamp
			// A visit, not a pass: what it came after.
			if a, err := time.Parse(time.RFC3339, b.ArriveAt); err == nil {
				c.nextLocked(ev.Character, p, a, at)
			}
			// Said at this visit: done.
			b.Told = nil
			if stay > wantContextStayMax {
				stay = wantContextStayMax
			}
			if stay > 0 {
				b.TimeTogetherSec += int64(stay / time.Second)
			}
		}
		b.StandingSince, b.visitUndo = "", nil
		// What it will greet them with next time, made while they are away.
		if c.onLeave != nil {
			c.onLeave(p.ID, ev.Character)
		}
	case ws.StoryKindWantOpen, ws.StoryKindWantExpand:
		// A card opens as its tile is stepped on, and again at each step
		// back on: one look a visit.
		since := at.Add(-wantVisitGap)
		if b.StandingSince != "" || continuing {
			if a, err := time.Parse(time.RFC3339, b.ArriveAt); err == nil {
				since = a
			}
		}
		if t, err := time.Parse(time.RFC3339, b.LookAt); err != nil || t.Before(since) {
			b.Looks++
			b.LookAt = stamp
		}
	case storyKindWantChange:
		b.Cares++
		if n := ev.Detail["name"]; n != "" {
			b.addMoment("named", stamp, map[string]string{"name": n})
		}
		for k, v := range ev.Detail {
			if !strings.HasPrefix(k, "param.") {
				continue
			}
			if b.Prefs == nil {
				b.Prefs = map[string]*wantBondTally{}
			}
			t := b.Prefs[k]
			if t == nil || t.Value != v {
				t = &wantBondTally{Value: v}
				b.Prefs[k] = t
			}
			t.Count++
			t.LastAt = stamp
		}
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

// continuing: whether arriving at at is the visit already begun — on it
// still (a step off unheard is let go after wantVisitGap), or back on soon
// after stepping off.
func (b *wantBond) continuing(at time.Time) bool {
	from := b.VisitEndAt
	if b.StandingSince != "" {
		from = b.LastSeenAt
	}
	t, err := time.Parse(time.RFC3339, from)
	return err == nil && from != "" && at.Sub(t) <= wantVisitGap
}

// keepLocked keeps what an answer to the character's asking tells of the
// bond, by wantBondRules; whether anything changed.
func (c *wantContextStore) keepLocked(b *wantBond, ev ws.StoryEvent, stamp string) bool {
	d := ev.Detail
	capability := d["capability"]
	if ev.Kind == ws.StoryKindTurnOutcome {
		capability = d["plan.capability"]
	}
	// The robot sent to it (robot.tool): its capability as want#name.
	if i := strings.LastIndex(capability, "#"); i >= 0 {
		capability = capability[i+1:]
	}
	if capability == "" {
		capability = "-"
	}
	switch {
	case ev.Kind == ws.StoryKindActDone && d["phase"] == "Succeeded" && d["action"] == "new":
		return b.addMoment("made", stamp, map[string]string{"capability": d["capability"]})
	case ev.Kind == ws.StoryKindActDone && d["phase"] == "Succeeded" && d["action"] == "existing":
		return b.addMoment("first_answer", stamp, map[string]string{"capability": d["capability"]})
	}
	changed := false
	if ev.Kind == ws.StoryKindTurnOutcome || ev.Kind == storyKindRobotTool || ev.Kind == storyKindCharacterTool {
		if b.Asked == nil {
			b.Asked = map[string]*wantBondTally{}
		}
		t := b.Asked[capability]
		if t == nil {
			t = &wantBondTally{}
			b.Asked[capability] = t
		}
		t.Count++
		t.LastAt = stamp
		changed = true
	}
	switch {
	case ev.Kind == ws.StoryKindTurnOutcome && d["outcome"] == "reask":
		if b.Unanswered == nil {
			b.Unanswered = map[string]wantBondEvent{}
		}
		b.Unanswered[capability] = wantBondEvent{Rule: "reask", At: stamp}
		return true
	case ev.Kind == ws.StoryKindTurnOutcome && d["outcome"] == "success":
		if _, ok := b.Unanswered[capability]; ok {
			delete(b.Unanswered, capability)
			return true
		}
	}
	return changed
}

// nextLocked: character's visit to p, from at to end (a pass is none) —
// the want whose visit ended just before, if within wantBondNextWithin, has
// p as what came next.
func (c *wantContextStore) nextLocked(character string, p *ws.StoryPlace, at, end time.Time) {
	if c.lastVisit == nil {
		c.lastVisit = map[string]wantVisitSeen{}
	}
	prev, ok := c.lastVisit[character]
	c.lastVisit[character] = wantVisitSeen{p.ID, end}
	if !ok || prev.want == p.ID || at.Sub(prev.at) > wantBondNextWithin || end.Before(prev.at) {
		return
	}
	wc := c.byWant[prev.want]
	if wc == nil || wc.Characters[character] == nil {
		return
	}
	b := wc.Characters[character]
	if b.Next == nil {
		b.Next = map[string]*wantBondTally{}
	}
	t := b.Next[p.ID]
	if t == nil {
		t = &wantBondTally{}
		b.Next[p.ID] = t
	}
	t.Count++
	t.LastAt = at.In(time.Local).Format(time.RFC3339)
	if p.Name != "" {
		t.Name = p.Name
	}
	// What has not come next for long is let go.
	for id, x := range b.Next {
		if lt, err := time.Parse(time.RFC3339, x.LastAt); err == nil && at.Sub(lt) > wantBondForgetAfter {
			delete(b.Next, id)
		}
	}
	c.dirty[prev.want] = true
}

// addMoment keeps a moment by rule, the first time only.
func (b *wantBond) addMoment(rule, stamp string, detail map[string]string) bool {
	for _, m := range b.Moments {
		if m.Rule == rule {
			return false
		}
	}
	for k, v := range detail {
		if v == "" {
			delete(detail, k)
		}
	}
	if len(detail) == 0 {
		detail = nil
	}
	b.Moments = append(b.Moments, wantBondEvent{Rule: rule, At: stamp, Detail: detail})
	if len(b.Moments) > wantBondMomentsMax {
		b.Moments = b.Moments[len(b.Moments)-wantBondMomentsMax:]
	}
	return true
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
	var rows []mywant.KeptRow
	for id := range c.dirty {
		if c.byWant[id] == nil {
			continue
		}
		if data, err := json.Marshal(c.byWant[id]); err == nil {
			rows = append(rows, mywant.KeptRow{ID: id, Data: data})
		}
	}
	c.dirty = map[string]bool{}
	c.mu.Unlock()
	t, err := c.table("want_bonds")
	if err != nil {
		return err
	}
	// Each row written only when its bytes changed.
	return t.PutMany(rows)
}

// fromStories counts what the stories hold into a store that has never had
// them counted — once, at start, before the story records anything new.
func (c *wantContextStore) fromStories(storiesRoot string) error {
	// Counted once: marked in the table want_context_marks (a file before).
	marks, err := c.table("want_context_marks")
	if err != nil {
		return err
	}
	if len(marks.IDsWithPrefix(wantContextFromStories)) > 0 {
		return nil
	}
	if _, err := os.Stat(filepath.Join(c.root(), wantContextFromStories)); err == nil {
		return marks.Put(wantContextFromStories, []byte(`"`+c.now().Format(time.RFC3339)+`"`))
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
	// Counted before by an older rule: counted again from the stories, the
	// greetings already made kept.
	type made struct{ greetings, tried map[string]string }
	kept := map[string]map[string]made{}
	for id, wc := range c.byWant {
		kept[id] = map[string]made{}
		for ch, b := range wc.Characters {
			kept[id][ch] = made{b.Greetings, b.GreetTried}
		}
		c.dirty[id] = true
	}
	old := c.byWant
	c.byWant = map[string]*wantContext{}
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
	for id, wc := range c.byWant {
		for ch, b := range wc.Characters {
			b.StandingSince, b.visitUndo = "", nil
			if m, ok := kept[id][ch]; ok {
				b.Greetings, b.GreetTried = m.greetings, m.tried
			}
		}
	}
	for id := range kept {
		if c.byWant[id] == nil {
			// Nothing the stories still hold: as it was.
			c.byWant[id] = old[id]
			delete(c.dirty, id)
		}
	}
	c.mu.Unlock()
	if err := c.flush(); err != nil {
		return err
	}
	log.Printf("[want-contexts] counted %d story events into the wants' contexts", len(events))
	return marks.Put(wantContextFromStories, []byte(`"`+c.now().Format(time.RFC3339)+`"`))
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
	onVisit := b.StandingSince != "" || b.continuing(now)
	if onVisit {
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
	if onVisit {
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
	if len(b.Moments) > 0 {
		moments := make([]map[string]any, 0, len(b.Moments))
		for _, m := range b.Moments {
			e := map[string]any{"rule": m.Rule, "why": wantBondRules[m.Rule]}
			if t, err := time.Parse(time.RFC3339, m.At); err == nil {
				e["days_ago"] = int(now.Sub(t).Hours() / 24)
			}
			for k, v := range m.Detail {
				e[k] = v
			}
			moments = append(moments, e)
		}
		out["moments"] = moments
	}
	if len(b.Unanswered) > 0 {
		caps := make([]string, 0, len(b.Unanswered))
		for k := range b.Unanswered {
			caps = append(caps, k)
		}
		sort.Strings(caps)
		var unanswered []map[string]any
		for _, k := range caps {
			e := map[string]any{"capability": k, "rule": "reask", "why": wantBondRules["reask"]}
			if t, err := time.Parse(time.RFC3339, b.Unanswered[k].At); err == nil {
				e["days_ago"] = int(now.Sub(t).Hours() / 24)
			}
			unanswered = append(unanswered, e)
		}
		out["unanswered"] = unanswered
	}
	recent := func(t *wantBondTally) bool {
		lt, err := time.Parse(time.RFC3339, t.LastAt)
		return err == nil && now.Sub(lt) <= wantBondForgetAfter
	}
	daysAgo := func(at string) any {
		if t, err := time.Parse(time.RFC3339, at); err == nil {
			return int(now.Sub(t).Hours() / 24)
		}
		return nil
	}
	tallied := func(m map[string]*wantBondTally, often int, rule, key string, keep func(*wantBondTally) bool) []map[string]any {
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var list []map[string]any
		for _, k := range keys {
			t := m[k]
			if t.Count < often || !keep(t) {
				continue
			}
			e := map[string]any{key: k, "count": t.Count, "rule": rule, "why": wantBondRules[rule], "days_ago": daysAgo(t.LastAt)}
			if t.Value != "" {
				e["value"] = t.Value
			}
			if t.Name != "" {
				e["name"] = t.Name
			}
			list = append(list, e)
		}
		return list
	}
	if l := tallied(b.Asked, wantBondAskedOften, "asked_often", "capability", recent); len(l) > 0 {
		out["asked_often"] = l
	}
	if l := tallied(b.Prefs, wantBondPrefOften, "preference", "param", func(*wantBondTally) bool { return true }); len(l) > 0 {
		for _, e := range l {
			e["param"] = strings.TrimPrefix(e["param"].(string), "param.")
		}
		out["preferences"] = l
	}
	if l := tallied(b.Next, wantBondNextOften, "usual_next", "want", recent); len(l) > 0 {
		out["usual_next"] = l
	}
	if t := b.Told; t != nil {
		if at, err := time.Parse(time.RFC3339, t.At); err == nil && now.Sub(at) <= wantBondToldFor {
			out["told"] = map[string]any{"rule": "told", "why": wantBondRules["told"],
				"timing": t.Detail["timing"], "said": t.Detail["said"], "days_ago": daysAgo(t.At)}
		}
	}
	awayKey := "-"
	if away >= 0 {
		awayKey = wantBondAwayBucket(away)
	}
	return out, strings.Join([]string{st.Name, awayKey, milestone, fmt.Sprint(out["here_usual"]),
		fmt.Sprintf("%d.%d.%d.%d.%d.%v", len(b.Moments), len(b.Unanswered), len(asSlice(out["asked_often"])),
			len(asSlice(out["preferences"])), len(asSlice(out["usual_next"])), out["told"] != nil)}, "|")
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

func asSlice(v any) []map[string]any {
	l, _ := v.([]map[string]any)
	return l
}

// standing: whether character is on want now.
func (c *wantContextStore) standing(wantID, character string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.loadLocked()
	wc := c.byWant[wantID]
	return wc != nil && wc.Characters[character] != nil && wc.Characters[character].StandingSince != ""
}

// partVisits is how many times character came to want in part of the day
// (朝, 昼, …): what makes it their usual one then (watchReads).
func (c *wantContextStore) partVisits(wantID, character, part string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.loadLocked()
	wc := c.byWant[wantID]
	if wc == nil || wc.Characters[character] == nil {
		return 0
	}
	return wc.Characters[character].Parts[part]
}

// standingOn is the characters on want now.
func (c *wantContextStore) standingOn(wantID string) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.loadLocked()
	wc := c.byWant[wantID]
	if wc == nil {
		return nil
	}
	var out []string
	for id, b := range wc.Characters {
		if b != nil && b.StandingSince != "" {
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}

// suggestQuiet: whether want keeps quiet with character (suggest_quiet).
func (c *wantContextStore) suggestQuiet(wantID, character string, now time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.loadLocked()
	wc := c.byWant[wantID]
	if wc == nil || wc.Characters[character] == nil {
		return false
	}
	t, err := time.Parse(time.RFC3339, wc.Characters[character].SuggestQuietUntil)
	return err == nil && now.Before(t)
}

// suggestOutcome counts what was offered: taken up, or not (suggest_quiet).
func (c *wantContextStore) suggestOutcome(wantID, character string, taken bool, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.loadLocked()
	wc := c.byWant[wantID]
	if wc == nil || wc.Characters[character] == nil {
		return
	}
	b := wc.Characters[character]
	if taken {
		b.SuggestUnanswered, b.SuggestQuietUntil = 0, ""
	} else {
		b.SuggestUnanswered++
		for _, q := range suggestQuiet {
			if b.SuggestUnanswered >= q.After {
				b.SuggestQuietUntil = now.Add(q.For).In(time.Local).Format(time.RFC3339)
			}
		}
	}
	c.dirty[wantID] = true
}
