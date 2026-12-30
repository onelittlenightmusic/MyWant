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
// Kept in state.db (they grow with use): table context_turns, a row a turn
// (id <character>/<context>/<number>, and <character>/<context>/ for the
// context itself, made with none); table context_current, the context each
// character uses (default: default). The files from before
// (want-contexts/character-<id>/<context>.jsonl, current, and the older
// character-<id>.answers.jsonl) are taken in at first use, renamed .imported.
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
	"log"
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
	cache map[string][]contextEntry // "<character>/<context>/" → its turns, as kept
	taken map[string]bool           // the store whose files were taken in (by dbDir)
	// fresh: characters whose context was just put in use — the next turn
	// is given its latest.
	fresh map[string]bool
}

// contextKey is the prefix of a context's rows.
func contextKey(character, name string) string { return character + "/" + name + "/" }

// contextTables are the turns and the context in use, the files from before
// taken in first (characterContexts held).
func contextTables() (turns, current *mywant.KeptTable, err error) {
	if turns, err = wantContexts.table("context_turns"); err != nil {
		return nil, nil, err
	}
	if current, err = wantContexts.table("context_current"); err != nil {
		return nil, nil, err
	}
	if characterContexts.taken == nil {
		characterContexts.taken = map[string]bool{}
	}
	if dir := wantContexts.dbDir(); !characterContexts.taken[dir] {
		characterContexts.taken[dir] = true
		takeInContextFiles(turns, current)
	}
	return turns, current, nil
}

// takeInContextFiles keeps the contexts kept as files before as rows.
func takeInContextFiles(turns, current *mywant.KeptTable) {
	root := wantContexts.root()
	// The answers kept before contexts were: the default context.
	olds, _ := filepath.Glob(filepath.Join(root, "character-*.answers.jsonl"))
	for _, old := range olds {
		ch := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(old), "character-"), ".answers.jsonl")
		if takeInContextFile(turns, ch, contextDefault, old) {
			_ = os.Rename(old, old+".imported")
		}
	}
	dirs, _ := filepath.Glob(filepath.Join(root, "character-*"))
	n := 0
	for _, dir := range dirs {
		if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
			continue
		}
		ch := strings.TrimPrefix(filepath.Base(dir), "character-")
		files, _ := filepath.Glob(filepath.Join(dir, "*.jsonl"))
		for _, f := range files {
			name := strings.TrimSuffix(filepath.Base(f), ".jsonl")
			if contextNameOK.MatchString(name) && takeInContextFile(turns, ch, name, f) {
				_ = os.Rename(f, f+".imported")
				n++
			}
		}
		cur := filepath.Join(dir, "current")
		if data, err := os.ReadFile(cur); err == nil {
			if name := strings.TrimSpace(string(data)); contextNameOK.MatchString(name) {
				if current.Put(ch, []byte(strconv.Quote(name))) == nil {
					_ = os.Rename(cur, cur+".imported")
				}
			}
		}
	}
	if n > 0 {
		log.Printf("[contexts] took %d contexts into state.db (kept as .imported)", n)
	}
}

// takeInContextFile adds the turns of a context file after those kept.
func takeInContextFile(turns *mywant.KeptTable, character, name, path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	var es []contextEntry
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		var e contextEntry
		if json.Unmarshal(sc.Bytes(), &e) == nil {
			es = append(es, e)
		}
	}
	_, err = putEntries(turns, character, name, es)
	return err == nil
}

// putEntries adds entries after a context's (made if it is not there); the
// entries as kept.
func putEntries(turns *mywant.KeptTable, character, name string, es []contextEntry) ([]contextEntry, error) {
	key := contextKey(character, name)
	n := len(turns.IDsWithPrefix(key))
	rows := []mywant.KeptRow{{ID: key, Data: []byte("{}")}} // the context itself
	if n == 0 {
		n = 1
	}
	kept := make([]contextEntry, 0, len(es))
	for _, e := range es {
		if e.At == "" {
			e.At = time.Now().Format(time.RFC3339)
		}
		data, err := json.Marshal(e)
		if err != nil {
			return nil, err
		}
		rows = append(rows, mywant.KeptRow{ID: fmt.Sprintf("%s%09d", key, n), Data: data})
		kept = append(kept, e)
		n++
	}
	return kept, turns.PutMany(rows)
}

