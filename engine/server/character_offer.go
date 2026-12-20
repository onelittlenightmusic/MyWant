package server

// character_offer.go — a character offering what it can, as the robot does
// (robot_offer.go), in the words of its own model.
//
// What it may offer is the rule's (robot_bond_offer.go): the person's story
// with the wants — what they go on to next, ask often now, asked again — and
// what the character heard and is asked to do. Whether to say one, which,
// and how, is the character's model's: its mind (an ACP agent such as Claude
// Code), or Apple FM for a character labelled speaks-with: apple-fm. Laya is
// the robot's; a character speaks for itself.
//
//   - asked: each message said to a mind carries the offers for the one who
//     said it (types.MindBondContext), for it to take up if they fit;
//   - unasked: a person beside the character for characterOfferAfter is
//     offered one, once a meeting — a mind gets a turn of its own
//     (types.MindNudge) and may answer なし; Apple FM words one, said over
//     the character with はい / いいえ in its chat (types.MindAsk), and a yes
//     does it.
//
//	GET /api/v1/characters/{id}/offers[?for=<person>] → {for, offers: [{key, want, text, ask}]}
//
// What it costs: nothing is asked of a model unless the rules give something
// to offer; a mind's turn is a whole agent turn, so once a meeting, and not
// while it is busy.

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	mywant "mywant/engine/core"
	"mywant/engine/types"

	"github.com/gorilla/mux"
)

const (
	// labelSpeaksWith names the model a character without a mind speaks
	// with; speaksWithAppleFM is Apple FM (fmtool, or a device's).
	labelSpeaksWith   = "speaks-with"
	speaksWithAppleFM = "apple-fm"
	// characterOfferAfter: a person beside a character this long is offered
	// something; characterOfferNear, in cells, is beside.
	characterOfferAfter = 8 * time.Second
	characterOfferNear  = 1.5
	// characterMeetingGap: apart this long, the next time beside is a new
	// meeting (one more offer).
	characterMeetingGap = 2 * time.Minute
	// characterOfferTick: how often who is beside whom is looked at — the
	// positions in memory, no I/O.
	characterOfferTick = 2 * time.Second
	// characterOffersMax: how many offers a model reads.
	characterOffersMax = 4
	// cursorLive: a character not moved for this long is not anybody there.
	cursorLive = 2 * time.Minute
)

// characterSpeaker is the model a character offers with: "mind" (an ACP
// agent), "apple-fm", or "" (none — it offers nothing of itself).
func characterSpeaker(c mywant.Character) string {
	if c.ID == robotCharacterID {
		return ""
	}
	if c.Mind != nil {
		return "mind"
	}
	if c.Labels[labelSpeaksWith] == speaksWithAppleFM {
		return speaksWithAppleFM
	}
	return ""
}

// offersText: the offers for person from teller, as lines a model reads.
func (s *Server) offersText(person, teller string) string {
	cands := s.bondOffers(person, teller, "", "", time.Now())
	if len(cands) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("（絆から勧められること）")
	for i, c := range cands {
		if i >= characterOffersMax {
			break
		}
		fmt.Fprintf(&b, "\n- %s", c.Text)
	}
	return b.String()
}

// getCharacterOffers handles GET /api/v1/characters/{id}/offers.
func (s *Server) getCharacterOffers(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		s.handleOptions(w, r)
		return
	}
	id := mux.Vars(r)["id"]
	if _, ok := mywant.GetCharacter(id); !ok {
		s.JSONError(w, r, http.StatusNotFound, "Character not found", id)
		return
	}
	person := strings.TrimSpace(r.URL.Query().Get("for"))
	if person == "" {
		person = newestCursorCharacter()
	}
	offers := []map[string]string{}
	for _, c := range s.bondOffers(person, id, "", "", time.Now()) {
		offers = append(offers, map[string]string{"key": c.Key, "want": c.Want, "text": c.Text, "ask": c.Ask})
	}
	s.JSONResponse(w, http.StatusOK, map[string]any{"for": person, "offers": offers})
}

// characterMeeting: a person beside a character.
type characterMeeting struct {
	since, last time.Time
	offered     bool
}

var characterMeetings struct {
	sync.Mutex
	m map[string]*characterMeeting // "<character>|<person>"
}

// watchCharacterOffers looks, every characterOfferTick, at who stands beside
// a character that speaks, and offers once a meeting.
func (s *Server) watchCharacterOffers() {
	t := time.NewTicker(characterOfferTick)
	defer t.Stop()
	for range t.C {
		s.characterOffersStep(time.Now())
	}
}

