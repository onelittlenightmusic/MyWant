package server

import "testing"

func TestIsHomeWord(t *testing.T) {
	for _, w := range []string{"うち", "家", "自宅", " おうち ", "Home"} {
		if !isHomeWord(w) {
			t.Errorf("%q should be home", w)
		}
	}
	for _, w := range []string{"国分寺", "うちだ", "中野坂上", ""} {
		if isHomeWord(w) {
			t.Errorf("%q should not be home", w)
		}
	}
}

func TestHomeThingIn(t *testing.T) {
	groups := []homeGroup{
		{name: "国分寺", things: [][2]string{{"stations", "国分寺"}, {"cities", "kokubunji"}}},
		{name: "中野坂上", things: [][2]string{{"addresses", "自宅"}, {"stations", "中野坂上"}, {"cities", "nakano"}}},
	}
	keys := map[string]bool{"addresses": true}
	if got := homeThingIn("station", keys, groups); got != "中野坂上" {
		t.Errorf("station: got %q, want 中野坂上", got)
	}
	if got := homeThingIn("address", keys, groups); got != "自宅" {
		t.Errorf("address: got %q, want 自宅", got)
	}
	if got := homeThingIn("artist", keys, groups); got != "" {
		t.Errorf("artist: got %q, want none", got)
	}
	if got := homeThingIn("station", map[string]bool{}, groups); got != "" {
		t.Errorf("no 自宅: got %q, want none", got)
	}
}
