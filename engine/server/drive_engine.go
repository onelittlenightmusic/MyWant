package server

import (
	"log"
	"math"
	"sync"
	"time"

	mywant "mywant/engine/core"
)

// baseSpeedCellsPerSec is the movement speed (in canvas grid cells) for a
// character with an effective gear multiplier of 1.0.
const baseSpeedCellsPerSec = 1.0

// driveHeadings remembers each driven character's last resolved heading, so a
// character keeps moving in the same direction on ticks where no "direction"
// want currently targets it. This also gives a later "route"/"redirection"
// phase a natural place to override the heading before it's applied.
//
// Keyed by characterID and touched from driveOneCharacterTick, which today's
// own want engine can call for different characters on different goroutines
// at once (each character's own "character_motion" want runs through the
// normal reconcile loop), so a map read/write here needs its own lock. See
// driveMu.
var driveHeadings = map[string]float64{}

// driveMu guards driveHeadings. Used to also guard a "going" ownership map
// shared across characters — removed once going itself moved onto each
// character's own "character_motion" want (see that type's "going" field):
// a character's going/stopped flag is that character's own state now, kept
// with them regardless of which going want (if any) they're currently
// touching, so there is nothing left to steal or leak between characters and
// nothing to carry forward — it was never anyone else's to begin with.
var driveMu sync.Mutex

type driveTarget struct {
	gearMultiplier float64
	hasGear        bool
	dirVectorX     float64
	dirVectorY     float64
	hasDirection   bool
}

// directionVectorOf and gearValueOf read a direction/gear want's persistent
// current-state fields through GetCurrent[float64], not a raw type
// assertion: a value SetCurrent wrote this tick really is a Go float64, but
// one loaded from state.yaml on boot came back through YAML's own decoder,
// which hands an integer-looking scalar back as int, not float64 — so
// `value.(float64)` used to fail silently for exactly the values these want
// types exist to persist (see want.go's prepareForRestart, fixed to stop
// discarding them — this is the next thing that broke once they actually
// survived a restart to be read). GetCurrent[T] coerces either
// representation.
func directionVectorOf(want *mywant.Want) (dx, dy float64) {
	return mywant.GetCurrent(want, "dx", 0.0), mywant.GetCurrent(want, "dy", 0.0)
}

func gearValueOf(want *mywant.Want) float64 {
	return mywant.GetCurrent(want, "value", 1.0)
}

// driveOneCharacterTick: one tick of motion for one character, from its character_motion want (handed over for
// its going field). Scans every want for the direction/gear votes naming it (O(wants), no reverse index).
// Returns the position and whether it moved, for the want to mirror.
func driveOneCharacterTick(s *Server, characterID string, motionWant *mywant.Want) (x, y float64, moved bool) {
	builder := mywant.GetGlobalChainBuilder()
	if builder == nil {
		return
	}

	target := collectDriveInputs(builder.GetWants(), targetsCharacters, characterID)

	going := mywant.GetCurrent(motionWant, "going", false)

	driveMu.Lock()
	heading, hasHeading := driveHeadings[characterID]
	if target.hasDirection && (target.dirVectorX != 0 || target.dirVectorY != 0) {
		heading = math.Atan2(target.dirVectorY, target.dirVectorX) * 180 / math.Pi
		if heading < 0 {
			heading += 360
		}
		hasHeading = true
		driveHeadings[characterID] = heading
	}
	driveMu.Unlock()

	dx, dy, moved := resolveMotion(going, heading, hasHeading, target.gearMultiplier, speedOfCharacter(characterID))
	if !moved {
		return 0, 0, false
	}
	x, y = moveDrivenCharacter(s, characterID, dx, dy)
	return x, y, true
}

// collectDriveInputs: every direction and gear want pointed at one target, character or thing alike (only
// the field naming it differs). O(wants) per target per tick.
func collectDriveInputs(allWants []*mywant.Want, field, id string) *driveTarget {
	target := &driveTarget{gearMultiplier: 1}
	for _, want := range allWants {
		switch want.Metadata.Type {
		case "gear":
			if !wantTargets(want, field, id) {
				continue
			}
			gearVal := gearValueOf(want)
			if !target.hasGear {
				target.gearMultiplier = 1
				target.hasGear = true
			}
			target.gearMultiplier *= gearVal
		case "direction":
			if !wantTargets(want, field, id) {
				continue
			}
			dxVal, dyVal := directionVectorOf(want)
			// Raw (unnormalized) vector: a want's magnitude acts as its weight
			// when combined with other direction wants naming the same target.
			target.dirVectorX += dxVal
			target.dirVectorY += dyVal
			target.hasDirection = true
		}
	}
	return target
}

// speedOfCharacter resolves a character's own configured speed, falling
// back to baseSpeedCellsPerSec when the character has none set (0) or isn't
// known at all.
func speedOfCharacter(characterID string) float64 {
	if character, ok := mywant.GetCharacter(characterID); ok && character.Speed > 0 {
		return character.Speed
	}
	return baseSpeedCellsPerSec
}

