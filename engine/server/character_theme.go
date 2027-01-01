package server

// character_theme.go — a character in charge of a theme: it puts together what
// several wants know and, when that comes to something worth telling a person
// on the board, walks up to them and says it. Nothing worth telling: it stays
// where it is.
//
// In charge of what: its document's spec.watch — its triggers, each
// a capability, on or off. Worth telling is those capabilities' to say (a want type's
// tell, character_watch.go) — no model — from the wants' state and their kept
// answers as they stand; no want is run for it.
//
// Looked at every themeTick, for every person who has stood on the board, the
// app open or not: it goes to where they stand. The same thing is told once
// (its key), so many things a day at most, between its hours only. It
// goes round the tiles, not over them: a tile stepped on answers (a button is
// pressed).
//
// Its words carry hearingCells. Coming within that of somebody who is not
// at the board, it is a notice (a device's notification); beside them, it is a
// visit, kept with the way it came, until their board has shown it — played
// back there, then said — and they have answered. Then it goes back to where
// it stood. The notice swept away: read, so it goes back unsaid.
//
// theme-trial: "true" — days are drawn, half of them quiet: what would have
// been told is kept as held, not told, so that the days can be compared.
//
//	GET  /api/v1/characters/{id}/theme[?for=<person>] → {theme, for, triggers, tell?, hold?}
//	GET  /api/v1/visits?for=<person>                  → {visits: [themeVisit]}
//	POST /api/v1/visits/{id} {"how": "shown" | "yes" | "later"}
//
// Kept in ~/.mywant: theme-visits.json, those not answered yet;
// theme-tells.jsonl, what kind, when, to whom, what became of it — not the words.

