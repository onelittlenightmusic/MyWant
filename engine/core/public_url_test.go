package mywant

import "testing"

func TestSetPublicURL(t *testing.T) {
	defer SetPublicURL("", 0)
	t.Setenv(PublicURLEnv, "")
	if got := SetPublicURL("", 8080); got != "http://127.0.0.1:8080" {
		t.Errorf("unset: %q, want the loopback on the port", got)
	}
	if got := SetPublicURL("https://x.fly.dev/", 8080); got != "https://x.fly.dev" {
		t.Errorf("configured: %q, want it without the slash", got)
	}
	t.Setenv(PublicURLEnv, "https://y.example")
	if got := SetPublicURL("https://x.fly.dev", 8080); got != "https://y.example" {
		t.Errorf("env: %q, want the environment over the config", got)
	}
}
