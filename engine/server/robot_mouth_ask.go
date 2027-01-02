package server

// robot_mouth_ask.go — the robot asks as every character asks: in its mouth's mind_waiting (types.MindAskWith),
// the board's bubble and the chat showing its answers as buttons, the answer back in mind_decision. What it asks:
// a want's question put through it (asks.go) and which of a few a request was (magic_resolve.go). One at a time: a
// new one takes the place of whatever waits there (an offer it made, the question before).

import (
	"context"
	"strings"
	"sync"
	"time"

	"mywant/engine/types"
)

// robotAskWait is how long a question waits in the robot's mouth.
const robotAskWait = 30 * time.Minute

var robotAsking struct {
	sync.Mutex
	id     string
	cancel context.CancelFunc
}

// askInMouth puts a question in the robot's mouth — id its kind and which
// (askOfferPrefix, resolveOfferPrefix), choices its answers, fields what more
// the bubble draws (question, tiles) — and hands what is chosen, as said, to
// answer.
func (s *Server) askInMouth(id, title string, choices []string, fields map[string]any, answer func(said string)) {
	robot, err := s.robotWantNow()
	if err != nil || len(choices) == 0 {
		return
	}
	opts := make([]types.MindOption, 0, len(choices))
	for _, c := range choices {
		opts = append(opts, types.MindOption{ID: c, Name: c})
	}
	ctx, cancel := context.WithTimeout(context.Background(), robotAskWait)
	robotAsking.Lock()
	if robotAsking.cancel != nil {
		robotAsking.cancel()
	}
	robotAsking.id, robotAsking.cancel = id, cancel
	robotAsking.Unlock()
	types.MindAskEnd(robot.Metadata.ID)
	go func() {
		defer cancel()
		said, ok := types.MindAskWith(ctx, robot, title, opts, types.MindAskMore{Fields: fields, Free: true})
		robot.SetCurrent("mind_status", "idle")
		robotAsking.Lock()
		if robotAsking.id == id {
			robotAsking.id, robotAsking.cancel = "", nil
		}
		robotAsking.Unlock()
		if ok {
			answer(said)
		}
	}()
}

// takeDownMouthAsk takes the robot's question down when it is one of prefix's
// (answered in words, or let go); another is left.
func takeDownMouthAsk(prefix string) {
	robotAsking.Lock()
	defer robotAsking.Unlock()
	if robotAsking.cancel != nil && strings.HasPrefix(robotAsking.id, prefix) {
		robotAsking.cancel()
		robotAsking.id, robotAsking.cancel = "", nil
	}
}
