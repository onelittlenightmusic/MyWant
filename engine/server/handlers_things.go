package server

import (
	"errors"
	ws "github.com/onelittlenightmusic/want-spec"
	"net/http"
	"os"
	"sort"
	"strconv"

	"github.com/gorilla/mux"

	mywant "mywant/engine/core"
)

// GET /api/v1/memo/suggestions/{subtype}
// Returns recorded values for a subtype, most-recent first.
// Query param: limit (default 20)
func (s *Server) getThingSuggestions(w http.ResponseWriter, r *http.Request) {
	subtype := mux.Vars(r)["subtype"]
	limit := 20
	if l := r.URL.Query().Get("limit"); l != "" {
		if v, err := strconv.Atoi(l); err == nil && v > 0 {
			limit = v
		}
	}
	suggestions := s.thingStore.Suggestions(subtype, limit)
	if suggestions == nil {
		suggestions = []string{}
	}
	s.JSONResponse(w, http.StatusOK, map[string]any{
		"subtype":     subtype,
		"suggestions": suggestions,
	})
}

// ThingFull is everything about one remembered value, in one place.
//
// The catalogs on disk hold only names, so for a long time a client wanting to
// draw a thing had to fetch the names, then the data types for its icon and
// colour, then the labels for where it sits, then the usage for which wants
// name it, then the stats — five round trips and a catalog→type reverse lookup
// that ended up reimplemented in three different files. All of that is derived
// from state this server already holds, so it belongs in the one GET.
type ThingFull struct {
	// ID is the thing's own id ("thg-<uuid>") — the id used everywhere a thing
	// is referred to; it survives its catalog and its name changing.
	ID      string `json:"id"`
	Catalog string `json:"catalog"`
	Subtype string `json:"subtype"`
	Value   string `json:"value"`

	// AddedOrder is the thing's place among all things in the order they were
	// added (the store appends): 0 the first. CreatedAt is when, for one added
	// since that was kept. Together they sort newest first.
	AddedOrder int    `json:"addedOrder"`
	CreatedAt  string `json:"createdAt,omitempty"`

	Icon  string `json:"icon"`
	Color string `json:"color"`
	// Background is the subtype's picture name, if it has one — see
	// DataTypeInfo.Background. Absent for every kind that does not.
	Background string `json:"background,omitempty"`

	// Definitions are the names given to this value, by every character — the
	// ledger's word, not any one character's copy.
	Definitions []ThingDefinition `json:"definitions,omitempty"`
	Stats       *MemoStat         `json:"stats,omitempty"`
	// WantIDs are the live wants naming this value right now.
	WantIDs []string `json:"wantIDs,omitempty"`
	// ListWantIDs are those of them that name it as one of several — a stop on
	// a route rather than either end of it. The board draws those dashed.
	ListWantIDs []string          `json:"listWantIDs,omitempty"`
	Labels      map[string]string `json:"labels,omitempty"`
}

// GET /api/v1/things
// Every remembered value, whole: name, type, who named it, where it sits, and
// which wants are naming it.
func (s *Server) getThings(w http.ResponseWriter, r *http.Request) {
	all := s.thingFulls()
	if specForm(r) {
		s.writeDocument(w, r, http.StatusOK, specList(ws.ThingKind, all))
		return
	}
	s.JSONResponse(w, http.StatusOK, typedList(ws.ThingKind, map[string]any{"things": all}))
}

// GET /api/v1/things/{id}
// One thing, whole — as GET /things gives each.
func (s *Server) getThing(w http.ResponseWriter, r *http.Request) {
	id := mux.Vars(r)["id"]
	for _, t := range s.thingFulls() {
		if t.ID == id {
			s.writeDocument(w, r, http.StatusOK, typed(ws.ThingKind, t))
			return
		}
	}
	s.JSONError(w, r, http.StatusNotFound, "no such thing", id)
}

