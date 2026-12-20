package server

import (
	"testing"

	mywant "mywant/engine/core"
)

// Who offers with what: a mind, Apple FM by label, else nothing; the robot
// is Laya's (robot_offer.go).
func TestCharacterSpeaker(t *testing.T) {
	cases := []struct {
		c    mywant.Character
		want string
	}{
		{mywant.Character{ID: "a", Mind: &mywant.CharacterMind{Agent: "mind_claude_code"}}, "mind"},
		{mywant.Character{ID: "b", Labels: map[string]string{labelSpeaksWith: speaksWithAppleFM}}, speaksWithAppleFM},
		{mywant.Character{ID: "c"}, ""},
		{mywant.Character{ID: robotCharacterID, Labels: map[string]string{labelSpeaksWith: speaksWithAppleFM}}, ""},
	}
	for _, tc := range cases {
		if got := characterSpeaker(tc.c); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.c.ID, got, tc.want)
		}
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
