package server

// offer_model.go — one interface for every offer a model words, whoever
// offers (the robot, a character, a want) and whichever model it speaks
// with.
//
// When: a trigger (offerTrigger) — news told, a person beside the one
// offering, its chat opened, a want stood on.
//
// In (offerRequest → offerPrompt, the same words for every model):
//
//	あなたは<speaker>。<person>に勧めるか決めます。
//	きっかけ: <trigger>
//	いま: <situation>
//	候補:
//	1. <candidate's text: what it does, and why it is a candidate>
//	…
//	答え方: 勧めるものを1行に1つ「番号: 一言」（一言は30字以内の問いかけ）、最大<max>つ。勧めるものがなければ「なし」とだけ。
//
// Out (offerReply ← parseOfferPicks): picks [{n, words}], none for なし.
//
// What a model may not answer — none there, a failure, words not read — is
// the same for all: the first candidates in their own words (Ask). What is
// a candidate is the rules' and the want's (gateOffers): its spec.answer
// lets it answer whoever offers (visitor for the want itself, want for the
// robot or a character), and a capability that says when to offer
// (suggest) holds now. A yes is done by the server (the candidate's run),
// whichever model chose it.
//
// The model a speaker offers with (offerModelOf): its mind (an ACP agent),
// else Apple FM. Laya is not one: it weighs, it does not word, and an offer
// is both (what Laya cannot do is not given to it).

import (
	"context"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	mywant "mywant/engine/core"
	"mywant/engine/types"
)

// offerTrigger is what an offer follows.
type offerTrigger string

const (
	triggerNews     offerTrigger = "news"      // the one offering told news
	triggerBeside   offerTrigger = "beside"    // a person stayed beside it
	triggerChatOpen offerTrigger = "chat_open" // its chat was opened
	triggerStay     offerTrigger = "stay"      // a want stood on
)

var triggerWords = map[offerTrigger]string{
	triggerNews:     "知らせを伝えた直後",
	triggerBeside:   "相手がそばにしばらくいる",
	triggerChatOpen: "相手がチャットを開いた",
	triggerStay:     "相手がこの want にしばらく乗っている",
}

const (
	// offerModelWait: how long a model may take to choose.
	offerModelWait = 25 * time.Second
	// offerMindWait: a mind's whole turn.
	offerMindWait = 90 * time.Second
	// offerCandidatesMax: how many candidates a model reads.
	offerCandidatesMax = 6
)

// offerRequest is one offer to decide: who offers whom, after what, among
// which candidates (already through gateOffers), how many at most.
type offerRequest struct {
	Trigger   offerTrigger
	Speaker   string // a character's id, "robot", or a want's id
	Person    string // a character's id
	Situation string
	Cands     []offerCandidate
	Max       int
}

// offerPick is one candidate chosen, in the model's words.
type offerPick struct {
	Cand  offerCandidate
	Words string
}

// offerPrompt is the request as every model reads it.
func offerPrompt(req offerRequest, speakerName, personName string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "あなたは%s。%sに勧めるか決めます。\nきっかけ: %s\n", speakerName, personName, triggerWords[req.Trigger])
	if strings.TrimSpace(req.Situation) != "" {
		fmt.Fprintf(&b, "いま: %s\n", strings.TrimSpace(req.Situation))
	}
	b.WriteString("候補:")
	for i, c := range req.Cands {
		fmt.Fprintf(&b, "\n%d. %s", i+1, c.Text)
	}
	fmt.Fprintf(&b, "\n答え方: 勧めるものを1行に1つ「番号: 一言」（一言は30字以内の問いかけ）、最大%dつ。勧めるものがなければ「%s」とだけ。", req.Max, types.MindQuiet)
	return b.String()
}

// parseOfferPicks reads a model's answer: lines of "番号: 一言", or なし (no
// picks, readable). Not readable: false.
func parseOfferPicks(text string, cands []offerCandidate, max int) ([]offerPick, bool) {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, false
	}
	if strings.HasPrefix(text, types.MindQuiet) {
		return nil, true
	}
	var out []offerPick
	seen := map[int]bool{}
	for _, line := range strings.Split(text, "\n") {
		m := offerChoice.FindStringSubmatch(strings.TrimSpace(strings.TrimLeft(line, "-*・ ")))
		if m == nil {
			continue
		}
		n, _ := strconv.Atoi(m[1])
		if n < 1 || n > len(cands) || seen[n] {
			continue
		}
		// Words of its own the model may not add: too long, or a number
		// the candidate does not hold (cleanSuggestion).
		words, ok := cleanSuggestion(m[2], cands[n-1].Text)
		if !ok {
			continue
		}
		seen[n] = true
		out = append(out, offerPick{Cand: cands[n-1], Words: words})
		if len(out) >= max {
			break
		}
	}
	return out, len(out) > 0
}

