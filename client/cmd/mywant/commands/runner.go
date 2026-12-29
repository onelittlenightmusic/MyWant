package commands

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"time"

	mywant "mywant/engine/core"

	"github.com/spf13/cobra"
)

// The runner is where plugin scripts run, shut in one call at a time (see
// engine/core/mrs_sandbox.go). On a Mac it is a Docker container, because the
// jail is Linux namespaces; on fly it is a container of the Machine.
//
//	mywant runner start    the container, and ~/.mywant/runner.json for the engine
//	mywant runner stop     both gone; scripts run in the engine again
//	mywant runner status   where it is and whether it answers
//	mywant runner serve    what the container runs

const (
	runnerContainer    = "mywant-runner"
	runnerDefaultImage = "ghcr.io/onelittlenightmusic/mywant-backend:latest"
	runnerBrowserImage = "ghcr.io/onelittlenightmusic/mywant-backend:browser" // Dockerfile.runner-browser
	runnerDefaultPort  = 8090
)

var RunnerCmd = &cobra.Command{
	Use:   "runner",
	Short: "Run plugin scripts in a sandbox container",
}

var runnerServeCmd = &cobra.Command{
	Use:   "serve",
	Short: "Be the runner (inside its container)",
	RunE: func(cmd *cobra.Command, args []string) error {
		host, _ := cmd.Flags().GetString("host")
		port, _ := cmd.Flags().GetInt("port")
		noJail, _ := cmd.Flags().GetBool("no-jail")
		expose, _ := cmd.Flags().GetStringArray("expose")
		apiURL, _ := cmd.Flags().GetString("api-url")
		relays, _ := cmd.Flags().GetStringArray("relay")
		maxConcurrency, _ := cmd.Flags().GetInt("max-concurrency")
		if maxConcurrency < 1 {
			return fmt.Errorf("--max-concurrency must be at least 1")
		}
		return mywant.ServeRunner(mywant.RunnerOptions{
			Host: host, Port: port, NoJail: noJail, Expose: expose, APIURL: apiURL, Relays: relays,
			MaxConcurrency: maxConcurrency,
		})
	},
}

