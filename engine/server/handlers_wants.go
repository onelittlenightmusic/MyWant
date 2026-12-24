package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"io"
	"log"
	"maps"
	"net/http"
	"sort"
	"strings"
	"time"

	want_spec "github.com/onelittlenightmusic/want-spec"
	mywant "mywant/engine/core"

	"github.com/gorilla/mux"
	"gopkg.in/yaml.v3"
)

// alwaysVisibleSystemWantTypes are system-want types that still appear in the
// default want list despite IsSystemWant=true — currently only "robot", which
// must always show as a dashboard card, unlike control-plane system wants
// (gui_state/capability_manager/scheduler) that stay hidden from the UI.
var alwaysVisibleSystemWantTypes = map[string]bool{
	"robot": true,
	// A character's chat want is infrastructure the way the robot's is, and
	// visible for the same reason: it is the card you open by walking onto that
	// character, and a card the board never receives cannot be opened. It stays
	// out of the want LIST by its type's list-visible label, which is a
	// different question — where it should not appear, rather than who should
	// be told it exists.
	"character_chat": true,
	// A going-toggle tile is one shared want, but going itself is each
	// character's own state now (see character_motion_types.go's "going"
	// field) — the client colors that tile from the *viewer's own*
	// character, which means it has to be able to look their own
	// character_motion want up at all. Stays out of the want LIST the same
	// way character_chat does, by its type's own list-visible label; this is
	// only about whether the API tells anyone it exists.
	"character_motion": true,
}

// shouldHideSystemWant centralizes the include-system-wants filter used by
// every want-listing endpoint, carving out alwaysVisibleSystemWantTypes.
func shouldHideSystemWant(want *mywant.Want, includeSystemWants bool) bool {
	if includeSystemWants || !want.Metadata.IsSystemWant {
		return false
	}
	return !alwaysVisibleSystemWantTypes[want.Metadata.Type]
}

// isProtectedSystemWant reports whether a want must never be deleted or
// suspended via the API — system wants are always-on infrastructure
// (gui_state, scheduler, robot, ...), not user-managed tasks.
func (s *Server) isProtectedSystemWant(wantID string) bool {
	if s.globalBuilder == nil {
		return false
	}
	want, _, found := s.globalBuilder.FindWantByID(wantID)
	return found && want.Metadata.IsSystemWant
}

// dropProtectedWantIDs filters out IDs of protected system wants from a batch
// delete/suspend request, so the rest of the batch still proceeds.
func (s *Server) dropProtectedWantIDs(ids []string) []string {
	kept := make([]string, 0, len(ids))
	for _, id := range ids {
		if !s.isProtectedSystemWant(id) {
			kept = append(kept, id)
		}
	}
	return kept
}

// computeCollectionHash computes a stable hash over a sorted slice of want hashes.
func computeCollectionHash(hashes []string) string {
	sorted := make([]string, len(hashes))
	copy(sorted, hashes)
	sort.Strings(sorted)
	h := sha256.Sum256([]byte(strings.Join(sorted, ":")))
	return fmt.Sprintf("%x", h)[:16]
}

// wantHashEntry is a lightweight representation used by the /wants/hashes endpoint.
type wantHashEntry struct {
	ID        string `json:"id"`
	Hash      string `json:"hash"`
	UpdatedAt int64  `json:"updated_at"`
}

// listWantHashes returns only the ID+hash for every visible want.
// Clients can use If-None-Match against the collection ETag to skip the call entirely.
func (s *Server) listWantHashes(w http.ResponseWriter, r *http.Request) {
	includeSystemWants := strings.ToLower(r.URL.Query().Get("includeSystemWants")) == "true"
	includeCancelled := strings.ToLower(r.URL.Query().Get("includeCancelled")) == "true"

	wantsByID := make(map[string]*mywant.Want)

	if s.globalBuilder != nil {
		for _, want := range s.globalBuilder.GetAllWantStates() {
			wantsByID[want.Metadata.ID] = want
		}
	}

	entries := make([]wantHashEntry, 0, len(wantsByID))
	rawHashes := make([]string, 0, len(wantsByID))
	for _, want := range wantsByID {
		if shouldHideSystemWant(want, includeSystemWants) {
			continue
		}
		if !includeCancelled && want.GetStatus() == mywant.WantStatusCancelled {
			continue
		}
		h := mywant.CalculateWantHash(want)
		entries = append(entries, wantHashEntry{
			ID:        want.Metadata.ID,
			Hash:      h,
			UpdatedAt: want.Metadata.UpdatedAt,
		})
		rawHashes = append(rawHashes, h)
	}

	sort.Slice(entries, func(i, j int) bool { return entries[i].ID < entries[j].ID })
	// The client polls this to decide whether to refetch /wants; a thing
	// becoming named changes no want hash but does change the correlation the
	// full response carries, so it has to move this collection hash too.
	rawHashes = append(rawHashes, s.thingRelationFingerprint())
	collectionHash := computeCollectionHash(rawHashes)

	ifNoneMatch := strings.Trim(r.Header.Get("If-None-Match"), `"`)
	if ifNoneMatch != "" && ifNoneMatch == collectionHash {
		w.WriteHeader(http.StatusNotModified)
		return
	}

	w.Header().Set("ETag", `"`+collectionHash+`"`)
	s.JSONResponse(w, http.StatusOK, map[string]any{
		"collection_hash": collectionHash,
		"wants":           entries,
	})
}

