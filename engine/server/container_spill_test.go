package server

import "testing"

func TestSpillCellsStartsWhereTheContainerStood(t *testing.T) {
	occupied := map[[2]int]bool{{5, 4}: true}
	got := spillCells([2]int{5, 5}, 3, occupied)
	if len(got) != 3 {
		t.Fatalf("got %d cells, want 3", len(got))
	}
	if got[0] != [2]int{5, 5} {
		t.Fatalf("first cell %v, want the container's own cell", got[0])
	}
	seen := map[[2]int]bool{}
	for _, c := range got {
		if c == [2]int{5, 4} {
			t.Fatalf("gave a taken cell %v", c)
		}
		if seen[c] {
			t.Fatalf("gave %v twice", c)
		}
		seen[c] = true
		if d := max(absInt(c[0]-5), absInt(c[1]-5)); d > 1 {
			t.Fatalf("cell %v is not beside the container", c)
		}
	}
}
