package mywant

import (
	"fmt"
	"os"
	"strings"
	"sync"
)

// The engine as a person's browser reaches it (OAuth redirects, links) — not MYWANT_SERVER, the
// plugins' address. MYWANT_PUBLIC_URL, else config's public_url, else http://127.0.0.1:<port>.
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
