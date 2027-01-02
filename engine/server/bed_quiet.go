package server

// bed_quiet.go — お休みモード: while anyone lies on a bed want, nothing is pushed, told or offered unasked
// (the robot's chat still offers). What the bed hears (spec.hear: a reminder, an alarm beside it) still pushes.

import mywant "mywant/engine/core"

// bedType is the want type that quiets the board.
const bedType = "bed"

// occupiedBeds are the beds someone is in now.
func (s *Server) occupiedBeds() []*mywant.Want {
	if s == nil || s.globalBuilder == nil {
		return nil
	}
	var out []*mywant.Want
	for _, w := range s.globalBuilder.GetWants() {
		if w.Metadata.Type != bedType || w.IsArchived() {
			continue
		}
		if len(mywant.GetState[[]any](w, "characters", nil)) > 0 {
			out = append(out, w)
		}
	}
	return out
}

// asleep: someone is in a bed now.
func (s *Server) asleep() bool {
	return len(s.occupiedBeds()) > 0
}

// wakes: w's notice at these timings reaches the devices though someone is
// asleep — a bed they are in hears it: its spec.hear names w by name, or w's
// type with w among the nearest of it to the bed, and listens at one of the
// timings.
func (s *Server) wakes(w *mywant.Want, timings []string) bool {
	beds := s.occupiedBeds()
	if w == nil || len(beds) == 0 {
		return false
	}
	// A bed's own alarm wakes whoever sleeps in it (bed_alarm.go).
	if w.Metadata.Type == bedType && hearsAt([]string{bedAlarmTiming}, timings) {
		return true
	}
	var wants []*mywant.Want
	for _, bed := range beds {
		spec := bed.GetSpec()
		if spec == nil {
			continue
		}
		for _, e := range spec.Hear {
			if !hearsAt(e.Timings, timings) {
				continue
			}
			if e.Type == w.Metadata.Name {
				return true
			}
			if e.Type != w.Metadata.Type {
				continue
			}
			if wants == nil {
				wants = s.globalBuilder.GetWants()
			}
			if amongNearest(w, bed, wants, w.Metadata.Type, e.Nearest) {
				return true
			}
		}
	}
	return false
}
