package server

// character_watch.go — what a character looks after (want-spec's
// CharacterWatch, its document's spec.watch), asked: whether a capability of
// a want type has something worth telling now. What is worth telling, in what
// words, is the type's own (the capability's tell, in its YAML), read from
// the wants on the board as they stand and the answers they have kept;
// nothing here knows of any theme.
//
//	GET /api/v1/tells → {tells: [{want, capability, description, say}]},
//	                    what a trigger can name, of every want type

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	mywant "mywant/engine/core"

	ws "github.com/onelittlenightmusic/want-spec"
)

// watchSayWhen: what was seen longer ago than this is told with when it was.
const watchSayWhen = time.Hour

// watchUsual: now is in the part of the day person most comes to a want of
// the type in, and they came then least times at least (stats_facts.go).
var watchUsual = func(person, wantType string, least int, now time.Time) bool {
	part, n := storyFacts.usualPart(person, wantType)
	return part != "" && part == dayPart(now) && n >= int64(least)
}

// watchNowFor: a tell with no at (it is now) is worth telling this long.
const watchNowFor = 3 * time.Hour

// watchRead is a want as a watch reads it.
type watchRead struct {
	ID      string
	Person  string // whose it is read for (a tell's usual)
	Field   func(string) any
	Answers []mywant.ResultHistoryEntry
}

// watchReads finds the want of a type to read for a person: theirs, else
// nobody's — and of several, as the trigger picks it (pick, by type):
// ws.PickUsual the one they come to most at this part of the day (their
// commute of a morning among many routes: want_bonds' parts,
// watchUsualLeast visits at least); else the last.
func (s *Server) watchReads(person string, pick map[string]string) func(string) (watchRead, bool) {
	return func(wantType string) (watchRead, bool) {
		if s.globalBuilder == nil {
			return watchRead{}, false
		}
		var theirs, nobodys []*mywant.Want
		for _, w := range s.globalBuilder.GetWants() {
			labels := w.GetLabels()
			owner := labels[wantLabelOwnerCharacter]
			if w.Metadata.Type != wantType || labels[robotArchived] == "true" || (owner != "" && owner != person) {
				continue
			}
			if owner != "" {
				theirs = append(theirs, w)
			} else {
				nobodys = append(nobodys, w)
			}
		}
		of := theirs
		if len(of) == 0 {
			of = nobodys
		}
		var got *mywant.Want
		if len(of) > 0 {
			got = of[len(of)-1]
		}
		if pick[wantType] == ws.PickUsual {
			got = watchUsualWant(of, func(id string) int {
				return wantContexts.partVisits(id, person, dayPart(time.Now()))
			})
		}
		if got == nil {
			return watchRead{}, false
		}
		answers := got.ResultHistoryEntries()
		return watchRead{ID: got.Metadata.ID, Person: person, Answers: answers,
			Field: func(f string) any {
				if v, ok := got.GetCurrent(f); ok {
					return v
				}
				// When it last found its answer (found again counts): a tell's
				// checkedAt for a want that keeps no time of its own.
				if f == watchAnsweredAt && len(answers) > 0 {
					a := answers[len(answers)-1]
					if a.LastSeen.After(a.Timestamp) {
						return a.LastSeen.Format(time.RFC3339)
					}
					return a.Timestamp.Format(time.RFC3339)
				}
				return nil
			}}, true
	}
}

// watchAnsweredAt: the field a tell reads for when its want last answered.
const watchAnsweredAt = "answered_at"

// watchUsualLeast: visits at this part of the day that make a want the usual one.
const watchUsualLeast = 3

// watchUsualWant is the one of wants come to most now (visits), at least
// watchUsualLeast times; else the last of them.
func watchUsualWant(wants []*mywant.Want, visits func(id string) int) *mywant.Want {
	if len(wants) == 0 {
		return nil
	}
	got, most := wants[len(wants)-1], 0
	if len(wants) == 1 {
		return got
	}
	for _, w := range wants {
		if n := visits(w.Metadata.ID); n >= watchUsualLeast && n > most {
			got, most = w, n
		}
	}
	return got
}

// tellOf is the tell of a want type's capability.
func (s *Server) tellOf(wantType, capability string) (mywant.CapabilityTell, bool) {
	if s.wantTypeLoader == nil {
		return mywant.CapabilityTell{}, false
	}
	def := s.wantTypeLoader.GetDefinition(wantType)
	if def == nil {
		return mywant.CapabilityTell{}, false
	}
	for _, c := range def.Capabilities {
		if c.Name == capability && c.Tell != nil {
			return *c.Tell, c.Tell.Check() == nil
		}
	}
	return mywant.CapabilityTell{}, false
}