func (s *Server) createWant(w http.ResponseWriter, r *http.Request) {
	// Read request body
	data, err := io.ReadAll(r.Body)
	if err != nil {
		s.JSONError(w, r, http.StatusBadRequest, "Failed to read body", err.Error())
		return
	}

	contentType := r.Header.Get("Content-Type")

	// A list as want-spec writes it: {apiVersion, kind: WantList, items}.
	var dtoWants []*want_spec.Want
	var parseErr error
	var list struct {
		APIVersion string            `json:"apiVersion" yaml:"apiVersion"`
		Kind       string            `json:"kind" yaml:"kind"`
		Items      []*want_spec.Want `json:"items" yaml:"items"`
	}
	if strings.Contains(contentType, "yaml") {
		_ = yaml.Unmarshal(data, &list)
	} else {
		_ = json.Unmarshal(data, &list)
	}
	if list.Kind == want_spec.ListKind(want_spec.WantKind) {
		if !s.checkKind(w, r, list.APIVersion, "", want_spec.WantKind) {
			return
		}
		dtoWants = list.Items
	} else if strings.Contains(contentType, "yaml") {
		// Else a bare array of wants.
		parseErr = yaml.Unmarshal(data, &dtoWants)
	} else {
		parseErr = json.Unmarshal(data, &dtoWants)
	}

	// Fallback: try parsing as a single want_spec.Want
	if parseErr != nil || len(dtoWants) == 0 {
		var singleDTO *want_spec.Want
		if strings.Contains(contentType, "yaml") {
			parseErr = yaml.Unmarshal(data, &singleDTO)
		} else {
			parseErr = json.Unmarshal(data, &singleDTO)
		}
		if parseErr != nil || singleDTO == nil {
			s.JSONError(w, r, http.StatusBadRequest, "Invalid request: must be a Want object or array of Wants", parseErr.Error())
			return
		}
		dtoWants = []*want_spec.Want{singleDTO}
	}

	// Each is a Want: one that says it is something else is refused.
	for _, d := range dtoWants {
		if d != nil && !s.checkKind(w, r, d.APIVersion, d.Kind, want_spec.WantKind) {
			return
		}
	}

	// Convert DTOs to runtime wants
	runtimeWants := mywant.WantDTOSliceToRuntime(dtoWants)

	// Resolve fromGlobalParam references in spec.when using parameters.yaml values
	if err := mywant.ResolveFromGlobalParams(runtimeWants); err != nil {
		s.JSONError(w, r, http.StatusBadRequest, "Failed to resolve fromGlobalParam", err.Error())
		return
	}

	if err := s.validateWantTypes(runtimeWants); err != nil {
		s.JSONError(w, r, http.StatusBadRequest, "Invalid want type", err.Error())
		return
	}
	if err := s.validateWantSpec(runtimeWants); err != nil {
		s.JSONError(w, r, http.StatusBadRequest, "Invalid want spec", err.Error())
		return
	}

	// Assign IDs
	for i, want := range runtimeWants {
		if want.Metadata.ID == "" {
			want.Metadata.ID = generateWantID()
			dtoWants[i].Metadata.ID = want.Metadata.ID
		}
	}

	// Run all creation hooks (OrderKey, WantTypeDefaults, CanvasCoordinate, …).
	// Hooks mutate runtimeWants in place; sync changes back to dtoWants afterward.
	allWantStates := s.globalBuilder.GetAllWantStates()
	allWantSlice := make([]*mywant.Want, 0, len(allWantStates))
	for _, w := range allWantStates {
		allWantSlice = append(allWantSlice, w)
	}
	if err := s.runWantCreationHooks(runtimeWants, allWantSlice); err != nil {
		s.JSONError(w, r, http.StatusBadRequest, "Want creation hook failed", err.Error())
		return
	}
	for i, want := range runtimeWants {
		dtoWants[i].Metadata.Labels = want.Metadata.Labels
		dtoWants[i].Metadata.OrderKey = want.Metadata.OrderKey
		dtoWants[i].Spec.Requires = want.Spec.Requires
	}

	executionID := generateWantID()
	execution := &WantExecution{
		ID:     executionID,
		Wants:  dtoWants,
		Status: "created",
	}
	s.wantsMu.Lock()
	s.wants[executionID] = execution
	s.wantsMu.Unlock()

	wantIDs, err := s.globalBuilder.AddWantsAsyncWithTracking(runtimeWants)
	if err != nil {
		s.wantsMu.Lock()
		delete(s.wants, executionID)
		s.wantsMu.Unlock()
		s.JSONError(w, r, http.StatusConflict, "Failed to add wants", err.Error())
		return
	}

	wantNames := []string{}
	for _, want := range runtimeWants {
		wantNames = append(wantNames, want.Metadata.Name)
	}
	s.globalBuilder.LogAPIOperation("POST", "/api/v1/wants", strings.Join(wantNames, ", "), "success", http.StatusCreated, "", fmt.Sprintf("Created %d want(s)", len(runtimeWants)))
	s.notifyWantCreated(runtimeWants)
	boardWantsChanged(wantIDs...)
	s.ScheduleKataAnnounce()

	s.JSONResponse(w, http.StatusCreated, map[string]any{
		"id":       executionID,
		"status":   execution.Status,
		"wants":    len(runtimeWants),
		"want_ids": wantIDs,
		"message":  "Wants created and added to execution queue",
	})
}

func (s *Server) listWants(w http.ResponseWriter, r *http.Request) {
	includeSystemWants := strings.ToLower(r.URL.Query().Get("includeSystemWants")) == "true"
	includeCancelled := strings.ToLower(r.URL.Query().Get("includeCancelled")) == "true"
	// The versions of one want: every want carries a series, and the GUI asks
	// for a want's siblings each time one is selected. Without this it fetched
	// the whole board (cancelled wants included) to keep a handful of them.
	series := r.URL.Query().Get("series")

	filters := mywant.WantFilters{
		Type:         r.URL.Query().Get("type"),
		Labels:       make(map[string]string),
		UsingFilters: make(map[string]string),
	}

	for _, label := range r.URL.Query()["label"] {
		parts := strings.SplitN(label, "=", 2)
		if len(parts) == 2 {
			filters.Labels[parts[0]] = parts[1]
		}
	}

	for _, u := range r.URL.Query()["using"] {
		parts := strings.SplitN(u, "=", 2)
		if len(parts) == 2 {
			filters.UsingFilters[parts[0]] = parts[1]
		}
	}

	wantsByID := make(map[string]*mywant.Want)

	if s.globalBuilder != nil {
		for _, want := range s.globalBuilder.GetAllWantStates() {
			wantsByID[want.Metadata.ID] = want
		}
	}

	// Derived kata labels are opt-in: working them out means evaluating every
	// kata against every constellation, which the canvas wants and a plain list
	// does not need to pay for.
	var kataLabels map[string]map[string]string
	if strings.ToLower(r.URL.Query().Get("kata")) == "true" {
		kataLabels = s.kataLabelsByWant()
	}

	// Compute collection ETag before building full responses
	rawHashes := make([]string, 0, len(wantsByID))
	if fp := kataLabelFingerprint(kataLabels); fp != "" {
		// A kata catching fire changes no want, so without this the client would
		// keep serving the unlit board from its cache.
		rawHashes = append(rawHashes, fp)
	}
	// A value becoming named (or a constellation changing) adds a
	// parameter/constellation correlation entry that CalculateWantHash cannot
	// see — those are folded in only at response time, not on the want itself.
	rawHashes = append(rawHashes, s.thingRelationFingerprint())
	for _, want := range wantsByID {
		if shouldHideSystemWant(want, includeSystemWants) {
			continue
		}
		if !includeCancelled && want.GetStatus() == mywant.WantStatusCancelled {
			continue
		}
		if !want.MatchesFilters(filters) {
			continue
		}
		if series != "" && want.Metadata.Series != series {
			continue
		}
		rawHashes = append(rawHashes, mywant.CalculateWantHash(want))
	}
	// A list carries its wants' answers only unless it asks for every history
	// (see historyScopeOf); the two are different bodies, so not one ETag.
	scope := historyScopeOf(r, historyResults)
	if scope == historyAll {
		rawHashes = append(rawHashes, "history="+historyAll)
	}
	collectionHash := computeCollectionHash(rawHashes)
	w.Header().Set("ETag", `"`+collectionHash+`"`)

	ifNoneMatch := strings.Trim(r.Header.Get("If-None-Match"), `"`)
	if ifNoneMatch != "" && ifNoneMatch == collectionHash {
		w.WriteHeader(http.StatusNotModified)
		return
	}

	if specForm(r) {
		docs := make([]want_spec.Want, 0, len(wantsByID))
		for _, want := range wantsByID {
			if shouldHideSystemWant(want, includeSystemWants) ||
				(!includeCancelled && want.GetStatus() == mywant.WantStatusCancelled) ||
				!want.MatchesFilters(filters) || (series != "" && want.Metadata.Series != series) {
				continue
			}
			docs = append(docs, wantDocument(want))
		}
		sort.Slice(docs, func(i, j int) bool { return docs[i].Metadata.ID < docs[j].Metadata.ID })
		s.writeDocument(w, r, http.StatusOK, specList(want_spec.WantKind, docs))
		return
	}

	allWants := make([]wantAPIResponse, 0, len(wantsByID))
	params := s.parameterCorrelationIndex()
	for _, want := range wantsByID {
		if shouldHideSystemWant(want, includeSystemWants) {
			continue
		}
		if !includeCancelled && want.GetStatus() == mywant.WantStatusCancelled {
			continue
		}
		if !want.MatchesFilters(filters) {
			continue
		}
		if series != "" && want.Metadata.Series != series {
			continue
		}
		resp := s.buildWantAPIResponseWith(want, false, params)
		resp.keepHistory(scope)
		if extra := kataLabels[want.Metadata.ID]; len(extra) > 0 {
			// The response's map is already its own copy (see buildWantAPIResponse);
			// merged into a fresh one all the same, so the kata labels never leak
			// back into anything else holding that copy.
			labels := make(map[string]string, len(resp.Metadata.Labels)+len(extra))
			maps.Copy(labels, resp.Metadata.Labels)
			maps.Copy(labels, extra)
			resp.Metadata.Labels = labels
		}
		allWants = append(allWants, resp)
	}

	sort.Slice(allWants, func(i, j int) bool {
		keyI, keyJ := allWants[i].Metadata.OrderKey, allWants[j].Metadata.OrderKey
		if keyI == "" {
			keyI = allWants[i].Metadata.ID
		}
		if keyJ == "" {
			keyJ = allWants[j].Metadata.ID
		}
		if keyI != keyJ {
			return keyI < keyJ
		}
		return allWants[i].Metadata.ID < allWants[j].Metadata.ID
	})

	s.JSONResponse(w, http.StatusOK, typedList(want_spec.WantKind, map[string]any{
		"timestamp":    time.Now().Format(time.RFC3339),
		"execution_id": fmt.Sprintf("api-dump-%d", time.Now().Unix()),
		"wants":        allWants,
	}))
}

