package server

// want_suggest.go — what a want offers whoever stays on it.
//
// Stood on a while (suggestAfter), a want offers its visitor one thing it can
// do, out of its answer as it is now: the first of its type's capabilities
// whose suggest holds (want-spec's CapabilitySuggest — a field of the answer
// that holds, a time in it passed or still to come) and that its
// spec.answer.visitor allows. Which one, and the fact it is offered on, are
// the type's and the answer's, never a model's judgement; a model (Apple FM,
// generateText) only words the fact, made as they step on so it is ready
// when the time comes, and its words say no number the fact does not hold.
//
// Said once, to their page only (SSE want_suggest {want, character, …}), as
// the want's line with a button: never a notice. Taking it
// (POST /wants/{id}/suggestions/{sid}/take) does the capability; opening the
// want's card, changing it or asking about it within suggestReactWithin is
// taking it up too. Then one more, suggestNextAfter on; else none more this
// visit, and the bond keeps count (wantBondRules "suggest_quiet"; holding
// the want back for days after it, suggestQuiet, is off for now). At most suggestPerHour, every want
// together, to one character.
//
// Only what the engine can do for them is offered: a standard capability
// with an action of the server's own (restart). A type says when to offer it
// by naming it among its capabilities with suggest alone.
//
// One timer a visit, stopped when they step off: nothing looks round the
// board on a clock.

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	mywant "mywant/engine/core"

	"github.com/gorilla/mux"
	ws "github.com/onelittlenightmusic/want-spec"
)

// When (vars: a test's own).
var (
	// suggestFreshAfter: off this long, back on is offered afresh.
	suggestFreshAfter  = time.Minute
	suggestAfter       = 8 * time.Second
	suggestNextAfter   = 60 * time.Second
	suggestReactWithin = 20 * time.Second
)

const (
	suggestPerVisit = 2
	suggestPerHour  = 6
	offerWordsMax   = 48
)

// suggestQuiet: unanswered this many times in a row, quiet this long.
// Off for now (2026-12-20, the person: 反応なしの場合にサジェスチョンを抑止
// するのを一旦やめたい): the count is kept, nothing is held back. It was
// {2, 24h}, {3, 7 days}.
var suggestQuiet = []struct {
	After int
	For   time.Duration
}{}

type suggestKey struct{ want, character string }

// suggestion is one thing offered, as it is told to the page.
type suggestion struct {
	ID         string `json:"id"`
	Want       string `json:"want"`
	WantName   string `json:"want_name"`
	Character  string `json:"character"`
	Capability string `json:"capability"`
	Label      string `json:"label"`
	Say        string `json:"say"`
	Fact       string `json:"fact"`
	// Open: for goto, the place its page opens (its way: the want's
	// goto_template filled with goto_values, lib/webGuide).
	Open *suggestOpen `json:"open,omitempty"`
	// Kind: what taking it does (suggestKind*); Walk, the want walked to;
	// Ask, what the robot is asked (with the want's name before it).
	Kind string        `json:"kind"`
	Walk *suggestPlace `json:"walk,omitempty"`
	Ask  string        `json:"ask,omitempty"`
	// Choices: its replies, as the robot's offer has them (robotYesNo):
	// the first takes it, the other lets it go.
	Choices []string `json:"choices"`
	at      time.Time
	taken   bool
	judged  bool   // counted as not taken up; its buttons still answer
	done    string // what is said once done (suggest.done), unfilled
	// items: the answer items not told yet it is offered on (told_items.go).
	items []string
	// passed: for a suggest that holds once a time has gone by (after:), that
	// time — its passing is the happening offered on, not the items.
	passed time.Time
}

// suggestVisit is one stay's offers.
type suggestVisit struct {
	timer   *time.Timer
	gen     int
	offered []string    // capabilities offered this visit
	ready   *suggestion // made, not yet said
	open    *suggestion // said, its taking awaited
	done    bool        // not taken up: no more this visit
	leftAt  time.Time
}

type wantSuggester struct {
	s     *Server
	store *wantContextStore
	mu    sync.Mutex
	// visits: by want and character; let go wantVisitGap after stepping off.
	visits map[suggestKey]*suggestVisit
	byID   map[string]*suggestion
	hour   map[string][]time.Time
	seq    int
	now    func() time.Time
	// Seams for tests: the model, the page, the notice, what is offered.
	noticeFn  func(sg *suggestion)
	generate  func(ctx context.Context, prompt string) (string, modelBy, error)
	publish   func(event string, data any)
	candidate func(wantID string, offered []string, now time.Time) (*suggestion, string, bool)
	standing  func(wantID, character string) bool
}

var wantSuggests *wantSuggester

func newWantSuggester(s *Server, store *wantContextStore) *wantSuggester {
	g := &wantSuggester{s: s, store: store, visits: map[suggestKey]*suggestVisit{},
		byID: map[string]*suggestion{}, hour: map[string][]time.Time{}, now: time.Now,
		generate: func(ctx context.Context, prompt string) (string, modelBy, error) {
			return generateText(ctx, prompt, true, suggestAfter-time.Second)
		},
		publish: broadcastSSE,
	}
	g.candidate = g.boardCandidate
	g.standing = store.standing
	return g
}

