package server

// stats_batch.go — once an hour, what happened since the last time counted
// into statistics, kept in state.db for good, a row a key:
//
//	stats_bonds   character|type|month         the bonds (want_context.go) by
//	              want type: what grew since the last count
//	stats_story   character|type|part|month    the stories (story.go): visits,
//	              what was gone on to next, asks, how answers went
//	stats_offers  speaker_kind|person|kind|type|capability|trigger|part|month
//	              offers made (offer_log.go) and how they were answered
//	stats_cursor  where each count left off (a row per source)
//
// Counted by rule, never by a model. A batch reads only what came after its
// cursor, adds it to the rows it touches and writes only those that changed.
// The raw records go on as before (stories gzipped and let go by story.go;
// offer_log rows after offerLogKeep); what they told is here.

import (
	"bufio"
	"compress/gzip"
	"encoding/json"
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	ws "github.com/onelittlenightmusic/want-spec"
	mywant "mywant/engine/core"
)

const (
	statsEvery = time.Hour
	// statsCompactAt: free room in state.db past which it is compacted.
	statsCompactAt = 8 << 20
	statsFirstWait = 2 * time.Minute
	// statsNextWithin: arriving at a want this soon after leaving another is
	// going on to it (as the bonds' usual_next).
	statsNextWithin = 10 * time.Minute
)

// statsCounts is a row of counts: plain counts, and counts by a name.
type statsCounts struct {
	N  map[string]int64            `json:"n,omitempty"`
	By map[string]map[string]int64 `json:"by,omitempty"`
}

func (c *statsCounts) add(name string, d int64) {
	if d == 0 {
		return
	}
	if c.N == nil {
		c.N = map[string]int64{}
	}
	c.N[name] += d
}

func (c *statsCounts) addBy(group, name string, d int64) {
	if d == 0 || name == "" {
		return
	}
	if c.By == nil {
		c.By = map[string]map[string]int64{}
	}
	if c.By[group] == nil {
		c.By[group] = map[string]int64{}
	}
	c.By[group][name] += d
}

// statsTable is a stats table read whole for one batch.
type statsTable struct {
	t    *mywant.KeptTable
	rows map[string]*statsCounts
	dirt map[string]bool
}

func openStatsTable(dir, name string) (*statsTable, error) {
	t, err := mywant.StateTableIn(dir, name)
	if err != nil {
		return nil, err
	}
	st := &statsTable{t: t, rows: map[string]*statsCounts{}, dirt: map[string]bool{}}
	err = t.Each(func(id string, data []byte) error {
		var c statsCounts
		if json.Unmarshal(data, &c) == nil {
			st.rows[id] = &c
		}
		return nil
	})
	return st, err
}

func (st *statsTable) row(key string) *statsCounts {
	c := st.rows[key]
	if c == nil {
		c = &statsCounts{}
		st.rows[key] = c
	}
	st.dirt[key] = true
	return c
}

func (st *statsTable) save() error {
	var rows []mywant.KeptRow
	keys := make([]string, 0, len(st.dirt))
	for k := range st.dirt {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		data, _ := json.Marshal(st.rows[k])
		rows = append(rows, mywant.KeptRow{ID: k, Data: data})
	}
	if len(rows) == 0 {
		return nil
	}
	return st.t.PutMany(rows)
}

func statsKey(parts ...string) string {
	for i, p := range parts {
		if p == "" {
			parts[i] = "-"
		}
	}
	return strings.Join(parts, "|")
}

func month(t time.Time) string { return t.Format("2006-01") }

// statsBatch runs the counts; one at a time.
type statsBatch struct {
	mu      sync.Mutex
	dir     string // state.db's directory ("" home)
	stories string // the stories' root ("" story.root())
	bonds   *wantContextStore
	typeOf  func(wantID string) string
	now     func() time.Time
}

func (b *statsBatch) dbDir() string {
	if b.dir != "" {
		return b.dir
	}
	return mywant.MyWantHomeDir()
}

