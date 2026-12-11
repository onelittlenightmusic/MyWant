package server

// What a candidate Laya read a request as would do, as a Plan does it
// (want-spec PlanSpec): an action on a target — on a want already on the
// board (existing: answer what it says, show where it is, run it again), or
// a want of a type made (new). The robot's look and point are how an
// existing want's answer or place is got, not what is chosen: a type and the
// robot's look that land on the same want are one candidate, not two to ask
// the person between (「ゴルフの予約は？」 put 「スマートゴルフ」 beside
// 「様子を聞く」, both the SmartGolf want on the board).

import (
	"fmt"
	"log"
	"sort"
	"strings"
	"time"

	ws "github.com/onelittlenightmusic/want-spec"

	mywant "mywant/engine/core"
)

// What is done to an existing want, besides its type's own capabilities.
const (
	planAnswer = "answer" // what it says now, answered (look)
	planShow   = "show"   // where it is, shown (point)
)

// magicPlan is a candidate as a plan.
type magicPlan struct {
	Action     string // ws.PlanActionExisting or ws.PlanActionNew
	Target     string // existing: the want (or, shown, the thing) by name
	TargetType string
	Capability string // existing: planAnswer, planShow, or what is asked of it
	Type       string // new: the type made
	Params     map[string]string
}

// key is the same for two candidates that would do the same.
func (p magicPlan) key() string {
	if p.Action == ws.PlanActionExisting {
		return "existing:" + p.Target + "#" + p.Capability
	}
	var kv []string
	for k, v := range p.Params {
		if strings.TrimSpace(v) != "" {
			kv = append(kv, k+"="+v)
		}
	}
	sort.Strings(kv)
	return "new:" + p.Type + "?" + strings.Join(kv, "&")
}

// magicPlanOf is what the candidate would do. A type whose one want on the
// board it would only be made again (it reads no parameters, or the same) is
// that want, answered — as the robot's look on it is.
func (s *Server) magicPlanOf(c magicMatch) magicPlan {
	switch c.tool {
	case "look":
		name := strings.TrimSpace(c.params["name"])
		if w := s.boardWantNamed(name); w != nil {
			return magicPlan{Action: ws.PlanActionExisting, Target: w.Metadata.Name, TargetType: w.Metadata.Type, Capability: planAnswer}
		}
		return magicPlan{Action: ws.PlanActionExisting, Target: name, Capability: planAnswer}
	case "point":
		return magicPlan{Action: ws.PlanActionExisting, Target: strings.TrimSpace(c.params["name"]), Capability: planShow}
	case "":
	default:
		return magicPlan{Action: ws.PlanActionExisting, Target: strings.TrimSpace(c.params["name"]), Capability: c.tool}
	}
	if w := s.onlyWantOf(c); w != nil {
		return magicPlan{Action: ws.PlanActionExisting, Target: w.Metadata.Name, TargetType: w.Metadata.Type, Capability: planAnswer}
	}
	return magicPlan{Action: ws.PlanActionNew, Type: c.wantType, Params: c.params}
}

// boardWants are the wants on the board, not put away.
func (s *Server) boardWants() []*mywant.Want {
	if s.globalBuilder == nil {
		return nil
	}
	var out []*mywant.Want
	for _, w := range s.globalBuilder.GetWants() {
		if w.GetLabels()[robotArchived] != "true" && w.Metadata.Type != "robot" {
			out = append(out, w)
		}
	}
	return out
}

// boardWantNamed is the one want on the board the name names (as look finds
// it: its name, what it is called, its constellation), or nil.
func (s *Server) boardWantNamed(name string) *mywant.Want {
	if name == "" {
		return nil
	}
	wants := s.boardWants()
	cands := make([]robotLookCandidate, len(wants))
	for i, w := range wants {
		cands[i] = robotLookCandidate{name: w.Metadata.Name, typ: w.Metadata.Type, labels: w.GetLabels(), params: w.Spec.Params}
	}
	matches, exact := s.robotLookMatches(name, cands)
	switch {
	case exact >= 0:
		return wants[exact]
	case len(matches) == 1:
		return wants[matches[0].i]
	}
	return nil
}

// onlyWantOf is the type's one want on the board when the candidate would
// make it again: every parameter it read is the want's own (none read, the
// same want). Several, or none, or another parameter: nil.
func (s *Server) onlyWantOf(c magicMatch) *mywant.Want {
	if c.wantType == "" {
		return nil
	}
	var only *mywant.Want
	for _, w := range s.boardWants() {
		if w.Metadata.Type != c.wantType {
			continue
		}
		if only != nil {
			return nil
		}
		only = w
	}
	if only == nil {
		return nil
	}
	for k, v := range c.params {
		if v = strings.TrimSpace(v); v == "" {
			continue
		}
		if have, ok := only.Spec.Params[k]; !ok || strings.TrimSpace(toString(have)) != v {
			return nil
		}
	}
	return only
}

func toString(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	if v == nil {
		return ""
	}
	return strings.TrimSpace(fmt.Sprint(v))
}

// samePlanOnce gives each candidate its plan and keeps the first of those
// that would do the same (they come best first).
func (s *Server) samePlanOnce(cands []magicMatch) []magicMatch {
	var out []magicMatch
	seen := map[string]bool{}
	for _, c := range cands {
		c.plan = s.magicPlanOf(c)
		k := c.plan.key()
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, c)
	}
	return out
}