// note hears the story as it is told (story.go addLocked).
func (g *wantSuggester) note(ev ws.StoryEvent) {
	if g == nil || ev.Character == "" || ev.Character == storyUnknown || ev.Character == "robot" {
		return
	}
	p := wantContextPlace(ev)
	if p == nil {
		return
	}
	k := suggestKey{p.ID, ev.Character}
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.now()
	switch ev.Kind {
	case ws.StoryKindWantArrive:
		v := g.visits[k]
		// Back after a while, its offers start again — though to the bond
		// it is the same visit (wantVisitGap): coming back is what it says
		// something to; only a flicker of the tile's edge is not.
		if v != nil && !v.leftAt.IsZero() && now.Sub(v.leftAt) > suggestFreshAfter {
			v = nil
		}
		if v == nil {
			v = &suggestVisit{}
			g.visits[k] = v
		}
		if v.timer != nil || v.done || len(v.offered) >= suggestPerVisit {
			return
		}
		v.leftAt = time.Time{}
		g.scheduleLocked(k, v, suggestAfter)
	case ws.StoryKindWantLeave:
		if v := g.visits[k]; v != nil {
			v.leftAt = now
			v.gen++
			if v.timer != nil {
				v.timer.Stop()
				v.timer = nil
			}
			v.ready = nil
			// Its buttons go with them.
			if v.open != nil {
				g.judgeLocked(k, v.open)
				delete(g.byID, v.open.ID)
				v.open = nil
			}
		}
	case ws.StoryKindWantOpen, ws.StoryKindWantExpand, storyKindWantChange, ws.StoryKindTurnOutcome:
		if v := g.visits[k]; v != nil && v.open != nil && !v.open.judged && now.Sub(v.open.at) <= suggestReactWithin {
			g.takenLocked(k, v)
		}
	}
}

// scheduleLocked makes the next offer now and says it after d.
func (g *wantSuggester) scheduleLocked(k suggestKey, v *suggestVisit, d time.Duration) {
	v.gen++
	gen := v.gen
	offered := append([]string(nil), v.offered...)
	go g.make(k, gen, offered)
	v.timer = time.AfterFunc(d, func() { g.say(k, gen) })
}

// make finds what to offer and words it, for the visit gen.
func (g *wantSuggester) make(k suggestKey, gen int, offered []string) {
	now := g.now()
	if g.store.suggestQuiet(k.want, k.character, now) {
		return
	}
	// Someone asleep in a bed (bed_quiet.go): nothing offered unasked.
	if g.s != nil && g.s.asleep() {
		return
	}
	sg, role, ok := g.candidate(k.want, offered, now.Add(suggestAfter))
	if ok {
		// Only on what has not been told them: what it found, told already —
		// by it, the robot, a character — or nothing new since it was answered.
		if why := g.toldAlready(k, sg); why != "" {
			log.Printf("[visitor-offer] %s → %s %s: none — %s", k.want, k.character, sg.Capability, why)
			return
		}
		// Being taken somewhere (ride_flow.go): kept for afterwards.
		if holdOffer(k.character, "visitor-offer", k.want, strings.TrimRight(sg.Fact, "。")+"。"+sg.Label, k.want) {
			return
		}
	}
	if !ok {
		// Said why, for whoever wonders why it said nothing.
		why := "no capability of its type says to offer now"
		if len(offered) > 0 {
			why = "nothing more this visit (offered: " + strings.Join(offered, ", ") + ")"
		}
		log.Printf("[visitor-offer] %s → %s: none — %s", k.want, k.character, why)
		return
	}
	// Not made a second before it is to be said (the model's first start
	// is ~9 s), it is not offered.
	// Asked through the one interface every offer has (offer_model.go:
	// trigger stay, the want offering), its one candidate the rules chose.
	cand := offerCandidate{Key: "visitor", Text: strings.TrimRight(sg.Fact, "。") + "。" + sg.Label, Ask: suggestPlain(sg),
		Type: g.typeOfWant(k.want), Capability: sg.Capability}
	req := offerRequest{Trigger: triggerStay, Speaker: k.want, Person: k.character,
		Situation: offerNow(now), Cands: []offerCandidate{cand}, Max: 1}
	ctx, cancel := context.WithTimeout(context.Background(), suggestAfter-time.Second)
	start := time.Now()
	text, by, err := g.generate(ctx, offerPrompt(req, "盤面の want「"+role+"」", characterName(k.character)))
	cancel()
	took := time.Since(start).Round(time.Millisecond)
	words, good := "", false
	if err == nil {
		picks, readable := parseOfferPicks(text, req.Cands, 1)
		if readable && len(picks) == 0 {
			log.Printf("[visitor-offer] %s → %s %s: the model offers nothing now (%v, %s)", k.want, k.character, sg.Capability, took, by)
			return
		}
		if len(picks) > 0 {
			words, good = picks[0].Words, true
		}
	}
	if !good {
		// Offered all the same, in plain words: what to offer is the
		// answer's; the model only words it.
		words = suggestPlain(sg)
		log.Printf("[visitor-offer] %s → %s %s: the model's words not taken (%v, %s) %q %v — plain: %q", k.want, k.character, sg.Capability, took, by, text, err, words)
	} else {
		log.Printf("[visitor-offer] %s → %s %s: %q (%v, %s)", k.want, k.character, sg.Capability, words, took, by)
	}
	sg.Say, sg.Character = words, k.character
	g.mu.Lock()
	defer g.mu.Unlock()
	if v := g.visits[k]; v != nil && v.gen == gen {
		v.ready = sg
	}
}

