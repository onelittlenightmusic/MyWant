package mywant

// runner_needs.go — what a plugin needs of the runner beyond the standard one,
// and which `mywant runner start` gives it.
//
// The standard runner has Python's own library and its own localhost. A plugin
// that drives a browser wants Playwright, and one that talks to a server on
// this machine wants that port relayed. Neither is declared anywhere, so it is
// read off the plugin's source: a guess, used only to tell the person.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// RunnerBrowserPort is where Chrome's remote debugging listens by convention;
// `mywant runner start --browser` relays it.
const RunnerBrowserPort = 9222

// RunnerNeeds is what one plugin needs.
type RunnerNeeds struct {
	Plugin  string
	Browser bool  // imports Playwright
	Ports   []int // ports of localhost its source names
	Library bool  // imports mrs_browser, which is not installed here
}

// BrowserLibrary is the custom browser plugins import mrs_browser from. It
// goes by way of the server and the browser extension, so it needs neither
// Playwright nor a port of the runner — only to be installed.
const (
	BrowserLibrary       = "machine-readable-skills-browser"
	BrowserLibrarySource = "onelittlenightmusic/" + BrowserLibrary
)

// browserLibraryInstalled looks where the plugins do.
func browserLibraryInstalled() bool {
	home, _ := os.UserHomeDir()
	for _, dir := range []string{filepath.Join(home, "work"), UserCustomTypesDir()} {
		if info, err := os.Stat(filepath.Join(dir, BrowserLibrary)); err == nil && info.IsDir() {
			return true
		}
	}
	return false
}

var (
	needsPlaywright = regexp.MustCompile(`(?m)^\s*(?:from|import)\s+playwright\b`)
	needsMrsBrowser = regexp.MustCompile(`(?m)^\s*(?:from|import)\s+mrs_browser\b`)
	needsLocalPort  = regexp.MustCompile(`(?:localhost|127\.0\.0\.1):(\d{2,5})\b`)
	pyCommentLine   = regexp.MustCompile(`(?m)^\s*#.*$`)
)

// PluginRunnerNeeds reads the Python at the top of a plugin's directory.
// apiPort is this server's own, which a plugin reaches by MYWANT_URL.
func PluginRunnerNeeds(dir string, apiPort int) RunnerNeeds {
	n := RunnerNeeds{Plugin: filepath.Base(dir)}
	files, _ := filepath.Glob(filepath.Join(dir, "*.py"))
	for _, f := range files {
		if strings.HasPrefix(filepath.Base(f), "test_") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		src = pyCommentLine.ReplaceAll(src, nil)
		n.Browser = n.Browser || needsPlaywright.Match(src)
		n.Library = n.Library || needsMrsBrowser.Match(src)
		for _, m := range needsLocalPort.FindAllSubmatch(src, -1) {
			p, _ := strconv.Atoi(string(m[1]))
			if p > 0 && p < 65536 && p != apiPort && !slices.Contains(n.Ports, p) {
				n.Ports = append(n.Ports, p)
			}
		}
	}
	slices.Sort(n.Ports)
	n.Library = n.Library && !browserLibraryInstalled()
	return n
}

// InstalledRunnerNeeds is PluginRunnerNeeds of every installed custom type.
func InstalledRunnerNeeds(apiPort int) []RunnerNeeds {
	entries, _ := os.ReadDir(UserCustomTypesDir())
	var all []RunnerNeeds
	for _, e := range entries {
		all = append(all, PluginRunnerNeeds(filepath.Join(UserCustomTypesDir(), e.Name()), apiPort))
	}
	return all
}

// Missing is what of n the runner c lacks.
func (c MRSRunnerConfig) Missing(n RunnerNeeds) RunnerNeeds {
	m := RunnerNeeds{Plugin: n.Plugin, Browser: n.Browser && !c.Browser, Library: n.Library}
	for _, p := range n.Ports {
		if !slices.Contains(c.HostPorts, p) {
			m.Ports = append(m.Ports, p)
		}
	}
	return m
}

// None says there is nothing in n.
func (n RunnerNeeds) None() bool { return !n.OfRunner() && !n.Library }

// OfRunner says something in n is for `mywant runner start` to give.
func (n RunnerNeeds) OfRunner() bool { return n.Browser || len(n.Ports) > 0 }

// StartCommand is the `mywant runner start` that keeps what c has and adds
// what the needs ask for.
func (c MRSRunnerConfig) StartCommand(needs ...RunnerNeeds) string {
	browser, ports := c.Browser, slices.Clone(c.HostPorts)
	for _, n := range needs {
		browser = browser || n.Browser
		ports = append(ports, n.Ports...)
	}
	slices.Sort(ports)
	cmd := "mywant runner start"
	if c.CustomImage {
		cmd += " --image " + c.Image
	}
	if browser {
		cmd += " --browser"
	}
	for _, p := range slices.Compact(ports) {
		if !(browser && p == RunnerBrowserPort) {
			cmd += fmt.Sprintf(" --host-port %d", p)
		}
	}
	if c.MaxConcurrency > 0 {
		cmd += fmt.Sprintf(" --max-concurrency %d", c.MaxConcurrency)
	}
	return cmd
}

// LocalRunner is the runner `mywant runner start` left here, false when there
// is none or MYWANT_RUNNER names another.
func LocalRunner() (MRSRunnerConfig, bool) {
	var c MRSRunnerConfig
	if strings.TrimSpace(os.Getenv("MYWANT_RUNNER")) != "" {
		return c, false
	}
	data, err := os.ReadFile(filepath.Join(MyWantHomeDir(), MRSRunnerFile))
	if err != nil || json.Unmarshal(data, &c) != nil || c.URL == "" {
		return c, false
	}
	return c, true
}

var (
	noMrsBrowser = regexp.MustCompile(`No module named '?mrs_browser`)
	noPlaywright = regexp.MustCompile(`(?i)playwright module not found|No module named '?playwright`)
	notConnected = regexp.MustCompile(`(?i)ECONNREFUSED|ECONNRESET|connection refused|connection reset|socket hang up|closed connection without response|connection aborted`)
)

// withLibraryHint says how to get mrs_browser when a script had none, wherever
// it ran.
func withLibraryHint(err error) error {
	if err == nil || !noMrsBrowser.MatchString(err.Error()) {
		return err
	}
	return fmt.Errorf("%w\n→ run `mywant custom install %s`", err, BrowserLibrarySource)
}

// withRunnerHint adds to a plugin's own error what the runner has to do with
// it, when it does: the plugin only knows that something was not there.
func withRunnerHint(err error) error {
	if err == nil {
		return nil
	}
	c, ok := LocalRunner()
	if !ok {
		return err
	}
	text := err.Error()
	if noPlaywright.MatchString(text) && !c.Browser {
		return fmt.Errorf("%w\n→ the runner has no Playwright; run `%s`", err, c.StartCommand(RunnerNeeds{Browser: true}))
	}
	if !notConnected.MatchString(text) {
		return err
	}
	m := needsLocalPort.FindStringSubmatch(text)
	if m == nil {
		return err
	}
	port, _ := strconv.Atoi(m[1])
	if slices.Contains(c.HostPorts, port) {
		return fmt.Errorf("%w\n→ port %d is relayed to this machine, but nothing answered there; is it running? (`mywant runner status`)", err, port)
	}
	return fmt.Errorf("%w\n→ localhost is the runner's own; to reach port %d of this machine run `%s`", err, port, c.StartCommand(RunnerNeeds{Ports: []int{port}}))
}
