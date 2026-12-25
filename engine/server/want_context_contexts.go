package server

// want_context_contexts.go — a character's contexts: what it was told and
// what it answered, which outlive the model that answers for it.
//
// A character has one or more contexts, as kubectl has (create, use): each
// one history, and one in use. Everything its mind is told and answers goes
// into the context in use, by rule, every turn — a conversation, a question
// of the board's (an offer) — with when, from whom, and which mind answered;
// and what is read in (a memory folder, at create or import) goes in as what
// was told it. Nothing is left out and nothing is cut. Change the mind
// (characters mind) and the history goes on; change the context (use) and
// the mind goes on from another.
//
//	want-contexts/character-<id>/<context>.jsonl   one line a turn
//	want-contexts/character-<id>/current           the context in use (default: default)
//
// In the want-contexts folder, so it goes into the backup with the rest.
//
// What a turn is given back is a rule too (pastEntries): what in the context
// shares the most words with what is said now (contextPieces), not this
// conversation's own; and the latest few when its mind is not the one that
// answered last, or the context was just put in use — so whoever answers now
// takes up where it left off.
//
//	GET    /api/v1/characters/{id}/contexts                 → {current, contexts: [{name, entries, last_at}]}
//	POST   /api/v1/characters/{id}/contexts                 {name, entries?} → made
//	POST   /api/v1/characters/{id}/contexts/{name}/use      → put in use
//	GET    /api/v1/characters/{id}/contexts/{name}[?q=][&n=] → {entries, total}
//	POST   /api/v1/characters/{id}/contexts/{name}/entries  {entries} → read in
//	DELETE /api/v1/characters/{id}/contexts/{name}

import (
	"bufio"
	"encoding/json"
	"fmt"
	"mywant/engine/safefile"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	mywant "mywant/engine/core"
	"mywant/engine/types"

	"github.com/gorilla/mux"
)

const (
	// contextDefault is the context a character uses until it uses another.
	contextDefault = "default"
	// contextRelevant: how many earlier entries that fit a turn is given.
	contextRelevant = 3
	// contextOnSwitch: how many of the latest a new mind, or a context just
	// put in use, is given.
	contextOnSwitch = 5
	// contextThisConversation: entries this recent are the conversation
	// itself (the mind has them already), not given again.
	contextThisConversation = 30 * time.Minute
	// contextShown: how much of each entry a turn is given.
	contextShown = 160
	// contextMinShared: an entry shares at least this much with what is said
	// to be given (contextPieces' weights).
	contextMinShared = 1.0
)

// The kinds of entry.
const (
	entryChat     = "chat"     // told it in a conversation, and its answer
	entryBoard    = "board"    // a question of the board's (an offer), and its answer
	entryImported = "imported" // read in (a memory file): told it, no answer
)