var runnerStartCmd = &cobra.Command{
	Use:   "start",
	Short: "Start the runner container and send plugin scripts to it",
	Long: `Start the runner container and send plugin scripts to it.

Plugins that drive a browser need --browser: an image with Playwright in it, and
Chrome's remote debugging (port 9222 of this machine) relayed to the runner.
Plugins that talk to another server on this machine need its port: --host-port.
What the installed plugins need is said after the start, and by
'mywant runner status'. A start replaces the runner before it, flags and all.

Every plugin can reach a relayed port. With --browser that is everything the
Chrome behind it is signed in to, so give it a Chrome profile of its own.`,
	Example: `  mywant runner start
  mywant runner start --browser
  mywant runner start --browser --host-port 7100
  mywant runner start --max-concurrency 20     # plugin scripts at once; the rest wait
  mywant runner start --image my-runner        # see docs/RUNNER.md`,
	RunE: func(cmd *cobra.Command, args []string) error {
		image, _ := cmd.Flags().GetString("image")
		port, _ := cmd.Flags().GetInt("port")
		extra, _ := cmd.Flags().GetStringArray("expose")
		browser, _ := cmd.Flags().GetBool("browser")
		hostPorts, _ := cmd.Flags().GetIntSlice("host-port")
		customImage := cmd.Flags().Changed("image")
		// Passed on only when given: an older image does not know the flag.
		maxConcurrency := 0
		if cmd.Flags().Changed("max-concurrency") {
			if maxConcurrency, _ = cmd.Flags().GetInt("max-concurrency"); maxConcurrency < 1 {
				return fmt.Errorf("--max-concurrency must be at least 1")
			}
		}
		if browser && !customImage {
			image = runnerBrowserImage
		}
		hostPorts, err := relayedPorts(hostPorts, browser)
		if err != nil {
			return err
		}

		if _, err := exec.LookPath("docker"); err != nil {
			return fmt.Errorf("docker is not installed")
		}
		if out, err := exec.Command("docker", "info", "--format", "{{.ServerVersion}}").CombinedOutput(); err != nil {
			return fmt.Errorf("docker is not running (start Docker Desktop): %s", strings.TrimSpace(string(out)))
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		// Before the runner there is now is taken away.
		if err := pullRunnerImage(image, customImage); err != nil {
			return err
		}
		apiPort := localAPIPort()

		_ = exec.Command("docker", "rm", "-f", runnerContainer).Run()
		dockerArgs := runnerDockerArgs(home, image, port, apiPort, runnerMounts(home, extra), hostPorts, maxConcurrency)
		out, err := exec.Command("docker", dockerArgs...).CombinedOutput()
		if err != nil {
			return fmt.Errorf("docker run: %v: %s", err, strings.TrimSpace(string(out)))
		}

		url := fmt.Sprintf("http://127.0.0.1:%d", port)
		if err := waitRunner(url, 30*time.Second); err != nil {
			logs, _ := exec.Command("docker", "logs", "--tail", "20", runnerContainer).CombinedOutput()
			return fmt.Errorf("%v\n%s", err, logs)
		}
		started := mywant.MRSRunnerConfig{URL: url, Image: image, CustomImage: customImage, Browser: browser, HostPorts: hostPorts, MaxConcurrency: maxConcurrency}
		data, _ := json.MarshalIndent(started, "", "  ")
		if err := os.WriteFile(runnerFile(), append(data, '\n'), 0o644); err != nil {
			return err
		}
		fmt.Printf("Runner started at %s (%s). Plugin scripts now run there.\n", url, image)
		printRelayedPorts(started)
		printMissingNeeds(started, mywant.InstalledRunnerNeeds(apiPort))
		return nil
	},
}

var runnerStopCmd = &cobra.Command{
	Use:   "stop",
	Short: "Stop the runner container; plugin scripts run in the engine again",
	RunE: func(cmd *cobra.Command, args []string) error {
		_ = os.Remove(runnerFile()) // first, so no call is sent to a runner going away
		out, err := exec.Command("docker", "rm", "-f", runnerContainer).CombinedOutput()
		if err != nil && !strings.Contains(string(out), "No such container") {
			return fmt.Errorf("docker rm: %v: %s", err, strings.TrimSpace(string(out)))
		}
		fmt.Println("Runner stopped.")
		return nil
	},
}

var runnerStatusCmd = &cobra.Command{
	Use:   "status",
	Short: "Show where plugin scripts run",
	Run: func(cmd *cobra.Command, args []string) {
		url := mywant.MRSRunnerURL()
		if url == "" {
			fmt.Println("No runner: plugin scripts run in the engine, unsandboxed.")
			return
		}
		if err := waitRunner(url, 0); err != nil {
			fmt.Printf("Runner %s is not answering: %v\n", url, err)
			return
		}
		fmt.Printf("Runner %s is answering.\n", url)
		if c, ok := mywant.LocalRunner(); ok {
			if c.Image != "" {
				fmt.Printf("Image: %s\n", c.Image)
			}
			printRelayedPorts(c)
			printMissingNeeds(c, mywant.InstalledRunnerNeeds(localAPIPort()))
		}
	},
}

func runnerFile() string {
	return filepath.Join(mywant.MyWantHomeDir(), mywant.MRSRunnerFile)
}

// runnerMounts is what the container must see, each at the path the engine
// knows it by: ~/.mywant, and the directories its plugins are links to or
// look for outside it (a checkout under ~/work). All read-only but ~/.mywant,
// which the runner needs writable for plugin-data; what a call may write is
// decided by the jail, not by the mount.
func runnerMounts(home string, extra []string) []string {
	mywantDir := filepath.Join(home, ".mywant")
	seen := map[string]bool{}
	var dirs []string
	add := func(p string) {
		p = filepath.Clean(p)
		if seen[p] || strings.HasPrefix(p+string(filepath.Separator), mywantDir+string(filepath.Separator)) {
			return
		}
		if info, err := os.Stat(p); err == nil && info.IsDir() {
			seen[p] = true
			dirs = append(dirs, p)
		}
	}
	for _, root := range []string{"custom-types", "customs"} {
		entries, _ := os.ReadDir(filepath.Join(mywantDir, root))
		for _, e := range entries {
			if real, err := filepath.EvalSymlinks(filepath.Join(mywantDir, root, e.Name())); err == nil {
				add(real)
			}
		}
	}
	// mrs_browser's plugins look for a development checkout here first.
	add(filepath.Join(home, "work", "machine-readable-skills-browser"))
	for _, p := range extra {
		if abs, err := filepath.Abs(p); err == nil {
			add(abs)
		}
	}
	sort.Strings(dirs)
	return dirs
}

func runnerDockerArgs(home, image string, port, apiPort int, mounts []string, hostPorts []int, maxConcurrency int) []string {
	mywantDir := filepath.Join(home, ".mywant")
	args := []string{"run", "-d", "--name", runnerContainer, "--restart", "unless-stopped",
		"-p", fmt.Sprintf("127.0.0.1:%d:%d", port, runnerDefaultPort),
		"-e", "HOME=" + home,
		"-v", mywantDir + ":" + mywantDir,
		// unshare and mount, which the jail is made of; Docker's defaults
		// forbid both.
		"--cap-add", "SYS_ADMIN",
		"--security-opt", "seccomp=unconfined",
		"--security-opt", "apparmor=unconfined",
	}
	if tz := hostTimeZone(); tz != "" {
		args = append(args, "-e", "TZ="+tz)
	}
	for _, m := range mounts {
		args = append(args, "-v", m+":"+m+":ro")
	}
	args = append(args, "--entrypoint", "mywant", image,
		"runner", "serve", "--host", "0.0.0.0", "--port", fmt.Sprint(runnerDefaultPort),
		// From inside the container the engine on this Mac is the host.
		"--api-url", fmt.Sprintf("http://host.docker.internal:%d", apiPort))
	for _, m := range mounts {
		args = append(args, "--expose", m)
	}
	for _, p := range hostPorts {
		args = append(args, "--relay", fmt.Sprintf("%d=host.docker.internal:%d", p, p))
	}
	if maxConcurrency > 0 {
		args = append(args, "--max-concurrency", fmt.Sprint(maxConcurrency))
	}
	return args
}

func localAPIPort() int {
	if config, _ := LoadConfig(); config != nil && config.ServerPort > 0 {
		return config.ServerPort
	}
	return 8080
}

// relayedPorts is the ports to relay, sorted and once each.
func relayedPorts(ports []int, browser bool) ([]int, error) {
	ports = slices.Clone(ports)
	if browser {
		ports = append(ports, mywant.RunnerBrowserPort)
	}
	slices.Sort(ports)
	ports = slices.Compact(ports)
	for _, p := range ports {
		if p < 1 || p > 65535 {
			return nil, fmt.Errorf("--host-port %d is not a port", p)
		}
		if p == runnerDefaultPort {
			return nil, fmt.Errorf("--host-port %d is the port the runner itself listens on in its container", p)
		}
	}
	return ports, nil
}

// pullRunnerImage has the image here before the start needs it, its progress
// shown. One of ours is brought up to date, as the runner is started with this
// mywant's flags; a person's own is pulled only when it is not here.
func pullRunnerImage(image string, custom bool) error {
	have := exec.Command("docker", "image", "inspect", image).Run() == nil
	if custom && have {
		return nil
	}
	pull := exec.Command("docker", "pull", image)
	pull.Stdout, pull.Stderr = os.Stdout, os.Stderr
	if err := pull.Run(); err != nil {
		if have {
			fmt.Printf("Could not update %s; starting the copy that is here.\n", image)
			return nil
		}
		return fmt.Errorf("docker pull %s: %w", image, err)
	}
	return nil
}

// printRelayedPorts lists the ports of this machine the runner reaches, and
// whether anything is there; for Chrome, how to start it.
func printRelayedPorts(c mywant.MRSRunnerConfig) {
	for _, p := range c.HostPorts {
		conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", p), time.Second)
		if err == nil {
			conn.Close()
			fmt.Printf("Port %d of this machine: relayed, answering.\n", p)
			continue
		}
		fmt.Printf("Port %d of this machine: relayed, but nothing is listening there yet.\n", p)
		if p == mywant.RunnerBrowserPort {
			fmt.Printf("  Start a Chrome for plugins, with a profile of its own (they can use whatever it is signed in to):\n    %s\n", chromeCommand())
		}
	}
}

func chromeCommand() string {
	flags := fmt.Sprintf(`--remote-debugging-port=%d --user-data-dir="$HOME/.mywant-chrome"`, mywant.RunnerBrowserPort)
	if runtime.GOOS == "darwin" {
		return `open -na "Google Chrome" --args ` + flags
	}
	return "google-chrome " + flags
}

// printMissingNeeds names the plugins that look for something the runner does
// not have, and the start that gives it.
func printMissingNeeds(c mywant.MRSRunnerConfig, needs []mywant.RunnerNeeds) {
	printMissingLibrary(needs)
	var missing []mywant.RunnerNeeds
	for _, n := range needs {
		if m := c.Missing(n); m.OfRunner() {
			missing = append(missing, m)
		}
	}
	if len(missing) == 0 {
		return
	}
	fmt.Println("\nPlugins that look for something this runner does not have (read off their source):")
	for _, m := range missing {
		var what []string
		if m.Browser {
			what = append(what, "a browser (Playwright)")
		}
		for _, p := range m.Ports {
			if !(m.Browser && p == mywant.RunnerBrowserPort) {
				what = append(what, fmt.Sprintf("port %d of this machine", p))
			}
		}
		fmt.Printf("  %-44s %s\n", m.Plugin, strings.Join(what, ", "))
	}
	fmt.Printf("To give it to them:\n  %s\n", c.StartCommand(missing...))
	fmt.Println("Every plugin can then reach those ports (mywant runner start --help).")
	fmt.Println("A newer version of a plugin may not need it: mywant custom update.")
}

// printMissingLibrary names the plugins without the mrs_browser they import.
func printMissingLibrary(needs []mywant.RunnerNeeds) {
	var names []string
	for _, n := range needs {
		if n.Library {
			names = append(names, n.Plugin)
		}
	}
	if len(names) == 0 {
		return
	}
	fmt.Printf("\nPlugins that work through the MyWant browser extension, whose library is not installed: %s\n  mywant custom install %s\n",
		strings.Join(names, ", "), mywant.BrowserLibrarySource)
}

// waitRunner asks the runner's /health until it answers or wait runs out.
func waitRunner(url string, wait time.Duration) error {
	client := &http.Client{Timeout: 2 * time.Second}
	deadline := time.Now().Add(wait)
	for {
		resp, err := client.Get(url + "/health")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return nil
			}
			err = fmt.Errorf("HTTP %d", resp.StatusCode)
		}
		if time.Now().After(deadline) {
			return err
		}
		time.Sleep(500 * time.Millisecond)
	}
}

