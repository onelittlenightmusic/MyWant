package server

import (
	"testing"
	"time"
)

// What a turn is given of a context: earlier entries that fit (not this
// conversation's), what was read in when it fits, and the latest when the
// mind is new or the context was just put in use.
func TestPastEntries(t *testing.T) {
	now := time.Date(2026, 12, 20, 21, 0, 0, 0, time.Local)
	at := func(d time.Duration) string { return now.Add(-d).Format(time.RFC3339) }
	all := []contextEntry{
		{At: at(72 * time.Hour), Kind: entryImported, Said: "GUI にアニメーションを足すときは前後で負荷を測る"},
		{At: at(48 * time.Hour), Kind: entryChat, Mind: "mind_claude_code", Said: "天気はどう？", Answer: "晴れだよ"},
		{At: at(time.Minute), Kind: entryChat, Mind: "mind_claude_code", Said: "アニメーションの話の続き", Answer: "うん"},
	}
	got := pastEntries(all, "盤面にアニメーションを足したい", "mind_claude_code", false, now)
	if len(got) != 1 || got[0].Kind != entryImported {
		t.Fatalf("same mind: %+v", got)
	}
	if got := pastEntries(all, "こんにちは", "mind_ollama", false, now); len(got) != 3 {
		t.Fatalf("a new mind: %+v", got)
	}
	if got := pastEntries(all, "こんにちは", "mind_claude_code", true, now); len(got) != 3 {
		t.Fatalf("a context just put in use: %+v", got)
	}
}