// listTells handles GET /api/v1/tells.
func (s *Server) listTells(w http.ResponseWriter, r *http.Request) {
	type tell struct {
		WantType    string `json:"wantType"`
		Capability  string `json:"capability"`
		Description string `json:"description"`
		Say         string `json:"say"`
	}
	out := []tell{}
	if s.wantTypeLoader != nil {
		for _, def := range s.wantTypeLoader.GetAll() {
			for _, c := range def.Capabilities {
				if c.Tell != nil {
					out = append(out, tell{def.Metadata.Name, c.Name, c.Description, c.Tell.Say})
				}
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].WantType+capSep+out[i].Capability < out[j].WantType+capSep+out[j].Capability
	})
	s.JSONResponse(w, http.StatusOK, map[string]any{"tells": out})
}

// watchWordFor is what a watch has to tell person now.
func (s *Server) watchWordFor(w mywant.CharacterWatch, person string, now time.Time) (themeWord, bool) {
	return watchWordBy(w, s.tellOf, func(pick map[string]string) func(string) (watchRead, bool) {
		return s.watchReads(person, pick)
	}, now)
}

// watchWord is the first of a watch's triggers that is worth telling now.
func watchWord(w mywant.CharacterWatch, tellOf func(wantType, capability string) (mywant.CapabilityTell, bool), read func(string) (watchRead, bool), now time.Time) (themeWord, bool) {
	return watchWordBy(w, tellOf, func(map[string]string) func(string) (watchRead, bool) { return read }, now)
}

// watchWordBy is watchWord with the wants read as each trigger picks them (its pick).
func watchWordBy(w mywant.CharacterWatch, tellOf func(wantType, capability string) (mywant.CapabilityTell, bool), readOf func(pick map[string]string) func(string) (watchRead, bool), now time.Time) (themeWord, bool) {
	for _, a := range w.Triggers {
		if !a.On() {
			continue
		}
		read := readOf(a.Pick)
		if t, ok := tellOf(a.WantType, a.Capability); ok {
			if word, ok := watchTell(a.WantType, a.Capability, t, read, now); ok {
				return watchWith(word, a.With, tellOf, read, now), true
			}
		}
	}
	return themeWord{}, false
}

// watchWith adds to word what of with holds now, each on a line of its own.
func watchWith(word themeWord, with []string, tellOf func(wantType, capability string) (mywant.CapabilityTell, bool), read func(string) (watchRead, bool), now time.Time) themeWord {
	for _, k := range with {
		wt, c, _ := strings.Cut(k, "#")
		t, ok := tellOf(wt, c)
		if !ok {
			continue
		}
		if more, ok := watchTell(wt, c, t, read, now); ok {
			word.Text += "\n" + more.Text
			word.Next += "\n" + more.Text
			// Two lines of one want (its train, its delay): one stop, both said there.
			if n := len(word.Stops); n > 0 && word.Stops[n-1].WantID == more.WantID {
				word.Stops[n-1].Text += "\n" + more.Text
				word.Stops[n-1].Items = append(word.Stops[n-1].Items, more.Items...)
			} else {
				word.Stops = append(word.Stops, themeStop{WantID: more.WantID, Text: more.Text, Items: more.Items})
			}
		}
		// Held but for being old: looked up again before it is told
		// (character_theme.go themeRefresh), so this morning's train is said.
		if id, stale := watchStale(wt, t, read, now); stale && !slices.Contains(word.Stale, id) {
			word.Stale = append(word.Stale, id)
		}
	}
	return word
}

// watchStale says whether a tell of wantType is held back only by its answer
// being old (its fresh), and of which want.
func watchStale(wantType string, t mywant.CapabilityTell, read func(string) (watchRead, bool), now time.Time) (string, bool) {
	if t.Fresh == "" || t.Each {
		return "", false
	}
	r, ok := read(wantType)
	if !ok {
		return "", false
	}
	return r.ID, now.Sub(watchTime(r.Field, t.CheckedAt)) > watchSpan(t.Fresh)
}

