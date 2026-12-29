package commands

import "testing"

func TestTriggerNamed(t *testing.T) {
	names := []string{"a#soon", "b#soon", "b#usual"}
	for ref, want := range map[string]int{"b#soon": 1, "usual": 2, "soon": -1, "gone": -1} {
		if i, err := triggerNamed(names, ref); i != want || (err != nil) != (want < 0) {
			t.Errorf("%s: %d %v", ref, i, err)
		}
	}
}
