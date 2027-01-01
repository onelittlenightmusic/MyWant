package server

// ride_flow.go — what a character does when what it came to tell is answered:
// its trigger's actions (want-spec CharacterTrigger.Actions), in order.
//
//	ride    — it asks the person to ride with it (its vehicle, spec.ride);
//	          declined, or not answered in rideAskWait, nothing more is done.
//	takeTo  — it walks to the want it told of, the person riding with it.
//	tour    — it takes them, riding, to each want what it told came from
//	          (its trigger's with, in order), saying there what it told of
//	          it; they are let down at the last. 止める stops it on the way.
//	ask     — it says to its own mind what to do of what it told (the
//	          words, {item.<field>} filled in), as the person would: a
//	          mind's character goes on to do it.
//	use     — it uses a capability of that want for them, one whose `by`
//	          lets a character (and whose needs hold: ride — they rode); what
//	          is shown is the capability's `auto`: the card opened full, the
//	          item it told of lit, its words, the page opened — guided there
//	          by it (guideBy: rider) or the robot.
//
// While a person is taken somewhere, nothing else is offered them: what
// would have been — a want they stand on, the robot, another character — is
// held (heldOffers), to be seen afterwards (GET /offers/held).
//
//	GET  /api/v1/rides?for=<person>          → {ride?}   the ride asked or under way
//	POST /api/v1/rides/{id} {"how": "ride" | "decline" | "stop"}   stop: at any line on the way (やめる, Escape) — not once there
//	GET  /api/v1/offers/held?for=<person>    → {held: [heldOffer]}
//	DELETE /api/v1/offers/held/{id}?for=<person>
//	PUT  /api/v1/characters/{id}/ride {"vehicle"}

import (
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	mywant "mywant/engine/core"

	"github.com/gorilla/mux"
	ws "github.com/onelittlenightmusic/want-spec"
	"go.opentelemetry.io/otel/attribute"
)

const (
	// rideAskWait: asked to ride and not answered in this long, it is not
	// taken up.
	rideAskWait = 2 * time.Minute
	// heldAtMost: offers held for one person, the oldest let go past it.
	heldAtMost = 20
	rideEvent  = "ride"
	autoEvent  = "character_auto"
	heldEvent  = "offers_held"
)

// rideFlow is a character taking a person somewhere, step by step.
type rideFlow struct {
	ID        string    `json:"id"`
	Character string    `json:"character"`
	Person    string    `json:"person"`
	Vehicle   string    `json:"vehicle"`
	WantID    string    `json:"wantId"`
	Items     []string  `json:"items,omitempty"`
	stops     []themeStop
	Phase     string    `json:"phase"` // asking | riding | there | off | stopped
	Say       string    `json:"say,omitempty"`
	At        time.Time `json:"at"`
	actions   []ws.TriggerAction
	trace     string
	answer    chan string
	rode      bool
	went      bool // 行きましょう said: a tour's next stops go on without it
	off       bool // let down where it took them
	// stop: closed when the person stops it (やめる, Escape) — at any line.
	stop     chan struct{}
	stopOnce *sync.Once // a pointer: a rideFlow is copied to be published
}

// halt stops f wherever it is (POST /rides/{id} {"how":"stop"}).
func (f *rideFlow) halt() { f.stopOnce.Do(func() { close(f.stop) }) }

// stopped says whether f has been stopped.
func (f *rideFlow) stopped() bool {
	select {
	case <-f.stop:
		return true
	default:
		return false
	}
}

// wait sleeps d unless f is stopped meanwhile: false when it was.
func (f *rideFlow) wait(d time.Duration) bool {
	select {
	case <-f.stop:
		return false
	case <-time.After(d):
		return true
	}
}

// heldOffer is an offer not made while its person was taken somewhere.
type heldOffer struct {
	ID     string    `json:"id"`
	Kind   string    `json:"kind"` // visit | visitor-offer | robot
	From   string    `json:"from"`
	Text   string    `json:"text"`
	WantID string    `json:"wantId,omitempty"`
	At     time.Time `json:"at"`
}