func watchTell(wantType, capability string, t mywant.CapabilityTell, read func(string) (watchRead, bool), now time.Time) (themeWord, bool) {
	r, ok := read(wantType)
	if !ok || (t.Unless != nil && watchStands(*t.Unless, read, now)) {
		return themeWord{}, false
	}
	if t.Usual != nil && !watchUsual(r.Person, wantType, t.Usual.Most(), now) {
		return themeWord{}, false
	}
	of, seen := []func(string) any{r.Field}, watchTime(r.Field, t.CheckedAt)
	// The answer it is told of: the first of the last answer found again and
	// again — whose trace what is told of it goes in.
	items, came, answer := watchItems(r.Answers, t.Items)
	if t.Each {
		of, seen = items, came
	}
	if t.Fresh != "" && now.Sub(seen) > watchSpan(t.Fresh) {
		return themeWord{}, false
	}
	like := func(func(string) any, time.Time) bool { return true }
	if t.Like != nil {
		like = watchHabit(*t.Like, read, now)
	}
	var best func(string) any
	var at time.Time
	for _, f := range of {
		// Told them already — by the want, the robot, another — or seen:
		// not told again (told_items.go).
		if key, _ := f(watchItemKey).(string); t.Each && key != "" && watchToldItem(r.ID, key) {
			continue
		}
		// No at: it is now, told while If holds.
		when := now
		if t.At != "" {
			when = watchTime(f, t.At)
			off := when.Sub(now)
			if off <= 0 || off < watchSpan(t.From) || (t.Within != "" && off > watchSpan(t.Within)) {
				continue
			}
		}
		if (t.If != "" && !ws.TellIfHolds(t.If, f)) || !like(f, when) {
			continue
		}
		if best == nil || when.Before(at) {
			best, at = f, when
		}
	}
	if best == nil {
		return themeWord{}, false
	}
	say := func(words string) string {
		return watchFill(words, func(f string) any {
			switch f {
			case "when":
				return watchWhen(at, now)
			case "day":
				return at.Format(time.DateOnly)
			case "at":
				return at.Format(time.RFC3339)
			case "asof":
				return watchAsOf(seen, now)
			}
			return best(f)
		})
	}
	once, later := t.Once, t.Later
	if once == "" {
		once = "{at}"
	}
	if later == "" {
		later = "あとで"
	}
	until := at.Add(-watchSpan(t.From))
	if t.At == "" { // now: worth telling for a while
		until = now.Add(watchNowFor)
	}
	word := themeWord{Kind: capability, Key: capability + " " + say(once), Text: say(t.Say), Next: say(t.Next),
		Yes: t.Open, Later: later, WantID: r.ID, Until: until,
		WantType: wantType, Answer: answer, Rule: tellRule(t), At: at}
	if key, _ := best(watchItemKey).(string); t.Each && key != "" {
		word.Items = []string{key}
	}
	if word.Next == "" {
		word.Next = word.Text
	}
	return word, true
}

// watchStands says whether what u speaks of stands already, or is not known.
func watchStands(u ws.TellUnless, read func(string) (watchRead, bool), now time.Time) bool {
	r, ok := read(u.WantType)
	if !ok {
		return u.Known != ""
	}
	if u.Known != "" && now.Sub(watchTime(r.Field, u.CheckedAt)) > watchSpan(u.Known) {
		return true
	}
	if u.If == "" && u.At == "" {
		return false
	}
	return (u.If == "" || ws.TellIfHolds(u.If, r.Field)) && (u.At == "" || watchTime(r.Field, u.At).After(now))
}

// watchHabit says whether something at a time is as the person usually does.
func watchHabit(h ws.TellHabit, read func(string) (watchRead, bool), now time.Time) func(func(string) any, time.Time) bool {
	var times []time.Time
	often, most := map[string]int{}, ""
	r, _ := read(h.WantType)
	for _, e := range r.Answers {
		m, ok := e.Result.(map[string]any)
		if !ok {
			continue
		}
		f := func(k string) any { return m[k] }
		at := watchTime(f, h.At)
		if at.IsZero() || at.After(now) {
			continue
		}
		if h.Same != "" {
			same := watchText(m[h.Same])
			if same == "" {
				continue
			}
			if often[same]++; most == "" || often[same] > often[most] {
				most = same
			}
		}
		times = append(times, at)
	}
	weekend := func(t time.Time) bool { return t.Weekday() == time.Saturday || t.Weekday() == time.Sunday }
	hour := func(t time.Time) time.Duration {
		return time.Duration(t.Hour())*time.Hour + time.Duration(t.Minute())*time.Minute
	}
	return func(f func(string) any, at time.Time) bool {
		if h.Same != "" && (most == "" || watchText(f(h.Same)) != most) {
			return false
		}
		for _, t := range times {
			if (!h.DayKind || weekend(t) == weekend(at)) && (h.Hour == "" || (hour(t)-hour(at)).Abs() <= watchSpan(h.Hour)) {
				return true
			}
		}
		return false
	}
}