var contextNameOK = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,40}$`)

// contextEntry is one turn of a context, as it is kept.
type contextEntry struct {
	At     string `json:"at"`
	Kind   string `json:"kind"`
	Mind   string `json:"mind,omitempty"`
	From   string `json:"from,omitempty"`
	Said   string `json:"said"`
	Answer string `json:"answer,omitempty"`
	Source string `json:"source,omitempty"`
}

var characterContexts struct {
	sync.Mutex
	cache map[string]contextCache // file → what was read, at what size
	// fresh: characters whose context was just put in use — the next turn
	// is given its latest.
	fresh map[string]bool
}

type contextCache struct {
	size int64
	all  []contextEntry
}

func contextsDir(character string) string {
	return filepath.Join(wantContexts.root(), "character-"+character)
}

func contextFile(character, name string) string {
	if name == contextDefault {
		moveOldAnswers(character)
	}
	return filepath.Join(contextsDir(character), name+".jsonl")
}

// moveOldAnswers: a character's answers kept before it had contexts
// (want-contexts/character-<id>.answers.jsonl) become its default context.
func moveOldAnswers(character string) {
	old := filepath.Join(wantContexts.root(), "character-"+character+".answers.jsonl")
	if _, err := os.Stat(old); err != nil {
		return
	}
	dst := filepath.Join(contextsDir(character), contextDefault+".jsonl")
	if _, err := os.Stat(dst); err == nil {
		return
	}
	if os.MkdirAll(contextsDir(character), 0o755) == nil {
		_ = os.Rename(old, dst)
	}
}

// currentContext is the context character uses.
func currentContext(character string) string {
	data, err := os.ReadFile(filepath.Join(contextsDir(character), "current"))
	if name := strings.TrimSpace(string(data)); err == nil && contextNameOK.MatchString(name) {
		return name
	}
	return contextDefault
}

// appendEntries adds entries to character's context name.
func appendEntries(character, name string, entries []contextEntry) error {
	characterContexts.Lock()
	defer characterContexts.Unlock()
	if err := os.MkdirAll(contextsDir(character), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(contextFile(character, name), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	for _, e := range entries {
		if e.At == "" {
			e.At = time.Now().Format(time.RFC3339)
		}
		data, err := json.Marshal(e)
		if err != nil {
			return err
		}
		if _, err := f.Write(append(data, '\n')); err != nil {
			return err
		}
	}
	return nil
}

// contextEntries is every entry of character's context name, oldest first
// (read again only when the file has grown).
func contextEntries(character, name string) []contextEntry {
	characterContexts.Lock()
	defer characterContexts.Unlock()
	path := contextFile(character, name)
	info, err := os.Stat(path)
	if err != nil {
		return nil
	}
	if c, ok := characterContexts.cache[path]; ok && c.size == info.Size() {
		return c.all
	}
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var all []contextEntry
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		var e contextEntry
		if json.Unmarshal(sc.Bytes(), &e) == nil {
			all = append(all, e)
		}
	}
	if characterContexts.cache == nil {
		characterContexts.cache = map[string]contextCache{}
	}
	characterContexts.cache[path] = contextCache{size: info.Size(), all: all}
	return all
}

// contextNames: character's contexts, by name.
func contextNames(character string) []string {
	files, _ := filepath.Glob(filepath.Join(contextsDir(character), "*.jsonl"))
	var out []string
	for _, f := range files {
		out = append(out, strings.TrimSuffix(filepath.Base(f), ".jsonl"))
	}
	sort.Strings(out)
	return out
}

// keepTurn is types.MindAnswered: one more entry in the context in use.
func (s *Server) keepTurn(_ *mywant.Want, self string, a types.MindAnswer) {
	if self == "" {
		return
	}
	kind := entryBoard
	if a.Chat {
		kind = entryChat
	}
	_ = appendEntries(self, currentContext(self), []contextEntry{{Kind: kind, Mind: a.Mind, From: a.From, Said: a.Said, Answer: a.Answer}})
}

// pastEntries: what a turn on said is given of a context (see the file's
// head); mind is the one answering now, fresh whether the context was just
// put in use.
func pastEntries(all []contextEntry, said, mind string, fresh bool, now time.Time) []contextEntry {
	if len(all) == 0 {
		return nil
	}
	seen := map[int]bool{}
	var out []contextEntry
	lastMind := ""
	for i := len(all) - 1; i >= 0; i-- {
		if all[i].Kind != entryImported {
			lastMind = all[i].Mind
			break
		}
	}
	if fresh || (lastMind != "" && lastMind != mind) {
		for i := max(0, len(all)-contextOnSwitch); i < len(all); i++ {
			seen[i] = true
			out = append(out, all[i])
		}
	}
	asked := contextPieces(said)
	type scored struct {
		i int
		n float64
	}
	var fit []scored
	for i, e := range all {
		if seen[i] {
			continue
		}
		if t, err := time.Parse(time.RFC3339, e.At); err == nil && e.Kind != entryImported && now.Sub(t) < contextThisConversation {
			continue
		}
		n := 0.0
		for p, w := range contextPieces(e.Said + " " + e.Answer) {
			if _, ok := asked[p]; ok {
				n += w
			}
		}
		if n >= contextMinShared {
			fit = append(fit, scored{i, n})
		}
	}
	sort.SliceStable(fit, func(a, b int) bool {
		if fit[a].n != fit[b].n {
			return fit[a].n > fit[b].n
		}
		return fit[a].i > fit[b].i
	})
	var picked []int
	for j := 0; j < len(fit) && j < contextRelevant; j++ {
		picked = append(picked, fit[j].i)
	}
	sort.Ints(picked)
	for _, i := range picked {
		out = append(out, all[i])
	}
	return out
}

// contextPieces: the words of s as they are matched, each with its weight —
// CJK in two-letter pieces (kanji or katakana only 1, with kana in it 0.5;
// kana only — て・ます・して — not at all), other words whole, lower case,
// two letters or more (1).
func contextPieces(s string) map[string]float64 {
	out := map[string]float64{}
	cjk := func(r rune) bool {
		return unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r) || r == 'ー'
	}
	kana := func(r rune) bool { return unicode.Is(unicode.Hiragana, r) }
	var run, word []rune
	flushRun := func() {
		for i := 0; i+1 < len(run); i++ {
			switch a, b := kana(run[i]), kana(run[i+1]); {
			case a && b:
			case a || b:
				out[string(run[i:i+2])] = 0.5
			default:
				out[string(run[i:i+2])] = 1
			}
		}
		run = run[:0]
	}
	flushWord := func() {
		if len(word) >= 2 {
			out[strings.ToLower(string(word))] = 1
		}
		word = word[:0]
	}
	for _, r := range s {
		switch {
		case cjk(r):
			flushWord()
			run = append(run, r)
		case unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-':
			flushRun()
			word = append(word, r)
		default:
			flushRun()
			flushWord()
		}
	}
	flushRun()
	flushWord()
	return out
}

// entriesText: entries as the lines a mind is given.
func entriesText(es []contextEntry) string {
	if len(es) == 0 {
		return ""
	}
	cut := func(s string) string {
		s = strings.Join(strings.Fields(s), " ")
		if r := []rune(s); len(r) > contextShown {
			return string(r[:contextShown]) + "…"
		}
		return s
	}
	var b strings.Builder
	b.WriteString("（このコンテキストの、前のやりとり）")
	for _, e := range es {
		when := e.At
		if t, err := time.Parse(time.RFC3339, e.At); err == nil {
			when = t.Format("1/2 15:04")
		}
		who := "盤面"
		if e.From != "" {
			who = characterName(e.From)
		}
		if e.Kind == entryImported {
			fmt.Fprintf(&b, "\n- %s %sから言われたこと:「%s」", when, who, cut(e.Said))
			continue
		}
		fmt.Fprintf(&b, "\n- %s %s「%s」→ あなた「%s」", when, who, cut(e.Said), cut(e.Answer))
		if e.Mind != "" {
			fmt.Fprintf(&b, "（%s）", e.Mind)
		}
	}
	return b.String()
}

// mindContext is types.MindContext: what the context in use holds that fits
// what is said (and its latest, to a new mind or a context just put in use).
func (s *Server) mindContext(self, _ string, said string) string {
	mind := brainOf(self)
	characterContexts.Lock()
	fresh := characterContexts.fresh[self]
	delete(characterContexts.fresh, self)
	characterContexts.Unlock()
	return entriesText(pastEntries(contextEntries(self, currentContext(self)), said, mind, fresh, time.Now()))
}

// ── the API ─────────────────────────────────────────────────────────────────

type contextEntryIn struct {
	Said   string `json:"said"`
	From   string `json:"from"`
	Source string `json:"source"`
}

func importedEntries(in []contextEntryIn) []contextEntry {
	var out []contextEntry
	for _, e := range in {
		if strings.TrimSpace(e.Said) == "" {
			continue
		}
		out = append(out, contextEntry{Kind: entryImported, From: strings.TrimSpace(e.From), Said: strings.TrimSpace(e.Said), Source: e.Source})
	}
	return out
}

func (s *Server) contextCharacter(w http.ResponseWriter, r *http.Request) (string, bool) {
	id := mux.Vars(r)["id"]
	if _, ok := mywant.GetCharacter(id); !ok {
		s.JSONError(w, r, http.StatusNotFound, "Character not found", id)
		return "", false
	}
	return id, true
}

func (s *Server) contextNamed(w http.ResponseWriter, r *http.Request, id string, mustExist bool) (string, bool) {
	name := mux.Vars(r)["name"]
	if !contextNameOK.MatchString(name) {
		s.JSONError(w, r, http.StatusBadRequest, "Bad context name", "lower-case letters, digits, - and _")
		return "", false
	}
	if mustExist {
		if _, err := os.Stat(contextFile(id, name)); err != nil && !(name == contextDefault) {
			s.JSONError(w, r, http.StatusNotFound, "No such context", name)
			return "", false
		}
	}
	return name, true
}

// listCharacterContexts handles GET /api/v1/characters/{id}/contexts.
func (s *Server) listCharacterContexts(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		s.handleOptions(w, r)
		return
	}
	id, ok := s.contextCharacter(w, r)
	if !ok {
		return
	}
	cur := currentContext(id)
	names := contextNames(id)
	has := false
	for _, n := range names {
		has = has || n == cur
	}
	if !has {
		names = append([]string{cur}, names...)
	}
	list := []map[string]any{}
	for _, n := range names {
		es := contextEntries(id, n)
		last := ""
		if len(es) > 0 {
			last = es[len(es)-1].At
		}
		list = append(list, map[string]any{"name": n, "entries": len(es), "last_at": last, "current": n == cur})
	}
	s.JSONResponse(w, http.StatusOK, map[string]any{"current": cur, "contexts": list})
}

// createCharacterContext handles POST /api/v1/characters/{id}/contexts.
func (s *Server) createCharacterContext(w http.ResponseWriter, r *http.Request) {
	id, ok := s.contextCharacter(w, r)
	if !ok {
		return
	}
	var body struct {
		Name    string           `json:"name"`
		Entries []contextEntryIn `json:"entries"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || !contextNameOK.MatchString(body.Name) {
		s.JSONError(w, r, http.StatusBadRequest, "Bad context name", "lower-case letters, digits, - and _")
		return
	}
	if _, err := os.Stat(contextFile(id, body.Name)); err == nil {
		s.JSONError(w, r, http.StatusConflict, "Context exists", body.Name)
		return
	}
	if err := appendEntries(id, body.Name, importedEntries(body.Entries)); err != nil {
		s.JSONError(w, r, http.StatusInternalServerError, "Not made", err.Error())
		return
	}
	s.JSONResponse(w, http.StatusOK, map[string]any{"name": body.Name, "entries": len(contextEntries(id, body.Name))})
}

