package commands

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	mywant "mywant/engine/core"
	"mywant/engine/ext"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"
)

// GoalThinkerSettings holds goal_thinker configuration from config.yaml.
type GoalThinkerSettings struct {
	UseStub bool `yaml:"use_stub"` // If true, call stub Python script instead of LLM
}

// MyWantConfig represents the CLI configuration
type MyWantConfig struct {
	AgentMode string `yaml:"agent_mode"` // local, webhook, grpc
	// CurrentContext names the entry in Contexts the CLI talks to. Empty
	// means fall back to ServerHost/ServerPort.
	CurrentContext string `yaml:"current_context,omitempty"`
	// Contexts are the named backends the CLI can point at (local, fly, …).
	// See contexts.go for how a destination is resolved.
	Contexts         map[string]ServerContext `yaml:"contexts,omitempty"`
	ServerHost       string                   `yaml:"server_host"`        // Main server host (local processes; see CurrentContext for the API destination)
	ServerPort       int                      `yaml:"server_port"`        // Main server port
	GUIHost          string                   `yaml:"gui_host"`           // mywant-gui host
	GUIPort          int                      `yaml:"gui_port"`           // mywant-gui port
	AgentServiceHost string                   `yaml:"agent_service_host"` // Agent service host (for webhook mode)
	AgentServicePort int                      `yaml:"agent_service_port"` // Agent service port (for webhook mode)
	MockFlightPort   int                      `yaml:"mock_flight_port"`   // Mock flight server port
	HeaderPosition   string                   `yaml:"header_position"`    // top or bottom
	ColorMode        string                   `yaml:"color_mode"`         // light, dark, system
	CardHeight       string                   `yaml:"card_height"`        // sm, md, lg
	CardOpacity      *float64                 `yaml:"card_opacity"`       // 0.0–1.0 card background layer opacity
	SoundEnabled     *bool                    `yaml:"sound_enabled"`      // true (default) or false
	// Appearance settings edited from the GUI Settings modal. These are saved
	// to config.yaml by the server, so they must be read back here too —
	// otherwise they survive on disk but not across a server restart.
	IconFont            string `yaml:"icon_font"`             // lucide, lucide-thin, heroicons-outline, heroicons-solid
	GeocodeCountry      string `yaml:"geocode_country"`       // ISO 3166-1 alpha-2 ("jp"); restricts place-name lookups. "" = worldwide
	CanvasWeatherEffect string `yaml:"canvas_weather_effect"` // manual weather override ("" = auto)
	// Ext is the GUI extensions' own settings, keyed by extension name — the
	// canvas's pad is ext.canvas.dpad. Set with `mywant config set ext.<path>`.
	// See engine/ext.
	Ext map[string]any `yaml:"ext,omitempty"`
	// LegacyCanvasDPad is canvas_dpad from before ext: read once, moved to
	// ext.canvas.dpad by LoadConfig, never written.
	LegacyCanvasDPad *bool             `yaml:"canvas_dpad,omitempty"`
	InteractionMode  string            `yaml:"interaction_mode"` // edit or game
	Environments     map[string]string `yaml:"environments"`     // arbitrary env vars applied at startup
	OTELEndpoint     string            `yaml:"otel_endpoint"`    // OTLP/gRPC endpoint (e.g. "localhost:4317"). Falls back to OTEL_EXPORTER_OTLP_ENDPOINT env var.
	// PublicURL is the server as a person's browser reaches it — what OAuth
	// providers send the browser back to (engine/core/public_url.go). Empty:
	// http://127.0.0.1:<server_port>. MYWANT_PUBLIC_URL overrides it.
	PublicURL            string              `yaml:"public_url,omitempty"`
	// NearCells is the board's neighborhood radius, in cells (engine/server/
	// neighborhood.go): what is heard, spec.hear's reach, a character come near. 0: 5.
	NearCells float64 `yaml:"near_cells,omitempty"`
	GoalThinker          GoalThinkerSettings `yaml:"goal_thinker"`           // Goal thinker settings
	ActiveLocationDevice string              `yaml:"active_location_device"` // ID of the device sending location data
	LocationWantId       string              `yaml:"location_want_id"`       // Want ID of the active location want
	// CurrentWorld is the name of the currently-open world snapshot (~/.mywant/worlds/<name>.yaml).
	CurrentWorld string `yaml:"current_world"`
	// WebInspectorLANHost: this machine's LAN-reachable address (no scheme/
	// port), used to build phone-usable Web Inspector URLs instead of
	// "localhost" (meaningless to a phone on the same Wi-Fi).
	WebInspectorLANHost string `yaml:"web_inspector_lan_host"`
	// WebInspectorCACertPath: filesystem path to the Caddy internal CA root
	// cert, served at GET /api/v1/web-wants/ca-cert so an iPhone can download
	// and trust it directly from Safari.
	WebInspectorCACertPath string `yaml:"web_inspector_ca_cert_path"`
	// WebInspectorExternalHost: public hostname (no scheme/port) that reaches
	// this machine from outside the LAN, e.g. a Cloudflare Tunnel hostname.
	// TLS is terminated at the tunnel provider's edge with a publicly-trusted
	// cert, so unlike WebInspectorLANHost this needs no local CA setup.
	WebInspectorExternalHost string `yaml:"web_inspector_external_host"`
}

