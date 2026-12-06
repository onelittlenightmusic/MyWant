package server

import (
	"testing"

	ws "github.com/onelittlenightmusic/want-spec"
	mywant "mywant/engine/core"
)

func TestOutsideMurmurCarriesTheLinkAndWhereItCameFrom(t *testing.T) {
	m := heardFromOutside(ws.Murmur{
		Metadata: ws.MurmurMetadata{ID: "murmur-1", At: "2026-12-06T10:00:00Z"},
		Spec:     outsideMessage{Text: "見て", URL: "https://example.com/a", From: "Safari"}.murmur("w1").Spec,
	})
	if m.FromType != mywant.OutsideSpeakerType || m.FromName != "Safari" || m.FromID != "" || m.MurmurID != "murmur-1" {
		t.Fatalf("speaker = %q %q %q", m.FromType, m.FromName, m.FromID)
	}
	if m.Text != "見て\nhttps://example.com/a" {
		t.Fatalf("text = %q", m.Text)
	}
	if m.Fields["url"] != "https://example.com/a" || m.Fields["text"] != "見て" {
		t.Fatalf("fields = %v", m.Fields)
	}
	if bare := heardFromOutside(ws.Murmur{Spec: ws.MurmurSpec{URL: "https://example.com/a"}}); bare.Text != "https://example.com/a" || bare.FromName != "外から" {
		t.Fatalf("a link alone = %q from %q", bare.Text, bare.FromName)
	}
}

func TestOutsideTimingsAndReadingText(t *testing.T) {
	spec := ws.MurmurSpec{Text: "a", Reading: &ws.Reading{Lines: []string{"Player 1 | 87"}}}
	if got := outsideTimings(spec); len(got) != 2 || got[0] != "text" || got[1] != "photo" {
		t.Fatalf("timings = %v", got)
	}
	if got := readingText(&ws.Reading{Lines: []string{"x"}, Fields: map[string]string{"score": "87", "course": "富士"}}); got != "course: 富士\nscore: 87" {
		t.Fatalf("reading text = %q", got)
	}
	w := &mywant.Want{}
	w.Spec.Hear = []mywant.HearSpec{{Type: mywant.HearOutside, Timings: []string{"photo"}}}
	if mywant.HearsOutsideAt(w, []string{"text"}) || !mywant.HearsOutsideAt(w, []string{"text", "photo"}) {
		t.Fatal("hears outside at its timings only")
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