var rides = struct {
	sync.Mutex
	byPerson map[string]*rideFlow
	held     map[string][]heldOffer
	seq      int
}{byPerson: map[string]*rideFlow{}, held: map[string][]heldOffer{}}

// riding: person is being taken somewhere — nothing else is offered them.
func riding(person string) bool {
	rides.Lock()
	defer rides.Unlock()
	return rides.byPerson[person] != nil
}

// holdOffer keeps an offer not made to person, if they are being taken
// somewhere: whether it was held.
func holdOffer(person, kind, from, text, wantID string) bool {
	rides.Lock()
	defer rides.Unlock()
	if rides.byPerson[person] == nil {
		return false
	}
	for _, h := range rides.held[person] {
		if h.Kind == kind && h.From == from && h.Text == text {
			return true
		}
	}
	rides.seq++
	h := heldOffer{ID: fmt.Sprintf("held-%d-%d", time.Now().Unix(), rides.seq), Kind: kind, From: from, Text: text,
		WantID: wantID, At: time.Now()}
	list := append(rides.held[person], h)
	if len(list) > heldAtMost {
		list = list[len(list)-heldAtMost:]
	}
	rides.held[person] = list
	log.Printf("[ride] held for %s while taken: %s from %s", person, kind, from)
	go broadcastSSE(heldEvent, map[string]any{"person": person, "count": len(list)})
	return true
}

// triggerOf is c's trigger for what w was told by.
func triggerOf(c mywant.Character, w themeWord) (ws.CharacterTrigger, bool) {
	if c.Watch == nil {
		return ws.CharacterTrigger{}, false
	}
	for _, t := range c.Watch.Triggers {
		if t.WantType == w.WantType && t.Capability == w.Kind {
			return t, true
		}
	}
	return ws.CharacterTrigger{}, false
}

// actionsFor are what c does on how (yes, later) to what v told; none, nil.
func actionsFor(v *themeVisit, how string) []ws.TriggerAction {
	c, ok := mywant.GetCharacter(v.Character)
	if !ok || v.Word.WantID == "" {
		return nil
	}
	t, ok := triggerOf(*c, v.Word)
	if !ok || t.Actions == nil {
		return nil
	}
	switch how {
	case "yes":
		return t.Actions.Yes
	case "later":
		return t.Actions.Later
	}
	return nil
}

// startRide begins what c does for v's person on its answer: false when it
// does nothing (it goes back, as before).
func (s *Server) startRide(v *themeVisit, how string) bool {
	acts := actionsFor(v, how)
	if len(acts) == 0 {
		return false
	}
	vehicle := ws.RideVehiclePiggyback
	if c, ok := mywant.GetCharacter(v.Character); ok && c.Ride != nil && c.Ride.Vehicle != "" {
		vehicle = c.Ride.Vehicle
	}
	rides.Lock()
	if rides.byPerson[v.Person] != nil {
		rides.Unlock()
		return false
	}
	f := &rideFlow{ID: "ride-" + time.Now().UTC().Format("20060102T150405.000000000"), Character: v.Character,
		Person: v.Person, Vehicle: vehicle, WantID: v.Word.WantID, Items: v.Word.Items, stops: v.Word.Stops, At: time.Now(),
		actions: acts, trace: v.Trace, answer: make(chan string, 1), stop: make(chan struct{}), stopOnce: &sync.Once{}}
	rides.byPerson[v.Person] = f
	rides.Unlock()
	go s.runRide(f)
	return true
}

// runRide does f's actions in order; one not taken up ends it.
func (s *Server) runRide(f *rideFlow) {
	outcome := "done"
	defer func() {
		if f.stopped() {
			outcome = "stopped"
		}
		switch outcome {
		case "stopped":
			// Phase "stopped": nothing left to stop (no やめる under it), and
			// not "off" — the person is not taken on to the want.
			rides.Lock()
			f.Phase = "stopped"
			rides.Unlock()
			s.rideSayNow(f, "中止しました。")
			time.Sleep(ridePause) // seen and heard before it is gone
		case "done":
			s.rideSay(f, "では、また。")
		case "declined":
			s.rideSay(f, "わかりました。また今度。")
		}
		s.endRide(f, outcome)
	}()
	for _, a := range f.actions {
		if f.stopped() {
			return
		}
		switch a.Do {
		case ws.TriggerDoRide:
			if !s.askRide(f) {
				outcome = "declined"
				return
			}
		case ws.TriggerDoTakeTo:
			if !s.takeTo(f) {
				outcome = "not reached"
				return
			}
		case ws.TriggerDoTour:
			if !s.tour(f) {
				outcome = "not reached"
				return
			}
		case ws.TriggerDoUse:
			if !s.useFor(f, a.Arg) {
				outcome = "not used"
				return
			}
		case ws.TriggerDoAsk:
			if !s.askMind(f, a.Arg) {
				outcome = "not asked"
				return
			}
		default:
			log.Printf("[ride] %s: no such action %q", f.Character, a.Do)
		}
	}
}