func (b *statsBatch) cursor(name string, v any) (*mywant.KeptTable, bool) {
	t, err := mywant.StateTableIn(b.dbDir(), "stats_cursor")
	if err != nil {
		return nil, false
	}
	data, ok, err := t.Get(name)
	if err != nil || !ok {
		return t, false
	}
	return t, json.Unmarshal(data, v) == nil
}

func putStatsCursor(t *mywant.KeptTable, name string, v any) {
	if t == nil {
		return
	}
	data, _ := json.Marshal(v)
	_ = t.Put(name, data)
}

// run counts each source once.
func (b *statsBatch) run() {
	b.mu.Lock()
	defer b.mu.Unlock()
	start := time.Now()
	nb, err1 := b.countBonds()
	ns, err2 := b.countStories()
	no, err3 := b.countOffers()
	for _, err := range []error{err1, err2, err3} {
		if err != nil {
			log.Printf("[stats] %v", err)
		}
	}
	gone := 0
	var freed int64
	if b.dir == "" { // the home's: what devices told, let go after a while
		gone = trimDeviceLog(b.now())
	}
	// The room let go of given back to the disk, once there is much of it.
	if n, err := mywant.CompactStateDB(b.dbDir(), statsCompactAt); err != nil {
		log.Printf("[stats] compacting state.db: %v", err)
	} else {
		freed = n
	}
	log.Printf("[stats] counted: bonds %d, story events %d, offers %d; device log let go %d; state.db gave back %d KB (%v)",
		nb, ns, no, gone, freed>>10, time.Since(start).Round(time.Millisecond))
}

// ── A: the bonds, by want type ───────────────────────────────────────────

// bondSnap is what a bond had counted at the last batch.
type bondSnap struct {
	Visits, Looks, Cares, Notes, Heard int
	Sec                                int64
	Parts, Asked, Prefs                map[string]int
	MomentAt                           string
}

func (b *statsBatch) countBonds() (int, error) {
	if b.bonds == nil {
		return 0, nil
	}
	prev := map[string]bondSnap{}
	cur, _ := b.cursor("bonds", &prev)
	st, err := openStatsTable(b.dbDir(), "stats_bonds")
	if err != nil {
		return 0, err
	}
	m := month(b.now())
	next := map[string]bondSnap{}
	n := 0
	b.bonds.eachBond(func(want, typ, character string, bd *wantBond) {
		id := want + "|" + character
		was := prev[id]
		now := bondSnap{Visits: bd.Visits, Looks: bd.Looks, Cares: bd.Cares, Notes: bd.Notes, Heard: bd.Heard,
			Sec: bd.TimeTogetherSec, Parts: map[string]int{}, Asked: map[string]int{}, Prefs: map[string]int{}, MomentAt: was.MomentAt}
		for k, v := range bd.Parts {
			now.Parts[k] = v
		}
		for k, t := range bd.Asked {
			now.Asked[k] = t.Count
		}
		for k, t := range bd.Prefs {
			now.Prefs[k+"="+t.Value] = t.Count
		}
		var moments []wantBondEvent
		for _, mo := range bd.Moments {
			if mo.At > was.MomentAt {
				moments = append(moments, mo)
				if mo.At > now.MomentAt {
					now.MomentAt = mo.At
				}
			}
		}
		next[id] = now
		if typ == "" {
			typ = "-"
		}
		d := func(a, b int) int64 {
			if a < b { // counted afresh (a preference changed): what it has now
				return int64(a)
			}
			return int64(a - b)
		}
		var row *statsCounts
		get := func() *statsCounts {
			if row == nil {
				row = st.row(statsKey(character, typ, m))
				if _, seen := prev[id]; !seen {
					row.add("wants", 1)
				}
			}
			return row
		}
		if _, seen := prev[id]; !seen {
			get()
		}
		for name, v := range map[string]int64{"visits": d(now.Visits, was.Visits), "looks": d(now.Looks, was.Looks),
			"cares": d(now.Cares, was.Cares), "notes": d(now.Notes, was.Notes), "heard": d(now.Heard, was.Heard)} {
			if v > 0 {
				get().add(name, v)
			}
		}
		if s := now.Sec - was.Sec; s > 0 {
			get().add("seconds", s)
		}
		for k, v := range now.Parts {
			if x := d(v, was.Parts[k]); x > 0 {
				get().addBy("parts", k, x)
			}
		}
		for k, v := range now.Asked {
			if x := d(v, was.Asked[k]); x > 0 {
				get().addBy("asked", k, x)
			}
		}
		for k, v := range now.Prefs {
			if x := d(v, was.Prefs[k]); x > 0 {
				get().addBy("prefs", k, x)
			}
		}
		for _, mo := range moments {
			get().addBy("moments", mo.Rule, 1)
		}
		if row != nil {
			n++
		}
	})
	if err := st.save(); err != nil {
		return n, err
	}
	putStatsCursor(cur, "bonds", next)
	return n, nil
}

