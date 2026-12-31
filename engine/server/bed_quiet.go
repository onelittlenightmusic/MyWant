package server

// bed_quiet.go — the board's お休みモード: while anyone lies in a bed (stands
// on a want of type bed — its `characters`, kept by the occupancy rule), the
// board does not call out. Nothing is pushed to the devices (a want's news is
// still kept and murmured on its tile), the robot tells no news unasked, and
// nothing is offered unasked (the robot's after news, a character's beside
// someone, a want's to whoever stays on it); the robot's chat, opened by the
// person, still offers. Step off the bed, and it is as before.
//
// What must wake them still does: a want the bed hears (its spec.hear — a
// reminder, an alarm set beside it: the type and the nearest of it, or a want
// by name, at the timings named) still pushes its notices while they sleep
// (wakes).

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