func (s *Server) publishRide(f *rideFlow) {
	rides.Lock()
	snap := *f
	rides.Unlock()
	broadcastSSE(rideEvent, map[string]any{"person": f.Person, "ride": snap})
}

// askRide asks f's person to ride: whether they did.
func (s *Server) askRide(f *rideFlow) bool {
	rides.Lock()
	f.Phase, f.Say = "asking", rideAskWords(f.Vehicle)
	rides.Unlock()
	s.appendToCharacterChatIn(f.Character, f.Say, f.trace)
	s.publishRide(f)
	themeEvent(f.trace, "ride.asked", f.Character, f.Person, attribute.String("ride.vehicle", f.Vehicle))
	if !s.askRideOnly(f) {
		return false
	}
	s.setRiding(f.Person, f.Character)
	rides.Lock()
	f.Phase, f.rode, f.Say = "riding", true, ""
	rides.Unlock()
	s.publishRide(f)
	// Nothing said on getting on: a moment on the vehicle, then 行きましょう.
	f.wait(ridePause)
	return true
}

// askRideOnly waits for f's person's answer: whether they ride.
func (s *Server) askRideOnly(f *rideFlow) bool {
	select {
	case how := <-f.answer:
		themeEvent(f.trace, "ride."+how, f.Person, f.Character)
		if how != "ride" {
			return false
		}
	case <-time.After(rideAskWait):
		themeEvent(f.trace, "ride.unanswered", f.Person, f.Character)
		return false
	case <-f.stop:
		return false
	}
	return true
}

func rideAskWords(vehicle string) string {
	switch vehicle {
	case ws.RideVehicleSled:
		return "ソリに乗ってください。そこまで引いていきます。"
	case ws.RideVehicleCar, ws.RideVehicleGolfCart:
		return "乗ってください。そこまでお連れします。"
	}
	return "乗ってください。そこまでお連れします。"
}

// setRiding has person ride on mount ("" — off), as their page would.
func (s *Server) setRiding(person, mount string) {
	want := s.findWantByIDInAll(guiStateWantID)
	if want == nil {
		return
	}
	key := ridingKeyPrefix + person
	if mount == "" {
		want.DeleteState(key)
	} else {
		want.StoreState(key, mount)
		if !mywant.Contains(want.ProvidedStateFields, key) {
			want.ProvidedStateFields = append(want.ProvidedStateFields, key)
		}
	}
	resp := guiStateResponse{Seq: nextGUIStateSeq(), State: s.guiStateWithConfig(want)}
	go broadcastSSE("gui_state", resp)
}

// tour takes f's person, riding, to each of its stops in turn, saying there
// what was told of it; they are let down at the last (as takeTo does). A
// stop whose want is gone or has no cell is passed by; none reached: false.
func (s *Server) tour(f *rideFlow) bool {
	var stops []themeStop
	for _, st := range f.stops {
		if w, _, ok := s.globalBuilder.FindWantByID(st.WantID); ok {
			if _, _, ok := wantCell(w); ok {
				stops = append(stops, st)
			}
		}
	}
	if len(stops) == 0 {
		return false
	}
	for i, st := range stops {
		last := i == len(stops)-1
		rides.Lock()
		f.WantID, f.Items = st.WantID, st.Items
		rides.Unlock()
		if last {
			return s.takeTo(f) && s.sayAt(f, st.Text)
		}
		if !s.walkWith(f, i == 0) {
			return false
		}
		if !s.sayAt(f, st.Text) {
			return false
		}
	}
	return true
}