// hasContext: character has a context of that name.
func hasContext(character, name string) bool {
	characterContexts.Lock()
	defer characterContexts.Unlock()
	turns, _, err := contextTables()
	return err == nil && len(turns.IDsWithPrefix(contextKey(character, name))) > 0
}

// currentContext is the context character uses.
func currentContext(character string) string {
	characterContexts.Lock()
	defer characterContexts.Unlock()
	_, current, err := contextTables()
	if err != nil {
		return contextDefault
	}
	name := contextDefault
	_ = current.EachWithPrefix(character, func(id string, data []byte) error {
		var n string
		if id == character && json.Unmarshal(data, &n) == nil && contextNameOK.MatchString(n) {
			name = n
		}
		return nil
	})
	return name
}

// useContext puts name in use for character.
func useContext(character, name string) error {
	characterContexts.Lock()
	defer characterContexts.Unlock()
	_, current, err := contextTables()
	if err != nil {
		return err
	}
	return current.Put(character, []byte(strconv.Quote(name)))
}

// appendEntries adds entries to character's context name.
func appendEntries(character, name string, entries []contextEntry) error {
	characterContexts.Lock()
	defer characterContexts.Unlock()
	turns, _, err := contextTables()
	if err != nil {
		return err
	}
	key := contextKey(character, name)
	kept, err := putEntries(turns, character, name, entries)
	if err != nil {
		delete(characterContexts.cache, key)
		return err
	}
	// This server is their only writer: what it read, and what it added.
	if all, ok := characterContexts.cache[key]; ok {
		characterContexts.cache[key] = append(all[:len(all):len(all)], kept...)
	}
	return nil
}

// contextEntries is every entry of character's context name, oldest first
// (read again only when it changed here).
func contextEntries(character, name string) []contextEntry {
	characterContexts.Lock()
	defer characterContexts.Unlock()
	key := contextKey(character, name)
	if all, ok := characterContexts.cache[key]; ok {
		return all
	}
	turns, _, err := contextTables()
	if err != nil {
		return nil
	}
	var all []contextEntry
	_ = turns.EachWithPrefix(key, func(id string, data []byte) error {
		var e contextEntry
		if id != key && json.Unmarshal(data, &e) == nil {
			all = append(all, e)
		}
		return nil
	})
	if characterContexts.cache == nil {
		characterContexts.cache = map[string][]contextEntry{}
	}
	characterContexts.cache[key] = all
	return all
}

// contextNames: character's contexts, by name.
func contextNames(character string) []string {
	characterContexts.Lock()
	defer characterContexts.Unlock()
	turns, _, err := contextTables()
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, id := range turns.IDsWithPrefix(character + "/") {
		name, _, _ := strings.Cut(strings.TrimPrefix(id, character+"/"), "/")
		if !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

// deleteContext lets character's context name go (and its use, if in use).
func deleteContext(character, name string) error {
	characterContexts.Lock()
	defer characterContexts.Unlock()
	turns, current, err := contextTables()
	if err != nil {
		return err
	}
	key := contextKey(character, name)
	delete(characterContexts.cache, key)
	if err := turns.Delete(turns.IDsWithPrefix(key)...); err != nil {
		return err
	}
	var inUse bool
	_ = current.EachWithPrefix(character, func(id string, data []byte) error {
		inUse = inUse || (id == character && string(data) == strconv.Quote(name))
		return nil
	})
	if inUse {
		return current.Delete(character)
	}
	return nil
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
		if !hasContext(id, name) && name != contextDefault {
			s.JSONError(w, r, http.StatusNotFound, "No such context", name)
			return "", false
		}
	}
	return name, true
}

// listCharacterContexts handles GET /api/v1/characters/{id}/contexts.
func (s *Server) listCharacterContexts(w http.ResponseWriter, r *http.Request) {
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
	if hasContext(id, body.Name) {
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
	if err := useContext(id, name); err != nil {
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
	id, ok := s.contextCharacter(w, r)
	if !ok {
		return
	}
	name, ok := s.contextNamed(w, r, id, true)
	if !ok {
		return
	}
	if err := deleteContext(id, name); err != nil {
		s.JSONError(w, r, http.StatusInternalServerError, "Not deleted", err.Error())
		return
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
