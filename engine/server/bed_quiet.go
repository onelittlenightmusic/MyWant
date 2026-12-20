package server

// bed_quiet.go — the board's お休みモード: while anyone lies in a bed (stands
// on a want of type bed — its `characters`, kept by the occupancy rule), the
// board does not call out. Nothing is pushed to the devices (a want's news is
// still kept and murmured on its tile), the robot tells no news unasked, and
// nothing is offered unasked (the robot's after news, a character's beside
// someone, a want's to whoever stays on it); the robot's chat, opened by the
// person, still offers. Step off the bed, and it is as before.

import mywant "mywant/engine/core"

// bedType is the want type that quiets the board.
const bedType = "bed"

// asleep: someone is in a bed now.
func (s *Server) asleep() bool {
	if s == nil || s.globalBuilder == nil {
		return false
	}
	for _, w := range s.globalBuilder.GetWants() {
		if w.Metadata.Type != bedType || w.IsArchived() {
			continue
		}
		if len(mywant.GetState[[]any](w, "characters", nil)) > 0 {
			return true
		}
	}
	return false
}
