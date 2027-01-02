package mywant

import "time"

// CharacterMotionInterval is how often a "character_motion" want actually
// moves its character — self-paced (see that want type's own Progress()),
// since the engine reconciles every want far more often than this
// (GlobalReconcileInterval, 100ms) and each real move is a whole grid cell:
// calling the mover on every reconcile tick without pacing would move a
// character 2.5x too fast.
const CharacterMotionInterval = 250 * time.Millisecond

// CharacterMotionTick is set by the server (driveOneCharacterTick) to move one character a tick —
// cursor store, button occupancy, SSE — handed the character_motion want for its going field. Here
// to break the types→server import cycle; nil (no server) makes the tick a no-op.
var CharacterMotionTick func(characterID string, motionWant *Want) (x, y float64, moved bool)
