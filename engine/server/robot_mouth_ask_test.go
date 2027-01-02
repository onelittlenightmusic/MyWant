package server

import (
	"testing"
	"time"

	mywant "mywant/engine/core"
)

// The robot asks as any character asks: in its mouth's mind_waiting, answered
// by mind_decision; words from its picker are an answer too.
func TestRobotAsksInItsMouth(t *testing.T) {
	s := patchTestServer(t)
	// The server's own robot, once it is made and begun.
	var robot *mywant.Want
	for i := 0; i < 250; i++ {
		if r, err := s.robotWantNow(); err == nil && r.Metadata.Type == "robot" && r.Status == mywant.WantStatusReaching {
			robot = r
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if robot == nil {
		t.Skip("no robot on the test board")
	}
	got := make(chan string, 1)
	s.askInMouth(resolveOfferPrefix+"1", "AとBのどちら？", []string{"A", "B"},
		map[string]any{"tiles": []map[string]string{{"name": "A"}, {"name": "B"}}}, func(said string) { got <- said })

	// Asked in the robot's want — on a shared test board another test may
	// have put a want of the same name, so whichever of them it was.
	waiting := func() map[string]any {
		for i := 0; i < 50; i++ {
			for _, w := range s.globalBuilder.GetWants() {
				if w.Metadata.Name != robotWantName {
					continue
				}
				if mw := mywant.GetCurrent(w, "mind_waiting", map[string]any(nil)); mw["title"] != nil {
					robot = w
					return mw
				}
			}
			time.Sleep(20 * time.Millisecond)
		}
		return nil
	}
	w := waiting()
	if w == nil || w["title"] != "AとBのどちら？" || w["tiles"] == nil {
		t.Fatalf("mind_waiting = %v", w)
	}
	robot.SetCurrent("mind_decision", "B と A")
	select {
	case said := <-got:
		if said != "B と A" {
			t.Errorf("answered with %q", said)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the answer never came")
	}

	// Taken down (answered in words): it waits no more.
	s.askInMouth(askOfferPrefix+"2", "いい？", []string{"はい", "いいえ"}, nil, func(string) { t.Error("answered after it was taken down") })
	if waiting() == nil {
		t.Fatal("the second question was not asked")
	}
	takeDownMouthAsk(askOfferPrefix)
	for i := 0; i < 150 && mywant.GetCurrent(robot, "mind_waiting", map[string]any(nil))["title"] != nil; i++ {
		time.Sleep(20 * time.Millisecond)
	}
	if w := mywant.GetCurrent(robot, "mind_waiting", map[string]any(nil)); w["title"] != nil {
		t.Errorf("still waiting: %v", w)
	}
}