// thingFulls is every remembered value, whole, by catalog then value.
func (s *Server) thingFulls() []ThingFull {
	types := DataTypeDefinitions()

	usageByID := map[string][]string{}
	listByID := map[string][]string{}
	for _, u := range s.deriveThingUsage() {
		usageByID[u.ID] = u.WantIDs
		listByID[u.ID] = u.ListWantIDs
	}

	// Definitions are keyed by the name they gave, which is the catalog entry
	// itself: naming a value is what puts it in the catalog.
	defsByID := map[string][]ThingDefinition{}
	for _, d := range s.deriveThingDefinitions() {
		id := d.Catalog + "::" + d.Name
		defsByID[id] = append(defsByID[id], d)
	}

	stats := map[string]map[string]MemoStat{}
	if s.thingEvents != nil {
		stats = s.thingEvents.Stats()
	}
	// Where things in flight actually are, not where they last came to rest.
	labels := overlayThingMotion(s.thingLabels.All())

	out := []ThingFull{}
	for order, e := range s.thingStore.Entries() {
		if e.Value == "" {
			continue
		}
		subtype := keyToSubtype(e.Catalog)
		info := types[subtype]
		// Labels and usage hang off the thing's own id; definitions, stats and
		// usage are derived from what a want NAMED, which is a catalog and a
		// value, so those are still looked up by the pair.
		pair := e.Catalog + "::" + e.Value
		t := ThingFull{
			ID:          e.ID,
			Catalog:     e.Catalog,
			Subtype:     subtype,
			Value:       e.Value,
			AddedOrder:  order,
			CreatedAt:   e.CreatedAt,
			Icon:        info.Icon,
			Color:       info.Color,
			Background:  info.Background,
			Definitions: defsByID[pair],
			WantIDs:     usageByID[pair],
			ListWantIDs: listByID[pair],
			Labels:      labels[e.ID],
		}
		if t.Icon == "" {
			t.Icon = "Type"
		}
		if t.Color == "" {
			t.Color = "#64748b"
		}
		if st, ok := stats[e.Catalog][e.Value]; ok {
			t.Stats = &st
		}
		if s.thingReads != nil {
			if r, ok := s.thingReads.Get(e.Value); ok {
				if t.Stats == nil {
					t.Stats = &MemoStat{TopWantTypes: []WantTypeCount{}}
				}
				t.Stats.LastRead, t.Stats.ReadAs = r.LastRead, r.ReadAs
			}
		}
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Catalog != out[j].Catalog {
			return out[i].Catalog < out[j].Catalog
		}
		return out[i].Value < out[j].Value
	})
	return out
}

// GET /api/v1/memo/subtypes
// Backward-compat alias — redirects callers to /api/v1/datatypes response shape.
func (s *Server) getThingSubtypes(w http.ResponseWriter, r *http.Request) {
	s.JSONResponse(w, http.StatusOK, map[string]any{
		"subtypes": DataTypeDefinitions(),
	})
}

// GET /api/v1/memo/events
// Returns memo provenance events, most-recent first.
// Query params: limit (default 200); catalog + value to filter to one named value.
func (s *Server) getThingEvents(w http.ResponseWriter, r *http.Request) {
	limit := 200
	if l := r.URL.Query().Get("limit"); l != "" {
		if v, err := strconv.Atoi(l); err == nil && v > 0 {
			limit = v
		}
	}
	catalog := r.URL.Query().Get("catalog")
	value := r.URL.Query().Get("value")

	var events []ThingEvent
	if catalog != "" && value != "" {
		events = s.thingEvents.ForValue(catalog, value, limit)
	} else {
		events = s.thingEvents.All(limit)
	}
	if events == nil {
		events = []ThingEvent{}
	}
	s.JSONResponse(w, http.StatusOK, map[string]any{"events": events})
}

// getThingDefinitions handles GET /api/v1/things/definitions
//
// Every name in force, from every character — the ledger read back. This is
// what the frontend should ask for rather than walking each character's
// auraDefaults: a name belongs to the thing it names, not to the character
// who happened to give it.
//
// Marks made before the ledger carried NamedValue are folded in from
// characters.yaml, so nothing that was already named goes missing while both
// stores are in use. The ledger wins wherever they overlap.
func (s *Server) getThingDefinitions(w http.ResponseWriter, _ *http.Request) {
	s.JSONResponse(w, http.StatusOK, map[string]any{"definitions": s.deriveThingDefinitions()})
}