// sayAt says, at a stop of a tour, what was told of it: false when stopped.
func (s *Server) sayAt(f *rideFlow, words string) bool {
	if f.stopped() {
		return false
	}
	s.rideSay(f, words)
	return !f.stopped()
}

// walkWith walks f's character beside its want with its person riding on,
// not let down (a tour's stop on the way): whether it got there. first: just
// got on — a moment to see it, then 行きましょう.
func (s *Server) walkWith(f *rideFlow, first bool) bool {
	w, _, ok := s.globalBuilder.FindWantByID(f.WantID)
	if !ok {
		return false
	}
	x, y, ok := wantCell(w)
	if !ok {
		return false
	}
	to := themeSpot{x, y}
	if first && f.rode && !f.went {
		if !f.wait(rideSettle) {
			return false
		}
		s.rideSay(f, "行きましょう。")
		f.went = true
	}
	arrived := s.themeWalk(f.Character, func() (themeSpot, bool) { return to, !f.stopped() }, 1,
		func(themeSpot) bool { return !f.stopped() })
	themeEvent(f.trace, "ride.took", f.Character, f.Person, attribute.Bool("ride.arrived", arrived), attribute.String("ride.stop", f.WantID))
	return arrived && !f.stopped()
}

// takeTo walks f's character beside its want.
func (s *Server) takeTo(f *rideFlow) bool {
	w, _, ok := s.globalBuilder.FindWantByID(f.WantID)
	if !ok {
		return false
	}
	x, y, ok := wantCell(w)
	if !ok {
		return false
	}
	to := themeSpot{x, y}
	if f.rode && !f.went {
		// Got on: a moment to see it, then off they go — said, so it is known.
		if !f.wait(rideSettle) {
			return false
		}
		s.rideSay(f, "行きましょう。")
		f.went = true
	}
	arrived := s.themeWalk(f.Character, func() (themeSpot, bool) { return to, !f.stopped() }, 1,
		func(themeSpot) bool { return !f.stopped() })
	if f.stopped() {
		return false
	}
	themeEvent(f.trace, "ride.took", f.Character, f.Person, attribute.Bool("ride.arrived", arrived))
	if arrived {
		rides.Lock()
		f.Phase = "there"
		rides.Unlock()
		if f.rode {
			s.rideSay(f, "着きました。") // and let down at once
			// Let down onto the want itself. Phase "off" first: a person with a
			// tab is put there by the tab (it moves them onto WantID, as it
			// moved them along on the vehicle — useRideFollow), for a tab
			// numbers its own writes and takes no position pushed at it.
			rides.Lock()
			f.Phase, f.off = "off", true
			rides.Unlock()
			s.publishRide(f)
			s.setRiding(f.Person, "")
			// Without a tab, and for their story: the server puts them there.
			s.moveCharacterTo(f.Person, float64(to.x), float64(to.y))
		}
		s.publishRide(f)
	}
	return arrived
}

// How long it waits once they are on, and after saying something.
const (
	rideSettle = 1500 * time.Millisecond
	ridePause  = 2 * time.Second
)

// rideSay has f's character say words, as the ride goes.
func (s *Server) rideSay(f *rideFlow, words string) {
	if f.stopped() {
		return
	}
	rides.Lock()
	f.Say = words
	rides.Unlock()
	s.appendToCharacterChatIn(f.Character, words, f.trace)
	s.publishRide(f)
	themeEvent(f.trace, "ride.said", f.Character, f.Person, attribute.String("text.say", words))
	f.wait(ridePause) // every step said, and given time to be seen — unless stopped
}

// rideSayNow says words at once and goes on: its last line (中止しました).
func (s *Server) rideSayNow(f *rideFlow, words string) {
	rides.Lock()
	f.Say = words
	rides.Unlock()
	s.appendToCharacterChatIn(f.Character, words, f.trace)
	s.publishRide(f)
	themeEvent(f.trace, "ride.said", f.Character, f.Person, attribute.String("text.say", words))
}