// hierarchicalState groups state fields by their label classification.
// FinalResult is promoted to the top level for convenient access.
type hierarchicalState struct {
	FinalResult any            `json:"final_result,omitempty"`
	Current     map[string]any `json:"current,omitempty"`
	Goal        map[string]any `json:"goal,omitempty"`
	Plan        map[string]any `json:"plan,omitempty"`
	Internal    map[string]any `json:"internal,omitempty"`
}

// ExposableFieldInfo describes a state field that the want type has declared as exposable.
type ExposableFieldInfo struct {
	Name    string `json:"name"`
	Type    string `json:"type,omitempty"`
	SubType string `json:"subType,omitempty"`
}

// ImportableFieldInfo describes a state field the want type has declared as a
// slot it wants filled from elsewhere — the mirror of ExposableFieldInfo. Same
// shape on purpose: a reader that can draw one can draw the other.
type ImportableFieldInfo = ExposableFieldInfo

// enrichedCorrelationEntry mirrors want_spec.CorrelationEntry with an added
// RelationID and a Kind that distinguishes the three sorts of connection the
// canvas draws between the thing under attention and its neighbours:
//
//	"relation"      — a want↔want data dependency (import/expose/state access);
//	                  this is the only kind want_spec.CorrelationEntry carries,
//	                  and the default when Kind is empty.
//	"constellation" — the target shares a constellation/<name> label with this
//	                  want; the target may be a want or a thing.
//	"parameter"     — this want named a thing through one of its parameters
//	                  (`at: 国分寺`), or, on a thing's own relations list, a want
//	                  that named this thing.
//
// TargetKind ("want" by default, or "thing") and TargetID say what the other
// end is. For a want target TargetID equals WantID; for a thing target WantID
// is empty and TargetID is the thing id "<catalog>::<value>".
type enrichedCorrelationEntry struct {
	RelationID string   `json:"relationID,omitempty"`
	Kind       string   `json:"kind,omitempty"`
	WantID     string   `json:"wantID"`
	TargetKind string   `json:"targetKind,omitempty"`
	TargetID   string   `json:"targetID,omitempty"`
	Labels     []string `json:"labels"`
	Rate       int      `json:"rate"`
	DataType   string   `json:"dataType,omitempty"`
}

// apiMetadata mirrors mywant.Metadata for the API response, replacing Correlation with
// enrichedCorrelationEntry so each entry carries a RelationID.
type apiMetadata struct {
	mywant.Metadata
	Correlation []enrichedCorrelationEntry `json:"correlation,omitempty"`
}

// wantAPIResponse is the API-level representation of a Want with hierarchical state.
type wantAPIResponse struct {
	// apiVersion and kind (resource_form.go): said by a want handed alone,
	// left out of each want in a list (the list says it).
	APIVersion string          `json:"apiVersion,omitempty"`
	Kind       string          `json:"kind,omitempty"`
	Metadata   apiMetadata     `json:"metadata"`
	Spec       mywant.WantSpec `json:"spec"`
	// Status is how it is going, as want-spec's WantStatus: an object, its
	// phase ("reaching") — once the phase alone, a string.
	Status          *want_spec.WantStatus `json:"status,omitempty"`
	State           hierarchicalState     `json:"state"`
	StateTimestamps map[string]time.Time  `json:"state_timestamps,omitempty"`
	HiddenState     map[string]any        `json:"hidden_state,omitempty"`
	History         mywant.WantHistory    `json:"history"`
	// HistoryScope is "results" when History carries the answers alone — see
	// historyScopeOf. Absent when it is all of it.
	HistoryScope         string                      `json:"history_scope,omitempty"`
	ConnectivityMetadata mywant.ConnectivityMetadata `json:"connectivity_metadata,omitempty"`
	Hash                 string                      `json:"hash,omitempty"`
	// PollHash is the want's hash as GET /wants/hashes gives it — Hash with
	// no correlations folded in. What a poll compares, so a client that keeps
	// a want from a list can ask the hashes what changed since (the GUI's
	// first read of the board, from the copy it kept: 2026-12-24).
	PollHash         string                `json:"poll_hash,omitempty"`
	ExposableFields  []ExposableFieldInfo  `json:"exposable_fields,omitempty"`
	ImportableFields []ImportableFieldInfo `json:"importable_fields,omitempty"`
	// Included is what ?include= asked to come with it (wantIncludes).
	Included *wantIncluded `json:"included,omitempty"`
}

// wantIncluded is what a want's panel reads beside the want itself, sent with
// it when asked (GET /wants/{id}?include=results,type) — one answer where
// there were three, each a round trip of its own, two of them waiting on
// nothing but the panel having opened:
//
//	results  the same as GET /wants/{id}/results
//	type     the same as GET /want-types/{type}
type wantIncluded struct {
	Results any `json:"results,omitempty"`
	Type    any `json:"type,omitempty"`
}

