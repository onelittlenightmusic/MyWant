package server

import (
	"sort"
	"strconv"

	mywant "mywant/engine/core"
)

// What a container holds — a character's bag, a fridge on the board (the GUI's
// bag/bagModel) — is marked on each want held: the container's id and a pocket
// (annotations mywant.io/bag, mywant.io/bag-slot) in place of a cell.
const (
	containerOwnerAnnotation = "mywant.io/bag"
	containerSlotAnnotation  = "mywant.io/bag-slot"
)

// spillContainers puts what deleted wants held back on the board before they
// go: on the cell the container stood on, then the free cells nearest it, in
// pocket order — so a fridge deleted leaves its contents where it was, not
// somewhere the board would have to choose for them.
func (s *Server) spillContainers(deleted []string) {
	if s.globalBuilder == nil || len(deleted) == 0 {
		return
	}
	gone := make(map[string]bool, len(deleted))
	for _, id := range deleted {
		gone[id] = true
	}
	all := s.globalBuilder.GetWants()
	held := map[string][]*mywant.Want{}
	occupied := map[[2]int]bool{}
	for _, w := range all {
		if w == nil {
			continue
		}
		if o := w.GetAnnotation(containerOwnerAnnotation); o != "" && gone[o] {
			held[o] = append(held[o], w)
			continue
		}
		if !gone[w.Metadata.ID] {
			markWantOccupied(w, occupied)
		}
	}
	for _, id := range deleted {
		inside := held[id]
		if len(inside) == 0 {
			continue
		}
		c, _, found := s.globalBuilder.FindWantByID(id)
		if !found {
			continue
		}
		labels := c.GetAnnotations()
		x, errX := strconv.Atoi(labels[canvasLabelX])
		y, errY := strconv.Atoi(labels[canvasLabelY])
		if errX != nil || errY != nil {
			continue // a container with no cell (in a bag itself): the board places them
		}
		slot := func(w *mywant.Want) int {
			n, err := strconv.Atoi(w.GetAnnotation(containerSlotAnnotation))
			if err != nil {
				return 1 << 30
			}
			return n
		}
		sort.SliceStable(inside, func(i, j int) bool { return slot(inside[i]) < slot(inside[j]) })
		cells := spillCells([2]int{x, y}, len(inside), occupied)
		for i, w := range inside {
			wid := w.Metadata.ID
			if i < len(cells) {
				_ = s.globalBuilder.QueueWantSetAnnotation(wid, canvasLabelX, strconv.Itoa(cells[i][0]))
				_ = s.globalBuilder.QueueWantSetAnnotation(wid, canvasLabelY, strconv.Itoa(cells[i][1]))
			}
			_ = s.globalBuilder.QueueWantSetAnnotation(wid, containerOwnerAnnotation, "")
			_ = s.globalBuilder.QueueWantSetAnnotation(wid, containerSlotAnnotation, "")
		}
	}
}

// spillCells returns n free cells nearest at — at itself first — in rings
// outward, marking each taken as it is given.
func spillCells(at [2]int, n int, occupied map[[2]int]bool) [][2]int {
	out := make([][2]int, 0, n)
	take := func(c [2]int) bool {
		if occupied[c] {
			return false
		}
		occupied[c] = true
		out = append(out, c)
		return len(out) == n
	}
	if n == 0 || take(at) {
		return out
	}
	for r := 1; r <= 12; r++ {
		for dy := -r; dy <= r; dy++ {
			for dx := -r; dx <= r; dx++ {
				if max(absInt(dx), absInt(dy)) != r {
					continue
				}
				if take([2]int{at[0] + dx, at[1] + dy}) {
					return out
				}
			}
		}
	}
	return out
}