// eachBond calls fn for every bond, the store held.
func (c *wantContextStore) eachBond(fn func(want, typ, character string, b *wantBond)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.loadLocked()
	for id, wc := range c.byWant {
		for ch, bd := range wc.Characters {
			fn(id, wc.Type, ch, bd)
		}
	}
}

// ── B: the stories, by want type and part of the day ─────────────────────

// storyCursor is where a character's story was read up to, and what a
// batch needs to know of what came before: the want being stood on, the
// last left.
type storyCursor struct {
	Date    string `json:"date"`
	Lines   int    `json:"lines"`
	OnType  string `json:"on_type,omitempty"`
	OnAt    string `json:"on_at,omitempty"`
	LeftTyp string `json:"left_type,omitempty"`
	LeftAt  string `json:"left_at,omitempty"`
}

func (b *statsBatch) storiesRoot() string {
	if b.stories != "" {
		return b.stories
	}
	return story.root()
}

func (b *statsBatch) countStories() (int, error) {
	root := b.storiesRoot()
	dirs, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	curs := map[string]*storyCursor{}
	ct, _ := b.cursor("story", &curs)
	st, err := openStatsTable(b.dbDir(), "stats_story")
	if err != nil {
		return 0, err
	}
	n := 0
	for _, d := range dirs {
		if !d.IsDir() || !storyCharacterOK.MatchString(d.Name()) {
			continue
		}
		ch := d.Name()
		c := curs[ch]
		if c == nil {
			c = &storyCursor{}
			curs[ch] = c
		}
		n += b.countStory(filepath.Join(root, ch), ch, c, st)
	}
	if err := st.save(); err != nil {
		return n, err
	}
	putStatsCursor(ct, "story", curs)
	storyFacts.load(st.rows)
	return n, nil
}

// countStory reads a character's days from its cursor on.
func (b *statsBatch) countStory(dir, ch string, c *storyCursor, st *statsTable) int {
	ents, _ := os.ReadDir(dir)
	type day struct{ date, file string }
	byDate := map[string]string{}
	for _, e := range ents {
		name := e.Name()
		date := strings.TrimSuffix(strings.TrimSuffix(name, ".gz"), ".jsonl")
		if date == name || len(date) != 10 || date < c.Date {
			continue
		}
		if _, ok := byDate[date]; !ok || strings.HasSuffix(name, ".jsonl") {
			byDate[date] = name
		}
	}
	var days []day
	for d, f := range byDate {
		days = append(days, day{d, f})
	}
	sort.Slice(days, func(i, j int) bool { return days[i].date < days[j].date })
	n := 0
	for _, d := range days {
		skip := 0
		if d.date == c.Date {
			skip = c.Lines
		}
		lines := 0
		readStoryLines(filepath.Join(dir, d.file), func(ev ws.StoryEvent) {
			lines++
			if lines <= skip {
				return
			}
			b.countEvent(ch, ev, c, st)
			n++
		})
		if lines >= skip {
			c.Date, c.Lines = d.date, lines
		}
	}
	return n
}

