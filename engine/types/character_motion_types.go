package types

import (
	"time"

	. "mywant/engine/core"
)

func init() {
	RegisterWithInit(func() {
		RegisterWantImplementation[CharacterMotionWant, CharacterMotionLocals]("character_motion")
	})
}

// CharacterMotionLocals holds this want's own pacing clock. In-memory only,
// on purpose: a restart is itself a fine moment to start re-pacing from
// zero, and nothing about a paused clock needs to survive one.
type CharacterMotionLocals struct {
	lastTickAt time.Time
}

// CharacterMotionWant moves a character: its own going flag (set only by a footstep on a
// going want) and the gear/direction votes of what it stands on, resolved each
// CharacterMotionInterval into the cursor store; x/y only mirror it for the card. One per character.
type CharacterMotionWant struct {
	Want
}

func (w *CharacterMotionWant) GetLocals() *CharacterMotionLocals {
	return CheckLocalsInitialized[CharacterMotionLocals](&w.Want)
}

func (w *CharacterMotionWant) Initialize() {
	w.SetCurrent("x", 0.0)
	w.SetCurrent("y", 0.0)
	// Only on first init, not on every restart — same guard as going/
	// direction's own dx/dy/going, and for the same reason: a character who
	// was going when the server went down should still be going when it
	// comes back up, not silently reset to stopped.
	if _, ok := w.GetCurrent("going"); !ok {
		w.SetCurrent("going", false)
	}
	// Written once, not every tick: a character never finishes being able to
	// move, so this never has anywhere else to go. Progress() runs on the
	// engine's own 100ms reconcile cadence, far more often than this want
	// actually does anything (see CharacterMotionInterval) — restating an
	// unchanging value there would just be log noise on every tick that has
	// nothing to say.
	w.SetCurrent("achieving_percentage", 50)
}

// Progress moves the character at most once every CharacterMotionInterval,
// no matter how often the engine calls this — the engine reconciles every
// want far more often than that (GlobalReconcileInterval, 100ms), and each
// real move is a whole grid cell, so calling the mover on every reconcile
// tick unpaced would move a character several times too fast.
func (w *CharacterMotionWant) Progress() {
	locals := w.GetLocals()
	now := time.Now()
	if !locals.lastTickAt.IsZero() && now.Sub(locals.lastTickAt) < CharacterMotionInterval {
		return
	}
	locals.lastTickAt = now

	// Nil before the server has wired it up (or in a context with no server
	// at all, e.g. a unit test) — a no-op tick, same defensive style as the
	// GetGlobalChainBuilder() == nil checks throughout this codebase.
	if CharacterMotionTick == nil {
		return
	}
	characterID := w.GetStringParam("character_id", "")
	if characterID == "" {
		return
	}
	x, y, moved := CharacterMotionTick(characterID, &w.Want)
	if moved {
		w.SetCurrent("x", x)
		w.SetCurrent("y", y)
	}
}

// IsAchieved is always false: a character never finishes being able to
// move. Same reasoning as character_chat's own IsAchieved.
func (w *CharacterMotionWant) IsAchieved() bool { return false }
