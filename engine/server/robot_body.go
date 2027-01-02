package server

// robot_body.go — who is acting as a robot: any character labelled robot=true has a robot-type want for chat
// and body. Its body (character + want) travels on the turn (robotTurn.Body) and tool args (robotBodyArg); every
// walk, line and story entry is that body's. None named: the robot.

import (
	"fmt"
	"strings"

	mywant "mywant/engine/core"
)

// robotBodyArg carries, in a tool's arguments, which robot is running it (a
// character id); robotRunTool takes it out once the tool has run.
const robotBodyArg = "_body"

// robotBody is a character acting as a robot, and the want it acts through.
type robotBody struct {
	Character string
	Want      string
}

// theRobot is the robot there has always been.
var theRobot = robotBody{Character: robotCharacterID, Want: robotWantName}

// isRobotCharacter: the character acts as a robot — the robot itself, or one
// labelled so.
func isRobotCharacter(c mywant.Character) bool {
	return c.ID == robotCharacterID || mywant.IsRobotCharacter(c)
}

// bodyOf is the body of a character, the robot when it is none.
func bodyOf(character string) robotBody {
	if character == "" || character == robotCharacterID {
		return theRobot
	}
	c, ok := mywant.GetCharacter(character)
	if !ok || !isRobotCharacter(*c) {
		return theRobot
	}
	return robotBody{Character: c.ID, Want: characterChatWantName(c.ID)}
}

// bodyOfWant is the body whose want this is (a robot want's character_id).
func bodyOfWant(w *mywant.Want) robotBody {
	if w == nil || w.Metadata.Name == robotWantName {
		return theRobot
	}
	if id, _ := w.Spec.Params["character_id"].(string); id != "" {
		return bodyOf(id)
	}
	return theRobot
}

// bodyFromArgs is the body a tool runs as.
func bodyFromArgs(args map[string]string) robotBody {
	return bodyOf(args[robotBodyArg])
}

// withBody puts the body into a tool's arguments; the robot needs no mention.
func withBody(args map[string]string, b robotBody) map[string]string {
	if b.Character != "" && b.Character != robotCharacterID {
		args[robotBodyArg] = b.Character
	}
	return args
}

// withBodyID is the body as an act names it: "" for the robot.
func withBodyID(b robotBody) string {
	if b.Character == robotCharacterID {
		return ""
	}
	return b.Character
}

// carryBody copies the body from one tool's arguments to another's — a tool
// that walks by pointing (robotPoint) walks as the one it was run as.
func carryBody(from, to map[string]string) map[string]string {
	if b, ok := from[robotBodyArg]; ok {
		to[robotBodyArg] = b
	}
	return to
}

// robotBodies is every character acting as a robot now.
func robotBodies() []robotBody {
	out := []robotBody{theRobot}
	for _, c := range mywant.ListCharacters() {
		if c.ID != robotCharacterID && isRobotCharacter(c) {
			out = append(out, bodyOf(c.ID))
		}
	}
	return out
}

// bodyWant is the body's want.
func (s *Server) bodyWant(b robotBody) (*mywant.Want, error) {
	w := s.findWantByIDOrName(b.Want)
	if w == nil {
		return nil, fmt.Errorf("no %s on this board", b.Want)
	}
	return w, nil
}

// walkBody stands the body's character on a cell, as any character nobody
// plays is moved (placeCharacter); its want follows it there.
func (s *Server) walkBody(b robotBody, x, y int) error {
	s.placeCharacter(b.Character, float64(x), float64(y))
	return nil
}

// bodyCell is where the body's character stands.
func (s *Server) bodyCell(b robotBody) (int, int, bool) {
	if s.globalBuilder == nil {
		return 0, 0, false
	}
	return resolveCanvasNear(b.Character, s.globalBuilder.GetWants())
}

// seedBodies puts each robot in the roster where its want stands: the want
// follows its character (moveCharacterWant), so it holds where the robot
// was left — over a spot kept from before it was a character like any other.
func (s *Server) seedBodies() {
	for _, b := range robotBodies() {
		w := s.findWantByIDOrName(b.Want)
		if w == nil {
			continue
		}
		x, y, ok := wantCell(w)
		if !ok {
			continue
		}
		if cx, cy, here := s.bodyCell(b); here && cx == x && cy == y {
			continue
		}
		s.placeCharacter(b.Character, float64(x), float64(y))
	}
}

// sayBody puts words in the body's mouth (its bubble) and its speech record.
func (s *Server) sayBody(b robotBody, words, kind string) error {
	words = strings.TrimSpace(words)
	if words == "" {
		return nil
	}
	recordSpeechAs(b.Character, words, "say", kind)
	return s.backend("PUT", "/api/v1/states/"+b.Want, map[string]any{"say": words}, nil)
}

// turnBody is the body a turn was answered by.
func (s *Server) turnBody(id string) robotBody {
	if id == "" {
		return theRobot
	}
	turnsMu.Lock()
	defer turnsMu.Unlock()
	robot, err := s.robotWantNow()
	if err != nil {
		return theRobot
	}
	for _, t := range robotLoadTurns(robot) {
		if t.ID == id {
			return bodyOf(t.Body)
		}
	}
	return theRobot
}