// useCharacterContext handles POST /api/v1/characters/{id}/contexts/{name}/use:
// the character goes on from this context — a mind with a session starts a
// new one, and the next turn is given the context's latest.
func (s *Server) useCharacterContext(w http.ResponseWriter, r *http.Request) {
	id, ok := s.contextCharacter(w, r)
	if !ok {
		return
	}
	name, ok := s.contextNamed(w, r, id, true)
	if !ok {
		return
	}
	if err := os.MkdirAll(contextsDir(id), 0o755); err != nil {
		s.JSONError(w, r, http.StatusInternalServerError, "Not used", err.Error())
		return
	}
	if err := safefile.Write(filepath.Join(contextsDir(id), "current"), []byte(name+"\n"), 0o644); err != nil {
		s.JSONError(w, r, http.StatusInternalServerError, "Not used", err.Error())
		return
	}
	characterContexts.Lock()
	if characterContexts.fresh == nil {
		characterContexts.fresh = map[string]bool{}
	}
	characterContexts.fresh[id] = true
	characterContexts.Unlock()
	if mouth := s.characterMouth(id); mouth != nil {
		_, _ = types.ClearMindSession(mouth.Metadata.ID)
	}
	s.JSONResponse(w, http.StatusOK, map[string]any{"current": name})
}