// autoShown is what a capability used by a character shows (SSE
// character_auto): to its person's page.
type autoShown struct {
	Person     string            `json:"person"`
	Character  string            `json:"character"`
	WantID     string            `json:"wantId"`
	Capability string            `json:"capability"`
	Card       string            `json:"card,omitempty"`
	Highlight  string            `json:"highlight,omitempty"`
	Set        map[string]string `json:"set,omitempty"`
	Item       map[string]any    `json:"item,omitempty"`
	Say        string            `json:"say,omitempty"`
	Open       map[string]any    `json:"open,omitempty"`
	GuideBy    string            `json:"guideBy,omitempty"`
}

// useFor uses f's want's capability name for f's person: whether it could.
func (s *Server) useFor(f *rideFlow, name string) bool {
	w, _, ok := s.globalBuilder.FindWantByID(f.WantID)
	if !ok || w.WantTypeDefinition == nil {
		return false
	}
	var cp *mywant.WantCapabilityDef
	for i := range w.WantTypeDefinition.Capabilities {
		if w.WantTypeDefinition.Capabilities[i].Name == name {
			cp = &w.WantTypeDefinition.Capabilities[i]
		}
	}
	if why := mayUse(cp, f.rode); why != "" {
		log.Printf("[ride] %s may not use %s#%s for %s: %s", f.Character, w.Metadata.Type, name, f.Person, why)
		return false
	}
	item := autoItem(w, f.Items)
	out := autoShown{Person: f.Person, Character: f.Character, WantID: f.WantID, Capability: name}
	if a := cp.Auto; a != nil {
		out.Card = a.Card
		out.Highlight = fillItem(a.Highlight, item)
		if item != nil && out.Highlight != "" {
			out.Item = item.Fields
		}
		out.Say = fillItem(a.Say, item)
		if a.Open != nil {
			urlField, valuesField := firstNonEmptyStr(a.Open.URL, "url"), firstNonEmptyStr(a.Open.GotoValues, "goto_values")
			u, _ := itemField(item, urlField).(string)
			if u == "" && item == nil {
				// Told of no item: the want's own field (its sign-in page).
				u = mywant.GetState[string](w, urlField, "")
			}
			if u != "" {
				out.Open = map[string]any{"url": u, "goto_values": itemField(item, valuesField)}
			}
		}
		if a.GuideBy == ws.AutoGuideByRider {
			out.GuideBy = f.Character
		}
	}
	if out.Say != "" {
		// Said where the ride is seen, then done a moment after: what it does
		// is told before it is done.
		s.rideSay(f, out.Say)
	} else {
		s.rideSay(f, "やってみますね。")
	}
	if a := cp.Auto; a != nil && len(a.Set) > 0 {
		// As its own buttons would (PUT /states/{id}/{key}): the person said yes.
		for k, v := range a.Set {
			w.StoreState(k, fillItem(v, item))
			if w.StateLabels.Is(k, mywant.LabelPlan) {
				w.TriggerMonitorAgents()
			}
		}
		s.globalBuilder.TriggerSave()
		out.Set = a.Set
	}
	themeEvent(f.trace, "ride.used", f.Character, f.Person, attribute.String("ride.capability", name),
		attribute.String("ride.highlight", out.Highlight))
	broadcastSSE(autoEvent, out)
	if out.Set != nil || out.Open != nil {
		s.rideSay(f, "できました。")
	} // only shown — the person does it: nothing to say done
	log.Printf("[ride] %s used %s#%s for %s", f.Character, w.Metadata.Type, name, f.Person)
	return true
}

// mayUse says why a character may not use cp — "" when it may.
func mayUse(cp *mywant.WantCapabilityDef, rode bool) string {
	switch {
	case cp == nil:
		return "no such capability"
	case cp.By == nil || !cp.By.Character:
		return "its by does not let a character"
	}
	for _, n := range cp.By.Needs {
		if n == ws.TriggerDoRide && !rode {
			return "they did not ride"
		}
	}
	return ""
}