// readStoryLines reads a day's events, gzipped or not; a last line not
// ended yet (being written) is left for the next time.
func readStoryLines(path string, fn func(ws.StoryEvent)) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	var r io.Reader = f
	if strings.HasSuffix(path, ".gz") {
		gz, err := gzip.NewReader(f)
		if err != nil {
			return
		}
		defer gz.Close()
		r = gz
	}
	br := bufio.NewReaderSize(r, 64*1024)
	for {
		line, err := br.ReadBytes('\n')
		if err != nil {
			return // a line without its end: not yet
		}
		var ev ws.StoryEvent
		if json.Unmarshal(line, &ev) != nil {
			ev = ws.StoryEvent{} // counted as read, nothing in it
		}
		fn(ev)
	}
}

func (b *statsBatch) placeType(p *ws.StoryPlace) string {
	if p == nil || p.Kind != "want" {
		return ""
	}
	if p.Type != "" {
		return p.Type
	}
	if b.typeOf != nil && p.ID != "" {
		if t := b.typeOf(p.ID); t != "" {
			return t
		}
	}
	return "?"
}

func (b *statsBatch) countEvent(ch string, ev ws.StoryEvent, c *storyCursor, st *statsTable) {
	at, err := time.Parse(time.RFC3339, ev.At)
	if err != nil {
		return
	}
	at = at.Local()
	row := func(typ string) *statsCounts { return st.row(statsKey(ch, typ, dayPart(at), month(at))) }
	switch decisionKind(ev.Kind) {
	case ws.StoryKindWantArrive:
		typ := b.placeType(ev.To)
		if typ == "" {
			return
		}
		r := row(typ)
		r.add("arrive", 1)
		if c.LeftTyp != "" {
			if left, err := time.Parse(time.RFC3339, c.LeftAt); err == nil && at.Sub(left) <= statsNextWithin && at.Sub(left) >= 0 {
				st.row(statsKey(ch, c.LeftTyp, dayPart(left.Local()), month(left.Local()))).addBy("next", typ, 1)
			}
		}
		c.OnType, c.OnAt, c.LeftTyp, c.LeftAt = typ, ev.At, "", ""
	case ws.StoryKindWantLeave:
		typ := b.placeType(ev.From)
		if typ == "" {
			return
		}
		if c.OnType == typ {
			if on, err := time.Parse(time.RFC3339, c.OnAt); err == nil && at.After(on) && at.Sub(on) < 12*time.Hour {
				row(typ).add("seconds", int64(at.Sub(on)/time.Second))
			}
		}
		c.OnType, c.OnAt, c.LeftTyp, c.LeftAt = "", "", typ, ev.At
	case ws.StoryKindWantOpen, ws.StoryKindWantExpand, storyKindWantChange:
		if typ := b.placeType(ev.To); typ != "" {
			row(typ).add(strings.TrimPrefix(ev.Kind, "want."), 1)
		}
	case ws.StoryKindChatAsk:
		row("-").add("ask", 1)
	case ws.StoryKindActDone:
		typ := b.placeType(ev.To)
		if typ == "" {
			typ = "-"
		}
		r := row(typ)
		r.addBy("act", ev.Detail["action"], 1)
		r.addBy("capability", ev.Detail["capability"], 1)
	case ws.StoryKindTurnOutcome:
		typ := "-"
		if id := ev.Detail["shown"]; id != "" {
			typ = b.placeType(&ws.StoryPlace{Kind: "want", ID: strings.Split(id, ",")[0]})
		}
		row(typ).addBy("outcome", ev.Detail["outcome"], 1)
	case "robot.tool", "character.tool":
		typ := b.placeType(ev.To)
		if typ == "" {
			typ = "-"
		}
		row(typ).addBy("tool", ev.Detail["tool"], 1)
	case storyKindRobotDecide:
		typ := ev.Detail["want_type"]
		if typ == "" {
			typ = "-"
		}
		row(typ).addBy("decide", ev.Detail["event"]+":"+offerKind(ev.Detail["did"]), 1)
	case storyKindIrregular:
		typ := ev.Detail["want_type"]
		if typ == "" {
			typ = "-"
		}
		r := row(typ)
		for _, t := range strings.Split(ev.Detail["timings"], ",") {
			r.addBy("irregular", t, 1)
		}
		if ev.Detail["unattended"] == "true" {
			r.add("irregular_unattended", 1)
		} else {
			r.add("irregular_attended", 1)
		}
	case "notice.shown":
		typ := ev.Detail["want_type"]
		if typ == "" {
			typ = "-"
		}
		row(typ).addBy("shown", ev.Detail["where"], 1)
	case storyKindRobotPush:
		typ := ev.Detail["want_type"]
		if typ == "" {
			typ = "-"
		}
		r := row(typ)
		r.addBy("push", ev.Detail["push"], 1)
		r.addBy("push_reason", ev.Detail["reason"], 1)
	case storyKindRobotLabel:
		row("-").addBy("label", ev.Detail["by"], 1)
	case "suggest.take":
		if typ := b.placeType(ev.To); typ != "" {
			row(typ).addBy("suggest_take", ev.Detail["capability"], 1)
		}
	}
}