// say offers what was made, if they are on it still and may be told.
func (g *wantSuggester) say(k suggestKey, gen int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	v := g.visits[k]
	if v == nil || v.gen != gen {
		return
	}
	v.timer = nil
	sg := v.ready
	v.ready = nil
	now := g.now()
	if sg == nil || !g.standing(k.want, k.character) || !g.hourLeftLocked(k.character, now) {
		return
	}
	// Its answer may have changed while the words were made (searched
	// again): offered only if it still says so, on the same fact.
	if again, _, ok := g.candidate(k.want, v.offered, now); !ok || again.Capability != sg.Capability || again.Fact != sg.Fact {
		log.Printf("[visitor-offer] dropped %s → %s %s: its answer no longer says so", k.want, k.character, sg.Capability)
		return
	}
	g.seq++
	sg.ID = fmt.Sprintf("sg-%d-%d", now.Unix(), g.seq)
	sg.Choices = robotYesNo
	sg.at = now
	v.open = sg
	v.offered = append(v.offered, sg.Capability)
	g.byID[sg.ID] = sg
	g.hour[k.character] = append(g.hour[k.character], now)
	if g.noticeFn == nil { // a test's offers are not kept
		offerLog.made(offerRow{ID: sg.ID, Speaker: k.want, SpeakerKind: "want", Person: k.character,
			Trigger: string(triggerStay), Kind: "visitor", Type: g.typeOfWant(k.want), Capability: sg.Capability, Want: k.want}, now)
	}
	g.publish("want_suggest", sg)
	g.notice(sg)
	log.Printf("[visitor-offer] said %s → %s %s %s", k.want, k.character, sg.Capability, sg.ID)
	time.AfterFunc(suggestReactWithin, func() { g.judge(k, sg.ID) })
}

// notice tells the offer as a notice too — the Mac's and the iPhone's own
// notification (the app's Notices), its はい / いいえ answering it there
// for what the server does (do, walk); one their page does (a page opened,
// the card, the robot asked) opens the want on the board instead.
func (g *wantSuggester) notice(sg *suggestion) {
	if g.noticeFn != nil {
		g.noticeFn(sg)
		return
	}
	title := sg.WantName
	if title == "" {
		title = "MyWant"
	}
	labels := map[string]string{"reason": "visitor-offer", "offer": sg.ID, "offer_kind": sg.Kind,
		"character": sg.Character, "capability": sg.Capability}
	if sg.Open != nil {
		// Answered from the notification, the page is opened by the device.
		labels["open_url"] = sg.Open.URL
	}
	if len(sg.items) > 0 {
		labels[itemsLabel] = encodeItems(sg.items) // read once answered (told_items.go)
	}
	var wantType string
	if g.s != nil && g.s.globalBuilder != nil {
		if w, _, ok := g.s.globalBuilder.FindWantByID(sg.Want); ok {
			wantType = w.Metadata.Type
		}
	}
	_ = title
	// Heard by its visitor, standing on it: kept, and handed on from there —
	// their heard slot (notice_slots.go) — in place of the one before it of
	// the same origin (offer_rows.go).
	_ = noticeStore().tellOffer(noticeRecord{ID: sg.ID, WantID: sg.Want, Want: sg.WantName, WantType: wantType,
		Text: sg.Say, Moment: "visitor-offer", Labels: labels, Hearers: []string{sg.Character}})
}

// noticeAnswered: answered somewhere, its notification goes everywhere — said
// to every page now (notice_read), and kept as read, so a device that was not
// listening (an iPhone asleep, the browser extension's worker stopped) finds
// it read when it asks again (GET /notices?ids=).
func noticeAnswered(id string) { noticeAnsweredBy(id, "", rowReader{}) }

// noticeAnsweredBy is noticeAnswered keeping what was answered and who
// answered, on which device (offer_rows.go): its trace says so.
func noticeAnsweredBy(id, answer string, who rowReader) {
	who.How = "answered"
	_ = noticeStore().answerRow(id, answer, who)
	broadcastSSE(noticeReadEvent, map[string]any{"ids": []string{id}})
}

func (g *wantSuggester) hourLeftLocked(character string, now time.Time) bool {
	var kept []time.Time
	for _, t := range g.hour[character] {
		if now.Sub(t) < time.Hour {
			kept = append(kept, t)
		}
	}
	g.hour[character] = kept
	return len(kept) < suggestPerHour
}

// judge: not taken up within suggestReactWithin, nothing more this visit.
//
// Its buttons still answer while they stay — read, then pressed later:
// taken then, it counts as taken up after all (take).
func (g *wantSuggester) judge(k suggestKey, id string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.judgeLocked(k, g.byID[id])
}

func (g *wantSuggester) judgeLocked(k suggestKey, sg *suggestion) {
	if sg == nil || sg.taken || sg.judged {
		return
	}
	sg.judged = true
	if v := g.visits[k]; v != nil {
		v.done = true
	}
	g.store.suggestOutcome(k.want, k.character, false, g.now())
}

// takenLocked: what was offered was taken up — the bond's count goes back,
// and the next is made to be said suggestNextAfter on.
func (g *wantSuggester) takenLocked(k suggestKey, v *suggestVisit) {
	sg := v.open
	sg.taken = true
	v.open = nil
	offerLog.answered(sg.ID, offerAccepted, g.now())
	g.store.suggestOutcome(k.want, k.character, true, g.now())
	if len(v.offered) < suggestPerVisit && v.leftAt.IsZero() {
		g.scheduleLocked(k, v, suggestNextAfter)
	}
}

