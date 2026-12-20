package server

// want_context_taught.go — what a person taught a character, kept in their
// bond with its mouth (its chat want; the robot's want for the robot), and
// given to its mind when it fits what is said to it.
//
// Kept by a rule (wantBondRules "taught"), never by a model's judgement: only
// what the person said to keep — `mywant characters teach`, a memory file
// read in — and kept as they said it, until they forget it or teach it again
// under the same id. Not counted into the bond's score, not cut short.
//
// Which ones a turn is given is a rule too (lessonsFor): the lessons sharing
// the most with the message — CJK in two-letter pieces (one of kanji or
// katakana only counts 1, one with kana in it a half, one of kana only
// nothing), other words whole (1) — at least lessonMinShared, the best
// lessonsPerTurn. Every mind gets them the same way (types.MindLessons), so
// what a person taught reaches a character whatever model answers for it —
// not only one that reads CLAUDE.md.
//
//	GET    /api/v1/characters/{id}/lessons[?for=<person>][&q=<words>] → {for, lessons}
//	POST   /api/v1/characters/{id}/lessons {for, id, text, why, tags, source} → the lesson
//	DELETE /api/v1/characters/{id}/lessons/{lesson}[?for=<person>]

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"
	"unicode"

	mywant "mywant/engine/core"

	"github.com/gorilla/mux"
)

const (
	// lessonsPerTurn: how many lessons one turn is given.
	lessonsPerTurn = 3
	// lessonMinShared: a lesson shares at least this much with the message
	// to be given (see lessonPieces' weights).
	lessonMinShared = 1.0
	// lessonTextMax: a lesson longer than this is kept cut to it.
	lessonTextMax = 2000
)

// wantBondLesson is one thing taught: its id (a memory's name), the words,
// why, what it is about (tags), where it came from, and when.
type wantBondLesson struct {
	ID     string   `json:"id"`
	Text   string   `json:"text"`
	Why    string   `json:"why,omitempty"`
	Tags   []string `json:"tags,omitempty"`
	Source string   `json:"source,omitempty"`
	At     string   `json:"at"`
}

// teach keeps l in character's bond with the want (mouth), in place of one
// with the same id.
func (c *wantContextStore) teach(mouth *mywant.Want, character string, l wantBondLesson) wantBondLesson {
	if r := []rune(l.Text); len(r) > lessonTextMax {
		l.Text = string(r[:lessonTextMax])
	}
	if l.ID == "" {
		h := sha1.Sum([]byte(l.Text))
		l.ID = "lesson-" + hex.EncodeToString(h[:4])
	}
	l.At = c.now().Format(time.RFC3339)
	c.mu.Lock()
	c.loadLocked()
	_, b := c.bondLocked(storyWantPlace(mouth), character)
	kept := false
	for i := range b.Taught {
		if b.Taught[i].ID == l.ID {
			b.Taught[i], kept = l, true
		}
	}
	if !kept {
		b.Taught = append(b.Taught, l)
	}
	c.dirty[mouth.Metadata.ID] = true
	c.mu.Unlock()
	_ = c.flush()
	return l
}

// forget lets go the lesson id; whether there was one.
func (c *wantContextStore) forget(mouthID, character, id string) bool {
	c.mu.Lock()
	c.loadLocked()
	gone := false
	if wc := c.byWant[mouthID]; wc != nil {
		if b := wc.Characters[character]; b != nil {
			kept := b.Taught[:0]
			for _, l := range b.Taught {
				if l.ID == id {
					gone = true
					continue
				}
				kept = append(kept, l)
			}
			b.Taught = kept
		}
	}
	if gone {
		c.dirty[mouthID] = true
	}
	c.mu.Unlock()
	if gone {
		_ = c.flush()
	}
	return gone
}

// lessons is every lesson character taught the want, oldest first.
func (c *wantContextStore) lessons(mouthID, character string) []wantBondLesson {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.loadLocked()
	if wc := c.byWant[mouthID]; wc != nil {
		if b := wc.Characters[character]; b != nil {
			return append([]wantBondLesson(nil), b.Taught...)
		}
	}
	return nil
}

// lessonsFor: the lessons a message is given (see the file's head).
func (c *wantContextStore) lessonsFor(mouthID, character, text string) []wantBondLesson {
	asked := lessonPieces(text)
	if len(asked) == 0 {
		return nil
	}
	type scored struct {
		l wantBondLesson
		n float64
	}
	var out []scored
	for _, l := range c.lessons(mouthID, character) {
		n := 0.0
		for p, w := range lessonPieces(l.ID + " " + l.Text + " " + l.Why + " " + strings.Join(l.Tags, " ")) {
			if _, ok := asked[p]; ok {
				n += w
			}
		}
		if n >= lessonMinShared {
			out = append(out, scored{l, n})
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].n != out[j].n {
			return out[i].n > out[j].n
		}
		return out[i].l.At > out[j].l.At
	})
	var picked []wantBondLesson
	for i := 0; i < len(out) && i < lessonsPerTurn; i++ {
		picked = append(picked, out[i].l)
	}
	return picked
}