func (s *Server) characterOffersStep(now time.Time) {
	speakers := map[string]string{}
	for _, c := range mywant.ListCharacters() {
		if sp := characterSpeaker(c); sp != "" {
			speakers[c.ID] = sp
		}
	}
	if len(speakers) == 0 {
		return
	}
	type pos struct{ x, y float64 }
	at := map[string]pos{}
	cursorsMu.RLock()
	for id, e := range lastCursorPos {
		if now.UnixMilli()-e.LastSeen <= cursorLive.Milliseconds() {
			at[id] = pos{e.X, e.Y}
		}
	}
	cursorsMu.RUnlock()

	var due [][2]string
	characterMeetings.Lock()
	if characterMeetings.m == nil {
		characterMeetings.m = map[string]*characterMeeting{}
	}
	for c := range speakers {
		cp, ok := at[c]
		if !ok {
			continue
		}
		for p, pp := range at {
			if p == c || p == robotCharacterID || speakers[p] != "" {
				continue
			}
			if math.Abs(cp.x-pp.x) > characterOfferNear || math.Abs(cp.y-pp.y) > characterOfferNear {
				continue
			}
			key := c + "|" + p
			m := characterMeetings.m[key]
			if m == nil || now.Sub(m.last) > characterMeetingGap {
				m = &characterMeeting{since: now}
				characterMeetings.m[key] = m
			}
			m.last = now
			if !m.offered && now.Sub(m.since) >= characterOfferAfter {
				m.offered = true
				due = append(due, [2]string{c, p})
			}
		}
	}
	for k, m := range characterMeetings.m {
		if now.Sub(m.last) > characterMeetingGap {
			delete(characterMeetings.m, k)
		}
	}
	characterMeetings.Unlock()
	for _, d := range due {
		go s.characterOffer(d[0], d[1], speakers[d[0]])
	}
}

// characterOffer: character c offers person p one thing, in its own model's
// words — or nothing.
func (s *Server) characterOffer(c, p, speaker string) {
	cands := s.bondOffers(p, c, "", "", time.Now())
	if len(cands) == 0 {
		return
	}
	if len(cands) > characterOffersMax {
		cands = cands[:characterOffersMax]
	}
	mouth := s.findWantByIDOrName(characterChatWantName(c))
	if mouth == nil {
		return
	}
	var list strings.Builder
	for i, x := range cands {
		fmt.Fprintf(&list, "\n%d. %s", i+1, x.Text)
	}
	switch speaker {
	case "mind":
		types.MindNudge(mouth, c, fmt.Sprintf("（きっかけ）%s（%s）が、あなたのそばに%d秒います。"+
			"その人とのこれまでから規則で選んだ、勧めの候補です:%s\n"+
			"今合うものが1つあれば、%s に短く一言（30字以内の問いかけ）で勧めてください。はいと言われたら、それをしてください。"+
			"どれも合わなければ「%s」とだけ答えてください。",
			characterName(p), p, int(characterOfferAfter.Seconds()), list.String(), characterName(p), types.MindQuiet))
	case speaksWithAppleFM:
		s.appleFMOffer(mouth, c, p, cands, list.String())
	}
}

var offerChoice = regexp.MustCompile(`^\s*(\d+)\s*[:：.．、)]\s*(.+)$`)

// appleFMOffer: Apple FM chooses one (or none) and words it; it is said over
// the character and asked in its chat, and a yes does it.
func (s *Server) appleFMOffer(mouth *mywant.Want, c, p string, cands []offerCandidate, list string) {
	prompt := fmt.Sprintf("あなたは盤面のキャラクター「%s」です。隣に「%s」がいます。"+
		"次の候補から、今言うと役に立つものを1つ選び、「番号: 一言」の形で答えてください。一言は30字以内の問いかけです。"+
		"どれも合わなければ「%s」とだけ答えてください。\n候補:%s",
		characterName(c), characterName(p), types.MindQuiet, list)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	text, _, err := generateText(ctx, prompt, false, 20*time.Second)
	cancel()
	pick, line := 0, ""
	switch text = strings.TrimSpace(text); {
	case err != nil || text == "":
		// No model now: the first, in its plain words.
		line = cands[0].Ask
	case strings.HasPrefix(text, types.MindQuiet):
		return
	default:
		m := offerChoice.FindStringSubmatch(strings.SplitN(text, "\n", 2)[0])
		if m == nil {
			line = cands[0].Ask
			break
		}
		n, _ := strconv.Atoi(m[1])
		if n < 1 || n > len(cands) {
			return
		}
		pick, line = n-1, strings.TrimSpace(m[2])
	}
	cand := cands[pick]
	recordSpeech(c, line, "offer")
	s.appendToCharacterChat(c, line)
	ctx, cancel = context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	chosen, ok := types.MindAsk(ctx, mouth, line, []types.MindOption{
		{ID: "yes", Name: "はい", Kind: "allow_once"},
		{ID: "no", Name: "いいえ", Kind: "reject_once"},
	})
	mywant.StoreStateMulti(mouth, map[string]any{"mind_status": "idle"})
	if !ok || chosen != "yes" || cand.run == nil {
		return
	}
	said := cand.Done
	if _, err := cand.run(s); err != nil {
		said = "うまくいかなかった…"
	} else if said == "" {
		said = "わかった、やってみるね"
	}
	recordSpeech(c, said, "offer")
	s.appendToCharacterChat(c, said)
}