// ── C: the offers, by what made them ─────────────────────────────────────

func offerStatsKey(r offerRow, m string) string {
	return statsKey(r.SpeakerKind, r.Person, r.Kind, r.Type, r.Capability, r.Trigger, r.Part, m)
}

func (b *statsBatch) countOffers() (int, error) {
	st, err := openStatsTable(b.dbDir(), "stats_offers")
	if err != nil {
		return 0, err
	}
	now := b.now()
	var changed []offerRow
	var gone []string
	n := 0
	for _, r := range offerLog.rows() {
		at, err := time.Parse(time.RFC3339, r.At)
		if err != nil {
			gone = append(gone, r.ID)
			continue
		}
		if now.Sub(at) > offerLogKeep {
			gone = append(gone, r.ID)
			continue
		}
		if r.Held || r.NoTell { // not put before anyone
			continue
		}
		dirty := false
		if r.Outcome == "" && now.Sub(at) > offerNoAnswerAfter {
			r.Outcome, dirty = offerNone, true
		}
		key := offerStatsKey(r, month(at.Local()))
		row := (*statsCounts)(nil)
		if r.CountedAs == "" {
			row = st.row(key)
			row.add("made", 1)
			r.CountedAs, dirty = "made", true
			n++
		}
		if r.Outcome != "" && r.CountedAs != r.Outcome {
			if row == nil {
				row = st.row(key)
			}
			if r.CountedAs != "made" {
				row.add(r.CountedAs, -1)
			}
			row.add(r.Outcome, 1)
			r.CountedAs, dirty = r.Outcome, true
		}
		if dirty {
			changed = append(changed, r)
		}
	}
	if err := st.save(); err != nil {
		return n, err
	}
	offerLog.settle(changed, gone)
	offerRates.load(st.rows)
	return n, nil
}

// ── the clock ─────────────────────────────────────────────────────────────

var statsRunner *statsBatch

// startStats counts statsFirstWait after start, then every statsEvery.
func (s *Server) startStats() {
	statsRunner = &statsBatch{bonds: wantContexts, now: time.Now, typeOf: func(id string) string {
		if w := s.findWantByIDOrName(id); w != nil {
			return w.Metadata.Type
		}
		return ""
	}}
	// What was counted before, for the offers to read now.
	if st, err := openStatsTable(statsRunner.dbDir(), "stats_offers"); err == nil {
		offerRates.load(st.rows)
	}
	if st, err := openStatsTable(statsRunner.dbDir(), "stats_story"); err == nil {
		storyFacts.load(st.rows)
	}
	go func() {
		time.Sleep(statsFirstWait)
		for {
			statsRunner.run()
			time.Sleep(statsEvery)
		}
	}()
}