// deriveThingDefinitions is the derivation itself, shared with getThings so a
// caller never has to ask twice for the same answer.
// oldestThingEventAt is the earliest moment the ledger still remembers, used to
// date a definition it never recorded. Empty when the ledger is empty, where
// there is nothing to be older than.
func (s *Server) oldestThingEventAt() string {
	if s.thingEvents == nil {
		return ""
	}
	events := s.thingEvents.All(0) // newest first
	if len(events) == 0 {
		return ""
	}
	return events[len(events)-1].At
}

func (s *Server) deriveThingDefinitions() []ThingDefinition {
	defs := []ThingDefinition{}
	if s.thingEvents != nil {
		defs = s.thingEvents.Definitions()
	}

	at := make(map[string]int, len(defs))
	for i, d := range defs {
		at[d.CharacterID+"\x00"+d.Subtype+"\x00"+d.Name] = i
	}
	for _, c := range mywant.ListCharacters() {
		for _, mark := range c.AuraDefaults {
			if mark.Target.IsBinding() || mark.Target.Name == "" {
				continue
			}
			k := c.ID + "\x00" + mark.Target.Kind + "\x00" + mark.Target.Name
			if i, ok := at[k]; ok {
				// The ledger knows this name but was written before it carried
				// the value — fill it in rather than skipping, or a name that
				// predates NamedValue would read as pointing at nothing.
				if defs[i].Value == nil {
					defs[i].Value = mark.Value
				}
				continue
			}
			// A name the ledger has never heard of: one given before the ledger
			// existed, or one whose lines have since scrolled off the end of it
			// (see maxMemoEvents). The mark itself carries no time — a mark is a
			// standing fact, not an event — so the only honest answer to "when"
			// is the oldest moment still on record. That keeps it BEHIND
			// everything the ledger can date, which is the right way round: a
			// name of unknown age must not win a tie against one that can prove
			// when it was given.
			defs = append(defs, ThingDefinition{
				Catalog:       subtypeToKey(mark.Target.Kind),
				Subtype:       mark.Target.Kind,
				Name:          mark.Target.Name,
				Value:         mark.Value,
				At:            s.oldestThingEventAt(),
				CharacterID:   c.ID,
				CharacterName: c.Name,
			})
		}
	}

	// A name with nothing behind it is not a definition. These are names given
	// before the ledger recorded values and since taken back, so neither store
	// has the value any more — they would show up as a name pointing at
	// nothing. Dropped from what is in force, NOT from the ledger: the lines
	// recording that they were once named stay where they are.
	inForce := make([]ThingDefinition, 0, len(defs))
	for _, d := range defs {
		if d.Value == nil {
			continue
		}
		inForce = append(inForce, d)
	}
	return inForce
}

// GET /api/v1/memo/stats
// Per-value usage stats (count + lastUsed), derived from the event log, keyed
// by catalog then value.
func (s *Server) getThingStats(w http.ResponseWriter, r *http.Request) {
	s.JSONResponse(w, http.StatusOK, map[string]any{"stats": s.thingEvents.Stats()})
}

// POST /api/v1/things   body: {catalog, value}
// Remembers one value. Returns the thing, identity included.
func (s *Server) createThing(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Catalog string `json:"catalog"`
		Value   string `json:"value"`
	}
	if err := DecodeDocument(r, &body, ws.ThingKind); err != nil {
		s.JSONError(w, r, http.StatusBadRequest, "invalid request body", err.Error())
		return
	}
	if body.Catalog == "" || body.Value == "" {
		s.JSONError(w, r, http.StatusBadRequest, "catalog and value are required", "")
		return
	}
	catalog := body.Catalog
	if _, isSubtype := DataTypeDefinitions()[catalog]; isSubtype {
		catalog = subtypeToKey(catalog)
	}
	entry, err := s.thingStore.Add(catalog, body.Value)
	if err != nil {
		s.JSONError(w, r, http.StatusInternalServerError, "failed to save thing", err.Error())
		return
	}
	// Said out loud. A thing appearing is a change to what the city knows, and
	// the only listeners that could learn it before were ones that happened to
	// ask again — see the world-switch broadcast below, which was the sole
	// thing_changed until now.
	boardThingsChanged(entry.ID)
	s.JSONResponse(w, http.StatusOK, entry)
}