// askMind says to f's character's own mind the words, filled in with the
// item it told of, from the person who answered yes.
func (s *Server) askMind(f *rideFlow, words string) bool {
	w, _, ok := s.globalBuilder.FindWantByID(f.WantID)
	if !ok || strings.TrimSpace(words) == "" {
		return false
	}
	text := fillItem(words, autoItem(w, f.Items))
	if strings.Contains(text, "{item") {
		return false // the item is gone: not asked to do nothing
	}
	from := f.Person
	if p, ok := mywant.GetCharacter(f.Person); ok && p.Name != "" {
		from = p.Name
	}
	_, code, why := s.sayFromOutside(ws.Murmur{Spec: ws.MurmurSpec{
		From: ws.MurmurParty{Kind: ws.MurmurPartyOutside, Name: from},
		To:   &ws.MurmurParty{Kind: ws.MurmurPartyCharacter, ID: f.Character},
		Text: text,
	}})
	if code >= 300 {
		log.Printf("[ride] %s: ask: %s", f.Character, why)
		return false
	}
	themeEvent(f.trace, "ride.asked_mind", f.Character, f.Person, attribute.String("ride.ask", text))
	s.rideSay(f, "取りかかりますね。")
	return true
}

// autoItem is the item of w's answer the first of keys names; nil if none.
type answerItem struct {
	Key    string
	Fields map[string]any
}

func autoItem(w *mywant.Want, keys []string) *answerItem {
	if len(keys) == 0 {
		return nil
	}
	es := w.ResultHistoryEntries()
	for i := len(es) - 1; i >= 0; i-- {
		// The answer, else a list among its fields (a tell's items: emails).
		lists := []any{es[i].Result}
		for _, f := range es[i].Fields {
			lists = append(lists, f)
		}
		for _, l := range lists {
			list, _ := l.([]any)
			for _, v := range list {
				if mywant.ItemKey(v) == keys[0] {
					m, _ := v.(map[string]any)
					return &answerItem{Key: keys[0], Fields: m}
				}
			}
		}
	}
	return &answerItem{Key: keys[0]}
}

func itemField(it *answerItem, f string) any {
	if it == nil || it.Fields == nil {
		return nil
	}
	return it.Fields[strings.TrimPrefix(f, "item.")]
}

// fillItem fills {item} with the item's key and {item.<field>} with its fields.
func fillItem(s string, it *answerItem) string {
	if s == "" {
		return ""
	}
	if it == nil {
		return strings.ReplaceAll(s, "{item}", "")
	}
	out := strings.ReplaceAll(s, "{item}", it.Key)
	for k, v := range it.Fields {
		out = strings.ReplaceAll(out, "{item."+k+"}", fmt.Sprint(v))
	}
	return out
}

// endRide ends f: the person gets off where they are, the character goes
// back to where it stood, and what was held is told of.
func (s *Server) endRide(f *rideFlow, outcome string) {
	rides.Lock()
	if rides.byPerson[f.Person] == f {
		delete(rides.byPerson, f.Person)
	}
	held := len(rides.held[f.Person])
	rides.Unlock()
	if f.rode && !f.off {
		s.setRiding(f.Person, "")
	}
	themeEvent(f.trace, "ride."+strings.ReplaceAll(outcome, " ", "_"), f.Character, f.Person)
	broadcastSSE(rideEvent, map[string]any{"person": f.Person, "ended": f.ID, "outcome": outcome})
	if held > 0 {
		broadcastSSE(heldEvent, map[string]any{"person": f.Person, "count": held})
	}
	log.Printf("[ride] %s and %s: %s (%d held)", f.Character, f.Person, outcome, held)
	lockThemes()
	themes.away[f.Character] = true
	themes.Unlock()
	go func() {
		defer func() {
			lockThemes()
			delete(themes.away, f.Character)
			themes.Unlock()
		}()
		if home, ok := s.rideHome(f.Character); ok {
			s.themeWalk(f.Character, func() (themeSpot, bool) { return home, true }, 0, nil)
		}
	}()
}

// rideHome is where c goes back to: beside the want type it watches.
func (s *Server) rideHome(c string) (themeSpot, bool) {
	ch, ok := mywant.GetCharacter(c)
	if !ok || ch.Watch == nil || ch.Watch.Beside == "" {
		return themeSpot{}, false
	}
	for _, w := range s.globalBuilder.GetWants() {
		if w.Metadata.Type == ch.Watch.Beside {
			if x, y, ok := wantCell(w); ok {
				if x, y, ok = spiralFreeCell(x, y, 1, s.themeFree(c)); ok {
					return themeSpot{x, y}, true
				}
			}
		}
	}
	return themeSpot{}, false
}

