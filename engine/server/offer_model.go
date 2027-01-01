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
// The model a speaker offers with (offerMindOf): its mind, whatever model it
// is (types/mind.go) — the robot's too (Apple FM unless it names another);
// only a want, which has none, asks Apple FM directly. Laya is not one: it
// weighs, it does not word, and an offer is both (what Laya cannot do is not
// given to it).

import (
	"context"
	"fmt"
	"go.opentelemetry.io/otel/attribute"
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
	triggerHeard    offerTrigger = "heard"     // it heard a want near it (heard_answer.go)
)

var triggerWords = map[offerTrigger]string{
	triggerNews:     "知らせを伝えた直後",
	triggerBeside:   "相手がそばにしばらくいる",
	triggerChatOpen: "相手がチャットを開いた",
	triggerStay:     "相手がこの want にしばらく乗っている",
	triggerHeard:    "近くの want が言ったのを聞いた直後",
}

const (
	// offerModelWait: how long a model may take to choose.
	offerModelWait = 25 * time.Second
	// offerMindWait: a mind's whole turn.
	offerMindWait = 3 * time.Minute // a local model (Ollama) is slow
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
	rated := false
	for i, c := range req.Cands {
		r := offerRates.rateWords(c)
		rated = rated || r != ""
		fmt.Fprintf(&b, "\n%d. %s%s", i+1, c.Text, r)
	}
	// What was taken up before (offer_rates.go), once enough is counted.
	if avoid := offerRates.avoided(); rated || len(avoid) > 0 {
		b.WriteString("\n（受けられた率は、これまでに勧めて、はい・いいえの答えがあったもののうち、はいの割合）")
		if len(avoid) > 0 {
			b.WriteString("\n断られやすい勧め:")
			for _, a := range avoid {
				b.WriteString("\n- " + a)
			}
		}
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

// robotMindDefault is the robot's mind when it was given none: Apple FM.
const robotMindDefault = "mind_apple_fm"

// robotMindLabel: the robot's mind, kept on a label of the robot character —
// not its mind field, which would make it a minded character (asking before
// it changes a want, and the rest): its mind only offers.
const robotMindLabel = "mind"

// robotMind is the robot's mind, and whether it is the default.
func robotMind() (string, bool) {
	if c, ok := mywant.GetCharacter(robotCharacterID); ok {
		if a := c.Labels[robotMindLabel]; a != "" && types.IsMind(a) {
			return a, false
		}
	}
	return robotMindDefault, true
}

// offerMindOf is the mind speaker offers with (a capability labelled mind,
// types/mind.go) and its mouth: the robot's, its own (robotMindDefault
// unless the robot character names another), with its want for a mouth; a
// character's, with its chat. "" for none — a want, which has no mind:
// Apple FM asked directly.
func (s *Server) offerMindOf(speaker string) (string, *mywant.Want) {
	if speaker == robotCharacterID {
		agent, _ := robotMind()
		return agent, s.findWantByIDOrName(robotCharacterID)
	}
	if c, ok := mywant.GetCharacter(speaker); ok && c.Mind != nil && types.IsMind(c.Mind.Agent) {
		return c.Mind.Agent, s.findWantByIDOrName(characterChatWantName(speaker))
	}
	return "", nil
}

// offerModelOf names the model speaker offers with: its mind's name, else
// apple-fm (a want).
func (s *Server) offerModelOf(speaker string) string {
	if agent, _ := s.offerMindOf(speaker); agent != "" {
		return agent
	}
	return speaksWithAppleFM
}

// decideOffer asks the speaker's model to choose among req's candidates and
// word them (see the file's head).
func (s *Server) decideOffer(req offerRequest) []offerPick {
	if len(req.Cands) == 0 || req.Max <= 0 {
		return nil
	}
	// Someone asleep in a bed (bed_quiet.go): nothing offered unasked — the
	// chat's pills, asked for by opening it, still are.
	if req.Trigger != triggerChatOpen && s.asleep() {
		return nil
	}
	// Being taken somewhere by a character (ride_flow.go): kept for afterwards.
	if req.Trigger != triggerChatOpen && holdOffer(req.Person, "robot", req.Speaker, firstNonEmptyStr(req.Cands[0].Ask, req.Cands[0].Text), req.Cands[0].WantID) {
		return nil
	}
	if len(req.Cands) > offerCandidatesMax {
		req.Cands = req.Cands[:offerCandidatesMax]
	}
	prompt := offerPrompt(req, s.offerSpeakerName(req.Speaker), characterName(req.Person))
	agent, mouth := s.offerMindOf(req.Speaker)
	model := s.offerModelOf(req.Speaker)
	started := time.Now()
	var text string
	var answered bool
	switch {
	case agent != "":
		text, answered = types.MindReplyBy(agent, mouth, req.Speaker, prompt, offerMindWait)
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
	if how == "fallback (not read)" || how == "none" {
		log.Printf("[offer] the model's answer (%s): %q", how, text)
	}
	traceOffer(req, picks, model, how)
	return picks
}

// traceOffer keeps an offer made — who offered to whom on what trigger, the
// candidates and which were picked (each a rule's key: heard:, reask:, cap:,
// restart:), the words — as a span of its own, linked to the wants picked:
// what was offered, and on what, can be looked up after. Nothing picked,
// nothing kept.
func traceOffer(req offerRequest, picks []offerPick, model, how string) {
	if len(picks) == 0 {
		return
	}
	var cands, picked, words, links []string
	for _, c := range req.Cands {
		cands = append(cands, c.Key)
	}
	for _, p := range picks {
		picked = append(picked, p.Cand.Key)
		words = append(words, p.Words)
		if p.Cand.WantID != "" {
			links = append(links, mywant.Traceparent(mywant.ContextFor(mywant.ActorWant, p.Cand.WantID)))
		}
	}
	actor := mywant.Ref{Kind: mywant.ActorWant, ID: req.Speaker}
	if req.Speaker == robotCharacterID {
		actor = mywant.Ref{Kind: mywant.ActorRobot, ID: req.Speaker}
	} else if _, ok := mywant.GetCharacter(req.Speaker); ok {
		actor = mywant.Ref{Kind: mywant.ActorCharacter, ID: req.Speaker}
	}
	_, sp := mywant.SpanLinked("offer.made", actor, mywant.Ref{Kind: mywant.ActorCharacter, ID: req.Person}, links,
		attribute.String("offer.trigger", string(req.Trigger)), attribute.String("offer.model", model),
		attribute.String("offer.how", how), attribute.String("offer.candidates", strings.Join(cands, "\n")),
		attribute.String("offer.picked", strings.Join(picked, "\n")),
		attribute.String(mywant.TextAttrPrefix+"offer.words", strings.Join(words, "\n")),
		attribute.String(mywant.AttrCharacter, req.Person))
	sp.End()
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