// PATCH /api/v1/things/{id}   body: {catalog?, value?}
//
// The operation the old whole-catalog PUT could not express: change what a
// thing is filed under, or what it is called, WITHOUT changing which thing it
// is. Everything pointing at it — where it sits on the board, which group it
// joined — is keyed by the id and so simply keeps pointing.
func (s *Server) patchThing(w http.ResponseWriter, r *http.Request) {
	id := mux.Vars(r)["id"]
	var body struct {
		Catalog string `json:"catalog"`
		Value   string `json:"value"`
	}
	if err := DecodeRequest(r, &body); err != nil {
		s.JSONError(w, r, http.StatusBadRequest, "invalid request body", err.Error())
		return
	}
	// Callers say either the catalog key ("landmarks", what the GUI has in
	// hand) or the subtype name ("landmark", what a person types). Normalise,
	// or the same move made from two places files the thing under two
	// different catalogs.
	catalog := body.Catalog
	if _, isSubtype := DataTypeDefinitions()[catalog]; isSubtype {
		catalog = subtypeToKey(catalog)
	}
	entry, err := s.thingStore.Update(id, catalog, body.Value)
	switch {
	case errors.Is(err, os.ErrNotExist):
		s.JSONError(w, r, http.StatusNotFound, "thing not found", id)
		return
	case errors.Is(err, os.ErrExist):
		s.JSONError(w, r, http.StatusConflict, "that catalog already holds that value", id)
		return
	case err != nil:
		s.JSONError(w, r, http.StatusInternalServerError, "failed to update thing", err.Error())
		return
	}
	s.JSONResponse(w, http.StatusOK, entry)
}

// DELETE /api/v1/things/{id}
func (s *Server) deleteThing(w http.ResponseWriter, r *http.Request) {
	id := mux.Vars(r)["id"]
	if err := s.thingStore.Delete(id); err != nil {
		s.JSONError(w, r, http.StatusInternalServerError, "failed to delete thing", err.Error())
		return
	}
	boardThingsChanged(id)
	s.JSONResponse(w, http.StatusOK, map[string]any{"message": "thing deleted", "id": id})
}

// PUT /api/v1/memo
// Replaces the entire memo with the provided map[string][]string.
//
// Kept for callers that still speak in whole catalogs. It cannot express
// identity — a value that moves between catalogs across two of these looks
// like a delete and an unrelated create — so the store preserves the id of any
// catalog/value pair that survives the write, and anything genuinely new gets
// a fresh one. Prefer POST/PATCH/DELETE above.
func (s *Server) putThings(w http.ResponseWriter, r *http.Request) {
	var data map[string][]string
	if err := DecodeRequest(r, &data); err != nil {
		s.JSONError(w, r, http.StatusBadRequest, "invalid request body", err.Error())
		return
	}
	if err := s.thingStore.Replace(data); err != nil {
		s.JSONError(w, r, http.StatusInternalServerError, "failed to save memo", err.Error())
		return
	}
	s.JSONResponse(w, http.StatusOK, map[string]any{"message": "memo updated"})
}

// sharedThingResult is one thing made from what was shared, as /things/share
// answers it: what it was read as, and what became of it.
type sharedThingResult struct {
	sharedThing
	ID      string `json:"id,omitempty"`
	Catalog string `json:"catalog,omitempty"`
	Icon    string `json:"icon,omitempty"`
	Color   string `json:"color,omitempty"`
	// Picture: the image the thing wears (its picture-url), so the device
	// that shared it can read it itself — the words and the file's metadata —
	// and keep the reading on the thing (picture-read), sparing the server.
	Picture string `json:"picture,omitempty"`
	Pinned  bool   `json:"pinned"`
	// Captured: added to the capture target's constellation (`capture`).
	Captured bool   `json:"captured,omitempty"`
	Error    string `json:"error,omitempty"`
}

