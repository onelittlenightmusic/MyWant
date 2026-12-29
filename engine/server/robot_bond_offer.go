package server

// robot_bond_offer.go — what the robot offers from the person's story with
// the wants (their bonds, want_context.go), in place of running again any
// want busy lately (「XXXも最新にしましょうか？」, which nobody wanted).
//
// What is offered is chosen by rule, from what the bonds kept by rule — never
// a model's judgement of what to keep (Laya weighs only whether an offer fits
// now, robot_offer.go):
//
//   - usual_next: the want they go on to after this one, five times or more
//     (after news, from the want that told it; in the chat, from the want
//     they were on last);
//   - asked_often, now: what they asked of a want three times or more, the
//     last time in this part of the day;
//   - reask: what they asked again, not answered since (within a day);
//   - heard: what a want said to the one offering (the robot, a character),
//     newer than their last time with it (within a day) — taken to them;
//   - and what the one offering is asked to do often now (its own asked:
//     robot.tool, character.tool).
//
// The person's bonds, not the robot's: the robot goes where it is sent and
// follows, so where it has been is not what they like. What it heard, and
// what it is asked, are its own. Any character offers the same way — its
// own LLM says whether and how (character_offer.go), as Laya does for the
// robot. With little in the bonds, little is offered: an offer of
// nothing in particular is worse than none.

import (
	"fmt"
	"sort"
	"time"

	mywant "mywant/engine/core"
)

const (
	// bondOfferRecent: what is offered from a reask, or a word the robot
	// heard, is this fresh.
	bondOfferRecent = 24 * time.Hour
	// bondOffersMax: how many offers the bonds make.
	bondOffersMax = 6
)

// bondSeed is one offer as the bonds give it, read under the store's lock,
// made into a candidate after.
type bondSeed struct {
	rule, want, capability, said string
	count                        int
}

// bondSeeds: what the person's (character) bonds, and the teller's (the one
// offering), give to offer now; from is the want the offer follows ("" — the
// one they were on last).
func (c *wantContextStore) bondSeeds(character, teller, from string, now time.Time) []bondSeed {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.loadLocked()
	if from == "" {
		if v, ok := c.lastVisit[character]; ok {
			from = v.want
		}
	}
	recent := func(at string, within time.Duration) bool {
		t, err := time.Parse(time.RFC3339, at)
		return err == nil && now.Sub(t) <= within
	}
	var out []bondSeed
	if wc := c.byWant[from]; wc != nil && character != "" {
		if b := wc.Characters[character]; b != nil {
			for id, t := range b.Next {
				if t.Count >= wantBondNextOften && recent(t.LastAt, wantBondForgetAfter) {
					out = append(out, bondSeed{rule: "usual_next", want: id, count: t.Count})
				}
			}
		}
	}
	part := dayPart(now)
	often := func(id string, b *wantBond) {
		for capability, t := range b.Asked {
			at, err := time.Parse(time.RFC3339, t.LastAt)
			if err == nil && t.Count >= wantBondAskedOften && now.Sub(at) <= wantBondForgetAfter && dayPart(at) == part {
				out = append(out, bondSeed{rule: "asked_often", want: id, capability: capability, count: t.Count})
			}
		}
	}
	for id, wc := range c.byWant {
		if r := wc.Characters[teller]; r != nil && teller != character {
			often(id, r)
		}
		if b := wc.Characters[character]; b != nil && character != "" {
			often(id, b)
			for capability, e := range b.Unanswered {
				if recent(e.At, bondOfferRecent) {
					out = append(out, bondSeed{rule: "reask", want: id, capability: capability})
				}
			}
		}
		// What the teller heard of it, newer than their last time with it.
		if r := wc.Characters[teller]; r != nil && teller != character && len(r.Shared) > 0 && id != from {
			last := r.Shared[len(r.Shared)-1]
			seen := ""
			if b := wc.Characters[character]; b != nil {
				seen = b.LastSeenAt
			}
			if recent(last.At, bondOfferRecent) && (seen == "" || seen < last.At) && !toldOfWant(id, last.At) {
				out = append(out, bondSeed{rule: "heard", want: id, said: last.Say})
			}
		}
	}
	// The likeliest first: a reask, what comes next, what is asked often,
	// what was heard; the more often, the earlier.
	rank := map[string]int{"reask": 0, "usual_next": 1, "asked_often": 2, "heard": 3}
	sort.SliceStable(out, func(i, j int) bool {
		if rank[out[i].rule] != rank[out[j].rule] {
			return rank[out[i].rule] < rank[out[j].rule]
		}
		if out[i].count != out[j].count {
			return out[i].count > out[j].count
		}
		return out[i].want < out[j].want
	})
	return out
}

