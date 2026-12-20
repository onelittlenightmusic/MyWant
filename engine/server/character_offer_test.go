package server

import (
	"testing"

	mywant "mywant/engine/core"
)

// Who offers of itself: a character with a mind registered (any model);
// not one without, nor the robot.
func TestCharacterSpeaker(t *testing.T) {
	if got := characterSpeaker(mywant.Character{ID: "c"}); got != "" {
		t.Errorf("no mind: %q", got)
	}
	if got := characterSpeaker(mywant.Character{ID: robotCharacterID}); got != "" {
		t.Errorf("the robot: %q", got)
	}
}

// The model's pick, read: "番号: 一言".
func TestOfferChoice(t *testing.T) {
	for in, want := range map[string]string{"2: 天気も見る？": "2", "1．乗り換え、調べる？": "1", "天気も見る？": ""} {
		m := offerChoice.FindStringSubmatch(in)
		got := ""
		if m != nil {
			got = m[1]
		}
		if got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}
