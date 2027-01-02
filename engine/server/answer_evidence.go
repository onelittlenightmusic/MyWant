package server

import (
	"log"
	"strings"
)

// The robot goes to what an answer was read off — the photo whose field was the answer, else the want
// (an answer stands for its want) — so a person sees where it came from.

// walkRobotToEvidence stands the robot on the thing or want an answer was
// read off. Quietly nothing when it is not on the board.
func (s *Server) walkRobotToEvidence(id string) {
	s.walkBodyToEvidence(theRobot, id)
}

// walkBodyToEvidence is walkRobotToEvidence for a body.
func (s *Server) walkBodyToEvidence(b robotBody, id string) {
	if i := strings.Index(id, answerSep); i >= 0 {
		id = id[:i]
	}
	if id == "" {
		return
	}
	tiles, err := s.robotTiles()
	if err != nil {
		return
	}
	for _, t := range tiles {
		if t.id != id {
			continue
		}
		if err := s.walkBody(b, t.x, t.y); err != nil {
			log.Printf("[robot] could not walk to %s: %v", t.name, err)
		}
		return
	}
}