func init() {
	runnerServeCmd.Flags().String("host", "127.0.0.1", "Address to listen on")
	runnerServeCmd.Flags().Int("port", runnerDefaultPort, "Port to listen on")
	runnerServeCmd.Flags().Bool("no-jail", false, "Fork each call without shutting it in (for a machine without Linux namespaces; never deploy this)")
	runnerServeCmd.Flags().StringArray("expose", nil, "A directory plugin scripts may also read (repeatable)")
	runnerServeCmd.Flags().String("api-url", "", "MYWANT_URL as seen from inside the runner")

	runnerServeCmd.Flags().StringArray("relay", nil, "PORT=HOST:PORT, a port of the runner's localhost passed on (repeatable)")
	runnerServeCmd.Flags().Int("max-concurrency", mywant.MRSRunnerMaxConcurrency, "Plugin scripts running at once; the rest wait their turn")

	runnerStartCmd.Flags().Bool("browser", false, "For plugins that drive a browser: an image with Playwright, and this machine's Chrome (port 9222) relayed")
	runnerStartCmd.Flags().IntSlice("host-port", nil, "A port of this machine plugins find on their localhost (repeatable)")
	runnerStartCmd.Flags().String("image", runnerDefaultImage, "Image to run (one with this mywant in it)")
	runnerStartCmd.Flags().Int("port", runnerDefaultPort, "Port on this machine for the runner")
	runnerStartCmd.Flags().StringArray("expose", nil, "Another directory plugin scripts may read (repeatable)")
	runnerStartCmd.Flags().Int("max-concurrency", mywant.MRSRunnerMaxConcurrency, "Plugin scripts running at once; the rest wait their turn")

	RunnerCmd.AddCommand(runnerServeCmd, runnerStartCmd, runnerStopCmd, runnerStatusCmd)
}

// hostTimeZone is this machine's time zone for the runner's container, so a
// script there reads the clock as the person does (Gmail's 「今日／昨日」):
// TZ when set, else the zone /etc/localtime names — macOS sets no TZ, and
// the container left without one runs in UTC.
func hostTimeZone() string {
	if tz := os.Getenv("TZ"); tz != "" {
		return tz
	}
	link, err := os.Readlink("/etc/localtime")
	if err != nil {
		return ""
	}
	if i := strings.Index(link, "zoneinfo/"); i >= 0 {
		return link[i+len("zoneinfo/"):]
	}
	return ""
}