// offerEndListener: a visitor gone out of hearing of a want (hearingCells,
// the distance its words are heard at) ends its offers to them — their
// notifications on every device with them (offer_rows.go).
var offerEndListener = nearListener{
	name: "offer-end",
	on: func(_ intersectionContext, ev nearEvent) {
		if ev.Kind != nearGo || ev.Want == nil || wantSuggests == nil || !wantSuggests.hasOffersOf(ev.Want.Metadata.ID, ev.Character) {
			return
		}
		_, cause := ev.cause("offer-end")
		wantSuggests.endOffersOf(suggestKey{ev.Want.Metadata.ID, ev.Character}, cause)
	},
}

// endOffersOf ends the offers of k's want to k's character in the log.
func (g *wantSuggester) endOffersOf(k suggestKey, cause ...rowLink) {
	if g.noticeFn != nil { // a test's notices are not kept
		return
	}
	noticeStore().endOffers(func(want, character string) bool { return want == k.want && character == k.character }, cause...)
}

// hasOffersOf: the want has unread offers to the character in the log.
func (g *wantSuggester) hasOffersOf(want, character string) bool {
	if g.noticeFn != nil {
		return true
	}
	return noticeStore().hasOffers(want, character)
}

// endOffersAway ends, on start, the offers to visitors out of hearing of
// the want (hearingCells), or nowhere on the board.
func (g *wantSuggester) endOffersAway() int {
	cells := characterCells()
	var wants []*mywant.Want
	if g.s != nil && g.s.globalBuilder != nil {
		wants = g.s.globalBuilder.GetWants()
	}
	return noticeStore().endOffers(func(want, character string) bool {
		c, ok := cells[character]
		x, errX := strconv.ParseFloat(c[0], 64)
		y, errY := strconv.ParseFloat(c[1], 64)
		if !ok || errX != nil || errY != nil {
			return true
		}
		for _, w := range wantsWithin(x, y, hearingCells, wants) {
			if w.Metadata.ID == want {
				return false
			}
		}
		return true
	})
}