// ApplyEnvironments sets entries from the environments section as environment
// variables. Existing env vars (e.g. set in shell) always take precedence.
//
// The work lives in engine/core so that the server can redo it on demand —
// `mywant config env set` writes this block while the server is running, and
// POST /api/v1/config/reload-env re-applies it. Going through the same function
// is what lets the reload know which keys are the file's to overwrite.
func (c *MyWantConfig) ApplyEnvironments() {
	mywant.SetConfigEnvPath(getConfigPath())
	if _, err := mywant.ApplyConfigEnvironments(); err != nil {
		fmt.Printf("Warning: failed to apply environments from config: %v\n", err)
	}
}

// DefaultConfig returns the default configuration
func DefaultConfig() *MyWantConfig {
	return &MyWantConfig{
		AgentMode:        "local",
		ServerHost:       "localhost",
		ServerPort:       8080,
		GUIHost:          "localhost",
		GUIPort:          8081,
		AgentServiceHost: "localhost",
		AgentServicePort: 8082,
		MockFlightPort:   8090,
		HeaderPosition:   "top",
		ColorMode:        "system",
		CardHeight:       "sm",
	}
}

// configFilePath holds the custom config file path if specified
var configFilePath string

// SetConfigPath sets a custom config file path
func SetConfigPath(path string) {
	configFilePath = path
}

// getConfigPath returns the path to the config file
func getConfigPath() string {
	if configFilePath != "" {
		return configFilePath
	}
	return filepath.Join(getMyWantDir(), "config.yaml")
}

// LoadConfig loads configuration from file or returns default
func LoadConfig() (*MyWantConfig, error) {
	configPath := getConfigPath()
	config := DefaultConfig()

	// If config doesn't exist, return default
	if _, err := os.Stat(configPath); os.IsNotExist(err) {
		return config, nil
	}

	data, err := os.ReadFile(configPath)
	if err != nil {
		return nil, fmt.Errorf("failed to read config: %w", err)
	}

	// Unmarshal into the default config to preserve defaults for missing fields
	if err := yaml.Unmarshal(data, config); err != nil {
		return nil, fmt.Errorf("failed to parse config: %w", err)
	}
	config.migrateToExt()

	return config, nil
}

// migrateToExt moves the canvas settings that predate ext into it. A value
// already under ext wins: it is the newer one.
func (c *MyWantConfig) migrateToExt() {
	if c.LegacyCanvasDPad != nil && ext.Get(c.Ext, "canvas", "dpad") == nil {
		c.Ext = ext.Set(c.Ext, *c.LegacyCanvasDPad, "canvas", "dpad")
	}
	c.LegacyCanvasDPad = nil
}