type sharedContentRequest struct {
	URLs  []string `json:"urls"`
	Texts []string `json:"texts"`
	// Pin: put each thing on the board (mywant.io/canvas = "true", as the
	// GUI's pin does). Absent means yes — what is shared is wanted in sight.
	Pin *bool `json:"pin"`
	// Capture: also add each thing to the capture target's constellation
	// (capture_target.go). With no target, the things are still made and
	// pinned, and the answer says there was nowhere to capture them.
	Capture bool `json:"capture"`
	// Ask: the sender asks about what it captured itself — waits for the
	// proposals (GET /capture/proposals) and answers them — so the board
	// leaves them alone for a while (captureAskWait).
	Ask bool `json:"ask"`
}

var sharedContentClient = &http.Client{Timeout: peekTimeout}

// POST /api/v1/things/classify   body: {urls, texts}
//
// What /things/share would make, without making it: each link and text read
// as a thing of the subtype it is (thing_classify.go).
func (s *Server) classifySharedContent(w http.ResponseWriter, r *http.Request) {
	var body sharedContentRequest
	if err := DecodeRequest(r, &body); err != nil {
		s.JSONError(w, r, http.StatusBadRequest, "invalid request body", err.Error())
		return
	}
	types := DataTypeDefinitions()
	things := classifyShared(r.Context(), sharedContentClient, body.URLs, body.Texts)
	out := make([]sharedThingResult, 0, len(things))
	for _, t := range things {
		info := types[t.Subtype]
		out = append(out, sharedThingResult{sharedThing: t, Catalog: subtypeToKey(t.Subtype), Icon: info.Icon, Color: info.Color})
	}
	s.JSONResponse(w, http.StatusOK, map[string]any{"things": out})
}

// POST /api/v1/things/share   body: {urls, texts, pin?, capture?}
//
// What another app shared, made into things: each link and text read as the
// subtype it is (thing_classify.go), added — or found, when the catalog
// already holds it — and pinned on the board with no cell of its own, for the
// board to place. One thing failing does not stop the rest; its error is
// said in its entry.
//
// With `capture`, each is also added to the capture target's constellation —
// the answer carries `capture: {target}` then, or `captureError` when there
// is no target to capture into. A target not in a constellation yet names
// one now: the answer's `proposals` are the captures waiting for that name,
// for the sender to ask and answer (POST /capture/proposals/{thing}) —
// else the board asks.
func (s *Server) shareContent(w http.ResponseWriter, r *http.Request) {
	var body sharedContentRequest
	if err := DecodeRequest(r, &body); err != nil {
		s.JSONError(w, r, http.StatusBadRequest, "invalid request body", err.Error())
		return
	}
	pin := body.Pin == nil || *body.Pin
	types := DataTypeDefinitions()
	things := classifyShared(r.Context(), sharedContentClient, body.URLs, body.Texts)
	if len(things) == 0 {
		s.JSONError(w, r, http.StatusBadRequest, "nothing to make a thing of", "no link or text was shared")
		return
	}
	var target *CaptureTarget
	if body.Capture {
		target = captureTargets.Get()
	}
	pictures := picturesOf(r.Context(), sharedContentClient, things)
	out := make([]sharedThingResult, 0, len(things))
	proposals := []captureProposal{}
	for i, t := range things {
		info := types[t.Subtype]
		res := sharedThingResult{sharedThing: t, Catalog: subtypeToKey(t.Subtype), Icon: info.Icon, Color: info.Color}
		entry, err := s.thingStore.Add(res.Catalog, t.Value)
		if err != nil {
			res.Error = err.Error()
			out = append(out, res)
			continue
		}
		res.ID = entry.ID
		// A picture is drawn where it already is (picturesOf): the thing
		// keeps its URL as a label, never a copy.
		if pictures[i] != "" {
			if err := s.thingLabels.Set(entry.ID, thingPictureLabel, pictures[i]); err != nil {
				res.Error = err.Error()
			}
			res.Picture = pictures[i]
			// Its words read now, as it is saved (thing_picture_text.go).
			s.readThingPictureSoon(entry.ID, pictures[i])
		}
		if pin {
			if err := s.thingLabels.Set(entry.ID, thingCanvasPinLabel, "true"); err != nil {
				res.Error = err.Error()
			} else {
				res.Pinned = true
			}
		}
		if target != nil {
			if p := s.captureThing(entry.ID, target, body.Ask); p != nil {
				proposals = append(proposals, *p)
			}
			res.Captured = true
		}
		boardThingsChanged(entry.ID)
		out = append(out, res)
	}
	reply := map[string]any{"things": out}
	if body.Capture {
		if target != nil {
			reply["capture"] = target
			reply["proposals"] = proposals
		} else {
			reply["captureError"] = "no capture target"
		}
	}
	s.JSONResponse(w, http.StatusOK, reply)
}