// offerFallback: the first candidates in their own words — what is said
// when a model does not choose, the same for every model.
func offerFallback(cands []offerCandidate, max int) []offerPick {
	var out []offerPick
	for _, c := range cands {
		if len(out) >= max {
			break
		}
		out = append(out, offerPick{Cand: c, Words: c.Ask})
	}
	return out
}

// offerGenerate is Apple FM asked an offer (a seam for tests).
var offerGenerate = func(ctx context.Context, prompt string) (string, error) {
	t, _, err := generateText(ctx, prompt, false, offerModelWait)
	return t, err
}

// offerModelOf is the model speaker offers with: "mind" for a character
// with a mind (any: an ACP agent, Apple FM, an Ollama model — types/mind.go),
// else "apple-fm" (the robot, a want).
func offerModelOf(speaker string) string {
	if types.HasMind(speaker) {
		return "mind"
	}
	return speaksWithAppleFM
}

// decideOffer asks the speaker's model to choose among req's candidates and
// word them (see the file's head).
func (s *Server) decideOffer(req offerRequest) []offerPick {
	if len(req.Cands) == 0 || req.Max <= 0 {
		return nil
	}
	if len(req.Cands) > offerCandidatesMax {
		req.Cands = req.Cands[:offerCandidatesMax]
	}
	prompt := offerPrompt(req, s.offerSpeakerName(req.Speaker), characterName(req.Person))
	model := offerModelOf(req.Speaker)
	started := time.Now()
	var text string
	var answered bool
	switch model {
	case "mind":
		mouth := s.findWantByIDOrName(characterChatWantName(req.Speaker))
		text, answered = types.MindReply(mouth, req.Speaker, prompt, offerMindWait)
	default:
		ctx, cancel := context.WithTimeout(context.Background(), offerModelWait+5*time.Second)
		t, err := offerGenerate(ctx, prompt)
		cancel()
		text, answered = t, err == nil
	}
	picks, readable := parseOfferPicks(text, req.Cands, req.Max)
	how := "model"
	switch {
	case !answered:
		picks, how = offerFallback(req.Cands, req.Max), "fallback (no answer)"
	case strings.TrimSpace(text) == "" || strings.HasPrefix(strings.TrimSpace(text), types.MindQuiet):
		picks, how = nil, "none"
	case !readable:
		picks, how = offerFallback(req.Cands, req.Max), "fallback (not read)"
	}
	log.Printf("[offer] %s by %s (%s) for %s: %d candidates, %d picked, %s in %s",
		req.Trigger, req.Speaker, model, req.Person, len(req.Cands), len(picks), how,
		time.Since(started).Round(time.Millisecond))
	if how == "fallback (not read)" {
		log.Printf("[offer] the model's answer, not read: %q", text)
	}
	return picks
}

// offerSpeakerName: how the one offering is called in the prompt.
func (s *Server) offerSpeakerName(speaker string) string {
	if speaker == robotCharacterID {
		return "盤面の案内役のロボット"
	}
	if c, ok := mywant.GetCharacter(speaker); ok {
		return "盤面のキャラクター「" + c.Name + "」"
	}
	if w := s.findWantByIDOrName(speaker); w != nil {
		return "盤面の want「" + w.Metadata.Name + "」"
	}
	return speaker
}

// gateOffers keeps the candidates the want lets answer audience (its
// spec.answer: visitor for the want itself, want for the robot or a
// character) and, for a capability that says when to offer (suggest), whose
// time it is now. A candidate with no capability of the type (running it
// again, the way somewhere) is kept.
func (s *Server) gateOffers(cands []offerCandidate, audience string, now time.Time) []offerCandidate {
	out := cands[:0:0]
	for _, c := range cands {
		if c.Capability == "" {
			out = append(out, c)
			continue
		}
		w := s.findWantByIDOrName(c.WantID)
		if w == nil {
			continue
		}
		if !mywant.AnswersOn(w, c.Capability, audience) {
			continue
		}
		if def := s.wantTypeLoader.GetDefinition(w.Metadata.Type); def != nil {
			held := true
			for _, cd := range def.Capabilities {
				if cd.Name == c.Capability && cd.Suggest != nil {
					ans, ok := currentAnswer(w)
					held = ok && suggestHolds(*cd.Suggest, ans, now)
				}
			}
			if !held {
				continue
			}
		}
		out = append(out, c)
	}
	return out
}