// decline is "no" pressed: let go at once, as one not taken up.
func (g *wantSuggester) decline(id, character string, device ...string) bool {
	if g == nil {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	sg := g.byID[id]
	if sg == nil || sg.taken || (character != "" && sg.Character != character) {
		return false
	}
	log.Printf("[visitor-offer] declined %s → %s %s %s", sg.Want, sg.Character, sg.Capability, sg.ID)
	noticeAnsweredBy(sg.ID, offerReply(1), rowReader{Character: sg.Character, Device: firstOf(device)})
	k := suggestKey{sg.Want, sg.Character}
	offerLog.answered(sg.ID, offerDeclined, g.now())
	g.judgeLocked(k, sg)
	delete(g.byID, id)
	if v := g.visits[k]; v != nil && v.open == sg {
		v.open = nil
	}
	return true
}

// take is a button pressed: whether it was one still open.
func (g *wantSuggester) take(id, character string, device ...string) (*suggestion, bool) {
	if g == nil {
		return nil, false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	sg := g.byID[id]
	if sg == nil || sg.taken || (character != "" && sg.Character != character) {
		return nil, false
	}
	log.Printf("[visitor-offer] taken %s → %s %s %s (late: %v)", sg.Want, sg.Character, sg.Capability, sg.ID, sg.judged)
	noticeAnsweredBy(sg.ID, offerReply(0), rowReader{Character: sg.Character, Device: firstOf(device)})
	k := suggestKey{sg.Want, sg.Character}
	delete(g.byID, id)
	if v := g.visits[k]; v != nil && v.open == sg && !sg.judged {
		g.takenLocked(k, v)
	} else {
		// Pressed after it was counted not taken up: taken after all.
		if v := g.visits[k]; v != nil && v.open == sg {
			v.open = nil
		}
		sg.taken = true
		g.store.suggestOutcome(sg.Want, sg.Character, true, g.now())
		offerLog.answered(sg.ID, offerAccepted, g.now())
	}
	return sg, true
}

// ── what is offered ────────────────────────────────────────────────────────

// boardCandidate is the first of the want's type's capabilities, not yet
// offered this visit, that its answer now says to offer, and the want's role.
func (g *wantSuggester) boardCandidate(wantID string, offered []string, now time.Time) (*suggestion, string, bool) {
	s := g.s
	if s == nil || s.globalBuilder == nil || s.wantTypeLoader == nil {
		return nil, "", false
	}
	w, _, found := s.globalBuilder.FindWantByID(wantID)
	if !found || w == nil {
		return nil, "", false
	}
	def := s.wantTypeLoader.GetDefinition(w.Metadata.Type)
	if def == nil {
		return nil, "", false
	}
	ans, ok := currentAnswer(w)
	if !ok {
		return nil, "", false
	}
	role := w.Metadata.Type
	if name := s.typeSpokenName(w.Metadata.Type); name != "" {
		role = name
	}
	// Best-taken first, once enough is counted (offer_rates.go).
	sg, ok := suggestFrom(offerRates.orderCaps(w.Metadata.Type, def.Capabilities), func(name string) bool {
		for _, o := range offered {
			if o == name {
				return false
			}
		}
		return mywant.AnswersOn(w, name, mywant.AnswerVisitor)
	}, ans, now, s.nearestOfType(w), func(name string) bool {
		for _, c := range def.Capabilities {
			if c.Name == name {
				return capDoes(c)
			}
		}
		return false
	})
	if !ok {
		return nil, "", false
	}
	sg.Want, sg.WantName = w.Metadata.ID, w.Metadata.Name
	if sg.Ask != "" {
		sg.Ask = w.Metadata.Name + "の" + sg.Ask
	}
	return sg, role, true
}

// nearestOfType finds, for a suggest's walk, the want of a type nearest
// from on the board (not from itself, not one put away).
func (s *Server) nearestOfType(from *mywant.Want) func(typ string) *suggestPlace {
	return func(typ string) *suggestPlace {
		if s.globalBuilder == nil {
			return nil
		}
		fx, fy, fok := canvasCell(from)
		var best *mywant.Want
		bestD := -1.0
		for _, w := range s.globalBuilder.GetWants() {
			if w == nil || w.Metadata.Type != typ || w.Metadata.ID == from.Metadata.ID || w.Metadata.Labels[robotArchived] == "true" {
				continue
			}
			d := 0.0
			if x, y, ok := canvasCell(w); ok && fok {
				d = (x-fx)*(x-fx) + (y-fy)*(y-fy)
			}
			if best == nil || d < bestD {
				best, bestD = w, d
			}
		}
		if best == nil {
			return nil
		}
		return &suggestPlace{ID: best.Metadata.ID, Name: best.Metadata.Name}
	}
}

// suggestFrom is the first capability allowed whose suggest holds of ans.
func suggestFrom(caps []mywant.WantCapabilityDef, allowed func(string) bool, ans mywant.ResultHistoryEntry, now time.Time, walkTo func(typ string) *suggestPlace, hasAction func(capability string) bool) (*suggestion, bool) {
	for _, c := range caps {
		if c.Suggest == nil || strings.TrimSpace(c.Suggest.Fact) == "" || !allowed(c.Name) {
			continue
		}
		std, isStd := stdCapNamed(c.Name)
		desc := std.Description
		sg := &suggestion{Capability: c.Name, done: c.Suggest.Done}
		// What taking it does: in that order, as the type says it.
		switch {
		case c.Name == visitorGoto:
			// Opened by their page: the place the answer is at.
			if sg.Open = openOf(ans, c.Suggest.Open); sg.Open == nil {
				continue
			}
			sg.Kind, desc = suggestKindGoto, visitorGotoDesc
		case c.Suggest.Walk != "":
			// Walked to another want: the nearest of the type named.
			if walkTo == nil {
				continue
			}
			if sg.Walk = walkTo(c.Suggest.Walk); sg.Walk == nil {
				continue
			}
			sg.Kind = suggestKindWalk
		case c.Suggest.Show:
			sg.Kind = suggestKindShow // its card opened, by their page
		case isStd && std.Action != "":
			sg.Kind = suggestKindDo // the server's own action
		case hasAction != nil && hasAction(c.Name):
			sg.Kind = suggestKindAction // done by its skill (capDoes)
		case !isStd && capAnswersAsked(c):
			sg.Kind = suggestKindAsk // asked of the robot for them
		default:
			continue // nothing the engine can do for them
		}
		if !suggestHolds(*c.Suggest, ans, now) {
			continue
		}
		if c.Suggest.After != "" {
			sg.passed, _ = offerTime(ans, c.Suggest.After)
		}
		fact, ok := fillFields(c.Suggest.Fact, ans)
		if !ok {
			continue
		}
		label := c.Description
		if strings.TrimSpace(label) == "" {
			label = desc
		}
		sg.Fact, sg.Label = fact, capLabel(label)
		if sg.Kind == suggestKindAsk {
			sg.Ask = capAsked(c.Description)
		}
		return sg, true
	}
	return nil, false
}

// What taking an offer does.
const (
	suggestKindDo   = "do"   // the server's own action (restart)
	suggestKindGoto = "goto" // a page opened by theirs
	suggestKindWalk = "walk" // walked to another want
	suggestKindShow = "show" // its card opened by their page
	suggestKindAsk  = "ask"  // asked of the robot, by their page
	// suggestKindAction: done by its skill (capDoes), as the robot or a
	// card would.
	suggestKindAction = "action"
)

// suggestPlace is a want walked to.
type suggestPlace struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// capAnswersAsked: a capability that answers when asked (data to read, a
// prompt, a skill) — not one that only attends to a need.
func capAnswersAsked(c mywant.WantCapabilityDef) bool {
	return c.Returns != nil || len(c.Reads) > 0 || strings.TrimSpace(c.Prompt) != "" || strings.TrimSpace(c.Skill) != ""
}

var capAskEnding = regexp.MustCompile(`(を|が)?(答えられる|調べられる|検索できる|分かる|わかる|教えられる|読める|見られる)$`)

// capAsked is a capability as the question it answers — 「これまでのラウンドを
// 調べられる — …」 asked 「これまでのラウンドは？」.
func capAsked(desc string) string {
	head := strings.TrimSpace(strings.SplitN(firstLine(desc, 200), " — ", 2)[0])
	head = strings.TrimRight(head, "。.")
	if what := strings.TrimSpace(capAskEnding.ReplaceAllString(head, "")); what != "" {
		head = what
	}
	return head + "は？"
}

// visitorGoto is a capability a visitor may be offered beside the standard
// ones: the place the answer is at, opened on its page with the way there
// shown (lib/webGuide's openWithGuide) — by their page, from the press, for
// a new tab opens only from one; the server only notes it taken. Not the
// robot's: it has no page to open it on.
const (
	visitorGoto     = "goto"
	visitorGotoDesc = "ページを開いて、そこまで案内する"
)

// suggestOpen is the place a goto opens: its page, and the values its way
// is filled with.
type suggestOpen struct {
	URL        string `json:"url"`
	GotoValues any    `json:"goto_values,omitempty"`
}

// openOf is where the answer is at: the fields its type's suggest names
// (open: url, goto_values), else url and goto_values.
func openOf(ans mywant.ResultHistoryEntry, names *ws.SuggestOpen) *suggestOpen {
	urlField, valuesField := "url", "goto_values"
	if names != nil {
		if names.URL != "" {
			urlField = names.URL
		}
		if names.GotoValues != "" {
			valuesField = names.GotoValues
		}
	}
	if u, ok := ans.Fields[urlField].(string); ok && strings.HasPrefix(u, "http") {
		return &suggestOpen{URL: u, GotoValues: ans.Fields[valuesField]}
	}
	return nil
}

// currentAnswer is the want's answer as it is now.
//
// When none is current — its answer now is empty, as Gmail's list with
// nothing unread, and is not kept as an answer — it is the want's state as it
// is now, not the last answer kept: that one is stale (48 unread offered to
// be marked read with none left).
func currentAnswer(w *mywant.Want) (mywant.ResultHistoryEntry, bool) {
	entries := w.ResultHistoryEntries()
	for i := len(entries) - 1; i >= 0; i-- {
		if entries[i].Current {
			return entries[i], true
		}
	}
	state := w.GetAllState()
	if len(state) == 0 {
		return mywant.ResultHistoryEntry{}, false
	}
	return mywant.ResultHistoryEntry{Timestamp: time.Now(), Current: true, Fields: state}, true
}

// answeredAt is when the answer was found: when it was recorded. A route is
// recorded anew at every search (requestAsNew), so a search today is
// today's. Not LastSeen — a server started again records the answers it
// kept as seen — nor About, which a route takes from its last murmur's time.
func answeredAt(ans mywant.ResultHistoryEntry) time.Time {
	return ans.Timestamp
}

// offerField is a field of the answer: its fields, answered_on (the day
// it was found, M/D) and answered_when (今日, else M/D).
func offerField(ans mywant.ResultHistoryEntry, name string) (any, bool) {
	if name == "answered_when" && !answeredAt(ans).IsZero() {
		t := answeredAt(ans).In(time.Local)
		now := time.Now()
		if t.Format("2006-01-02") == now.Format("2006-01-02") {
			return "今日", true
		}
		return fmt.Sprintf("%d/%d", int(t.Month()), t.Day()), true
	}
	if name == "answered_on" && !answeredAt(ans).IsZero() {
		t := answeredAt(ans).In(time.Local)
		return fmt.Sprintf("%d/%d", int(t.Month()), t.Day()), true
	}
	v, ok := ans.Fields[name]
	return v, ok && v != nil
}

// offerTime reads a time field: RFC3339, or HH:MM on the day the answer was
// found (the next day if that is well before it).
func offerTime(ans mywant.ResultHistoryEntry, name string) (time.Time, bool) {
	v, ok := offerField(ans, name)
	if !ok {
		return time.Time{}, false
	}
	s := strings.TrimSpace(fmt.Sprint(v))
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, true
	}
	hm, err := time.Parse("15:04", s)
	if err != nil || answeredAt(ans).IsZero() {
		return time.Time{}, false
	}
	at := answeredAt(ans).In(time.Local)
	t := time.Date(at.Year(), at.Month(), at.Day(), hm.Hour(), hm.Minute(), 0, 0, time.Local)
	if t.Before(at.Add(-12 * time.Hour)) {
		t = t.AddDate(0, 0, 1)
	}
	return t, true
}

func truthy(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case float64:
		return x != 0
	case int:
		return x != 0
	case string:
		s := strings.TrimSpace(strings.ToLower(x))
		return s != "" && s != "false" && s != "0"
	case nil:
		return false
	}
	return true
}