// SaveConfig saves configuration to file.
//
// The write merges onto whatever is already on disk instead of replacing it:
// the server writes its own keys into the same file (see
// Server.saveFrontendConfig), and several of them — system_font_size,
// tunnel_url, https_path — have no field on MyWantConfig. A plain marshal of
// this struct would silently drop them on every `mywant config set`.
func (c *MyWantConfig) Save() error {
	configPath := getConfigPath()

	data, err := yaml.Marshal(c)
	if err != nil {
		return fmt.Errorf("failed to marshal config: %w", err)
	}

	var ours map[string]any
	if err := yaml.Unmarshal(data, &ours); err != nil {
		return fmt.Errorf("failed to normalize config: %w", err)
	}

	merged := map[string]any{}
	if existing, err := os.ReadFile(configPath); err == nil {
		_ = yaml.Unmarshal(existing, &merged)
	}
	if merged == nil {
		merged = map[string]any{}
	}
	for k, v := range ours {
		merged[k] = v
	}
	// Keys with `omitempty` vanish from `ours` once cleared, so they have to be
	// dropped from the merge explicitly — otherwise the stale value on disk
	// survives (e.g. delete-context leaving current_context behind).
	if c.CurrentContext == "" {
		delete(merged, "current_context")
	}
	if len(c.Contexts) == 0 {
		delete(merged, "contexts")
	}
	// Same for the last `config env unset`: an empty map marshals to `{}`, which
	// would sit in the file looking like a setting rather than the absence of one.
	if len(c.Environments) == 0 {
		delete(merged, "environments")
	}
	if len(c.Ext) == 0 {
		delete(merged, "ext")
	}
	// Moved under ext (canvas_dpad), or read by nothing any more
	// (canvas_bg_color, canvas_design — a character's own now).
	for _, k := range []string{"canvas_dpad", "canvas_bg_color", "canvas_design"} {
		delete(merged, k)
	}

	out, err := yaml.Marshal(merged)
	if err != nil {
		return fmt.Errorf("failed to marshal config: %w", err)
	}

	if err := os.WriteFile(configPath, out, 0600); err != nil {
		return fmt.Errorf("failed to write config: %w", err)
	}

	return nil
}

// SaveReplacing overwrites the config file with exactly this struct, dropping
// any key it does not know about. Only `config reset` wants this; everything
// else should use Save.
func (c *MyWantConfig) SaveReplacing() error {
	data, err := yaml.Marshal(c)
	if err != nil {
		return fmt.Errorf("failed to marshal config: %w", err)
	}

	if err := os.WriteFile(getConfigPath(), data, 0600); err != nil {
		return fmt.Errorf("failed to write config: %w", err)
	}

	return nil
}

var ConfigCmd = &cobra.Command{
	Use:     "config",
	Aliases: []string{"cfg"},
	Short:   "Manage MyWant CLI configuration",
	Long:    `Configure agent execution mode, server addresses, ports, and other settings.`,
}

