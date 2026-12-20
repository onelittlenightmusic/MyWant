package server

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// With no model to choose (no robot want here for its mind to answer in),
// the pills are the first candidates in their own words — the same fallback
// as every offer (offer_model.go); worked out by the robot's mind.
func TestPickSuggestionsFallback(t *testing.T) {
	saved := offerGenerate
	defer func() { offerGenerate = saved }()
	offerGenerate = func(context.Context, string) (string, error) { return "", fmt.Errorf("no model") }
	night := time.Date(2026, 11, 19, 21, 0, 0, 0, time.Local)
	cands := []offerCandidate{
		{Key: "home:夜:transit_search", Pill: "いつもの中野坂上への乗り換え", Ask: "いつもの中野坂上への乗り換えを調べましょうか？"},
		{Key: "heard:smartgolf", Pill: "「smartgolf」を見る", Ask: "「smartgolf」が空きを見つけました。見に行きますか？"},
	}
	shown, by := (&Server{}).pickSuggestions("base", cands, night)
	if by != robotMindDefault || len(shown) != 2 {
		t.Fatalf("worked out %d by %q", len(shown), by)
	}
	if shown[0].Pill != "いつもの中野坂上への乗り換え" || shown[0].Ask != cands[0].Ask {
		t.Errorf("first = %q / %q", shown[0].Pill, shown[0].Ask)
	}
	for _, s := range shown {
		if s.ID == "" {
			t.Errorf("pill %q has no id", s.Pill)
		}
	}
}

func TestTakeSuggestionNeedsAPillShown(t *testing.T) {
	robotSuggests.Lock()
	robotSuggests.shown, robotSuggests.kept = nil, nil
	robotSuggests.Unlock()
	if _, ok := (&Server{}).takeSuggestion("suggest-1-0"); ok {
		t.Error("a pill never shown was taken")
	}
}