// watchItems is the items of the last answer, when it came and its id: an
// answer read back at a restart is kept again, so the first of the same in a
// row.
func watchItems(entries []mywant.ResultHistoryEntry, field string) (items []func(string) any, at time.Time, id string) {
	listOf := func(e mywant.ResultHistoryEntry) any {
		if field != "" {
			return e.Fields[field]
		}
		return e.Result
	}
	last := ""
	for i := len(entries) - 1; i >= 0; i-- {
		e := entries[i]
		if e.Status == "failed" {
			continue
		}
		b, _ := json.Marshal(listOf(e))
		if last != "" && string(b) != last {
			break
		}
		if last == "" {
			last = string(b)
			list, _ := listOf(e).([]any)
			for _, v := range list {
				if m, ok := v.(map[string]any); ok {
					key := mywant.ItemKey(v)
					items = append(items, func(k string) any {
						if k == watchItemKey {
							return key
						}
						return m[k]
					})
				}
			}
		}
		at, id = e.Timestamp, e.ID
	}
	return items, at, id
}

// tellRule is a tell's conditions in a line, as its YAML names them: what a
// trace says it was told by.
func tellRule(t mywant.CapabilityTell) string {
	var p []string
	add := func(k, v string) {
		if v != "" {
			p = append(p, k+"="+v)
		}
	}
	if t.Each {
		p = append(p, "each")
	}
	add("at", t.At)
	add("from", t.From)
	add("within", t.Within)
	add("if", t.If)
	add("checkedAt", t.CheckedAt)
	add("fresh", t.Fresh)
	if h := t.Like; h != nil {
		var q []string
		for _, kv := range [][2]string{{"at", h.At}, {"same", h.Same}, {"hour", h.Hour}} {
			if kv[1] != "" {
				q = append(q, kv[0]+"="+kv[1])
			}
		}
		if h.DayKind {
			q = append(q, "dayKind")
		}
		p = append(p, "like="+h.WantType+"("+strings.Join(q, " ")+")")
	}
	if u := t.Unless; u != nil {
		var q []string
		for _, kv := range [][2]string{{"if", u.If}, {"at", u.At}, {"checkedAt", u.CheckedAt}, {"known", u.Known}} {
			if kv[1] != "" {
				q = append(q, kv[0]+"="+kv[1])
			}
		}
		p = append(p, "unless="+u.WantType+"("+strings.Join(q, " ")+")")
	}
	return strings.Join(p, " ")
}

var watchField = regexp.MustCompile(`\{([^{}]+)\}`)

func watchFill(words string, field func(string) any) string {
	return watchField.ReplaceAllStringFunc(words, func(m string) string { return watchText(field(m[1 : len(m)-1])) })
}

func watchText(v any) string {
	if v == nil {
		return ""
	}
	return fmt.Sprint(v)
}

// watchTime reads a time off a field, or off fields in braces; the zero time
// when there is none.
func watchTime(field func(string) any, at string) time.Time {
	if at == "" {
		return time.Time{}
	}
	if !strings.Contains(at, "{") {
		at = "{" + at + "}"
	}
	v := strings.ReplaceAll(strings.TrimSpace(watchFill(at, field)), "/", "-")
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return t.In(time.Local)
	}
	// Minutes and a zone, no seconds (ESPN's "2027-01-03T21:25Z").
	if t, err := time.Parse("2006-01-02T15:04Z07:00", v); err == nil {
		return t.In(time.Local)
	}
	for _, layout := range []string{"2006-01-02 15:04", "2006-01-02 15:04:05", "2006-01-02T15:04:05", "2006-01-02T15:04"} {
		if t, err := time.ParseInLocation(layout, v, time.Local); err == nil {
			return t
		}
	}
	return time.Time{}
}

// watchSpan is a length of time already checked (CapabilityTell.Check).
func watchSpan(v string) time.Duration {
	d, _ := time.ParseDuration(v)
	return d
}

// watchDays is how many calendar days apart two times are.
func watchDays(from, to time.Time) int {
	day := func(t time.Time) time.Time { return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC) }
	return int(day(to).Sub(day(from)).Hours() / 24)
}

func watchWhen(at, now time.Time) string {
	day := at.Format("1/2")
	switch watchDays(now, at) {
	case 0:
		day = "今日"
	case 1:
		day = "明日"
	}
	return day + at.Format("15:04")
}

func watchAsOf(seen, now time.Time) string {
	if seen.IsZero() || now.Sub(seen) < watchSayWhen {
		return ""
	}
	day := ""
	if watchDays(seen, now) > 0 {
		day = seen.Format("1/2 ")
	}
	return "（" + day + seen.Format("15:04") + "の時点）"
}

// watchItemKey: an item's key (core ItemKey), as a field of the item read.
const watchItemKey = "\x00key"

// watchToldItem: want's item has been told the person (its event row read,
// told_items.go).
var watchToldItem = func(wantID, key string) bool { return noticeStore().eventRead(wantID, key) }