// wantIncludes is what ?include= names (comma list): results, type.
func wantIncludes(r *http.Request) map[string]bool {
	out := map[string]bool{}
	for _, part := range strings.Split(r.URL.Query().Get("include"), ",") {
		if part = strings.TrimSpace(part); part != "" {
			out[part] = true
		}
	}
	return out
}

// include adds what was asked for to the response, and says what of it the
// want's hash does not already name (its type's definition), for the ETag.
func (s *Server) include(resp *wantAPIResponse, want *mywant.Want, asked map[string]bool) string {
	if len(asked) == 0 {
		return ""
	}
	inc := &wantIncluded{}
	extra := ""
	if asked["results"] {
		inc.Results = map[string]any{"data": want.GetAllState()}
	}
	if asked["type"] && s.wantTypeLoader != nil {
		name := want.Metadata.Type
		if def := s.wantTypeLoader.GetDefinition(name); def != nil {
			inc.Type = withSource(def, s.wantTypeLoader.GetOrigin(name))
			if b, err := json.Marshal(inc.Type); err == nil {
				extra = "-t" + fmt.Sprintf("%x", fnv32(b))
			}
		}
	}
	resp.Included = inc
	return extra
}

func fnv32(b []byte) uint32 {
	h := fnv.New32a()
	_, _ = h.Write(b)
	return h.Sum32()
}

// buildWantAPIResponse constructs a wantAPIResponse from a live Want, grouping state fields
// into current/goal/plan buckets. Unlabeled explicit state fields (including system-reserved
// fields like final_result) fall into the current bucket.
func (s *Server) buildWantAPIResponse(want *mywant.Want, includeConnectivity bool) wantAPIResponse {
	return s.buildWantAPIResponseWith(want, includeConnectivity, nil)
}

// buildWantAPIResponseWith is buildWantAPIResponse with the parameter
// correlations of every want already worked out (parameterCorrelationIndex) —
// what a list passes, so it works them out once rather than once per want.
// nil works out this want's alone.
func (s *Server) buildWantAPIResponseWith(want *mywant.Want, includeConnectivity bool, params map[string][]enrichedCorrelationEntry) wantAPIResponse {
	// One snapshot of the metadata, copied under the want's lock. The response
	// used to carry want.Metadata itself, so its labels map was the live want's
	// own and was read again, unlocked, when the response was encoded.
	md := want.GetMetadata()
	explicitState := want.GetExplicitState()
	current := make(map[string]any)
	goal := make(map[string]any)
	plan := make(map[string]any)
	internal := make(map[string]any)
	var finalResult any

	for k, v := range explicitState {
		if k == "final_result" {
			finalResult = v
			continue
		}
		label, hasLabel := want.StateLabels.Get(k)
		if !hasLabel {
			label = mywant.LabelNone
		}
		switch label {
		case mywant.LabelGoal:
			goal[k] = v
		case mywant.LabelPlan:
			plan[k] = v
		case mywant.LabelInternal:
			internal[k] = v
		default:
			// LabelCurrent, LabelNone (including system-reserved fields) → current
			current[k] = v
		}
	}

	// What this want's named parameters stand for, answered on the way out —
	// see resolveThingValues.
	for k, v := range s.resolveThingValues(want) {
		current[k] = v
	}

	exposableFields := s.exposableFieldsCache[md.Type]
	importableFields := s.importableFieldsCache[md.Type]

	// Build enriched correlation entries with RelationIDs.
	enrichedCorr := make([]enrichedCorrelationEntry, 0, len(md.Correlation))
	for _, ce := range md.Correlation {
		var relationID string
		for _, l := range ce.Labels {
			if strings.HasPrefix(l, "stateAccess/consumer:expose/") {
				// This want is the provider; compute ID from own ID + field name.
				fn := strings.TrimPrefix(l, "stateAccess/consumer:expose/")
				relationID = computeRelationID(md.ID, fn)
				break
			}
			if strings.HasPrefix(l, "stateAccess/provider:expose/") {
				// This want is the consumer; provider is ce.WantID.
				fn := strings.TrimPrefix(l, "stateAccess/provider:expose/")
				relationID = computeRelationID(ce.WantID, fn)
				break
			}
		}
		enrichedCorr = append(enrichedCorr, enrichedCorrelationEntry{
			RelationID: relationID,
			Kind:       "relation",
			WantID:     ce.WantID,
			TargetKind: "want",
			TargetID:   ce.WantID,
			Labels:     ce.Labels,
			Rate:       ce.Rate,
			DataType:   ce.DataType,
		})
	}
	// Constellation and parameter neighbours are not want↔want data
	// dependencies, so correlationPhase never sees them; they are derived here
	// from the label store and the live thing usage, and carried in the same
	// list under their own Kind.
	enrichedCorr = append(enrichedCorr, s.constellationCorrelationEntries(want)...)
	if params != nil {
		enrichedCorr = append(enrichedCorr, params[md.ID]...)
	} else {
		enrichedCorr = append(enrichedCorr, s.parameterCorrelationEntries(want)...)
	}
	meta := apiMetadata{Metadata: md, Correlation: enrichedCorr}

	resp := wantAPIResponse{
		Metadata:         meta,
		Spec:             *want.GetSpec(),
		Status:           &want_spec.WantStatus{Phase: string(want.GetStatus())},
		State:            hierarchicalState{FinalResult: finalResult, Current: current, Goal: goal, Plan: plan, Internal: internal},
		StateTimestamps:  want.GetStateTimestamps(),
		HiddenState:      want.GetHiddenState(),
		History:          want.BuildHistory(),
		Hash:             mywant.CalculateWantHash(want),
		ExposableFields:  exposableFields,
		ImportableFields: importableFields,
	}
	// Fold the derived correlation into the per-want hash too, so a single-want
	// GET's ETag busts when a parameter/constellation edge appears — same
	// reason as the collection ETag in listWants.
	resp.PollHash = resp.Hash
	if len(enrichedCorr) > 0 {
		sum := sha256.Sum256([]byte(resp.Hash + fmt.Sprintf("%v", enrichedCorr)))
		resp.Hash = fmt.Sprintf("%x", sum[:])
	}
	if includeConnectivity {
		resp.ConnectivityMetadata = want.ConnectivityMetadata
	}
	return resp
}

// History scopes — how much of a want's history a response carries.
//
// The board reads only a want's answers (resultHistory): its cards turn pages
// through them, its tiles and answer balls show them. The state, log, agent and
// parameter histories are what the details panel opens, and they are most of a
// want's weight — a robot's eight state snapshots ran to 290KB, sent again each
// time the board loaded. So a list carries answers only unless it asks for
// all, and a single want carries all unless it asks for answers only (the
// board's poll does).
const (
	historyAll     = "all"
	historyResults = "results"
)

// historyScopeOf is the scope ?history= asks for, or def when it names none.
func historyScopeOf(r *http.Request, def string) string {
	switch r.URL.Query().Get("history") {
	case historyAll:
		return historyAll
	case historyResults:
		return historyResults
	}
	return def
}