// planLabel is how a plan is named to the person: what is done, and to what.
func (s *Server) planLabel(c magicMatch) string {
	p := c.plan
	switch {
	case p.Action == ws.PlanActionExisting && p.Capability == planAnswer:
		// The robot walks to it and reads what it says (look): it goes to
		// ask it.
		return "「" + p.Target + "」に聞きにいく"
	case p.Action == ws.PlanActionExisting && p.Capability == planShow:
		return "「" + p.Target + "」へ案内する"
	case p.Action == ws.PlanActionExisting:
		return "「" + p.Target + "」に" + p.Capability + "を頼む"
	case p.Action == ws.PlanActionNew:
		return "「" + s.typeLabel(p.Type) + "」を新しく作る"
	}
	return ""
}

// magicAnswerExisting answers what the plan's want says now — worded by its
// type's answer template (plan_answer.go), no model asked. With none, or the
// want not done: not done here (false), for the robot's model to word.
func (s *Server) magicAnswerExisting(locale string, mm magicMatch) (string, *robotCard, magicMatch, bool) {
	w := s.findWantByIDOrName(mm.plan.Target)
	if w == nil || w.GetStatus() != mywant.WantStatusAchieved {
		return "", nil, mm, false
	}
	tmpl := answerTemplateFor(w.Metadata.Type, locale)
	if tmpl == "" {
		return "", nil, mm, false
	}
	answer, ok := fillAnswer(tmpl, w.Metadata.Name, func(k string) any { return mywant.GetCurrent[any](w, k, nil) })
	if !ok {
		return "", nil, mm, false
	}
	return answer, &robotCard{Kind: "want", ID: w.Metadata.ID, Name: w.Metadata.Name}, mm, true
}

// robotHandOver gives the robot's model what was asked, as if said to it in
// its chat — for what is not done without it (an existing want's answer
// worded).
func (s *Server) robotHandOver(b robotBody, said, who string) {
	robot, err := s.bodyWant(b)
	if err != nil || strings.TrimSpace(said) == "" {
		return
	}
	storeWebhookMessage(robot, webhookMessage{
		Sender: firstNonEmptyStr(who, "user"), Text: said, Timestamp: time.Now().Format(time.RFC3339),
		Context: s.contextForSpeaker(who), Character: who,
	}, ccStateCfg)
}

// magicLatestWords: asked for what a want says now, not what it said last
// (「最新に」「更新して」).
var magicLatestWords = []string{"最新", "更新", "再検索", "再チェック", "もう一度", "もういちど", "取り直", "リフレッシュ", "refresh", "update"}

func asksLatest(said string) bool {
	l := strings.ToLower(said)
	for _, w := range magicLatestWords {
		if strings.Contains(l, w) {
			return true
		}
	}
	return false
}

// magicAlreadyThere answers a request for a want already on the board: what
// it says now, after 「もうあります。」, with its card — or, asked for the
// latest, it run again and its answer reported when it comes (an errand).
// Either way the robot comes back to whoever asked: the card under the
// answer is how to get to the want, not a walk.
func (s *Server) magicAlreadyThere(b robotBody, question, who string, card *robotCard, mm magicMatch) (string, *robotCard, magicMatch, bool) {
	var w *mywant.Want
	if card != nil {
		w = s.findWantByIDOrName(card.ID)
	}
	if w == nil {
		return "もうあります。", card, mm, true
	}
	filled := s.robotAnswerCards(robotTurn{Steps: []robotStep{{Card: &robotCard{Kind: "want", ID: w.Metadata.ID, Name: w.Metadata.Name}}}})
	if len(filled) > 0 {
		card = &filled[0]
	}
	defer func() { go s.walkBackTo(b, who) }()
	if asksLatest(question) {
		if _, err := s.stdRestart(w, withBody(map[string]string{}, b)); err == nil {
			s.startErrand(b, w.Metadata.ID, question, who, rememberedOf(b.Character, w.Metadata.ID))
			return fmt.Sprintf("もうあります。「%s」を最新にしてきます。", w.Metadata.Name), card, mm, true
		}
	}
	if say, _ := s.standingWords(w); strings.TrimSpace(say) != "" {
		return "もうあります。" + strings.TrimSpace(say), card, mm, true
	}
	if answer, _, _, ok := s.magicAnswerExisting("", magicMatch{plan: magicPlan{Target: w.Metadata.Name}}); ok {
		return "もうあります。" + answer, card, mm, true
	}
	return fmt.Sprintf("もうあります（%s）。", w.Metadata.Name), card, mm, true
}

// walkBackTo brings the body back beside whoever asked, after it went to a
// want for them — a moment later, so the going is seen.
func (s *Server) walkBackTo(b robotBody, who string) {
	if who == "" || who == b.Character {
		return
	}
	time.Sleep(1500 * time.Millisecond)
	x, y, ok := s.askerCell(who)
	if !ok {
		return
	}
	if err := s.walkBody(b, x+1, y); err != nil {
		log.Printf("[robot] could not come back to %s: %v", who, err)
	}
}

// askerCell is where whoever asked (a character, by id or name) stands: where
// the board last saw them, else where their mouth is.
func (s *Server) askerCell(who string) (int, int, bool) {
	var wants []*mywant.Want
	if s.globalBuilder != nil {
		wants = s.globalBuilder.GetWants()
	}
	for _, c := range mywant.ListCharacters() {
		if c.ID != who && !strings.EqualFold(c.Name, who) {
			continue
		}
		if x, y, ok := characterCell(c, wants); ok {
			return x, y, true
		}
		if mouth := s.findWantByIDOrName(characterChatWantName(c.ID)); mouth != nil {
			return wantCell(mouth)
		}
		return 0, 0, false
	}
	return 0, 0, false
}