// bondOffers are the offers the bonds make (see the file's head), each about
// a want still on the board; except is the want whose own offers are made
// beside these (the news).
func (s *Server) bondOffers(character, teller, from, except string, now time.Time) []offerCandidate {
	var out []offerCandidate
	seen := map[string]bool{}
	for _, seed := range wantContexts.bondSeeds(character, teller, from, now) {
		if len(out) >= bondOffersMax {
			break
		}
		w := s.findWantByIDOrName(seed.want)
		if w == nil || w.Metadata.ID == except || w.Metadata.Type == "robot" {
			continue
		}
		c, ok := s.bondOffer(w, seed)
		if !ok || seen[c.Key] {
			continue
		}
		seen[c.Key] = true
		out = append(out, c)
	}
	return out
}

// bondOffer is one seed as an offer: what Laya reads (Text, with why), what
// the robot says (Ask), and what is done on a yes.
func (s *Server) bondOffer(w *mywant.Want, seed bondSeed) (offerCandidate, bool) {
	name := w.Metadata.Name
	switch seed.rule {
	case "usual_next":
		c := s.offerRestart(w, false)
		c.Text = fmt.Sprintf("いつもこのあとに見る「%s」を、もう一度実行して最新にする", name)
		c.Ask = fmt.Sprintf("いつもこのあと見る「%s」も最新にしましょうか？", name)
		return c, true
	case "asked_often", "reask":
		why := fmt.Sprintf("この時間によく頼む（%d回）", seed.count)
		ask := fmt.Sprintf("いつもの「%s」を調べましょうか？", name)
		if seed.rule == "reask" {
			why = "さっき聞き直して、まだ答えていない"
			ask = fmt.Sprintf("さっきの「%s」、もう一度調べましょうか？", name)
		}
		if seed.capability == "" || seed.capability == "-" || seed.capability == "restart" {
			c := s.offerRestart(w, false)
			c.Key = seed.rule + ":" + c.Key
			c.Text = fmt.Sprintf("「%s」を、もう一度実行して最新にする（%s）", name, why)
			c.Ask = ask
			return c, true
		}
		ref := name + "#" + seed.capability
		return offerCandidate{
			Key: seed.rule + ":cap:" + ref, Want: name, WantID: w.Metadata.ID, Type: w.Metadata.Type,
			Capability: seed.capability,
			Text:       fmt.Sprintf("「%s」で %s を調べる（%s）", name, seed.capability, why),
			Ask:        ask, Pill: fmt.Sprintf("「%s」を調べる", name),
			run: func(s *Server) (string, error) {
				return s.useCapability(map[string]string{"capability": ref})
			},
		}, true
	case "heard":
		said := firstLine(seed.said, 40)
		return offerCandidate{
			Key: "heard:" + name, Want: name, WantID: w.Metadata.ID, Type: w.Metadata.Type,
			Text: fmt.Sprintf("「%s」が「%s」と言っていた。まだ本人は見ていない。そこへ案内する", name, said),
			Ask:  fmt.Sprintf("「%s」が「%s」と言っていました。見に行きますか？", name, said),
			Pill: fmt.Sprintf("「%s」を見る", name),
			Done: fmt.Sprintf("「%s」に来ました。", name),
			run: func(s *Server) (string, error) {
				return s.robotRunTool("point", map[string]string{"name": name}), nil
			},
		}, true
	}
	return offerCandidate{}, false
}