// keepHistory cuts the response's history down to scope. The hash is left as
// it is: it names the want, not the body, so a client that keeps both kinds
// keeps an ETag for each.
func (resp *wantAPIResponse) keepHistory(scope string) {
	if scope != historyResults {
		return
	}
	resp.History = mywant.WantHistory{ResultHistory: answerHeadings(resp.History.ResultHistory)}
	resp.HistoryScope = historyResults
}

// answerBodyBudget is how much of a want's past answers the board is sent
// whole, newest first. The newest answer and the current one always are.
//
// A want that keeps big answers made every read of it heavy: on fly a golf
// availability check kept 20 answers of 60KB, 1.2MB the want and most of a
// 5MB list, and each re-check (a new lastSeen) moved its hash, so the board
// read the 1.2MB again — too big to ride board_changed (2026-12-24). The past
// answers are read when a card turns back to them, one want at a time.
const answerBodyBudget = 16 << 10

// answerHeadings is the answers as the board is sent them: each with its
// ResultHash; the newest, the current and as many more as fit
// answerBodyBudget whole, the rest headings (Partial). A copy: the want's own
// entries are not touched.
func answerHeadings(entries []mywant.ResultHistoryEntry) []mywant.ResultHistoryEntry {
	if len(entries) == 0 {
		return entries
	}
	out := make([]mywant.ResultHistoryEntry, len(entries))
	used := 0
	for i := len(entries) - 1; i >= 0; i-- {
		e := entries[i]
		body, _ := json.Marshal(e.Result)
		sum := sha256.Sum256(body)
		e.ResultHash = hex.EncodeToString(sum[:8])
		size := len(body)
		if len(e.Fields) > 0 || len(e.Change) > 0 || len(e.Advice) > 0 {
			rest, _ := json.Marshal([]any{e.Fields, e.Change, e.Advice})
			size += len(rest)
		}
		if i == len(entries)-1 || e.Current || used+size <= answerBodyBudget {
			used += size
		} else {
			e.Result, e.Fields, e.Change, e.Advice = nil, nil, nil, nil
			e.Partial = true
		}
		out[i] = e
	}
	return out
}

func (s *Server) getWant(w http.ResponseWriter, r *http.Request) {
	wantID := mux.Vars(r)["id"]
	includeConnectivity := r.URL.Query().Get("connectivityMetadata") == "true"
	scope := historyScopeOf(r, historyAll)
	asked := wantIncludes(r)

	serveWantResponse := func(want *mywant.Want) {
		if specForm(r) {
			s.writeDocument(w, r, http.StatusOK, wantDocument(want))
			return
		}
		resp := s.buildWantAPIResponse(want, includeConnectivity)
		resp.APIVersion, resp.Kind = want_spec.ResourceAPIVersion, want_spec.WantKind
		resp.keepHistory(scope)
		etag := resp.Hash + s.include(&resp, want, asked)
		w.Header().Set("ETag", `"`+etag+`"`)
		ifNoneMatch := strings.Trim(r.Header.Get("If-None-Match"), `"`)
		if ifNoneMatch != "" && ifNoneMatch == etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		s.JSONResponse(w, http.StatusOK, resp)
	}

	if s.globalBuilder != nil {
		if want, _, found := s.globalBuilder.FindWantByID(wantID); found {
			serveWantResponse(want)
			return
		}
	}

	s.JSONError(w, r, http.StatusNotFound, "Want not found", "")
}

// getWantVoice answers what a want says when someone stands on its tile:
// {"say": "…", "mood": "joy"}, or {"say": null} when it has nothing to say.
// See core/want_voice.go — the line is the want type's to decide, and its mood
// is what the board plays as it comes up.
//
// A want with news not yet heard — an unread alert, the "!" over its tile —
// says that first, with "news": true: the one who walked over to see what it
// was is told, not greeted. Hearing it is reading it; the board marks it read.
//
// ?lang= is the language the one standing there reads the board in: the line's
// translation when one has been made (translate.go), else the line as it is —
// never waited for. The mood is the line's own, read from its Japanese.
func (s *Server) getWantVoice(w http.ResponseWriter, r *http.Request) {
	wantID := mux.Vars(r)["id"]
	lang := r.URL.Query().Get("lang")
	if s.globalBuilder == nil {
		s.JSONError(w, r, http.StatusNotFound, "Want not found", "")
		return
	}
	want, _, found := s.globalBuilder.FindWantByID(wantID)
	if !found {
		s.JSONError(w, r, http.StatusNotFound, "Want not found", "")
		return
	}
	if s.notifications != nil {
		if e := s.notifications.LatestUnreadAlert(wantID); e != nil && e.Message != "" {
			mood := e.Mood
			if mood == "" {
				mood = mywant.MoodOf(e.Message)
			}
			s.JSONResponse(w, http.StatusOK, map[string]any{"say": translatedOrHeard(e.Message, lang), "mood": mood, "news": true})
			return
		}
	}
	script := ""
	if s.wantTypeLoader != nil {
		script = s.wantTypeLoader.GetVoiceScript(want.GetMetadata().Type)
	}
	// ?character=: whom it speaks to — its script is handed their bond
	// (want_context.go).
	character := r.URL.Query().Get("character")
	line := mywant.WantVoiceFor(r.Context(), want, script, character)
	if line.Say == "" {
		s.JSONResponse(w, http.StatusOK, map[string]any{"say": nil})
		return
	}
	say := translatedOrHeard(line.Say, lang)
	// What it has to greet them with at this visit, made ahead
	// (want_greeting.go), in front of its line.
	if g := wantContexts.greeting(want.Metadata.ID, character); g != "" && character != "" {
		say = greetingSentence(translatedOrHeard(g, lang)) + " " + say
	}
	s.JSONResponse(w, http.StatusOK, map[string]any{"say": say, "mood": line.Mood})
}

// getWantGuideVoice is POST /api/v1/wants/{id}/voice/guide {guide, lang}:
// the lines the want's voice says along a way it is showing someone (see
// mywant.WantGuideVoice) — {"say": {"<moment>": "…"}}, each in lang when its
// translation has been made, else as it was said (never waited for).
func (s *Server) getWantGuideVoice(w http.ResponseWriter, r *http.Request) {
	wantID := mux.Vars(r)["id"]
	var body struct {
		Guide any    `json:"guide"`
		Lang  string `json:"lang"`
	}
	if err := DecodeRequest(r, &body); err != nil {
		s.JSONError(w, r, http.StatusBadRequest, "invalid request body", err.Error())
		return
	}
	if s.globalBuilder == nil {
		s.JSONError(w, r, http.StatusNotFound, "Want not found", "")
		return
	}
	want, _, found := s.globalBuilder.FindWantByID(wantID)
	if !found {
		s.JSONError(w, r, http.StatusNotFound, "Want not found", "")
		return
	}
	script := ""
	if s.wantTypeLoader != nil {
		script = s.wantTypeLoader.GetVoiceScript(want.GetMetadata().Type)
	}
	say := map[string]string{}
	for k, line := range mywant.WantGuideVoice(r.Context(), want, script, body.Guide) {
		say[k] = translatedOrHeard(line, body.Lang)
	}
	s.JSONResponse(w, http.StatusOK, map[string]any{"say": say})
}

