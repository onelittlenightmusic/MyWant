package server

import (
	"testing"
	"time"
)

// What a turn is given of the history: earlier answers that fit (not this
// conversation's), and when the mind is new, the latest whatever they were.
func TestPastAnswers(t *testing.T) {
	now := time.Date(2026, 12, 20, 21, 0, 0, 0, time.Local)
	at := func(d time.Duration) string { return now.Add(-d).Format(time.RFC3339) }
	all := []keptAnswer{
		{At: at(48 * time.Hour), Mind: "mind_claude_code", Said: "アニメーションを足すときは？", Answer: "前後で負荷を測ってね"},
		{At: at(24 * time.Hour), Mind: "mind_claude_code", Said: "天気はどう？", Answer: "晴れだよ"},
		{At: at(time.Minute), Mind: "mind_claude_code", Said: "アニメーションの話の続き", Answer: "うん"},
	}
	got := pastAnswers(all, "盤面にアニメーションを足したい", "mind_claude_code", now)
	if len(got) != 1 || got[0].Answer != "前後で負荷を測ってね" {
		t.Fatalf("same mind: %+v", got)
	}
	got = pastAnswers(all, "こんにちは", "mind_ollama", now)
	if len(got) != 3 {
		t.Fatalf("a new mind is given the latest: %+v", got)
	}
}
