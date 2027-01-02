package types

import (
	"strings"
	"testing"
	"time"

	. "mywant/engine/core"

	"github.com/stretchr/testify/assert"
)

func newFollowingRobot(id string, params map[string]any) *RobotWant {
	params["character_id"] = id
	return &RobotWant{Want: Want{
		Metadata: Metadata{ID: id, Name: id, Type: "robot"},
		Spec:     WantSpec{Params: params},
	}}
}

// cells is where each character stands in a test: the robot starts at 0,0.
var cells map[string][2]int

func robotCell(w *RobotWant) (int, int) {
	at := cells[w.characterID()]
	return at[0], at[1]
}

func withTargetAt(t *testing.T, x, y int) {
	t.Helper()
	cells = map[string][2]int{}
	prevL, prevP := LocateCharacter, PlaceCharacter
	LocateCharacter = func(who string) (int, int, bool) {
		if at, ok := cells[who]; ok {
			return at[0], at[1], true
		}
		if strings.HasPrefix(who, "robot") {
			return 0, 0, true
		}
		return x, y, true
	}
	PlaceCharacter = func(who string, x, y int) { cells[who] = [2]int{x, y} }
	t.Cleanup(func() { LocateCharacter, PlaceCharacter = prevL, prevP })
}

func TestRobotFollow_StaysPutWithoutFollow(t *testing.T) {
	withTargetAt(t, 5, 5)
	w := newFollowingRobot("robot-still", map[string]any{"follow_delay_ms": 0, "follow_step_ms": 0})
	for range 5 {
		w.follow()
	}
	x, y := robotCell(w)
	assert.Equal(t, [2]int{0, 0}, [2]int{x, y})
}

func TestRobotFollow_WaitsThenStepsOneCellAtATime(t *testing.T) {
	withTargetAt(t, 3, 1)
	w := newFollowingRobot("robot-follow", map[string]any{
		"follow": "hero", "follow_delay_ms": 40, "follow_step_ms": 0,
	})

	// Out of reach, but the delay has not passed yet: it hesitates.
	w.follow()
	x, y := robotCell(w)
	assert.Equal(t, [2]int{0, 0}, [2]int{x, y})

	time.Sleep(50 * time.Millisecond)
	w.follow()
	x, y = robotCell(w)
	assert.Equal(t, [2]int{1, 1}, [2]int{x, y}, "one diagonal step toward the target")

	w.follow()
	x, y = robotCell(w)
	assert.Equal(t, [2]int{2, 1}, [2]int{x, y})

	// Beside them now: it stops rather than stepping onto their cell.
	w.follow()
	x, y = robotCell(w)
	assert.Equal(t, [2]int{2, 1}, [2]int{x, y})
}