func (s *Server) updateWant(w http.ResponseWriter, r *http.Request) {
	wantID := mux.Vars(r)["id"]
	var foundWant *mywant.Want

	if s.globalBuilder != nil {
		if want, _, found := s.globalBuilder.FindWantByID(wantID); found {
			foundWant = want
		}
	}

	if foundWant == nil {
		s.JSONError(w, r, http.StatusNotFound, "Want not found", "")
		return
	}

	var updatedWant *mywant.Want
	if err := DecodeDocument(r, &updatedWant, want_spec.WantKind); err != nil {
		s.JSONError(w, r, http.StatusBadRequest, "Invalid request", err.Error())
		return
	}

	// Detect unknown WantSpec fields — signals the client was built against a
	// newer want-spec than this engine.  Log a warning so operators can upgrade.
	if unknown := updatedWant.Spec.UnknownFields; len(unknown) > 0 {
		log.Printf("[WARN][want-spec drift] PUT /api/v1/wants/%s: unknown spec fields received: %v — client may be using a newer want-spec version than this engine", wantID, unknown)
	}

	updatedWant.Metadata.ID = foundWant.Metadata.ID
	// Who changed it, when the screen says (?by=): before it is changed.
	s.storyWantChangeBy(r, foundWant, updatedWant.Spec.Params, updatedWant.Metadata.Name)
	// Preserve metadata fields not supplied in the PUT body so partial updates don't
	// accidentally strip e.g. the name, type, labels, or ownerReferences.
	if updatedWant.Metadata.Name == "" {
		updatedWant.Metadata.Name = foundWant.Metadata.Name
	}
	if updatedWant.Metadata.Type == "" {
		updatedWant.Metadata.Type = foundWant.Metadata.Type
	}
	// A copy taken under the lock: foundWant is live, and its labels map is
	// both written concurrently and must not become shared with the update.
	foundLabels := foundWant.GetLabels()
	if updatedWant.Metadata.Labels == nil {
		updatedWant.Metadata.Labels = foundLabels
	}
	if updatedWant.Metadata.Annotations == nil {
		updatedWant.Metadata.Annotations = foundWant.GetAnnotations()
	}
	if updatedWant.Metadata.OwnerReferences == nil {
		updatedWant.Metadata.OwnerReferences = foundWant.Metadata.OwnerReferences
	}
	// Preserve spec fields not supplied in the PUT body so partial param updates don't
	// strip structural fields like Requires, Exposes, Imports, Using, FinalResultField, etc.
	// For slice/map fields we cannot distinguish "client sent []" from "client omitted the field"
	// (both deserialize to nil/len==0 due to omitempty).
	// Preserve only when the client sent a completely absent params map; for Exposes/Using/etc.
	// trust the client — an empty slice means "clear this field" (e.g. global param removal).
	if len(updatedWant.Spec.Requires) == 0 && foundWant.Spec.Requires != nil {
		updatedWant.Spec.Requires = foundWant.Spec.Requires
	}
	// Exposes: always trust the client value. An empty [] means intentional removal.
	// (Preserving would break global param drag-out which sends filtered/empty exposes.)
	if updatedWant.Spec.Imports == nil {
		updatedWant.Spec.Imports = foundWant.Spec.Imports
	}
	if len(updatedWant.Spec.Using) == 0 && foundWant.Spec.Using != nil {
		updatedWant.Spec.Using = foundWant.Spec.Using
	}
	if updatedWant.Spec.FinalResultField == "" {
		updatedWant.Spec.FinalResultField = foundWant.Spec.FinalResultField
	}

	// Game mode locks canvas tile positions — reject only if the x/y label
	// values actually changed (many unrelated PUTs, e.g. `params set`,
	// re-send the untouched canvas-x/-y labels as part of the full metadata).
	if s.config.InteractionMode == "game" {
		at := foundWant.GetAnnotations()
		if at[canvasLabelX] != updatedWant.Metadata.Annotations[canvasLabelX] ||
			at[canvasLabelY] != updatedWant.Metadata.Annotations[canvasLabelY] {
			s.JSONError(w, r, http.StatusConflict, "Tile movement is disabled in game mode", "")
			return
		}
	}

	s.commitWantUpdate(w, r, "PUT", wantID, updatedWant)
}

// commitWantUpdate is what PUT and PATCH do once the new want is settled:
// store it, record its SubType params as the creation hook does (so editing a
// want also feeds the suggestions), and tell everyone watching.
func (s *Server) commitWantUpdate(w http.ResponseWriter, r *http.Request, method, wantID string, updatedWant *mywant.Want) {
	// This change's ID: on its API log entry, and on the line of the restart
	// it causes (core/request_id.go).
	requestID := mywant.NewRequestID("q")
	// A datetime parameter given in words is read into its instant, as on
	// creation (DatetimeWordsHook).
	for _, hook := range s.wantCreationHooks {
		if hook.Name() == "datetime-words" {
			if err := hook.Run(updatedWant, nil, nil); err != nil {
				s.JSONError(w, r, http.StatusBadRequest, "Invalid parameter", err.Error())
				return
			}
			break
		}
	}
	if s.globalBuilder != nil {
		// With its state as it is now. The body is a want's metadata and
		// spec only, and applying the change puts the config copy's state in
		// place of the running want's — so without this, changing a want's
		// imports (the Wiring tab, a plugin's wiring) emptied its state, a
		// note's text and all.
		if live, _, found := s.globalBuilder.FindWantByID(wantID); found {
			mywant.StoreStateMulti(updatedWant, live.GetAllStateDeep())
		}
		updatedWant.SetChangeBy(requestID)
		s.globalBuilder.UpdateWant(updatedWant)
		s.globalBuilder.TriggerSave()
	}

	for _, hook := range s.wantCreationHooks {
		if hook.Name() == "memo" {
			_ = hook.Run(updatedWant, nil, nil)
			break
		}
	}

	s.globalBuilder.LogAPIRequest(requestID, method, "/api/v1/wants/{id}", wantID, "success", http.StatusOK, "", fmt.Sprintf("Updated want: %s", updatedWant.Metadata.Name))
	s.JSONResponse(w, http.StatusOK, updatedWant)
	boardWantsChanged(wantID)
	s.ScheduleKataAnnounce()
}

