package server

import (
	"log"

	mywant "mywant/engine/core"
)

// Every character gets one motion want (motion-<characterId>), which moves it on its own schedule by
// calling driveOneCharacterTick; without it nothing resolves its going/gear/direction votes.
const characterMotionWantType = "character_motion"

func characterMotionWantName(characterID string) string {
	return "motion-" + characterID
}

// ensureCharacterMotionWants creates the missing motion wants for every
// character that has none.
//
// Idempotent and cheap, same as ensureCharacterChatWants: looks for the want
// by name first, so a character that already has one costs a map lookup.
// Called on the way up and whenever a character is created, which between
// them covers characters that predate this and characters that arrive after
// it.
func (s *Server) ensureCharacterMotionWants() {
	for _, c := range mywant.ListCharacters() {
		s.ensureCharacterMotionWant(c.ID)
	}
}

func (s *Server) ensureCharacterMotionWant(characterID string) {
	name := characterMotionWantName(characterID)
	if existing := s.findWantByIDOrName(name); existing != nil {
		// Re-assert the mark. A want that predates this being a system want
		// is still on disk without it, and would be swept away by the next
		// world switch exactly as before (see clearNonSystemWants).
		existing.Metadata.IsSystemWant = true
		return
	}

	want := &mywant.Want{
		Metadata: mywant.Metadata{
			ID:   name,
			Name: name,
			Type: characterMotionWantType,
			// A character's legs belong to the person, not to the board —
			// same reasoning as the chat want. Switching worlds tears down
			// every want that is not a system want, which is right for the
			// things a world is made of and wrong for this: the person is
			// the same person in every world, and without the mark they
			// would stop being able to move the first time anybody
			// travelled.
			IsSystemWant: true,
			Annotations: map[string]string{
				canvasLabelNear: characterID,
			},
		},
		Spec: mywant.WantSpec{
			Params: map[string]any{"character_id": characterID},
		},
	}

	if _, err := s.globalBuilder.AddWantsAsyncWithTracking([]*mywant.Want{want}); err != nil {
		log.Printf("[CharacterMotion] could not create motion want for %s: %v", characterID, err)
		return
	}
	log.Printf("[CharacterMotion] created %s", name)
}
