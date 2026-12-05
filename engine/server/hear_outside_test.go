package server

import (
	"testing"
	"time"

	mywant "mywant/engine/core"
)

func TestOutsideMurmurCarriesTheLinkAndWhereItCameFrom(t *testing.T) {
	now := time.Unix(1700000000, 0)
	m := outsideMurmur(outsideMessage{Text: "見て", URL: "https://example.com/a", From: "Safari"}, now)
	if m.FromType != mywant.OutsideSpeakerType || m.FromName != "Safari" || m.FromID != "" {
		t.Fatalf("speaker = %q %q %q", m.FromType, m.FromName, m.FromID)
	}
	if m.Text != "見て\nhttps://example.com/a" {
		t.Fatalf("text = %q", m.Text)
	}
	if m.Fields["url"] != "https://example.com/a" || m.Fields["text"] != "見て" {
		t.Fatalf("fields = %v", m.Fields)
	}
	if bare := outsideMurmur(outsideMessage{URL: "https://example.com/a"}, now); bare.Text != "https://example.com/a" || bare.FromName != "外から" {
		t.Fatalf("a link alone = %q from %q", bare.Text, bare.FromName)
	}
}

func TestHearsOutsideOnlyWhenNamed(t *testing.T) {
	w := &mywant.Want{}
	w.Spec.Hear = []mywant.HearSpec{{Type: "game_score", Timings: []string{"scored"}}}
	if mywant.HearsOutside(w) {
		t.Fatal("a want hearing a type on the board heard from outside")
	}
	w.Spec.Hear = append(w.Spec.Hear, mywant.HearSpec{Type: mywant.HearOutside})
	if !mywant.HearsOutside(w) {
		t.Fatal("a want naming any-outside did not hear from outside")
	}
}