// As a want is a resource (handlers_wants.go), so is a thing: besides list,
// create, update and delete above, one read whole (getThing), several deleted
// at once, a label put on and taken off, and the lot written out as YAML and
// read back in (matched by catalog and value, its labels laid on):
//
//	GET    /api/v1/things/{id}
//	PUT    /api/v1/things/{id}              {catalog, value} (as PATCH)
//	DELETE /api/v1/things?ids=a,b
//	POST   /api/v1/things/{id}/labels       {key, value}
//	PATCH  /api/v1/things/{id}/labels       {set?: {key: value}, remove?: [key]}
//	DELETE /api/v1/things/{id}/labels/{key}
//	POST   /api/v1/things/export[?ids=a,b]  YAML
//	POST   /api/v1/things/import            YAML

// exportedThing is a thing as written out and read back in.
type exportedThing struct {
	ID        string            `yaml:"id,omitempty" json:"id,omitempty"`
	Catalog   string            `yaml:"catalog" json:"catalog"`
	Value     string            `yaml:"value" json:"value"`
	CreatedAt string            `yaml:"createdAt,omitempty" json:"createdAt,omitempty"`
	Labels    map[string]string `yaml:"labels,omitempty" json:"labels,omitempty"`
}

// DELETE /api/v1/things?ids=a,b
func (s *Server) deleteThings(w http.ResponseWriter, r *http.Request) {
	ids := splitList(r.URL.Query().Get("ids"))
	if len(ids) == 0 {
		s.JSONError(w, r, http.StatusBadRequest, "ids are required", "?ids=a,b")
		return
	}
	var deleted, missing []string
	for _, id := range ids {
		if !s.thingKnown(id) {
			missing = append(missing, id)
			continue
		}
		if err := s.thingStore.Delete(id); err != nil {
			s.JSONError(w, r, http.StatusInternalServerError, "failed to delete thing", err.Error())
			return
		}
		deleted = append(deleted, id)
	}
	boardThingsChanged(deleted...)
	s.JSONResponse(w, http.StatusOK, map[string]any{"deleted": deleted, "missing": missing})
}

// POST /api/v1/things/{id}/labels  {key, value}
func (s *Server) addLabelToThing(w http.ResponseWriter, r *http.Request) {
	id := mux.Vars(r)["id"]
	var req struct{ Key, Value string }
	if err := DecodeRequest(r, &req); err != nil || req.Key == "" {
		s.JSONError(w, r, http.StatusBadRequest, "key is required", "")
		return
	}
	if !s.thingKnown(id) {
		s.JSONError(w, r, http.StatusNotFound, "no such thing", id)
		return
	}
	if err := s.thingLabels.Set(id, req.Key, req.Value); err != nil {
		s.JSONError(w, r, http.StatusInternalServerError, "failed to set label", err.Error())
		return
	}
	// A label is how a thing gets pinned to the canvas — the same kind of news
	// as being named.
	boardThingsChanged(id)
	// A thing given a picture has its words read (thing_picture_text.go).
	if req.Key == thingPictureLabel {
		s.readThingPictureSoon(id, req.Value)
	}
	s.JSONResponse(w, http.StatusOK, map[string]any{"id": id, "key": req.Key, "value": req.Value})
}

