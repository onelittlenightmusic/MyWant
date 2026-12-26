package mywant

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestPluginRunnerNeeds(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "demo")
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(dir, "main.py"), []byte(`# see http://localhost:1111
try:
    from playwright.sync_api import sync_playwright
except ImportError:
    pass
CDP = "http://127.0.0.1:9222"
RPG = "http://localhost:7100"
API = "http://localhost:8080"
`), 0o644)
	os.WriteFile(filepath.Join(dir, "test_main.py"), []byte(`X = "http://localhost:2222"`), 0o644)

	n := PluginRunnerNeeds(dir, 8080)
	if !n.Browser || !slices.Equal(n.Ports, []int{7100, 9222}) {
		t.Fatalf("needs = %+v", n)
	}
	if got := (MRSRunnerConfig{}).StartCommand(n); got != "mywant runner start --browser --host-port 7100" {
		t.Errorf("command = %q", got)
	}
	// What it has already is kept, and only the rest is missing.
	has := MRSRunnerConfig{Image: "mine", CustomImage: true, HostPorts: []int{5000, 7100}}
	m := has.Missing(n)
	if !m.Browser || !slices.Equal(m.Ports, []int{9222}) {
		t.Errorf("missing = %+v", m)
	}
	if got := has.StartCommand(m); got != "mywant runner start --image mine --browser --host-port 5000 --host-port 7100" {
		t.Errorf("command = %q", got)
	}
	if !(MRSRunnerConfig{Browser: true, HostPorts: []int{7100, 9222}}).Missing(n).None() {
		t.Error("a runner with all of it lacks something")
	}
	if !PluginRunnerNeeds(filepath.Join(dir, "none"), 8080).None() {
		t.Error("no source, yet needs")
	}
}

func TestWithRunnerHint(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("MYWANT_RUNNER", "")
	os.MkdirAll(filepath.Join(home, ".mywant"), 0o755)
	refused := errors.New("connect_over_cdp (http://127.0.0.1:9222): connect ECONNREFUSED 127.0.0.1:9222")
	if got := withRunnerHint(refused); got != refused {
		t.Errorf("without a runner: %v", got)
	}
	set := func(c MRSRunnerConfig) {
		c.URL = "http://127.0.0.1:8090"
		data, _ := json.Marshal(c)
		os.WriteFile(filepath.Join(home, ".mywant", MRSRunnerFile), data, 0o644)
	}
	for _, c := range []struct {
		cfg  MRSRunnerConfig
		err  string
		want string // "" for the error as it was
	}{
		{MRSRunnerConfig{}, "playwright module not found. Install with: pip3", "`mywant runner start --browser`"},
		{MRSRunnerConfig{}, "No module named 'playwright'", "`mywant runner start --browser`"},
		{MRSRunnerConfig{Browser: true}, "http://localhost:7100: [Errno 111] Connection refused", "`mywant runner start --browser --host-port 7100`"},
		{MRSRunnerConfig{Browser: true, HostPorts: []int{9222}}, "http://127.0.0.1:9222: socket hang up", "relayed to this machine, but nothing answered"},
		{MRSRunnerConfig{}, "https://example.com: connection refused", ""},
		{MRSRunnerConfig{}, "HTTP 500 from http://localhost:7100", ""},
	} {
		set(c.cfg)
		in := errors.New(c.err)
		got := withRunnerHint(in)
		if !errors.Is(got, in) || (c.want == "") != (got == in) || !strings.Contains(got.Error(), c.want) {
			t.Errorf("%q: %v", c.err, got)
		}
	}
	t.Setenv("MYWANT_RUNNER", "http://elsewhere:1")
	if got := withRunnerHint(refused); got != refused {
		t.Errorf("a runner that is not ours to restart: %v", got)
	}
}

// A relayed port answers on the runner's localhost, both ways, to the end of
// each side; with nothing behind it the connection is closed, not left hanging.
func TestMRSRunner_Relay(t *testing.T) {
	mrsNeedPython(t)
	mrsSandboxHome(t)
	echo, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echo.Close()
	go func() {
		for {
			c, err := echo.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				data, _ := io.ReadAll(c) // answers only once the other side is done
				_, _ = c.Write(append([]byte("got "), data...))
			}()
		}
	}()
	free := func() int {
		l, _ := net.Listen("tcp", "127.0.0.1:0")
		defer l.Close()
		return l.Addr().(*net.TCPAddr).Port
	}
	up, down, nobody := free(), free(), free()
	mrsStartRunner(t, RunnerOptions{Host: "127.0.0.1", NoJail: true, Relays: []string{
		fmt.Sprintf("%d=%s", up, echo.Addr()), fmt.Sprintf("%d=127.0.0.1:%d", down, nobody)}})

	dial := func(port int) *net.TCPConn {
		c, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		if err != nil {
			t.Fatal(err)
		}
		_ = c.SetDeadline(time.Now().Add(10 * time.Second))
		return c.(*net.TCPConn)
	}
	c := dial(up)
	defer c.Close()
	sent := strings.Repeat("x", 300_000)
	go func() { _, _ = io.WriteString(c, sent); _ = c.CloseWrite() }()
	if got, err := io.ReadAll(c); err != nil || string(got) != "got "+sent {
		t.Errorf("relayed %d bytes, err %v", len(got), err)
	}
	d := dial(down)
	defer d.Close()
	if _, err := bufio.NewReader(d).ReadByte(); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Errorf("nothing behind the port: err = %v", err)
	}
}

// mrs_browser is a custom of its own: missing until it is where the plugins
// look, and nothing a runner start would give.
func TestBrowserLibraryNeeded(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, "demo")
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(dir, "main.py"), []byte("from mrs_browser import browser_run  # noqa\n"), 0o644)
	n := PluginRunnerNeeds(dir, 8080)
	if !n.Library || n.OfRunner() || n.None() {
		t.Errorf("not installed: %+v", n)
	}
	for _, at := range []string{".mywant/custom-types", "work"} {
		lib := filepath.Join(home, at, BrowserLibrary)
		os.MkdirAll(lib, 0o755)
		if n := PluginRunnerNeeds(dir, 8080); !n.None() {
			t.Errorf("installed in %s: %+v", at, n)
		}
		os.RemoveAll(lib)
	}

	in := errors.New("ModuleNotFoundError: No module named 'mrs_browser'")
	if got := withLibraryHint(in); !errors.Is(got, in) || !strings.Contains(got.Error(), "`mywant custom install "+BrowserLibrarySource+"`") {
		t.Errorf("hint: %v", got)
	}
	if other := errors.New("boom"); withLibraryHint(other) != other {
		t.Error("another error was changed")
	}
}