var configSetCmd = &cobra.Command{
	Use:     "set [key value]",
	Aliases: []string{"s"},
	Short:   "Set configuration value (or interactively if no args given)",
	Long: `Set a single config key directly:
  mywant config set otel_endpoint localhost:4317
  mywant config set public_url https://x.fly.dev   # the server as your browser reaches it (OAuth callbacks)
  mywant config set server_port 9090

Or run without arguments for interactive setup.

Valid keys: agent_mode, current_context, server_host, server_port, agent_service_host, agent_service_port, mock_flight_port, header_position, color_mode, otel_endpoint, public_url`,
	Run: func(cmd *cobra.Command, args []string) {
		// Non-interactive: config set <key> <value>
		if len(args) == 2 {
			config, err := LoadConfig()
			if err != nil {
				fmt.Printf("Warning: Failed to load config, using defaults: %v\n", err)
				config = DefaultConfig()
			}
			key, value := args[0], args[1]
			if err := applyConfigKey(config, key, value); err != nil {
				fmt.Printf("Error: %v\n", err)
				os.Exit(1)
			}
			if err := config.Save(); err != nil {
				fmt.Printf("Error saving config: %v\n", err)
				os.Exit(1)
			}
			fmt.Printf("✅ %s = %s\n", key, value)
			return
		}

		reader := bufio.NewReader(os.Stdin)

		// Load current config or use default
		config, err := LoadConfig()
		if err != nil {
			fmt.Printf("Warning: Failed to load config, using defaults: %v\n", err)
			config = DefaultConfig()
		}

		fmt.Println("🔧 MyWant Configuration")
		fmt.Println("━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━")
		fmt.Println()

		// 1. Agent Mode
		fmt.Printf("Agent Execution Mode [%s]:\n", config.AgentMode)
		fmt.Println("  1) local   - In-process execution (fastest, default)")
		fmt.Println("  2) webhook - External HTTP service (language-agnostic)")
		fmt.Println("  3) grpc    - gRPC service (high-performance)")
		fmt.Print("Select (1-3) or press Enter to keep current: ")

		modeInput, _ := reader.ReadString('\n')
		modeInput = strings.TrimSpace(modeInput)
		if modeInput != "" {
			switch modeInput {
			case "1":
				config.AgentMode = "local"
			case "2":
				config.AgentMode = "webhook"
			case "3":
				config.AgentMode = "grpc"
			default:
				fmt.Println("Invalid selection, keeping current value")
			}
		}
		fmt.Println()

		// 2. Server Host
		fmt.Printf("Main Server Host [%s]: ", config.ServerHost)
		hostInput, _ := reader.ReadString('\n')
		hostInput = strings.TrimSpace(hostInput)
		if hostInput != "" {
			config.ServerHost = hostInput
		}

		// 3. Server Port
		fmt.Printf("Main Server Port [%d]: ", config.ServerPort)
		portInput, _ := reader.ReadString('\n')
		portInput = strings.TrimSpace(portInput)
		if portInput != "" {
			if port, err := strconv.Atoi(portInput); err == nil {
				config.ServerPort = port
			} else {
				fmt.Println("Invalid port, keeping current value")
			}
		}
		fmt.Println()

		// 4. Agent Service settings (only for webhook/grpc mode)
		if config.AgentMode == "webhook" || config.AgentMode == "grpc" {
			fmt.Println("Agent Service Settings (for webhook/grpc mode):")

			fmt.Printf("Agent Service Host [%s]: ", config.AgentServiceHost)
			agentHostInput, _ := reader.ReadString('\n')
			agentHostInput = strings.TrimSpace(agentHostInput)
			if agentHostInput != "" {
				config.AgentServiceHost = agentHostInput
			}

			fmt.Printf("Agent Service Port [%d]: ", config.AgentServicePort)
			agentPortInput, _ := reader.ReadString('\n')
			agentPortInput = strings.TrimSpace(agentPortInput)
			if agentPortInput != "" {
				if port, err := strconv.Atoi(agentPortInput); err == nil {
					config.AgentServicePort = port
				} else {
					fmt.Println("Invalid port, keeping current value")
				}
			}
			fmt.Println()
		}

		// 5. Mock Flight Port
		fmt.Printf("Mock Flight Server Port [%d]: ", config.MockFlightPort)
		mockPortInput, _ := reader.ReadString('\n')
		mockPortInput = strings.TrimSpace(mockPortInput)
		if mockPortInput != "" {
			if port, err := strconv.Atoi(mockPortInput); err == nil {
				config.MockFlightPort = port
			} else {
				fmt.Println("Invalid port, keeping current value")
			}
		}
		fmt.Println()

		// 6. Header Position
		fmt.Printf("Header Position [%s]:\n", config.HeaderPosition)
		fmt.Println("  1) top    - Display header at the top (default)")
		fmt.Println("  2) bottom - Display header at the bottom (better for mobile)")
		fmt.Print("Select (1-2) or press Enter to keep current: ")

		posInput, _ := reader.ReadString('\n')
		posInput = strings.TrimSpace(posInput)
		if posInput != "" {
			switch posInput {
			case "1":
				config.HeaderPosition = "top"
			case "2":
				config.HeaderPosition = "bottom"
			default:
				fmt.Println("Invalid selection, keeping current value")
			}
		}
		fmt.Println()

		// Save configuration
		if err := config.Save(); err != nil {
			fmt.Printf("❌ Failed to save config: %v\n", err)
			os.Exit(1)
		}

		fmt.Println("✅ Configuration saved to", getConfigPath())
		fmt.Println()
		displayConfig(config)
	},
}

var configGetCmd = &cobra.Command{
	Use:     "get",
	Aliases: []string{"g", "show"},
	Short:   "Display current configuration",
	Run: func(cmd *cobra.Command, args []string) {
		config, err := LoadConfig()
		if err != nil {
			fmt.Printf("Error loading config: %v\n", err)
			os.Exit(1)
		}

		displayConfig(config)
	},
}

