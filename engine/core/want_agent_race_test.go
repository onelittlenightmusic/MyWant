package mywant

import (
	"sync"
	"testing"
)

// ExecuteAgents is called from the progression loop and from lifecycle hooks at
// once; its cache of resolved agents was written by both and the server died of
// "concurrent map writes" (perfwatch, 2026-12-19). Run with -race.
func TestExecuteAgentsConcurrentCallers(t *testing.T) {
	reg := NewAgentRegistry()
	w := &Want{Metadata: Metadata{Name: "w"}, Spec: WantSpec{Requires: []string{"a", "b", "c"}}}
	w.SetAgentRegistry(reg)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				if i == 0 && j%20 == 0 {
					reg.RegisterCapability(Capability{Name: "cap", Gives: []string{"z"}}) // a new generation: the cache is rebuilt
				}
				_ = w.ExecuteAgents()
			}
		}(i)
	}
	wg.Wait()
}
