package server

import (
	"strings"
	"testing"
)

// One prompt for every model: who, after what, the candidates numbered, how
// to answer.
func TestOfferPrompt(t *testing.T) {
	p := offerPrompt(offerRequest{Trigger: triggerBeside, Situation: "夜です。",
		Cands: []offerCandidate{{Text: "天気を最新にする"}, {Text: "乗り換えを調べる"}}, Max: 1}, "盤面のキャラクター「fm」", "Hero")
	for _, want := range []string{"あなたは盤面のキャラクター「fm」。Heroに勧めるか決めます。", "きっかけ: 相手がそばにしばらくいる", "いま: 夜です。", "1. 天気を最新にする", "2. 乗り換えを調べる", "最大1つ", "「なし」"} {
		if !strings.Contains(p, want) {
			t.Errorf("prompt lacks %q:\n%s", want, p)
		}
	}
}

// One reader for every model's answer: 番号: 一言 lines, なし, else unread;
// a number the candidate does not hold is not taken.
func TestParseOfferPicks(t *testing.T) {
	cands := []offerCandidate{{Text: "中野新橋店の20:00が空いている"}, {Text: "天気を最新にする"}}
	if p, ok := parseOfferPicks("2: 天気も見る？\n1: 20:00、行く？", cands, 3); !ok || len(p) != 2 || p[0].Words != "天気も見る？" || p[0].Cand.Text != cands[1].Text {
		t.Errorf("two picks: %v %v", p, ok)
	}
	if p, ok := parseOfferPicks("なし", cands, 1); !ok || len(p) != 0 {
		t.Errorf("なし: %v %v", p, ok)
	}
	if _, ok := parseOfferPicks("天気も見る？", cands, 1); ok {
		t.Error("words with no number read as a pick")
	}
	if _, ok := parseOfferPicks("1: 21:00が空いてるよ？", cands, 1); ok {
		t.Error("a number the candidate does not hold taken")
	}
	if p, _ := parseOfferPicks("2: 天気も見る？\n1: 行く？", cands, 1); len(p) != 1 {
		t.Errorf("more than max: %d", len(p))
	}
}