// getCharacterContext handles GET /api/v1/characters/{id}/contexts/{name}:
// the latest n entries (default 20), or with q those a turn on q is given.
func (s *Server) getCharacterContext(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		s.handleOptions(w, r)
		return
	}
	id, ok := s.contextCharacter(w, r)
	if !ok {
		return
	}
	name, ok := s.contextNamed(w, r, id, true)
	if !ok {
		return
	}
	all := contextEntries(id, name)
	var out []contextEntry
	if q := strings.TrimSpace(r.URL.Query().Get("q")); q != "" {
		mind := ""
		if c, ok := mywant.GetCharacter(id); ok && c.Mind != nil {
			mind = c.Mind.Agent
		}
		out = pastEntries(all, q, mind, false, time.Now())
	} else {
		n, err := strconv.Atoi(r.URL.Query().Get("n"))
		if err != nil || n <= 0 {
			n = 20
		}
		out = all[max(0, len(all)-n):]
	}
	if out == nil {
		out = []contextEntry{}
	}
	s.JSONResponse(w, http.StatusOK, map[string]any{"name": name, "entries": out, "total": len(all)})
}

// importCharacterContext handles POST /api/v1/characters/{id}/contexts/{name}/entries.
func (s *Server) importCharacterContext(w http.ResponseWriter, r *http.Request) {
	id, ok := s.contextCharacter(w, r)
	if !ok {
		return
	}
	name, ok := s.contextNamed(w, r, id, false)
	if !ok {
		return
	}
	var body struct {
		Entries []contextEntryIn `json:"entries"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		s.JSONError(w, r, http.StatusBadRequest, "Invalid body", err.Error())
		return
	}
	es := importedEntries(body.Entries)
	if err := appendEntries(id, name, es); err != nil {
		s.JSONError(w, r, http.StatusInternalServerError, "Not read in", err.Error())
		return
	}
	s.JSONResponse(w, http.StatusOK, map[string]any{"name": name, "added": len(es), "entries": len(contextEntries(id, name))})
}

// deleteCharacterContext handles DELETE /api/v1/characters/{id}/contexts/{name};
// the one in use goes back to default.
func (s *Server) deleteCharacterContext(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		s.handleOptions(w, r)
		return
	}
	id, ok := s.contextCharacter(w, r)
	if !ok {
		return
	}
	name, ok := s.contextNamed(w, r, id, true)
	if !ok {
		return
	}
	characterContexts.Lock()
	err := os.Remove(contextFile(id, name))
	delete(characterContexts.cache, contextFile(id, name))
	characterContexts.Unlock()
	if err != nil && !os.IsNotExist(err) {
		s.JSONError(w, r, http.StatusInternalServerError, "Not deleted", err.Error())
		return
	}
	if currentContext(id) == name {
		_ = os.Remove(filepath.Join(contextsDir(id), "current"))
	}
	s.JSONResponse(w, http.StatusOK, map[string]any{"deleted": name, "current": currentContext(id)})
}

// brainOf is the brain (the model) character thinks with: its mind's agent;
// the robot's (Apple FM unless its label names another); and Apple FM for one
// acting as a robot — the robot's way, on the device's model.
func brainOf(character string) string {
	if character == robotCharacterID {
		agent, _ := robotMind()
		return agent
	}
	c, ok := mywant.GetCharacter(character)
	if !ok {
		return ""
	}
	if isRobotCharacter(*c) {
		return "mind_apple_fm"
	}
	if c.Mind != nil {
		return c.Mind.Agent
	}
	return ""
}

// keepRobotTurn keeps a turn the robot (or one acting as a robot) answered
// in that character's context in use, as every mind's turn is kept: what it
// was asked, by whom, its answer, and its brain.
func (s *Server) keepRobotTurn(t robotTurn) {
	if strings.TrimSpace(t.Answer) == "" {
		return
	}
	who := t.Body
	if who == "" {
		who = robotCharacterID
	}
	_ = appendEntries(who, currentContext(who), []contextEntry{{Kind: entryChat, Mind: brainOf(who),
		From: t.Character, Said: t.Question, Answer: t.Answer}})
}

// characterMouth is character's mouth: the robot's want for the robot, its
// chat want for any other.
func (s *Server) characterMouth(character string) *mywant.Want {
	if character == robotCharacterID {
		return s.findWantByIDOrName(robotCharacterID)
	}
	return s.findWantByIDOrName(characterChatWantName(character))
}