// resolveMotion: one tick's motion from going/heading/gear, in whole cells — `speed * gearMultiplier` cells a
// tick, not scaled by the interval, so a character hops cell to cell. No heading: stand still. Pure.
func resolveMotion(going bool, heading float64, hasHeading bool, gearMultiplier, speed float64) (dx, dy float64, moved bool) {
	if !going {
		return 0, 0, false
	}
	// A going character with nobody currently or ever telling it which way
	// to go must not move at all — not "east", which is just where an unset
	// float64 happens to point. Stepping onto a bare going plate, with no
	// direction want anywhere in the mix, used to send the character
	// marching off it on its own; standing still until an actual heading
	// exists is what "going" without a direction should mean. Once a
	// direction want *has* targeted this character at least once, its last
	// resolved heading persists (see driveHeadings) and keeps steering
	// movement even on a tick where the vote briefly drops out.
	if !hasHeading {
		return 0, 0, false
	}
	distance := gearMultiplier * speed
	rad := heading * math.Pi / 180
	return distance * math.Cos(rad), distance * math.Sin(rad), true
}

// A want says who it acts on with an array of ids in its current state, and
// there are two of those now: "characters" and "things". They are read the
// same way and mean the same thing — everything standing on me, or named by
// me — so the field is a parameter rather than two copies of this code.
const (
	targetsCharacters = "characters"
	targetsThings     = "things"
)

// wantTargets reports whether id is in the want's `field` current-state array.
func wantTargets(want *mywant.Want, field, id string) bool {
	for _, got := range targetIDsOf(want, field) {
		if got == id {
			return true
		}
	}
	return false
}

// characterIDsOf reads a want's "characters" current-state array (mirrored
// there from the "characters" parameter at Initialize time, or from
// footstep occupancy — see button_occupancy.go).
func characterIDsOf(want *mywant.Want) []string {
	return targetIDsOf(want, targetsCharacters)
}

// targetIDsOf reads one of a want's target arrays.
func targetIDsOf(want *mywant.Want, field string) []string {
	raw, ok := want.GetCurrent(field)
	if !ok {
		return nil
	}
	switch v := raw.(type) {
	case []string:
		return v
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

// moveDrivenCharacter applies a relative (dx, dy) movement (in grid-cell
// units) to a character's position in the shared ephemeral cursor store,
// enriching the entry with the character's display fields, and broadcasts
// the updated snapshot over SSE. Also re-checks which form-type:button want
// (if any) the character now stands on, since a "going" push is exactly the
// kind of move that can walk them onto or off of one.
func moveDrivenCharacter(s *Server, characterID string, dx, dy float64) (newX, newY float64) {
	character, ok := mywant.GetCharacter(characterID)
	if !ok {
		log.Printf("[DriveEngine] unknown character %q referenced by a drive want; skipping", characterID)
		return 0, 0
	}

	// Built before the lock — it walks every want — so the check and the write
	// below stay atomic with respect to each other.
	blocked := s.blockedCellSnapshot()

	cursorsMu.Lock()
	entry := cursors[characterID]
	// This is walking, so the whole segment is verified, not just where it
	// lands: a gear-multiplied push covers several cells in one tick and
	// would otherwise step clean over a wall instead of into it. Being
	// stopped is not an error — a character held against a wall simply does
	// not advance this tick, and keeps trying on the next one.
	var stopped bool
	// Through the shared mover, which is the same one every moving thing on
	// the board goes through — see body_motion.go. What is left here is only
	// what is genuinely a character's: where the position is kept.
	entry.X, entry.Y, _, stopped = stepBody(blocked, body{x: entry.X, y: entry.Y, dx: dx, dy: dy})
	// Walking into something solid makes a noise, and this is the one path
	// where the browser never gets the chance to make it itself — nothing
	// here started in a keypress. See bumpEffectType.
	if stopped {
		entry.Effects = appendEffect(entry.Effects, effectEvent{
			Type: bumpEffectType, Nonce: time.Now().UnixMilli(), X: entry.X, Y: entry.Y,
		})
	} else {
		entry.Effects = appendNoop(entry.Effects)
	}
	entry.Avatar = character.Avatar
	entry.Color = character.Color
	entry.Name = character.Name
	entry.LastSeen = time.Now().UnixMilli()
	// Stamped as the server's own, so the browser whose character this is
	// applies it. Its own-cursor sync drops any position carrying a seq it has
	// already sent — which every client-authored position does — and this is
	// the one kind of move that is genuinely news to the player: nobody
	// pressed anything for it. See cursorEntry.Seq.
	entry.Seq = serverAuthoredSeq(characterID)
	cursors[characterID] = entry
	newX, newY = entry.X, entry.Y
	cursorsMu.Unlock()

	s.syncButtonOccupancy(characterID, newX, newY)

	go broadcastSSE("cursor", snapshotCursors())
	return newX, newY
}