// configResetCmd replaces the whole file, which is why it is the only command
// here that asks first and the only one that refuses arguments.
//
// It takes NO key. Every other write in this package merges onto what is on
// disk — Save() above, and the server's own saveFrontendConfig — and this one
// alone calls SaveReplacing(), so what it resets is the file, not a setting.
// `mywant config reset GOOGLE_MAP_API_KEY` used to be accepted and silently
// ignore the argument: it wiped the contexts, the current context and every
// stored environment secret of an install whose owner meant to clear one key,
// and the loss was only noticed a month later when a `--context` stopped
// resolving. An argument here is therefore an error with the command that
// actually does that job, and the no-argument form asks before it acts.
var configResetCmd = &cobra.Command{
	Use:     "reset",
	Aliases: []string{"r"},
	Short:   "Reset the whole configuration file to defaults",
	Long: `Replace ~/.mywant/config.yaml with the built-in defaults.

This resets EVERYTHING — contexts, the current context, stored environment
secrets, display settings — and cannot be undone. It takes no arguments.

To clear one key instead:
  mywant config unset <KEY>          # an environment secret
  mywant config set <key> <value>    # a setting, back to what you want
  mywant config delete-context <name>`,
	Args: func(cmd *cobra.Command, args []string) error {
		if len(args) == 0 {
			return nil
		}
		return fmt.Errorf(`reset takes no arguments and resets the WHOLE file, not %[1]q.

To clear just %[1]s:
  mywant config unset %[1]s            (if it is an environment secret)
  mywant config set %[1]s <value>      (if it is a setting)

To reset everything anyway: mywant config reset`, args[0])
	},
	Run: func(cmd *cobra.Command, args []string) {
		yes, _ := cmd.Flags().GetBool("yes")

		// Named out loud rather than described: "resets your configuration" is
		// agreeable-sounding, and the things actually about to go are the ones
		// nobody keeps a second copy of.
		if !yes {
			existing, _ := LoadConfig()
			fmt.Printf("This replaces %s with the built-in defaults.\n", getConfigPath())
			if existing != nil {
				if n := len(existing.Contexts); n > 0 {
					fmt.Printf("  %d context(s) will be deleted: %s\n", n, strings.Join(contextNames(existing), ", "))
				}
				if n := len(existing.Environments); n > 0 {
					fmt.Printf("  %d stored environment secret(s) will be deleted\n", n)
				}
			}
			fmt.Print("This cannot be undone. Continue? [y/N]: ")
			reader := bufio.NewReader(os.Stdin)
			line, _ := reader.ReadString('\n')
			if line = strings.TrimSpace(strings.ToLower(line)); line != "y" && line != "yes" {
				fmt.Println("Aborted.")
				return
			}
		}

		config := DefaultConfig()

		if err := config.SaveReplacing(); err != nil {
			fmt.Printf("❌ Failed to save config: %v\n", err)
			os.Exit(1)
		}

		fmt.Println("✅ Configuration reset to defaults")
		fmt.Println()
		displayConfig(config)
	},
}

var configEditCmd = &cobra.Command{
	Use:     "edit",
	Aliases: []string{"e"},
	Short:   "Edit configuration file directly",
	Run: func(cmd *cobra.Command, args []string) {
		configPath := getConfigPath()

		// Ensure config exists
		if _, err := os.Stat(configPath); os.IsNotExist(err) {
			config := DefaultConfig()
			if err := config.Save(); err != nil {
				fmt.Printf("❌ Failed to create config: %v\n", err)
				os.Exit(1)
			}
		}

		editor := os.Getenv("EDITOR")
		if editor == "" {
			editor = "vim"
		}

		fmt.Printf("Opening %s with %s...\n", configPath, editor)
		// Note: actual editor launching would need exec.Command
		fmt.Printf("Please edit manually: %s\n", configPath)
	},
}