// lessonPieces: the words of s as they are matched, each with its weight —
// CJK in two-letter pieces (kanji or katakana only 1, with kana in it 0.5;
// kana only — て・ます・して — not at all), other words whole, lower case,
// two letters or more (1).
func lessonPieces(s string) map[string]float64 {
	out := map[string]float64{}
	cjk := func(r rune) bool {
		return unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r) || r == 'ー'
	}
	kana := func(r rune) bool { return unicode.Is(unicode.Hiragana, r) }
	var run []rune
	var word []rune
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

// lessonsText: the lessons a mind is given with a message, as lines.
func lessonsText(ls []wantBondLesson) string {
	if len(ls) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("（教わったこと。この人があなたに覚えておくよう言ったこと）")
	for _, l := range ls {
		fmt.Fprintf(&b, "\n- %s", strings.TrimSpace(l.Text))
		if l.Why != "" {
			fmt.Fprintf(&b, "（理由: %s）", strings.TrimSpace(l.Why))
		}
	}
	return b.String()
}

// characterMouth is character's mouth: the robot's want for the robot, its
// chat want for any other.
func (s *Server) characterMouth(character string) *mywant.Want {
	if character == robotCharacterID {
		return s.findWantByIDOrName(robotCharacterID)
	}
	return s.findWantByIDOrName(characterChatWantName(character))
}

// mindLessons is types.MindLessons: what person taught self that fits text.
func (s *Server) mindLessons(self, person, text string) string {
	mouth := s.characterMouth(self)
	if mouth == nil || person == "" {
		return ""
	}
	return lessonsText(wantContexts.lessonsFor(mouth.Metadata.ID, person, text))
}

// lessonsRequest: the character and the person a lessons call is about.
func (s *Server) lessonsRequest(w http.ResponseWriter, r *http.Request, person string) (*mywant.Want, string, bool) {
	id := mux.Vars(r)["id"]
	if _, ok := mywant.GetCharacter(id); !ok {
		s.JSONError(w, r, http.StatusNotFound, "Character not found", id)
		return nil, "", false
	}
	mouth := s.characterMouth(id)
	if mouth == nil {
		s.JSONError(w, r, http.StatusNotFound, "No mouth", "the character has no chat want")
		return nil, "", false
	}
	if person == "" {
		person = newestCursorCharacter()
	}
	if _, ok := mywant.GetCharacter(person); !ok {
		s.JSONError(w, r, http.StatusBadRequest, "Who taught it", "name the person (for)")
		return nil, "", false
	}
	return mouth, person, true
}

// getCharacterLessons handles GET /api/v1/characters/{id}/lessons.
func (s *Server) getCharacterLessons(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		s.handleOptions(w, r)
		return
	}
	mouth, person, ok := s.lessonsRequest(w, r, strings.TrimSpace(r.URL.Query().Get("for")))
	if !ok {
		return
	}
	var ls []wantBondLesson
	if q := strings.TrimSpace(r.URL.Query().Get("q")); q != "" {
		ls = wantContexts.lessonsFor(mouth.Metadata.ID, person, q)
	} else {
		ls = wantContexts.lessons(mouth.Metadata.ID, person)
	}
	if ls == nil {
		ls = []wantBondLesson{}
	}
	s.JSONResponse(w, http.StatusOK, map[string]any{"for": person, "lessons": ls})
}

// teachCharacter handles POST /api/v1/characters/{id}/lessons.
func (s *Server) teachCharacter(w http.ResponseWriter, r *http.Request) {
	var body struct {
		For    string   `json:"for"`
		ID     string   `json:"id"`
		Text   string   `json:"text"`
		Why    string   `json:"why"`
		Tags   []string `json:"tags"`
		Source string   `json:"source"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || strings.TrimSpace(body.Text) == "" {
		s.JSONError(w, r, http.StatusBadRequest, "Nothing to teach", "text is required")
		return
	}
	mouth, person, ok := s.lessonsRequest(w, r, strings.TrimSpace(body.For))
	if !ok {
		return
	}
	l := wantContexts.teach(mouth, person, wantBondLesson{
		ID: strings.TrimSpace(body.ID), Text: strings.TrimSpace(body.Text), Why: strings.TrimSpace(body.Why),
		Tags: body.Tags, Source: strings.TrimSpace(body.Source),
	})
	s.JSONResponse(w, http.StatusOK, l)
}

// forgetLesson handles DELETE /api/v1/characters/{id}/lessons/{lesson}.
func (s *Server) forgetLesson(w http.ResponseWriter, r *http.Request) {
	mouth, person, ok := s.lessonsRequest(w, r, strings.TrimSpace(r.URL.Query().Get("for")))
	if !ok {
		return
	}
	if !wantContexts.forget(mouth.Metadata.ID, person, mux.Vars(r)["lesson"]) {
		s.JSONError(w, r, http.StatusNotFound, "Not taught", mux.Vars(r)["lesson"])
		return
	}
	s.JSONResponse(w, http.StatusOK, map[string]any{"forgot": mux.Vars(r)["lesson"]})
}
