package server

// want_context_answers.go — every answer a character's mind gives, kept as
// its character's history: the character's context, which outlives the model
// that answered. A mind can be changed (Claude Code to an Ollama model, or
// back); what the character said goes on with it.
//
// Kept by rule, every one (types.MindAnswered): what it was told and what it
// answered in a conversation, and its answer to a question of the board's
// (an offer) — which mind answered, when, and to whom. Nothing is left out
// and nothing is cut: one line each in the want-contexts folder
// (want-contexts/character-<id>.answers.jsonl), so it goes into the backup
// with the rest. Kept by the character, not its mouth: a mouth is made again
// when its kind changes (swapCharacterChatWant), the character is not.
//
// What a turn is given back is a rule too (pastAnswers): the answers before
// this conversation that share the most words with what is said now
// (lessonPieces), and — when the mind is not the one that answered last —
// the latest few whatever they were about, so the new mind takes up where
// the other left off.
//
//	GET /api/v1/characters/{id}/answers[?q=<words>][&n=<count>] → {answers}

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	mywant "mywant/engine/core"
	"mywant/engine/types"

	"github.com/gorilla/mux"
)

const (
	// answersRelevant: how many earlier answers that fit a turn is given.
	answersRelevant = 3
	// answersOnSwitch: how many of the latest a new mind is given.
	answersOnSwitch = 5
	// answersThisConversation: answers this recent are the conversation
	// itself (the mind has them already), not given again.
	answersThisConversation = 30 * time.Minute
	// answerShown: how much of each one a turn is given.
	answerShown = 160
)

// keptAnswer is one answer as it is kept.
type keptAnswer struct {
	At     string `json:"at"`
	Mind   string `json:"mind,omitempty"`
	From   string `json:"from,omitempty"`
	Said   string `json:"said"`
	Answer string `json:"answer"`
	Chat   bool   `json:"chat,omitempty"`
}

var answerLog struct {
	sync.Mutex
	cache map[string]answerCache // character id → what was read, at what size
}

type answerCache struct {
	size int64
	all  []keptAnswer
}

func answersFile(character string) string {
	return filepath.Join(wantContexts.root(), "character-"+character+".answers.jsonl")
}

// keepAnswer is types.MindAnswered: one more line in the character's history.
func (s *Server) keepAnswer(_ *mywant.Want, self string, a types.MindAnswer) {
	if self == "" {
		return
	}
	k := keptAnswer{At: time.Now().Format(time.RFC3339), Mind: a.Mind, From: a.From,
		Said: a.Said, Answer: a.Answer, Chat: a.Chat}
	data, err := json.Marshal(k)
	if err != nil {
		return
	}
	answerLog.Lock()
	defer answerLog.Unlock()
	_ = os.MkdirAll(wantContexts.root(), 0o755)
	f, err := os.OpenFile(answersFile(self), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	_, _ = f.Write(append(data, '\n'))
	_ = f.Close()
}

// answersOf is every answer kept for the character, oldest first (read
// again only when the file has grown).
func answersOf(character string) []keptAnswer {
	answerLog.Lock()
	defer answerLog.Unlock()
	path := answersFile(character)
	info, err := os.Stat(path)
	if err != nil {
		return nil
	}
	if c, ok := answerLog.cache[character]; ok && c.size == info.Size() {
		return c.all
	}
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var all []keptAnswer
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		var k keptAnswer
		if json.Unmarshal(sc.Bytes(), &k) == nil {
			all = append(all, k)
		}
	}
	if answerLog.cache == nil {
		answerLog.cache = map[string]answerCache{}
	}
	answerLog.cache[character] = answerCache{size: info.Size(), all: all}
	return all
}

