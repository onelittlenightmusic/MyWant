package server

// offer_candidate.go — what a character can offer a person, as candidates for its model (offer_model.go):
// the bond offers (robot_bond_offer.go), the way home (character_home.go), and the chat's pills
// (chat_suggest.go); and whether a reply is a yes or a no.

import (
	"fmt"
	"sort"
	"strings"

	mywant "mywant/engine/core"
)

const (
	offerQuestionID = "offer"
	// offerOtherWants is how many of the board's wants offerFinders gives.
	offerOtherWants = 8
)

// offerQuestion is asked of each candidate — the same question every time, so
// a head fitted on the replies serves candidates it never saw: the candidate
// is in the state, not in the labels.
var offerQuestion = decisionQuestion{
	Type:         "choice",
	Instructions: "ロボットがこの提案をしたら、本人は受けるか",
	Criteria: map[string]string{
		"accept": "受ける。今それをしてほしい",
		"skip":   "断る。今は必要ない",
	},
}

// offerCandidate is one thing a character could offer to do.
type offerCandidate struct {
	Key  string // restart:<want> | cap:<want>#<capability>
	Want string
	Text string // what Laya reads
	Ask  string // what the robot says
	Pill string // the same, as a pill in the chat (robot_suggest.go)
	// The want it is about, when there is one, and its type — what a client
	// draws its pill with (its icon, its colour).
	WantID, Type string
	// Capability: the want type's capability it does ("" — running it
	// again, the way somewhere): what spec.answer and its suggest are read
	// for (gateOffers).
	Capability string
	// Done is what the robot says once it is done, when the default words do
	// not fit (a want's proposal, hear.go).
	Done string
	run  func(s *Server) (string, error)
}

// withHomes adds the home candidates, each in place of its want's plain
// restart.
func withHomes(out, homes []offerCandidate) []offerCandidate {
	if len(homes) == 0 {
		return out
	}
	replaced := map[string]bool{}
	for _, h := range homes {
		replaced["restart:"+h.Want] = true
	}
	kept := out[:0]
	for _, c := range out {
		if !replaced[c.Key] {
			kept = append(kept, c)
		}
	}
	return append(kept, homes...)
}

// offerRestart is running w again, as a candidate.
func (s *Server) offerRestart(w *mywant.Want) offerCandidate {
	name := w.Metadata.Name
	about := ""
	if def := s.wantTypeLoader.GetDefinition(w.Metadata.Type); def != nil {
		about = def.Metadata.Title
		if about == "" {
			about = robotFirstSentence(def.Metadata.Description, 30)
		}
	}
	text := fmt.Sprintf("「%s」をもう一度実行して最新にする", name)
	if about != "" {
		text = fmt.Sprintf("「%s」（%s）をもう一度実行して最新にする", name, about)
	}
	ask := fmt.Sprintf("「%s」も最新にしましょうか？", name)
	return offerCandidate{
		Key: "restart:" + name, Want: name, Text: text, Ask: ask, Pill: fmt.Sprintf("「%s」を最新に", name),
		WantID: w.Metadata.ID, Type: w.Metadata.Type,
		run: func(s *Server) (string, error) {
			return s.useCapability(map[string]string{"capability": "restart", "want": name})
		},
	}
}

// offerFinders are the wants on the board that find things (their type keeps
// a result), but except — those with news lately first.
func (s *Server) offerFinders(except string) []*mywant.Want {
	out := s.boardFinders(except)
	recent := map[string]int{}
	if s.notifications != nil {
		for i, n := range s.notifications.All(200) {
			if _, seen := recent[n.TargetID]; !seen && n.TargetType == "want" {
				recent[n.TargetID] = i
			}
		}
	}
	rank := func(w *mywant.Want) int {
		if i, ok := recent[w.Metadata.ID]; ok {
			return i
		}
		return 1 << 20
	}
	sort.SliceStable(out, func(i, j int) bool { return rank(out[i]) < rank(out[j]) })
	if len(out) > offerOtherWants {
		out = out[:offerOtherWants]
	}
	return out
}

// boardFinders are the wants on the board that find things (a result
// field), out in the open (not archived, placed), not a character's nor the
// robot's.
func (s *Server) boardFinders(except string) []*mywant.Want {
	if s.globalBuilder == nil || s.wantTypeLoader == nil {
		return nil
	}
	var out []*mywant.Want
	for _, w := range s.globalBuilder.GetWants() {
		if w.Metadata.ID == except || characterWantTypes[w.Metadata.Type] || w.Metadata.Name == robotWantName {
			continue
		}
		if w.GetLabel(robotArchived) == "true" || w.GetAnnotation(robotCanvasX) == "" {
			continue
		}
		if def := s.wantTypeLoader.GetDefinition(w.Metadata.Type); def == nil || def.FinalResultField == "" {
			continue
		}
		out = append(out, w)
	}
	return out
}

var (
	offerYes = []string{"はい", "うん", "お願い", "おねがい", "頼む", "たのむ", "やって", "いいよ", "ok", "yes", "よろしく", "そうして"}
	offerNo  = []string{"いいえ", "いや", "いらない", "結構", "けっこう", "やめて", "大丈夫", "no", "不要", "しない"}
)

// offerReplyKind says whether said is a yes or a no to an offer ("" neither):
// short, and starting with one of the words.
func offerReplyKind(said string) string {
	t := strings.ToLower(strings.TrimSpace(strings.Trim(said, "。！!、,. ")))
	if t == "" || len([]rune(t)) > 12 {
		return ""
	}
	for _, w := range offerNo { // 「いいえ」 before 「いいよ」
		if strings.HasPrefix(t, w) {
			return "skip"
		}
	}
	for _, w := range offerYes {
		if strings.HasPrefix(t, w) {
			return "accept"
		}
	}
	return ""
}
