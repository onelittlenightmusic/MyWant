package commands

import (
	"slices"
	"strings"
	"testing"
)

func TestRelayedPorts(t *testing.T) {
	got, err := relayedPorts([]int{9222, 7100, 7100}, true)
	if err != nil || !slices.Equal(got, []int{7100, 9222}) {
		t.Fatalf("%v, %v", got, err)
	}
	for _, p := range []int{0, 70000, runnerDefaultPort} {
		if _, err := relayedPorts([]int{p}, false); err == nil {
			t.Errorf("port %d was taken", p)
		}
	}
	args := strings.Join(runnerDockerArgs("/h", "img", 8090, 8080, nil, got, 0), " ")
	if !strings.HasSuffix(args, "--relay 7100=host.docker.internal:7100 --relay 9222=host.docker.internal:9222") {
		t.Errorf("args = %s", args)
	}
	if strings.Contains(args, "--max-concurrency") {
		t.Errorf("a flag not given was passed on: %s", args)
	}
	if args := strings.Join(runnerDockerArgs("/h", "img", 8090, 8080, nil, nil, 3), " "); !strings.HasSuffix(args, "--max-concurrency 3") {
		t.Errorf("args = %s", args)
	}
	// Nothing is relayed unasked, nor an older image given a flag it lacks.
	if got, _ := relayedPorts(nil, false); len(got) != 0 || strings.Contains(strings.Join(runnerDockerArgs("/h", "img", 8090, 8080, nil, got, 0), " "), "--relay") {
		t.Errorf("relayed without being asked: %v", got)
	}
}