// GET /api/v1/rides?for=<person>
func (s *Server) getRide(w http.ResponseWriter, r *http.Request) {
	person := r.URL.Query().Get("for")
	rides.Lock()
	var out *rideFlow
	if f := rides.byPerson[person]; f != nil {
		c := *f
		out = &c
	}
	rides.Unlock()
	s.JSONResponse(w, http.StatusOK, map[string]any{"ride": out})
}

// POST /api/v1/rides/{id} {"how": "ride" | "decline" | "stop"}
func (s *Server) answerRide(w http.ResponseWriter, r *http.Request) {
	id := mux.Vars(r)["id"]
	var body struct {
		How string `json:"how"`
	}
	if !s.decodeBody(w, r, &body) {
		return
	}
	if body.How != "ride" && body.How != "decline" && body.How != "stop" {
		s.JSONError(w, r, http.StatusBadRequest, "how is ride, decline or stop", body.How)
		return
	}
	rides.Lock()
	var f *rideFlow
	for _, x := range rides.byPerson {
		// stop: on the way only — once there (着きました) it is not stopped.
		if x.ID == id && (x.Phase == "asking" || (body.How == "stop" && x.Phase == "riding")) {
			f = x
		}
	}
	rides.Unlock()
	if f != nil && body.How == "stop" {
		f.halt()
		s.JSONResponse(w, http.StatusOK, map[string]any{"ok": true})
		return
	}
	if f == nil {
		s.JSONError(w, r, http.StatusNotFound, "No ride asked", id)
		return
	}
	select {
	case f.answer <- body.How:
	default:
	}
	s.JSONResponse(w, http.StatusOK, map[string]any{"ok": true})
}

// GET /api/v1/offers/held?for=<person>
func (s *Server) listHeldOffers(w http.ResponseWriter, r *http.Request) {
	person := r.URL.Query().Get("for")
	rides.Lock()
	out := append([]heldOffer{}, rides.held[person]...)
	rides.Unlock()
	s.JSONResponse(w, http.StatusOK, map[string]any{"held": out})
}

// DELETE /api/v1/offers/held/{id}?for=<person>: seen, let go.
func (s *Server) dropHeldOffer(w http.ResponseWriter, r *http.Request) {
	person, id := r.URL.Query().Get("for"), mux.Vars(r)["id"]
	rides.Lock()
	list := rides.held[person]
	for i, h := range list {
		if h.ID == id {
			rides.held[person] = append(list[:i:i], list[i+1:]...)
			break
		}
	}
	n := len(rides.held[person])
	rides.Unlock()
	broadcastSSE(heldEvent, map[string]any{"person": person, "count": n})
	s.JSONResponse(w, http.StatusOK, map[string]any{"ok": true})
}

// PUT /api/v1/characters/{id}/ride {"vehicle"}: "" or piggyback — none.
func (s *Server) setCharacterRide(w http.ResponseWriter, r *http.Request) {
	id := mux.Vars(r)["id"]
	var body struct {
		Vehicle string `json:"vehicle"`
	}
	if !s.decodeBody(w, r, &body) {
		return
	}
	var ride *mywant.CharacterRide
	switch body.Vehicle {
	case "", ws.RideVehiclePiggyback:
	default:
		if !mywant.Contains(ws.RideVehicles, body.Vehicle) {
			s.JSONError(w, r, http.StatusBadRequest, "vehicle is one of "+strings.Join(ws.RideVehicles, ", "), body.Vehicle)
			return
		}
		ride = &mywant.CharacterRide{Vehicle: body.Vehicle}
	}
	c, ok := mywant.SetCharacterRide(id, ride)
	if !ok {
		s.JSONError(w, r, http.StatusNotFound, "Character not found", id)
		return
	}
	go broadcastSSE("character_changed", id)
	s.writeDocument(w, r, http.StatusOK, c.Document())
}