// suggestHolds: every condition the suggest names holds of ans at now.
func suggestHolds(c ws.CapabilitySuggest, ans mywant.ResultHistoryEntry, now time.Time) bool {
	if c.If != "" {
		if v, ok := offerField(ans, c.If); !ok || !truthy(v) {
			return false
		}
	}
	if c.After != "" {
		t, ok := offerTime(ans, c.After)
		if !ok || !now.After(t) {
			return false
		}
	}
	if c.Before != "" {
		t, ok := offerTime(ans, c.Before)
		if !ok || !now.Before(t) {
			return false
		}
		if c.Within != "" {
			d, err := time.ParseDuration(c.Within)
			if err != nil || t.Sub(now) > d {
				return false
			}
		}
	}
	return true
}

var fieldRef = regexp.MustCompile(`\{([A-Za-z0-9_.]+)\}`)

// fillFields puts the answer's fields in a fact; false when one is missing.
func fillFields(fact string, ans mywant.ResultHistoryEntry) (string, bool) {
	ok := true
	out := fieldRef.ReplaceAllStringFunc(fact, func(m string) string {
		v, has := offerField(ans, m[1:len(m)-1])
		if !has {
			ok = false
			return ""
		}
		return fmt.Sprint(v)
	})
	return out, ok
}

// capLabel is a capability's description as a button: its first part.
func capLabel(desc string) string {
	d := firstLine(desc, 200)
	for _, cut := range []string{"（", "(", " — ", "、"} {
		if i := strings.Index(d, cut); i > 0 {
			d = d[:i]
		}
	}
	r := []rune(strings.TrimSpace(d))
	if len(r) > 16 {
		r = r[:16]
	}
	return string(r)
}

// suggestPlain is the words when the model gave none: the fact, then the
// capability asked.
func suggestPlain(sg *suggestion) string {
	return strings.TrimRight(sg.Fact, "。") + "。" + sg.Label + "？"
}

var digitRun = regexp.MustCompile(`[0-9０-９]+`)

