package server

import (
	"testing"
	"time"

	ws "github.com/onelittlenightmusic/want-spec"
	mywant "mywant/engine/core"
)

func TestBedAlarmStep(t *testing.T) {
	at := func(s string) time.Time { return testAt("2026-12-31 " + s) }
	rang := at("07:00").Format(time.RFC3339)
	yesterday := testAt("2026-12-30 07:00").Format(time.RFC3339)
	for name, c := range map[string]struct {
		alarm, rangAt, wokeAt string
		before, in            []string
		looked                bool
		now                   time.Time
		ring                  bool
		woke                  string
	}{
		"rings":               {"07:00", yesterday, "", []string{"p"}, []string{"p"}, true, at("07:00"), true, ""},
		"not yet":             {"07:00", "", "", []string{"p"}, []string{"p"}, true, at("06:59"), false, ""},
		"rung today":          {"07:00", rang, "", []string{"p"}, []string{"p"}, true, at("07:10"), false, ""},
		"nobody in bed":       {"07:00", "", "", nil, nil, true, at("07:00"), false, ""},
		"too late to ring":    {"07:00", "", "", []string{"p"}, []string{"p"}, true, at("10:30"), false, ""},
		"no alarm":            {"", "", "", []string{"p"}, nil, true, at("07:05"), false, ""},
		"got up":              {"07:00", rang, "", []string{"p"}, nil, true, at("07:05"), false, "p"},
		"got up early":        {"07:00", "", "", []string{"p"}, nil, true, at("06:30"), false, "p"},
		"got up in the night": {"07:00", "", "", []string{"p"}, nil, true, at("03:00"), false, ""},
		"woke already":        {"07:00", rang, rang, []string{"p"}, nil, true, at("07:30"), false, ""},
		"first look":          {"07:00", rang, "", nil, nil, false, at("07:05"), false, ""},
		"one of two got up":   {"07:00", rang, "", []string{"p", "q"}, []string{"q"}, true, at("07:05"), false, "p"},
	} {
		ring, woke := bedAlarmStep(c.alarm, c.rangAt, c.wokeAt, c.before, c.in, c.looked, c.now)
		if ring != c.ring || woke != c.woke {
			t.Errorf("%s: ring %v woke %q", name, ring, woke)
		}
	}
}

// A trigger's with: what of it holds is told along.
func TestWatchWith(t *testing.T) {
	tells := map[string]string{
		"bed#woke":      "if: woke_by\nsay: おはようございます。\nonce: \"{woke_by}\"",
		"weather#today": "if: weather_text\nsay: \"{weather_text}\"\nonce: x",
		"gmail#travel":  "if: travel\nsay: 旅のメール\nonce: x",
	}
	tellOf := func(w, c string) (mywant.CapabilityTell, bool) {
		text, ok := tells[w+"#"+c]
		if !ok {
			return mywant.CapabilityTell{}, false
		}
		return tellFrom(t, text), true
	}
	state := map[string]any{"woke_by": "p", "weather_text": "快晴 7°C"}
	read := func(string) (watchRead, bool) { return watchOf(state), true }
	watch := mywant.CharacterWatch{Triggers: []ws.CharacterTrigger{{WantType: "bed", Capability: "woke",
		With: []string{"weather#today", "gmail#travel", "nothing#here"}}}}
	w, ok := watchWord(watch, tellOf, read, testAt("2026-12-31 07:05"))
	if !ok || w.Text != "おはようございます。\n快晴 7°C" || w.Kind != "woke" {
		t.Fatalf("%v %q", ok, w.Text)
	}
}