func displayConfig(config *MyWantConfig) {
	fmt.Println("📋 Current Configuration")
	fmt.Println("━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━")
	fmt.Printf("Agent Mode:         %s\n", config.AgentMode)

	url, _, err := ResolveServer(config)
	if err != nil {
		fmt.Printf("Server:             (error: %v)\n", err)
	} else if name := ActiveContextName(config); name != "" {
		fmt.Printf("Server:             %s  [context: %s]\n", url, name)
	} else {
		fmt.Printf("Server:             %s\n", url)
	}
	fmt.Printf("Local Server:       %s:%d\n", config.ServerHost, config.ServerPort)

	if config.AgentMode == "webhook" || config.AgentMode == "grpc" {
		fmt.Printf("Agent Service:      %s:%d\n", config.AgentServiceHost, config.AgentServicePort)
	}

	fmt.Printf("Mock Flight Port:   %d\n", config.MockFlightPort)
	fmt.Printf("Header Position:    %s\n", config.HeaderPosition)
	if config.NearCells > 0 {
		fmt.Printf("Near cells:         %g\n", config.NearCells)
	}
	if config.PublicURL != "" {
		fmt.Printf("Public URL:         %s\n", config.PublicURL)
	}

	if len(config.Environments) > 0 {
		fmt.Println()
		fmt.Println("Environments:")
		for k, v := range config.Environments {
			masked := maskSecret(v)
			fmt.Printf("  %s = %s\n", k, masked)
		}
	}

	if len(config.Ext) > 0 {
		fmt.Println()
		fmt.Println("Extensions (ext):")
		if out, err := yaml.Marshal(config.Ext); err == nil {
			for _, line := range strings.Split(strings.TrimRight(string(out), "\n"), "\n") {
				fmt.Printf("  %s\n", line)
			}
		}
	}

	fmt.Println("━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━")
	fmt.Printf("Config file: %s\n", getConfigPath())
}

// applyConfigKey sets a single config field by name.
func applyConfigKey(config *MyWantConfig, key, value string) error {
	// ext.<extension>.<setting>: the GUI extensions' own settings, which this
	// CLI stores without knowing what they mean. The value is read as YAML, so
	// true, 2 and "text" arrive as a bool, a number and a string; "null"
	// removes the key.
	if path, ok := strings.CutPrefix(key, "ext."); ok {
		parts := strings.Split(path, ".")
		for _, p := range parts {
			if p == "" {
				return fmt.Errorf("invalid ext key %q", key)
			}
		}
		var v any
		if err := yaml.Unmarshal([]byte(value), &v); err != nil {
			v = value
		}
		config.Ext = ext.Set(config.Ext, v, parts...)
		return nil
	}
	switch key {
	case "agent_mode":
		config.AgentMode = value
	case "current_context":
		if _, ok := config.Contexts[value]; !ok {
			return fmt.Errorf("context %q not found (available: %s)", value, strings.Join(contextNames(config), ", "))
		}
		config.CurrentContext = value
	case "server_host":
		config.ServerHost = value
	case "server_port":
		port, err := strconv.Atoi(value)
		if err != nil {
			return fmt.Errorf("server_port must be an integer")
		}
		config.ServerPort = port
	case "agent_service_host":
		config.AgentServiceHost = value
	case "agent_service_port":
		port, err := strconv.Atoi(value)
		if err != nil {
			return fmt.Errorf("agent_service_port must be an integer")
		}
		config.AgentServicePort = port
	case "mock_flight_port":
		port, err := strconv.Atoi(value)
		if err != nil {
			return fmt.Errorf("mock_flight_port must be an integer")
		}
		config.MockFlightPort = port
	case "header_position":
		config.HeaderPosition = value
	case "color_mode":
		config.ColorMode = value
	case "otel_endpoint":
		config.OTELEndpoint = value
	case "public_url":
		if value != "" && !strings.HasPrefix(value, "http://") && !strings.HasPrefix(value, "https://") {
			return fmt.Errorf("public_url must start with http:// or https://")
		}
		config.PublicURL = strings.TrimRight(value, "/")
	case "near_cells":
		// The board's neighborhood radius; "" back to the default (5).
		if value == "" {
			config.NearCells = 0
			break
		}
		n, err := strconv.ParseFloat(value, 64)
		if err != nil || n <= 0 {
			return fmt.Errorf("near_cells must be a positive number of cells")
		}
		config.NearCells = n
	default:
		return fmt.Errorf("unknown config key %q. Valid keys: agent_mode, current_context, server_host, server_port, agent_service_host, agent_service_port, mock_flight_port, header_position, color_mode, otel_endpoint, public_url, ext.<extension>.<setting>", key)
	}
	return nil
}

// maskSecret masks all but the first 4 characters of a secret value
func maskSecret(v string) string {
	if len(v) <= 4 {
		return "****"
	}
	return v[:4] + strings.Repeat("*", len(v)-4)
}

func init() {
	ConfigCmd.AddCommand(configSetCmd)
	ConfigCmd.AddCommand(configGetCmd)
	configResetCmd.Flags().BoolP("yes", "y", false, "Skip the confirmation prompt")
	ConfigCmd.AddCommand(configResetCmd)
	ConfigCmd.AddCommand(configEditCmd)
}
