package mywant

import (
	"fmt"
	"os"
	"strings"
	"sync"
)

// The engine as a person's browser reaches it — "https://x.fly.dev",
// "http://127.0.0.1:8080". Not the address a plugin reaches the engine by
// (MYWANT_SERVER): under the runner that is http://host.docker.internal:8080,
// a name only the container knows. What a browser is sent to — an OAuth
// provider's redirect back to /api/v1/oauth/callback, a link in a message —
// is built on this one.
//
// From, first that is set: MYWANT_PUBLIC_URL in the engine's environment (a
// Fly secret), config.yaml's public_url, then http://127.0.0.1:<port>.
// It is the engine's: plugin scripts are not given it — a service a plugin
// needs a sign-in to is signed in to by the engine (types/oauth_token.go).
var publicURL struct {
	sync.RWMutex
	url string
}

// PublicURLEnv, in the engine's environment, overrides config.yaml's public_url.
const PublicURLEnv = "MYWANT_PUBLIC_URL"

// SetPublicURL settles the engine's public address at startup: configured
// (config.yaml's public_url) unless the environment says otherwise, else
// this machine's loopback on port.
func SetPublicURL(configured string, port int) string {
	u := strings.TrimSpace(os.Getenv(PublicURLEnv))
	if u == "" {
		u = strings.TrimSpace(configured)
	}
	if u == "" && port > 0 {
		u = fmt.Sprintf("http://127.0.0.1:%d", port)
	}
	u = strings.TrimRight(u, "/")
	publicURL.Lock()
	publicURL.url = u
	publicURL.Unlock()
	return u
}

// PublicURL is the engine's public address, without a trailing slash; empty
// before SetPublicURL (a test, a tool without a server).
func PublicURL() string {
	publicURL.RLock()
	defer publicURL.RUnlock()
	return publicURL.url
}
