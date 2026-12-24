package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"envorca.dev/envorca/api/ipc"
)

// Config holds daemon settings. Empty fields resolve to platform defaults,
// so a missing config file is not an error.
type Config struct {
	// StateDir is the root of Envorca local application state.
	StateDir string `yaml:"state_dir"`
	// LogLevel is one of debug, info, warn, error.
	LogLevel string `yaml:"log_level"`
	// Socket overrides the IPC endpoint (pipe name on Windows, socket path
	// elsewhere). Env override ENVORCA_SOCKET wins if both are set.
	Socket string `yaml:"socket"`
	// MonitorInterval is how often the daemon checks the environment in the
	// background, as a Go duration ("5m", "90s"). "0" or "off" disables
	// background monitoring. Minimum 30s.
	MonitorInterval string `yaml:"monitor_interval"`
	// AutoRepair lets the background monitor apply repairs that need no
	// confirmation (e.g. wsl.start). Off by default.
	AutoRepair bool `yaml:"auto_repair"`
}

// DefaultMonitorInterval is the background check interval when unset.
const DefaultMonitorInterval = 5 * time.Minute

// MinMonitorInterval is the shortest accepted background check interval.
const MinMonitorInterval = 30 * time.Second

// Defaults returns the platform default configuration.
func Defaults() Config {
	return Config{
		StateDir:        ipc.DefaultStateDir(),
		LogLevel:        "info",
		MonitorInterval: DefaultMonitorInterval.String(),
	}
}

// Monitor returns the background check interval; 0 means monitoring is
// disabled.
func (c Config) Monitor() (time.Duration, error) {
	switch strings.ToLower(strings.TrimSpace(c.MonitorInterval)) {
	case "":
		return DefaultMonitorInterval, nil
	case "0", "off", "false", "disabled":
		return 0, nil
	}
	d, err := time.ParseDuration(strings.TrimSpace(c.MonitorInterval))
	if err != nil {
		return 0, fmt.Errorf("monitor_interval %q: %w", c.MonitorInterval, err)
	}
	if d == 0 {
		return 0, nil
	}
	if d < MinMonitorInterval {
		return 0, fmt.Errorf("monitor_interval %s is below the minimum %s", d, MinMonitorInterval)
	}
	return d, nil
}

func (c Config) RuntimeDir() string { return filepath.Join(c.StateDir, "run") }
func (c Config) LogDir() string     { return filepath.Join(c.StateDir, "logs") }
func (c Config) DBPath() string     { return filepath.Join(c.StateDir, "state.db") }

// Endpoint returns the IPC endpoint for this configuration.
func (c Config) Endpoint() string {
	if c.Socket != "" {
		return c.Socket
	}
	return ipc.DefaultEndpoint(c.StateDir)
}

// Load reads the given YAML file, falling back to defaults when absent, and
// creates the state directories.
func Load(path string) (Config, error) {
	cfg := Defaults()
	if path == "" {
		path = os.Getenv("ENVORCA_CONFIG")
	}
	if path != "" {
		b, err := os.ReadFile(path)
		if err != nil {
			return Config{}, fmt.Errorf("read config %s: %w", path, err)
		}
		if err := yaml.Unmarshal(b, &cfg); err != nil {
			return Config{}, fmt.Errorf("parse config %s: %w", path, err)
		}
		if cfg.StateDir == "" {
			cfg.StateDir = Defaults().StateDir
		}
		if cfg.LogLevel == "" {
			cfg.LogLevel = "info"
		}
	}
	if _, err := cfg.Monitor(); err != nil {
		return Config{}, fmt.Errorf("config %s: %w", path, err)
	}
	for _, dir := range []string{cfg.StateDir, cfg.RuntimeDir(), cfg.LogDir()} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return Config{}, fmt.Errorf("create dir %s: %w", dir, err)
		}
	}
	return cfg, nil
}