// patchWant changes some of a want's labels and params and leaves the rest:
// a JSON merge patch (RFC 7396), where null takes a key away —
//
//	PATCH /api/v1/wants/{id}
//	{"metadata": {"labels": {"mywant.io/archived": null}},
//	 "spec": {"params": {"to": "銀座"}}}
//
// PUT replaces the whole want, so a client that only meant to take the archive
// label off had to send everything back — and the label could not go through
// DELETE …/labels/{key} either, its "/" ending the path segment. Only labels
// and params: what else a want carries (requires, using, exposes…) is its
// structure, which PUT is for.
func (s *Server) patchWant(w http.ResponseWriter, r *http.Request) {
	wantID := mux.Vars(r)["id"]
	var foundWant *mywant.Want
	if s.globalBuilder != nil {
		if want, _, found := s.globalBuilder.FindWantByID(wantID); found {
			foundWant = want
		}
	}
	if foundWant == nil {
		s.JSONError(w, r, http.StatusNotFound, "Want not found", "")
		return
	}

	labelsPatch, annotationsPatch, paramsPatch, err := decodeWantPatch(r)
	if err != nil {
		s.JSONError(w, r, http.StatusBadRequest, "Invalid patch", err.Error())
		return
	}
	// Changed by a character (?as=, `mywant-guiex i change`): asked first
	// when theirs is a mind that asks, and kept in their story.
	as := strings.TrimSpace(r.URL.Query().Get("as"))
	if as != "" {
		if status, why := s.changeAllowed(r, as, foundWant, paramsPatch, labelsPatch); status != 0 {
			s.JSONError(w, r, status, "Not changed", why)
			return
		}
		defer s.storyWantChange(as, foundWant, paramsPatch, labelsPatch)
	}
	s.storyWantChangeBy(r, foundWant, paramsPatch, "")

	foundLabels := foundWant.GetLabels()
	labels := maps.Clone(foundLabels)
	if labels == nil {
		labels = map[string]string{}
	}
	for k, v := range labelsPatch {
		if v == nil {
			delete(labels, k)
		} else {
			labels[k] = *v
		}
	}
	spec := foundWant.GetSpec()
	if spec == nil {
		spec = &mywant.WantSpec{}
	}
	if len(paramsPatch) > 0 && spec.Params == nil {
		spec.Params = map[string]any{}
	}
	for k, v := range paramsPatch {
		if v == nil {
			delete(spec.Params, k)
		} else {
			spec.Params[k] = v
		}
	}

	foundAnnotations := foundWant.GetAnnotations()
	annotations := maps.Clone(foundAnnotations)
	if annotations == nil {
		annotations = map[string]string{}
	}
	for k, v := range annotationsPatch {
		if v == nil {
			delete(annotations, k)
		} else {
			annotations[k] = *v
		}
	}

	// Game mode locks canvas tile positions, as for PUT.
	if s.config.InteractionMode == "game" &&
		(foundAnnotations[canvasLabelX] != annotations[canvasLabelX] || foundAnnotations[canvasLabelY] != annotations[canvasLabelY]) {
		s.JSONError(w, r, http.StatusConflict, "Tile movement is disabled in game mode", "")
		return
	}

	updatedWant := &mywant.Want{Metadata: foundWant.GetMetadata(), Spec: *spec}
	updatedWant.Metadata.Labels = labels
	updatedWant.Metadata.Annotations = annotations
	s.commitWantUpdate(w, r, "PATCH", wantID, updatedWant)
}

// decodeWantPatch reads a want's merge patch: label values are strings or
// null, param values anything or null. Any other field is refused rather than
// dropped, so a client that meant to change it hears that it did not.
func decodeWantPatch(r *http.Request) (labels, annotations map[string]*string, params map[string]any, err error) {
	var body map[string]json.RawMessage
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		return nil, nil, nil, err
	}
	for top, raw := range body {
		var section map[string]json.RawMessage
		if err := json.Unmarshal(raw, &section); err != nil {
			return nil, nil, nil, fmt.Errorf("%s: %v", top, err)
		}
		for field, value := range section {
			switch top + "." + field {
			case "metadata.labels":
				if err := json.Unmarshal(value, &labels); err != nil {
					return nil, nil, nil, fmt.Errorf("metadata.labels: values are strings, or null to remove one: %v", err)
				}
			case "metadata.annotations":
				if err := json.Unmarshal(value, &annotations); err != nil {
					return nil, nil, nil, fmt.Errorf("metadata.annotations: values are strings, or null to remove one: %v", err)
				}
			case "spec.params":
				var raw map[string]json.RawMessage
				if err := json.Unmarshal(value, &raw); err != nil {
					return nil, nil, nil, fmt.Errorf("spec.params: %v", err)
				}
				params = make(map[string]any, len(raw))
				for k, v := range raw {
					var val any
					if err := json.Unmarshal(v, &val); err != nil {
						return nil, nil, nil, fmt.Errorf("spec.params.%s: %v", k, err)
					}
					params[k] = val // nil for null: removed
				}
			default:
				return nil, nil, nil, fmt.Errorf("%s.%s cannot be patched: only metadata.labels, metadata.annotations and spec.params (PUT replaces the rest)", top, field)
			}
		}
	}
	return labels, annotations, params, nil
}