// pastAnswers: what a turn on said is given of the character's history (see
// the file's head); mind is the one answering now.
func pastAnswers(all []keptAnswer, said, mind string, now time.Time) []keptAnswer {
	if len(all) == 0 {
		return nil
	}
	seen := map[int]bool{}
	var out []keptAnswer
	// A mind not the one that answered last: the latest, to go on from.
	if last := all[len(all)-1]; last.Mind != mind {
		for i := max(0, len(all)-answersOnSwitch); i < len(all); i++ {
			seen[i] = true
			out = append(out, all[i])
		}
	}
	asked := lessonPieces(said)
	type scored struct {
		i int
		n float64
	}
	var fit []scored
	for i, k := range all {
		if seen[i] {
			continue
		}
		if t, err := time.Parse(time.RFC3339, k.At); err == nil && now.Sub(t) < answersThisConversation {
			continue
		}
		n := 0.0
		for p, w := range lessonPieces(k.Said + " " + k.Answer) {
			if _, ok := asked[p]; ok {
				n += w
			}
		}
		if n >= lessonMinShared {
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
	for j := 0; j < len(fit) && j < answersRelevant; j++ {
		picked = append(picked, fit[j].i)
	}
	sort.Ints(picked)
	for _, i := range picked {
		out = append(out, all[i])
	}
	return out
}

// answersText: past answers as the lines a mind is given.
func answersText(ks []keptAnswer) string {
	if len(ks) == 0 {
		return ""
	}
	cut := func(s string) string {
		s = strings.Join(strings.Fields(s), " ")
		if r := []rune(s); len(r) > answerShown {
			return string(r[:answerShown]) + "…"
		}
		return s
	}
	var b strings.Builder
	b.WriteString("（あなたが前に答えたこと）")
	for _, k := range ks {
		when := k.At
		if t, err := time.Parse(time.RFC3339, k.At); err == nil {
			when = t.Format("1/2 15:04")
		}
		who := "盤面"
		if k.From != "" {
			who = characterName(k.From)
		}
		fmt.Fprintf(&b, "\n- %s %s「%s」→「%s」", when, who, cut(k.Said), cut(k.Answer))
		if k.Mind != "" {
			fmt.Fprintf(&b, "（%s）", k.Mind)
		}
	}
	return b.String()
}

// mindContext is types.MindContext: what person taught self, and what self
// answered before, that fit what they said.
func (s *Server) mindContext(self, person, said string) string {
	mouth := s.characterMouth(self)
	if mouth == nil {
		return ""
	}
	var parts []string
	if person != "" {
		if t := lessonsText(wantContexts.lessonsFor(mouth.Metadata.ID, person, said)); t != "" {
			parts = append(parts, t)
		}
	}
	mind := ""
	if c, ok := mywant.GetCharacter(self); ok && c.Mind != nil {
		mind = c.Mind.Agent
	}
	if t := answersText(pastAnswers(answersOf(self), said, mind, time.Now())); t != "" {
		parts = append(parts, t)
	}
	return strings.Join(parts, "\n\n")
}

// getCharacterAnswers handles GET /api/v1/characters/{id}/answers: the
// latest n (default 20), or with q those a turn on q would be given.
func (s *Server) getCharacterAnswers(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		s.handleOptions(w, r)
		return
	}
	id := mux.Vars(r)["id"]
	c, ok := mywant.GetCharacter(id)
	if !ok {
		s.JSONError(w, r, http.StatusNotFound, "Character not found", id)
		return
	}
	all := answersOf(id)
	var out []keptAnswer
	if q := strings.TrimSpace(r.URL.Query().Get("q")); q != "" {
		mind := ""
		if c.Mind != nil {
			mind = c.Mind.Agent
		}
		out = pastAnswers(all, q, mind, time.Now())
	} else {
		n, err := strconv.Atoi(r.URL.Query().Get("n"))
		if err != nil || n <= 0 {
			n = 20
		}
		out = all[max(0, len(all)-n):]
	}
	if out == nil {
		out = []keptAnswer{}
	}
	s.JSONResponse(w, http.StatusOK, map[string]any{"answers": out, "total": len(all)})
}