import (
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"log"
	"math"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	mywant "mywant/engine/core"

	"github.com/gorilla/mux"
	ws "github.com/onelittlenightmusic/want-spec"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

const (
	labelTheme      = "theme"
	labelThemeTrial = "theme-trial"

	themeTick = 30 * time.Second
	// themeShownStay: shown and not answered, it goes back after this.
	themeShownStay = time.Minute
	// themeUnseenAfter: come to somebody taken to be at the board and shown on
	// no page in this long, they had just left it: the notice goes after all.
	themeUnseenAfter = time.Minute
	// themeHere: somebody who did something this lately is at the board.
	themeHere = 2 * time.Minute
	// themeFar: further than this, it starts from themeNearStart cells off.
	themeFar       = 40
	themeNearStart = 8
	// themeMaxSteps: a walk after somebody who keeps moving is given up here.
	themeMaxSteps = 120
)

// themeWord is something worth telling: key names the thing itself, the same
// however it is worded.
type themeWord struct {
	Key  string `json:"key"`
	Kind string `json:"kind"`
	Text string `json:"text"`
	// Next is what is said instead to who has read Text in the notice.
	Next string `json:"next"`
	// Yes is what they may do about it: the want WantID gone to.
	Yes    string `json:"yes,omitempty"`
	Later  string `json:"later"`
	WantID string `json:"wantId,omitempty"`
	// Takes: a yes is done by the character (its trigger's yes actions,
	// ride_flow.go) — the board does not go to WantID itself, or the person
	// is already there before being asked to get on.
	Takes bool `json:"takes,omitempty"`
	// Until: not worth telling after this.
	Until time.Time `json:"until"`
	// Items: the answer items it tells of — read when it reaches them
	// (told_items.go).
	Items []string `json:"items,omitempty"`
	// Stops: what of its trigger's with was told too, each from its own want
	// — where a tour takes them (ride_flow.go), in order.
	Stops []themeStop `json:"stops,omitempty"`
	// Stale: wants of its with-lines held back only by an old answer — run
	// again before it is told (themeRefresh). Not kept.
	Stale []string `json:"-"`
	// What it was told by: the want type, the answer (its result history
	// entry, whose trace it is told in), the tell's conditions (tellRule),
	// and when the thing told of is.
	WantType string    `json:"wantType,omitempty"`
	Answer   string    `json:"answer,omitempty"`
	Rule     string    `json:"rule,omitempty"`
	At       time.Time `json:"at,omitzero"`
}

// themeStop is one want a tour stops at, and what is said there.
type themeStop struct {
	WantID string   `json:"wantId"`
	Text   string   `json:"text"`
	Items  []string `json:"items,omitempty"`
}

// themeVisit is a character come to tell a person something.
type themeVisit struct {
	ID        string    `json:"id"`
	Character string    `json:"character"`
	Person    string    `json:"person"`
	Word      themeWord `json:"word"`
	// Path: the cells it came by, where it stood first.
	Path [][2]int  `json:"path"`
	At   time.Time `json:"at"`
	// Here: they were at the board and saw it come.
	Here bool `json:"here,omitempty"`
	// Notice is its notice's id; Read, that they opened it.
	Notice string    `json:"notice,omitempty"`
	Read   bool      `json:"read,omitempty"`
	Shown  time.Time `json:"shown,omitzero"`
	// Trace: the trace it is told in (traceparent, character_theme_trace.go).
	Trace string `json:"trace,omitempty"`
}

const themeVisitEvent = "theme_visit"

// themeTold is one thing told — or held, on a quiet day of the trial.
type themeTold struct {
	At        string `json:"at"`
	Character string `json:"character"`
	Person    string `json:"person"`
	Kind      string `json:"kind"`
	Key       string `json:"key"`
	Held      bool   `json:"held,omitempty"`
	// How: what became of one told before (shown, yes, later, dismissed,
	// ignored, expired).
	How string `json:"how,omitempty"`
}

func themeTellsFile() string { return initiativeHomeFile("theme-tells.jsonl") }

// Why a thing worth telling is not told now.
const (
	themeHoldTold  = "told"  // told (or held) already
	themeHoldDay   = "day"   // enough for one day
	themeHoldTrial = "trial" // a quiet day of the trial
)

// themeHold is why w is not told to person now, "" when it is.
func themeHold(kept []themeTold, character, person string, w themeWord, trial bool, most int, now time.Time) string {
	today := now.Format(time.DateOnly)
	n := 0
	for _, k := range kept {
		if k.Character != character || k.Person != person || k.How != "" {
			continue
		}
		if k.Key == w.Key {
			return themeHoldTold
		}
		if at, err := time.Parse(time.RFC3339, k.At); err == nil && !k.Held && at.In(now.Location()).Format(time.DateOnly) == today {
			n++
		}
	}
	if n >= most {
		return themeHoldDay
	}
	if trial && themeQuietDay(character, today) {
		return themeHoldTrial
	}
	return ""
}

// themeQuietDay draws a day: the same all day, and after a restart.
func themeQuietDay(character, day string) bool {
	h := fnv.New32a()
	_, _ = h.Write([]byte(character + " " + day))
	// The low bit of FNV follows the last byte's; one from the middle does not.
	return h.Sum32()>>13&1 == 1
}

// themeListener is a person on the board: not a robot, a mind or a character
// in charge of a theme itself.
func themeListener(id string) bool {
	c, ok := mywant.GetCharacter(id)
	return ok && id != robotCharacterID && !mywant.IsRobotCharacter(*c) &&
		characterSpeaker(*c) == "" && c.Watch == nil && c.Labels[labelTheme] == ""
}

// themes is who is on their way, and who has come.
var themes struct {
	sync.Mutex
	loaded bool
	here   map[string]time.Time   // by person: last did something
	away   map[string]bool        // by character: walking
	visits map[string]*themeVisit // by character
}

func themeVisitsFile() string { return initiativeHomeFile("theme-visits.json") }

// lockThemes locks themes, its visits read from where they are kept.
func lockThemes() {
	themes.Lock()
	if themes.loaded {
		return
	}
	themes.loaded = true
	themes.here, themes.away, themes.visits = map[string]time.Time{}, map[string]bool{}, map[string]*themeVisit{}
	if b, err := os.ReadFile(themeVisitsFile()); err == nil {
		if err := json.Unmarshal(b, &themes.visits); err != nil || themes.visits == nil {
			log.Printf("[theme] visits not read: %v", err)
			themes.visits = map[string]*themeVisit{}
		}
	}
}

// keepVisits writes the visits (themes held).
func keepVisits() {
	b, err := json.Marshal(themes.visits)
	if err == nil {
		tmp := themeVisitsFile() + ".tmp"
		if err = os.WriteFile(tmp, b, 0o600); err == nil {
			err = os.Rename(tmp, themeVisitsFile())
		}
	}
	if err != nil {
		log.Printf("[theme] visits not kept: %v", err)
	}
}

// themeHereNow: a person did something on the board (story.go).
func themeHereNow(person string) {
	lockThemes()
	defer themes.Unlock()
	themes.here[person] = time.Now()
}

func themeAwake(w mywant.CharacterWatch, now time.Time) bool {
	from, to := w.Between()
	return now.Hour() >= from && now.Hour() < to
}

// watchThemes looks, every themeTick, for what is worth telling.
func (s *Server) watchThemes() {
	t := time.NewTicker(themeTick)
	defer t.Stop()
	for range t.C {
		now := time.Now()
		s.bedAlarms(now) // a bed's alarm rung, who got up (bed_alarm.go)
		s.themesStep(now)
	}
}

// unseen: v came with no notice, to somebody who was not there to see it.
func (v *themeVisit) unseen(now time.Time) bool {
	return v != nil && v.Here && v.Notice == "" && v.Shown.IsZero() && now.Sub(v.At) > themeUnseenAfter
}

func (s *Server) themesStep(now time.Time) {
	if s.globalBuilder == nil {
		return
	}
	for _, c := range mywant.ListCharacters() {
		if c.Watch == nil {
			continue
		}
		lockThemes()
		v, away := themes.visits[c.ID], themes.away[c.ID]
		how := ""
		if v != nil {
			switch {
			case now.After(v.Word.Until):
				how = "expired"
			case !v.Shown.IsZero() && now.Sub(v.Shown) > themeShownStay:
				how = "ignored"
			}
		}
		id := ""
		if v != nil {
			id = v.ID
		}
		if how == "" && v.unseen(now) && !s.asleep() {
			v.Here = false
			v.Notice = s.tellThemeNotice(c, v.Word, v.Trace)
			keepVisits()
		}
		themes.Unlock()
		if how != "" {
			s.themeLeave(id, how)
		}
		if id != "" || away {
			continue
		}
		s.themeSettle(c.ID, c.Watch.Beside)
		if !themeAwake(*c.Watch, now) || s.asleep() {
			continue
		}
		for _, p := range mywant.ListCharacters() {
			if p.ID == c.ID || !themeListener(p.ID) {
				continue
			}
			w, ok := s.watchWordFor(*c.Watch, p.ID, now)
			if ok && s.themeRefresh(w, now) {
				continue // what it tells with is being looked up again: told once it is in
			}
			if ok && holdOffer(p.ID, "visit", c.ID, w.Text, w.WantID) {
				continue // being taken somewhere: told afterwards (ride_flow.go)
			}
			if ok && s.themeTell(c, p.ID, w, now) {
				break
			}
		}
	}
}

// themeRefreshWait: how long a tell waits for what it tells with to be
// looked up again; then it is told without it.
const themeRefreshWait = 90 * time.Second

var themeRefreshing = struct {
	sync.Mutex
	at map[string]time.Time // a tell's key → when its with-lines were run again
}{at: map[string]time.Time{}}

// themeRefresh runs again the wants w tells with whose answers are too old
// (w.Stale: this morning's train, not yesterday's) and says to wait — once a
// tell, themeRefreshWait at most; their answers in, it is told with them.
func (s *Server) themeRefresh(w themeWord, now time.Time) bool {
	if len(w.Stale) == 0 {
		return false
	}
	themeRefreshing.Lock()
	defer themeRefreshing.Unlock()
	for k, at := range themeRefreshing.at {
		if now.Sub(at) > 24*time.Hour {
			delete(themeRefreshing.at, k)
		}
	}
	at, asked := themeRefreshing.at[w.Key]
	if asked {
		return now.Sub(at) < themeRefreshWait
	}
	themeRefreshing.at[w.Key] = now
	for _, id := range w.Stale {
		if err := s.backend("POST", "/api/v1/wants/"+id+"/restart", nil, nil); err != nil {
			log.Printf("[theme] run again %s: %v", id, err)
			continue
		}
		log.Printf("[theme] %s: run again before telling %q", id, w.Kind)
	}
	return true
}

// themeSettle puts one that has never stood anywhere beside a want of a type.
func (s *Server) themeSettle(c, beside string) {
	if _, _, ok := s.characterCell(c); ok {
		return
	}
	for _, w := range s.globalBuilder.GetWants() {
		if w.Metadata.Type != beside {
			continue
		}
		if x, y, ok := wantCell(w); ok {
			if x, y, ok = spiralFreeCell(x, y, 1, s.themeFree(c)); ok {
				s.placeCharacter(c, float64(x), float64(y))
			}
			return
		}
	}
}

// themeTell has c go and tell person w, unless it is held: whether it set off.
func (s *Server) themeTell(c mywant.Character, person string, w themeWord, now time.Time) bool {
	rec := themeTold{At: now.Format(time.RFC3339), Character: c.ID, Person: person, Kind: w.Kind, Key: w.Key}
	switch themeHold(themeKept(), c.ID, person, w, c.Labels[labelThemeTrial] == "true", c.Watch.Most(), now) {
	case "":
	case themeHoldTrial:
		rec.Held = true
		_ = keepThemeTold(rec)
		_, sp := themeSpan(c, person, w, themeHoldTrial)
		sp.End()
		return false
	default:
		return false
	}
	return s.themeSetOff(c, person, w, rec) == ""
}

// themeSetOff has c go and tell person w now, held or not: "" when it set
// off, else why not.
func (s *Server) themeSetOff(c mywant.Character, person string, w themeWord, rec themeTold) string {
	if _, ok := s.personSpot(person); !ok {
		return "the person is not on the board"
	}
	lockThemes()
	defer themes.Unlock()
	if themes.away[c.ID] || themes.visits[c.ID] != nil {
		return "already on its way or there"
	}
	themes.away[c.ID] = true
	ctx, sp := themeSpan(c, person, w, "")
	go s.themeGo(ctx, sp, c, person, w, rec)
	return ""
}

// tellCharacterThemeNow: POST /characters/{id}/theme[?for=person] — the
// character goes and tells now what its triggers would tell, though it was
// told today or held: for trying a character out (mywant characters trigger
// fire). Still nothing when no trigger holds of the wants now.
func (s *Server) tellCharacterThemeNow(w http.ResponseWriter, r *http.Request) {
	c, ok := mywant.GetCharacter(mux.Vars(r)["id"])
	if !ok {
		s.JSONError(w, r, http.StatusNotFound, "Character not found", mux.Vars(r)["id"])
		return
	}
	if c.Watch == nil {
		s.JSONError(w, r, http.StatusNotFound, "Looks after nothing (its spec.watch)", c.Name)
		return
	}
	person := strings.TrimSpace(r.URL.Query().Get("for"))
	if person == "" {
		person = newestCursorCharacter()
	}
	now := time.Now()
	word, ok := s.watchWordFor(*c.Watch, person, now)
	if !ok {
		s.JSONError(w, r, http.StatusConflict, "None of its triggers holds now", c.Name)
		return
	}
	rec := themeTold{At: now.Format(time.RFC3339), Character: c.ID, Person: person, Kind: word.Kind, Key: word.Key}
	if why := s.themeSetOff(*c, person, word, rec); why != "" {
		s.JSONError(w, r, http.StatusConflict, why, c.Name)
		return
	}
	s.JSONResponse(w, http.StatusAccepted, map[string]any{"character": c.ID, "for": person, "tell": word})
}

// themeKept is every tell kept, and what became of each — from the offers'
// log (offer_log.go, trigger theme), a row a tell.
func themeKept() []themeTold {
	takeInThemeTells()
	var kept []themeTold
	for _, r := range offerLog.rows() {
		if r.Trigger != themeTrigger {
			continue
		}
		k := themeTold{At: r.At, Character: r.Speaker, Person: r.Person, Kind: r.Kind, Key: r.Key, Held: r.Held}
		if !r.NoTell {
			kept = append(kept, k)
		}
		if r.How != "" {
			k.How, k.Held = r.How, false
			if r.AnsweredAt != "" {
				k.At = r.AnsweredAt
			}
			kept = append(kept, k)
		}
	}
	return kept
}

const themeTrigger = "theme"

// themeTellID is the row of a tell: one a character, person and key.
func themeTellID(character, person, key string) string {
	h := fnv.New64a()
	_, _ = h.Write([]byte(character + "\x00" + person + "\x00" + key))
	return fmt.Sprintf("th-%016x", h.Sum64())
}

// themeHowOutcome is what an answer to a tell is as an offer's.
var themeHowOutcome = map[string]string{"yes": offerAccepted, "dismissed": offerDeclined}

// keepThemeTold keeps a tell (How "") or what became of it on its row.
func keepThemeTold(k themeTold) error {
	takeInThemeTells()
	return keepThemeToldNow(k)
}

// keepThemeToldNow keeps it, the file of before not looked for: what the
// take-in itself keeps with (in its sync.Once — asking it again waits for
// itself, for ever).
func keepThemeToldNow(k themeTold) error {
	if _, err := offerLog.tableErr(); err != nil {
		return err
	}
	at, err := time.Parse(time.RFC3339, k.At)
	if err != nil {
		at = time.Now()
	}
	offerLog.edit(themeTellID(k.Character, k.Person, k.Key), func(r *offerRow, ok bool) {
		if !ok || (k.How == "" && r.NoTell) {
			r.At, r.Part = at.Format(time.RFC3339), dayPart(at)
			r.Speaker, r.SpeakerKind, r.Person = k.Character, "character", k.Person
			r.Trigger, r.Kind, r.Key = themeTrigger, k.Kind, k.Key
			r.NoTell = k.How != ""
		}
		if k.How == "" {
			r.Held = k.Held
			return
		}
		if k.How == "shown" && r.How != "" {
			return // answered already
		}
		r.How, r.AnsweredAt = k.How, at.Format(time.RFC3339)
		if o, ok := themeHowOutcome[k.How]; ok && (r.Outcome == "" || r.Outcome == offerNone) {
			r.Outcome = o
		}
	})
	return nil
}

var themeTellsTaken sync.Once

// takeInThemeTells puts theme-tells.jsonl, of before, into the offers' log,
// once, and renames it .imported.
func takeInThemeTells() {
	themeTellsTaken.Do(func() {
		file := themeTellsFile()
		if _, err := os.Stat(file); err != nil {
			return
		}
		var all []themeTold
		readJSONLines(file, func(k themeTold) { all = append(all, k) })
		for _, k := range all {
			_ = keepThemeToldNow(k)
		}
		_ = os.Rename(file, file+".imported")
	})
}

// themeGo walks c up to person, its notice sent once its words carry to them,
// and leaves it there as a visit. Not got to, nothing is told: it is tried
// again. sp: its theme.tell, ended here, how it came out on it.
func (s *Server) themeGo(ctx context.Context, sp trace.Span, c mywant.Character, person string, w themeWord, rec themeTold) {
	outcome := "not reached"
	defer func() {
		sp.SetAttributes(attribute.String("theme.outcome", outcome))
		sp.End()
		lockThemes()
		delete(themes.away, c.ID)
		themes.Unlock()
	}()
	tp := mywant.Traceparent(ctx)
	w.Takes = len(actionsFor(&themeVisit{Character: c.ID, Word: w}, "yes")) > 0
	v := &themeVisit{ID: "visit-" + time.Now().UTC().Format("20060102T150405.000000000"), Character: c.ID, Person: person, Word: w, Trace: tp}
	told := false
	tell := func() bool {
		if told {
			return true
		}
		// Kept before it is told: not kept, it would be told again and again.
		if err := keepThemeTold(rec); err != nil {
			log.Printf("[theme] %s: not told, could not keep it: %v", c.ID, err)
			return false
		}
		told = true
		lockThemes()
		v.Here = time.Since(themes.here[person]) < themeHere
		themes.Unlock()
		if !v.Here {
			v.Notice = s.tellThemeNotice(c, w, tp)
		}
		return true
	}
	from, ok := s.themeStart(c.ID, person)
	if !ok {
		outcome = "no start"
		return
	}
	v.Path = [][2]int{{from.x, from.y}}
	_, walk := mywant.Span(ctx, "theme.walk", mywant.Ref{Kind: mywant.ActorCharacter, ID: c.ID}, mywant.Ref{Kind: mywant.ActorCharacter, ID: person})
	arrived := s.themeWalk(c.ID, func() (themeSpot, bool) { return s.personSpot(person) }, 1, func(at themeSpot) bool {
		v.Path = append(v.Path, [2]int{at.x, at.y})
		// Within hearing of them: the neighborhood's come (neighborhood.go).
		_, ok := s.personSpot(person)
		return !ok || !nearNow(c.ID, person) || tell()
	})
	walk.SetAttributes(attribute.Int("walk.steps", len(v.Path)-1), attribute.Bool("walk.arrived", arrived))
	walk.End()
	if !told && (!arrived || !tell()) {
		return
	}
	outcome = "told"
	if !v.Here {
		outcome = "noticed"
	}
	v.At = time.Now()
	lockThemes()
	themes.visits[c.ID] = v
	keepVisits()
	themes.Unlock()
	s.appendToCharacterChatIn(c.ID, w.Text, tp)
	themeEvent(tp, "theme.visit", c.ID, person, attribute.String("visit.id", v.ID), attribute.Bool("visit.here", v.Here),
		attribute.String("visit.notice", v.Notice))
	broadcastSSE(themeVisitEvent, map[string]string{"person": person, "id": v.ID})
	log.Printf("[theme] %s came to %s: %s (here %v)", c.ID, person, w.Kind, v.Here)
}

// tellThemeNotice sends w as c's notice. It names no want: pressed, the app
// opens where they stand, c beside them. Born in the trace traceparent names.
func (s *Server) tellThemeNotice(c mywant.Character, w themeWord, traceparent string) string {
	id := "notif-" + time.Now().UTC().Format("20060102T150405.000000000")
	labels := map[string]string{"reason": "theme", "timing": w.Kind, "character": c.ID}
	if w.WantID != "" && len(w.Items) > 0 {
		// Read once it reaches them (told_items.go).
		labels[itemsOfLabel], labels[itemsLabel] = w.WantID, encodeItems(w.Items)
	}
	// Kept, and handed on from there: c's slot rewritten (notice_slots.go).
	noteNotice(noticeRecord{ID: id, Character: c.ID, Text: w.Text, Moment: w.Kind, Timings: []string{w.Kind}, Labels: labels, Trace: traceparent})
	return id
}

// themeNoticeRead: a notice read on a device — opened, its visit goes on from
// there; swept away, it is over.
func (s *Server) themeNoticeRead(notice, how string) {
	lockThemes()
	id := ""
	for _, v := range themes.visits {
		if notice != "" && v.Notice == notice {
			if how == "dismissed" {
				id = v.ID
			} else if !v.Read {
				v.Read = true
				keepVisits()
			}
		}
	}
	themes.Unlock()
	if id != "" {
		s.themeLeave(id, how)
	}
}

// themeLeave ends a visit, how it ended kept, and c goes back to where it
// stood; false when there is no such visit.
func (s *Server) themeLeave(id, how string) bool {
	lockThemes()
	var v *themeVisit
	for c, x := range themes.visits {
		if x.ID == id {
			v = x
			delete(themes.visits, c)
			themes.away[c] = true
			keepVisits()
		}
	}
	themes.Unlock()
	if v == nil {
		return false
	}
	_ = keepThemeTold(themeTold{At: time.Now().Format(time.RFC3339), Character: v.Character,
		Person: v.Person, Kind: v.Word.Kind, Key: v.Word.Key, How: how})
	themeToldItems(v, how)
	from, to := visitBy(v, how)
	themeEvent(v.Trace, "visit."+how, from, to, attribute.String("visit.id", v.ID))
	if v.Notice != "" {
		noticesRead("", []string{v.Notice})
	}
	broadcastSSE(themeVisitEvent, map[string]string{"person": v.Person, "id": v.ID})
	// What its trigger does on this answer (ride_flow.go): it goes back
	// once that is done.
	if s.startRide(v, how) {
		return true
	}
	go func() {
		defer func() {
			lockThemes()
			delete(themes.away, v.Character)
			themes.Unlock()
		}()
		if len(v.Path) > 0 {
			home := themeSpot{v.Path[0][0], v.Path[0][1]}
			s.themeWalk(v.Character, func() (themeSpot, bool) { return home, true }, 0, nil)
		}
	}()
	return true
}

// listThemeVisits handles GET /api/v1/visits?for=<person>.
func (s *Server) listThemeVisits(w http.ResponseWriter, r *http.Request) {
	person := r.URL.Query().Get("for")
	out := []themeVisit{}
	lockThemes()
	for _, v := range themes.visits {
		if v.Person == person {
			out = append(out, *v)
		}
	}
	themes.Unlock()
	s.JSONResponse(w, http.StatusOK, map[string]any{"visits": out})
}

// answerThemeVisit handles POST /api/v1/visits/{id} {"how"}.
func (s *Server) answerThemeVisit(w http.ResponseWriter, r *http.Request) {
	id := mux.Vars(r)["id"]
	var body struct {
		How string `json:"how"`
	}
	if !s.decodeBody(w, r, &body) {
		return
	}
	ok := false
	switch body.How {
	case "shown":
		var shown *themeVisit
		lockThemes()
		for _, v := range themes.visits {
			if v.ID != id {
				continue
			}
			ok = true
			if v.Shown.IsZero() {
				v.Shown = time.Now()
				keepVisits()
				_ = keepThemeTold(themeTold{At: v.Shown.Format(time.RFC3339), Character: v.Character,
					Person: v.Person, Kind: v.Word.Kind, Key: v.Word.Key, How: "shown"})
				themeToldItems(v, "shown")
				c := *v
				shown = &c
			}
		}
		themes.Unlock()
		if shown != nil {
			themeEvent(shown.Trace, "visit.shown", shown.Person, shown.Character, attribute.String("visit.id", shown.ID))
		}
	case "yes", "later":
		ok = s.themeLeave(id, body.How)
	default:
		s.JSONError(w, r, http.StatusBadRequest, "how is shown, yes or later", body.How)
		return
	}
	if !ok {
		s.JSONError(w, r, http.StatusNotFound, "No such visit", id)
		return
	}
	s.JSONResponse(w, http.StatusOK, map[string]any{"ok": true})
}

type themeSpot struct{ x, y int }

func (a themeSpot) from(b themeSpot) int { return max(absInt(a.x-b.x), absInt(a.y-b.y)) }

// themeCell is where a character in charge of a theme stands: where it was
// put, else where its mouth is.
func (s *Server) themeCell(c string) (themeSpot, bool) {
	if x, y, ok := s.characterCell(c); ok {
		return themeSpot{int(math.Round(x)), int(math.Round(y))}, true
	}
	if m := s.findWantByIDOrName(characterChatWantName(c)); m != nil {
		if x, y, ok := wantCell(m); ok {
			return themeSpot{x, y}, true
		}
	}
	return themeSpot{}, false
}

// personSpot is where a person stands on the board, the app open or not.
func (s *Server) personSpot(id string) (themeSpot, bool) {
	cursorsMu.RLock()
	e, ok := lastCursorPos[id]
	cursorsMu.RUnlock()
	if ok {
		return themeSpot{int(math.Round(e.X)), int(math.Round(e.Y))}, true
	}
	if x, y, ok := s.characterCell(id); ok {
		return themeSpot{int(math.Round(x)), int(math.Round(y))}, true
	}
	return themeSpot{}, false
}

// themeStart is where c sets off for person from: where it stands, or — too
// far to walk — somewhere nearer.
func (s *Server) themeStart(c, person string) (themeSpot, bool) {
	to, ok := s.personSpot(person)
	if !ok {
		return to, false
	}
	at, ok := s.themeCell(c)
	if ok && at.from(to) <= themeFar {
		return at, true
	}
	x, y, found := spiralFreeCell(to.x, to.y, themeNearStart, s.themeFree(c))
	if found {
		s.placeCharacter(c, float64(x), float64(y))
	}
	return themeSpot{x, y}, found
}

// themeFree says whether a cell has no tile on it.
func (s *Server) themeFree(c string) func(x, y int) bool {
	self := s.findWantByIDOrName(characterChatWantName(c))
	if self == nil {
		self = &mywant.Want{}
	}
	var tiles []*mywant.Want
	for _, w := range s.globalBuilder.GetWants() {
		// A character is not in the way: it is walked past.
		if !characterWantTypes[w.Metadata.Type] {
			tiles = append(tiles, w)
		}
	}
	_, free := canvasOccupancy(self, tiles, nil)
	return free
}

// themeWalk walks c a cell at a time to within `within` cells of target,
// looking again for the way when the target has moved. each is told each cell
// it comes to, and stops it with false.
func (s *Server) themeWalk(c string, target func() (themeSpot, bool), within int, each func(themeSpot) bool) bool {
	at, ok := s.themeCell(c)
	if !ok {
		return false
	}
	defer walking(c)() // each step glided on the page, not jumped
	var path []themeSpot
	var aimed themeSpot
	for step := 0; step < themeMaxSteps; step++ {
		to, ok := target()
		if !ok {
			return false
		}
		if d := at.from(to); d <= within && (d > 0 || within == 0) {
			return true
		}
		if len(path) == 0 || to != aimed {
			if path = pathAround(at, to, within, s.themeFree(c)); len(path) == 0 {
				return false
			}
			aimed = to
		}
		at, path = path[0], path[1:]
		s.placeCharacter(c, float64(at.x), float64(at.y))
		if each != nil && !each(at) {
			return false
		}
		time.Sleep(walkStep)
	}
	return false
}

// pathAround is the shortest way from a cell to within `within` cells of
// another (never onto it, unless within is 0), over free cells only.
func pathAround(from, to themeSpot, within int, free func(x, y int) bool) []themeSpot {
	const margin = 12
	lo := themeSpot{min(from.x, to.x) - margin, min(from.y, to.y) - margin}
	hi := themeSpot{max(from.x, to.x) + margin, max(from.y, to.y) + margin}
	came := map[themeSpot]themeSpot{from: from}
	for queue := []themeSpot{from}; len(queue) > 0; queue = queue[1:] {
		at := queue[0]
		if d := at.from(to); at != from && d <= within && (d > 0 || within == 0) {
			var path []themeSpot
			for ; at != from; at = came[at] {
				path = append([]themeSpot{at}, path...)
			}
			return path
		}
		for _, d := range ringCells(1) {
			next := themeSpot{at.x + d.dx, at.y + d.dy}
			if _, seen := came[next]; seen || next.x < lo.x || next.y < lo.y || next.x > hi.x || next.y > hi.y || !free(next.x, next.y) {
				continue
			}
			came[next] = at
			queue = append(queue, next)
		}
	}
	return nil
}

// getCharacterTheme handles GET /api/v1/characters/{id}/theme: what it would
// tell now, and why it does not. Nothing is told by asking.
func (s *Server) getCharacterTheme(w http.ResponseWriter, r *http.Request) {
	c, ok := mywant.GetCharacter(mux.Vars(r)["id"])
	if !ok {
		s.JSONError(w, r, http.StatusNotFound, "Character not found", mux.Vars(r)["id"])
		return
	}
	theme := c.Labels[labelTheme]
	if c.Watch == nil {
		s.JSONError(w, r, http.StatusNotFound, "Looks after nothing (its spec.watch)", c.Name)
		return
	}
	person := strings.TrimSpace(r.URL.Query().Get("for"))
	if person == "" {
		person = newestCursorCharacter()
	}
	now := time.Now()
	triggers := []map[string]any{}
	for _, a := range c.Watch.Triggers {
		trigger := map[string]any{"wantType": a.WantType, "capability": a.Capability, "enabled": a.On()}
		if _, ok := s.tellOf(a.WantType, a.Capability); !ok {
			trigger["missing"] = true // no such type or capability here, or its tell is not right
		} else if one, ok := s.watchWordFor(mywant.CharacterWatch{Triggers: []ws.CharacterTrigger{{WantType: a.WantType, Capability: a.Capability}}}, person, now); ok {
			trigger["tell"] = one.Text
		}
		triggers = append(triggers, trigger)
	}
	out := map[string]any{"theme": theme, "for": person, "triggers": triggers}
	if word, ok := s.watchWordFor(*c.Watch, person, now); ok {
		out["tell"] = word
		if hold := themeHold(themeKept(), c.ID, person, word, c.Labels[labelThemeTrial] == "true", c.Watch.Most(), now); hold != "" {
			out["hold"] = hold
		}
	}
	s.JSONResponse(w, http.StatusOK, out)
}

// themeToldItems: a visit's words reached its person (shown to them, answered,
// put off, dismissed): what it told of is told (told_items.go) — no other
// teller tells it again.
func themeToldItems(v *themeVisit, how string) {
	switch how {
	case "shown", "yes", "later", "dismissed":
	default:
		return
	}
	if v.Word.WantID == "" || len(v.Word.Items) == 0 {
		return
	}
	go noticeStore().readEvents(v.Word.WantID, v.Word.Items, "told", rowReader{Character: v.Person}, v.Notice)
}