// cleanSuggestion is a model's answer as an offer, or false: too long, the
// instructions said back, or a number the fact does not hold.
func cleanSuggestion(text, fact string) (string, bool) {
	t := strings.Join(strings.Fields(strings.ReplaceAll(text, "\n", " ")), " ")
	t = strings.Trim(t, " 「」『』\"'“”")
	if t == "" || utf8.RuneCountInString(t) > offerWordsMax {
		return "", false
	}
	for _, said := range []string{"できること", "そのわけ", "きまり", "セリフ", "一言"} {
		if strings.Contains(t, said) {
			return "", false
		}
	}
	if strings.HasPrefix(t, "-") || strings.HasPrefix(t, "・") {
		return "", false
	}
	half := func(s string) string {
		return strings.Map(func(r rune) rune {
			if r >= '０' && r <= '９' {
				return r - '０' + '0'
			}
			return r
		}, s)
	}
	f := half(fact)
	for _, n := range digitRun.FindAllString(half(t), -1) {
		if !strings.Contains(f, n) {
			return "", false
		}
	}
	return t, true
}

// open is the offers still open to character (not answered), as they were
// said: for a page opened again, or come back to the front (the iPhone
// unlocked from its notification), which was not there when it was said.
func (g *wantSuggester) open(character string) []*suggestion {
	if g == nil {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	var out []*suggestion
	for _, sg := range g.byID {
		if sg.taken || (character != "" && sg.Character != character) {
			continue
		}
		out = append(out, sg)
	}
	return out
}

// listWantSuggestions is GET /api/v1/suggestions?character= — what wants
// offer them now, still to be answered.
func (s *Server) listWantSuggestions(w http.ResponseWriter, r *http.Request) {
	out := wantSuggests.open(r.URL.Query().Get("character"))
	if out == nil {
		out = []*suggestion{}
	}
	s.JSONResponse(w, http.StatusOK, map[string]any{"suggestions": out})
}

// takeWantSuggestion is POST /api/v1/wants/{id}/suggestions/{sid}/take
// [?character=]: the visitor took what was offered — done for them.
func (s *Server) takeWantSuggestion(w http.ResponseWriter, r *http.Request) {
	// ?choice= the other reply ("いいえ"): let go.
	if c := r.URL.Query().Get("choice"); c != "" && len(robotYesNo) > 0 && c != robotYesNo[0] {
		if !wantSuggests.decline(mux.Vars(r)["sid"], r.URL.Query().Get("character"), r.URL.Query().Get("device")) {
			s.JSONError(w, r, http.StatusNotFound, "No such offer", "it was answered, or is no longer open")
			return
		}
		s.JSONResponse(w, http.StatusOK, map[string]any{"declined": mux.Vars(r)["sid"]})
		return
	}
	sg, ok := wantSuggests.take(mux.Vars(r)["sid"], r.URL.Query().Get("character"), r.URL.Query().Get("device"))
	if !ok {
		s.JSONError(w, r, http.StatusNotFound, "No such offer", "it was taken, or is no longer open")
		return
	}
	want, _, found := s.globalBuilder.FindWantByID(sg.Want)
	if !found {
		s.JSONError(w, r, http.StatusNotFound, "Want not found", "")
		return
	}
	std, _ := stdCapNamed(sg.Capability)
	note := func() {
		story.add(ws.StoryEvent{Character: sg.Character, Kind: storyKindSuggestTake, To: storyWantPlace(want),
			Detail: map[string]string{"capability": sg.Capability, "kind": sg.Kind}})
	}
	switch sg.Kind {
	case suggestKindAction:
		// Done by its skill, then looked again when it asks (what it changed shows).
		note()
		go func() {
			said, err := s.runCapabilityAction(want, sg.Capability, "")
			if err != nil {
				log.Printf("[visitor-offer] %s %s: %v", want.Metadata.Name, sg.Capability, err)
				said = "うまくできなかった：" + err.Error()
			} else if sg.done != "" {
				if words, ok := fillFieldsNow(s, sg.Want, sg.done); ok {
					said = words
				}
			}
			if wantContexts.standing(sg.Want, sg.Character) {
				broadcastSSE("want_suggest", &suggestion{ID: sg.ID + "-done", Want: sg.Want, WantName: sg.WantName,
					Character: sg.Character, Capability: sg.Capability, Say: said, Choices: []string{}})
			}
		}()
		s.JSONResponse(w, http.StatusOK, map[string]any{"taken": sg.ID, "capability": sg.Capability, "say": suggestAck})
		return
	case suggestKindAsk:
		// From a notification (?via=notice), no page to ask from: the
		// robot is asked here, as their page would ask it.
		note()
		if r.URL.Query().Get("via") == "notice" {
			go func() {
				body := map[string]any{"text": sg.Ask, "sender": "user", "character": sg.Character}
				if err := s.backend("POST", "/api/v1/webhooks/robot", body, nil); err != nil {
					log.Printf("[visitor-offer] could not ask the robot %q: %v", sg.Ask, err)
				}
			}()
		}
		s.JSONResponse(w, http.StatusOK, map[string]any{"taken": sg.ID, "capability": sg.Capability, "say": suggestAsking})
		return
	case suggestKindGoto, suggestKindShow:
		// Done by their page as it was pressed (a page opened, the card
		// opened, the robot asked): noted, and answered.
		note()
		say := map[string]string{suggestKindGoto: suggestOpening, suggestKindShow: suggestShowing, suggestKindAsk: suggestAsking}[sg.Kind]
		s.JSONResponse(w, http.StatusOK, map[string]any{"taken": sg.ID, "capability": sg.Capability, "say": say})
		return
	case suggestKindWalk:
		// Walked there, a cell at a time (the summon a person's own
		// character goes by): set off, and answered at once.
		note()
		go func() {
			if err := s.backend("POST", "/api/v1/characters/"+sg.Character+"/summon", map[string]any{"to": sg.Walk.Name}, nil); err != nil {
				log.Printf("[visitor-offer] could not walk %s to %s: %v", sg.Character, sg.Walk.Name, err)
			}
		}()
		s.JSONResponse(w, http.StatusOK, map[string]any{"taken": sg.ID, "capability": sg.Capability, "say": fmt.Sprintf(suggestWalking, sg.Walk.Name)})
		return
	}
	switch std.Action {
	case "restart":
		if err := s.backend("POST", "/api/v1/wants/"+want.Metadata.ID+"/restart", nil, nil); err != nil {
			s.JSONError(w, r, http.StatusBadGateway, "Not done", err.Error())
			return
		}
	default:
		s.JSONError(w, r, http.StatusNotImplemented, "Not done", "no way to do "+sg.Capability)
		return
	}
	story.add(ws.StoryEvent{Character: sg.Character, Kind: storyKindSuggestTake, To: storyWantPlace(want),
		Detail: map[string]string{"capability": sg.Capability}})
	// Done when it settles: said so, to them, while they stay — in the
	// type's words for the answer it came to (suggest.done), when there is
	// a new one.
	takenAt := time.Now()
	go func() {
		s.robotWaitSettled(want.Metadata.ID, planResultWait)
		if !wantContexts.standing(sg.Want, sg.Character) {
			return
		}
		broadcastSSE("want_suggest", &suggestion{ID: sg.ID + "-done", Want: sg.Want, WantName: sg.WantName,
			Character: sg.Character, Capability: sg.Capability, Say: s.suggestDoneWords(sg, takenAt), Choices: []string{}})
	}()
	// Said at once, as the robot answers a yes (its words, not a model's).
	s.JSONResponse(w, http.StatusOK, map[string]any{"taken": sg.ID, "capability": sg.Capability, "say": suggestAck})
}

// suggestDoneWords is what is said once an offer taken at takenAt is done:
// the type's done filled from the answer it came to, else suggestDone.
func (s *Server) suggestDoneWords(sg *suggestion, takenAt time.Time) string {
	if strings.TrimSpace(sg.done) == "" {
		return suggestDone
	}
	w, _, found := s.globalBuilder.FindWantByID(sg.Want)
	if !found {
		return suggestDone
	}
	ans, ok := currentAnswer(w)
	if !ok || ans.Timestamp.Before(takenAt.Add(-time.Second)) {
		return suggestDone // no new answer yet
	}
	if words, ok := fillFields(sg.done, ans); ok {
		return words
	}
	return suggestDone
}

// What a want says when what it offered is taken: at once, and once done.
const (
	suggestAck     = "わかった、待ってね"
	suggestOpening = "開くね、案内するよ"
	suggestShowing = "開くね"
	suggestAsking  = "ロボットに聞いてみるね"
	suggestWalking = "%sへ行こう"
	suggestDone    = "調べ直したよ"
)

// storyKindSuggestTake: a visitor took what a want offered them.
const storyKindSuggestTake = "suggest.take"

// fillFieldsNow fills words with the want's answer as it is now.
func fillFieldsNow(s *Server, wantID, words string) (string, bool) {
	w, _, found := s.globalBuilder.FindWantByID(wantID)
	if !found {
		return "", false
	}
	ans, ok := currentAnswer(w)
	if !ok {
		return "", false
	}
	return fillFields(words, ans)
}

// toldAlready says why sg is not to be offered — "" when it is. Every offer
// rests on happenings not told yet (event rows unread, told_items.go), and
// names them, so its answer reads them: the items its answer added; a time
// gone by it is offered on (suggest after:), itself a happening; for a want
// whose answers name no items, its latest answer.
func (g *wantSuggester) toldAlready(k suggestKey, sg *suggestion) string {
	if g.noticeFn != nil { // a test's: nothing kept
		return ""
	}
	n := noticeStore()
	key, words := "", ""
	switch {
	case !sg.passed.IsZero():
		key, words = passedEventKey(sg.passed), sg.Fact
	default:
		if fresh, tracked := n.unreadEvents(k.want, 0); tracked {
			if len(fresh) == 0 {
				return "what it found has been told already"
			}
			sg.items = fresh
			return ""
		}
		if g.s == nil || g.s.globalBuilder == nil {
			return ""
		}
		w, _, ok := g.s.globalBuilder.FindWantByID(k.want)
		if !ok {
			return ""
		}
		es := w.ResultHistoryEntries()
		if len(es) == 0 || es[len(es)-1].ID == "" {
			return ""
		}
		key, words = answerEventKey(es[len(es)-1].ID), sg.Fact
	}
	wantType := ""
	if g.s != nil && g.s.globalBuilder != nil {
		if w, _, ok := g.s.globalBuilder.FindWantByID(k.want); ok {
			wantType = w.Metadata.Type
		}
	}
	n.noteEvent(k.want, wantType, key, words)
	if n.eventRead(k.want, key) {
		return "told already: " + key
	}
	sg.items = []string{key}
	return ""
}

// typeOfWant is the type of the want (none in a test without a server).
func (g *wantSuggester) typeOfWant(id string) string {
	if g.s == nil {
		return ""
	}
	if w := g.s.findWantByIDOrName(id); w != nil {
		return w.Metadata.Type
	}
	return ""
}
