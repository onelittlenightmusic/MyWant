package commands

import (
	"os"
	"testing"
)

// The runner's container is given this machine's zone: TZ when set, else the
// one /etc/localtime names (macOS sets no TZ).
func TestHostTimeZone(t *testing.T) {
	t.Setenv("TZ", "Europe/Paris")
	if got := hostTimeZone(); got != "Europe/Paris" {
		t.Fatalf("TZ: %q", got)
	}
	t.Setenv("TZ", "")
	link, err := os.Readlink("/etc/localtime")
	if err != nil {
		t.Skip("no /etc/localtime link here")
	}
	if got := hostTimeZone(); got == "" || len(got) >= len(link) {
		t.Fatalf("from %s: %q", link, got)
	}
}