func (s *Server) deleteWant(w http.ResponseWriter, r *http.Request) {
	wantID := mux.Vars(r)["id"]

	if s.isProtectedSystemWant(wantID) {
		s.JSONError(w, r, http.StatusForbidden, "System wants cannot be deleted", "")
		return
	}

	if s.globalBuilder != nil {
		if want, _, found := s.globalBuilder.FindWantByID(wantID); found {
			s.spillContainers([]string{wantID})
			want.SetStatus(mywant.WantStatusDeleting)
			s.globalBuilder.DeleteWantsAsyncWithTracking([]string{wantID})
			boardWantsChanged(wantID)
			s.ScheduleKataAnnounce()
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}
	s.JSONError(w, r, http.StatusNotFound, "Want not found", "")
}

func (s *Server) deleteWants(w http.ResponseWriter, r *http.Request) {
	idsParam := r.URL.Query().Get("ids")
	if idsParam != "" {
		wantIDs := s.dropProtectedWantIDs(strings.Split(idsParam, ","))
		if len(wantIDs) == 0 {
			s.JSONError(w, r, http.StatusForbidden, "System wants cannot be deleted", "")
			return
		}
		s.spillContainers(wantIDs)
		if err := s.globalBuilder.QueueWantDelete(wantIDs); err != nil {
			s.JSONError(w, r, http.StatusInternalServerError, "Batch deletion failed", err.Error())
			return
		}
		boardWantsChanged(wantIDs...)
		s.ScheduleKataAnnounce()
		s.JSONResponse(w, http.StatusAccepted, map[string]any{
			"message": "Batch deletion queued",
			"ids":     wantIDs,
		})
		return
	}
	s.handleBatchOperation(w, r, "delete")
}

// Batch operations
func (s *Server) suspendWant(w http.ResponseWriter, r *http.Request) {
	vars := mux.Vars(r)
	s.handleSingleLifecycle(w, r, vars["id"], "suspend")
}
func (s *Server) resumeWant(w http.ResponseWriter, r *http.Request) {
	vars := mux.Vars(r)
	s.handleSingleLifecycle(w, r, vars["id"], "resume")
}
func (s *Server) stopWant(w http.ResponseWriter, r *http.Request) {
	vars := mux.Vars(r)
	s.handleSingleLifecycle(w, r, vars["id"], "stop")
}
func (s *Server) startWant(w http.ResponseWriter, r *http.Request) {
	vars := mux.Vars(r)
	s.handleSingleLifecycle(w, r, vars["id"], "start")
}

func (s *Server) handleSingleLifecycle(w http.ResponseWriter, r *http.Request, wantID, operation string) {
	if operation == "suspend" && s.isProtectedSystemWant(wantID) {
		s.JSONError(w, r, http.StatusForbidden, "System wants cannot be suspended", "")
		return
	}

	var err error
	switch operation {
	case "suspend":
		err = s.globalBuilder.QueueWantSuspend([]string{wantID})
	case "resume":
		err = s.globalBuilder.QueueWantResume([]string{wantID})
	case "stop":
		err = s.globalBuilder.QueueWantStop([]string{wantID})
	case "start":
		err = s.globalBuilder.QueueWantStart([]string{wantID})
	case "restart":
		err = s.globalBuilder.QueueWantRestart([]string{wantID})
	}

	if err != nil {
		s.JSONError(w, r, http.StatusInternalServerError, "Operation failed", err.Error())
		return
	}

	s.globalBuilder.LogAPIOperation("POST", fmt.Sprintf("/api/v1/wants/{id}/%s", operation), wantID, "success", http.StatusAccepted, "", operation+" queued")
	s.JSONResponse(w, http.StatusAccepted, map[string]any{
		"message": operation + " operation queued",
		"wantId":  wantID,
	})
}

func (s *Server) suspendWants(w http.ResponseWriter, r *http.Request) {
	s.handleBatchOperation(w, r, "suspend")
}
func (s *Server) resumeWants(w http.ResponseWriter, r *http.Request) {
	s.handleBatchOperation(w, r, "resume")
}
func (s *Server) stopWants(w http.ResponseWriter, r *http.Request) {
	s.handleBatchOperation(w, r, "stop")
}
func (s *Server) startWants(w http.ResponseWriter, r *http.Request) {
	s.handleBatchOperation(w, r, "start")
}
func (s *Server) restartWant(w http.ResponseWriter, r *http.Request) {
	vars := mux.Vars(r)
	s.handleSingleLifecycle(w, r, vars["id"], "restart")
}
func (s *Server) restartWants(w http.ResponseWriter, r *http.Request) {
	s.handleBatchOperation(w, r, "restart")
}

func (s *Server) handleBatchOperation(w http.ResponseWriter, r *http.Request, operation string) {
	var body struct {
		IDs []string `json:"ids"`
	}
	if err := DecodeRequest(r, &body); err != nil {
		s.JSONError(w, r, http.StatusBadRequest, "Invalid request", err.Error())
		return
	}

	if operation == "delete" || operation == "suspend" {
		body.IDs = s.dropProtectedWantIDs(body.IDs)
		if len(body.IDs) == 0 {
			s.JSONError(w, r, http.StatusForbidden, "System wants cannot be "+operation+"d", "")
			return
		}
	}

	var err error
	switch operation {
	case "delete":
		err = s.globalBuilder.QueueWantDelete(body.IDs)
	case "suspend":
		err = s.globalBuilder.QueueWantSuspend(body.IDs)
	case "resume":
		err = s.globalBuilder.QueueWantResume(body.IDs)
	case "stop":
		err = s.globalBuilder.QueueWantStop(body.IDs)
	case "start":
		err = s.globalBuilder.QueueWantStart(body.IDs)
	case "restart":
		err = s.globalBuilder.QueueWantRestart(body.IDs)
	}

	if err != nil {
		s.JSONError(w, r, http.StatusInternalServerError, "Batch operation failed", err.Error())
		return
	}

	s.globalBuilder.LogAPIOperation("POST", "/api/v1/wants/"+operation, strings.Join(body.IDs, ","), "success", http.StatusAccepted, "", "Batch "+operation+" queued")
	s.JSONResponse(w, http.StatusAccepted, map[string]any{
		"message": "Batch " + operation + " operation queued",
		"count":   len(body.IDs),
	})
}

func (s *Server) getWantStatus(w http.ResponseWriter, r *http.Request) {
	wantID := mux.Vars(r)["id"]
	if want, _, found := s.globalBuilder.FindWantByID(wantID); found {
		s.JSONResponse(w, http.StatusOK, map[string]any{
			"id":     wantID,
			"status": string(want.GetStatus()),
		})
		return
	}
	s.JSONError(w, r, http.StatusNotFound, "Want not found", "")
}

func (s *Server) getWantResults(w http.ResponseWriter, r *http.Request) {
	wantID := mux.Vars(r)["id"]
	if want, _, found := s.globalBuilder.FindWantByID(wantID); found {
		s.JSONResponse(w, http.StatusOK, map[string]any{"data": want.GetAllState()})
		return
	}
	s.JSONError(w, r, http.StatusNotFound, "Want not found", "")
}

// updateWantOrder handles PUT /api/v1/wants/{id}/order
func (s *Server) updateWantOrder(w http.ResponseWriter, r *http.Request) {
	wantID := mux.Vars(r)["id"]
	var req struct {
		PreviousWantID string `json:"previousWantId"`
		NextWantID     string `json:"nextWantId"`
	}

	if err := DecodeRequest(r, &req); err != nil {
		s.JSONError(w, r, http.StatusBadRequest, "Invalid request body", err.Error())
		return
	}

	want, _, found := s.globalBuilder.FindWantByID(wantID)
	if !found {
		s.JSONError(w, r, http.StatusNotFound, "Want not found", "")
		return
	}

	// Heal any want that is missing an order key before reading the
	// neighbours' keys. GenerateOrderKeyBetween cannot tell "this neighbour has
	// no key" apart from "there is no neighbour on this side", so a keyless
	// neighbour made the dragged want jump past it to the end (or start) of the
	// list instead of landing where it was dropped.
	allStates := s.globalBuilder.GetAllWantStates()
	allWants := make([]*mywant.Want, 0, len(allStates))
	for _, existing := range allStates {
		allWants = append(allWants, existing)
	}
	mywant.SortWantsByOrderKey(allWants)
	for _, healed := range mywant.BackfillMissingOrderKeys(allWants) {
		s.globalBuilder.UpdateWant(healed)
	}

	var prevKey, nextKey string
	if req.PreviousWantID != "" {
		if pw, _, found := s.globalBuilder.FindWantByID(req.PreviousWantID); found && pw != nil {
			prevKey = pw.Metadata.OrderKey
		}
	}
	if req.NextWantID != "" {
		if nw, _, found := s.globalBuilder.FindWantByID(req.NextWantID); found && nw != nil {
			nextKey = nw.Metadata.OrderKey
		}
	}

	newOrderKey := mywant.GenerateOrderKeyBetween(prevKey, nextKey)
	want.Metadata.OrderKey = newOrderKey
	s.globalBuilder.UpdateWant(want)

	s.globalBuilder.LogAPIOperation("PUT", "/api/v1/wants/{id}/order", wantID, "success", http.StatusOK, "", fmt.Sprintf("Updated order key for want: %s", want.Metadata.Name))
	s.JSONResponse(w, http.StatusOK, map[string]any{
		"success":  true,
		"orderKey": newOrderKey,
		"wantId":   wantID,
	})
}