// DELETE /api/v1/things/{id}/labels/{key}
func (s *Server) removeLabelFromThing(w http.ResponseWriter, r *http.Request) {
	id, key := mux.Vars(r)["id"], mux.Vars(r)["key"]
	if !s.thingKnown(id) {
		s.JSONError(w, r, http.StatusNotFound, "no such thing", id)
		return
	}
	if err := s.thingLabels.Remove(id, key); err != nil {
		s.JSONError(w, r, http.StatusInternalServerError, "failed to remove label", err.Error())
		return
	}
	boardThingsChanged(id)
	s.JSONResponse(w, http.StatusOK, map[string]any{"id": id, "key": key})
}

// PATCH /api/v1/things/{id}/labels  {set?: {key: value}, remove?: [key]}
// Several labels at once — a tile moved is its x and its y — told to the
// board once rather than once a label.
func (s *Server) patchThingLabels(w http.ResponseWriter, r *http.Request) {
	id := mux.Vars(r)["id"]
	var req struct {
		Set    map[string]string `json:"set"`
		Remove []string          `json:"remove"`
	}
	if err := DecodeRequest(r, &req); err != nil {
		s.JSONError(w, r, http.StatusBadRequest, "invalid request body", err.Error())
		return
	}
	if !s.thingKnown(id) {
		s.JSONError(w, r, http.StatusNotFound, "no such thing", id)
		return
	}
	for k, v := range req.Set {
		if err := s.thingLabels.Set(id, k, v); err != nil {
			s.JSONError(w, r, http.StatusInternalServerError, "failed to set label", err.Error())
			return
		}
	}
	for _, k := range req.Remove {
		if err := s.thingLabels.Remove(id, k); err != nil {
			s.JSONError(w, r, http.StatusInternalServerError, "failed to remove label", err.Error())
			return
		}
	}
	boardThingsChanged(id)
	if v, ok := req.Set[thingPictureLabel]; ok {
		s.readThingPictureSoon(id, v)
	}
	s.JSONResponse(w, http.StatusOK, map[string]any{"id": id, "labels": s.thingLabels.Get(id)})
}

// POST /api/v1/things/export[?ids=a,b]
func (s *Server) exportThings(w http.ResponseWriter, r *http.Request) {
	only := map[string]bool{}
	for _, id := range splitList(r.URL.Query().Get("ids")) {
		only[id] = true
	}
	labels := s.thingLabels.All()
	out := []exportedThing{}
	for _, e := range s.thingStore.Entries() {
		if e.Value == "" || (len(only) > 0 && !only[e.ID]) {
			continue
		}
		out = append(out, exportedThing{ID: e.ID, Catalog: e.Catalog, Value: e.Value, CreatedAt: e.CreatedAt, Labels: labels[e.ID]})
	}
	writeYAML(w, out)
}

// POST /api/v1/things/import
func (s *Server) importThings(w http.ResponseWriter, r *http.Request) {
	var in []exportedThing
	if err := readYAML(r, &in); err != nil {
		s.JSONError(w, r, http.StatusBadRequest, "invalid YAML", err.Error())
		return
	}
	var ids []string
	for _, t := range in {
		if t.Catalog == "" || t.Value == "" {
			s.JSONError(w, r, http.StatusBadRequest, "catalog and value are required", t.ID)
			return
		}
		catalog := t.Catalog
		if _, isSubtype := DataTypeDefinitions()[catalog]; isSubtype {
			catalog = subtypeToKey(catalog)
		}
		entry, err := s.thingStore.AddWithID(t.ID, catalog, t.Value)
		if err != nil {
			s.JSONError(w, r, http.StatusInternalServerError, "failed to save thing", err.Error())
			return
		}
		for k, v := range t.Labels {
			_ = s.thingLabels.Set(entry.ID, k, v)
		}
		ids = append(ids, entry.ID)
	}
	boardThingsChanged(ids...)
	s.JSONResponse(w, http.StatusOK, map[string]any{"imported": ids})
}
