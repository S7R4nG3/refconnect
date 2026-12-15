// Package config loads and saves application configuration from a YAML file.
// The config file is stored at $XDG_CONFIG_HOME/refconnect/config.yaml,
// falling back to ~/.config/refconnect/config.yaml.
package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Config is the root application configuration struct.
type Config struct {
	Version           int              `yaml:"version"`
	Callsign          string           `yaml:"callsign"`
	CallsignSuffix    string           `yaml:"callsign_suffix"` // gateway module letter appended to callsign, e.g. "D"
	Radio             RadioConfig      `yaml:"radio"`
	Reflectors        []ReflectorEntry `yaml:"reflectors"`
	LastUsedReflector string           `yaml:"last_used_reflector"`
	APRS              APRSConfig       `yaml:"aprs"`
	UI                UIConfig         `yaml:"ui"`
	// DebugLog turns on verbose protocol logging in the log file (see
	// package debuglog). Off by default.
	DebugLog bool `yaml:"debug_log,omitempty"`
}

// APRSConfig holds settings for DPRS (APRS over D-STAR slow data) beaconing.
// Position can come from the radio's GPS (via DPRS in the slow-data stream)
// or from a static Latitude/Longitude configured here. When both are
// available the radio GPS takes priority; when neither is set the beacon
// is skipped until a fix arrives. The beacon uses the main callsign with a
// static "-1" SSID (APRS "Primary Station").
type APRSConfig struct {
	Enabled               bool    `yaml:"enabled"`
	Symbol                string  `yaml:"symbol"`       // APRS symbol character, e.g. ">" (car), "-" (house)
	SymbolTable           string  `yaml:"symbol_table"` // "/" (primary) or "\\" (alternate)
	Comment               string  `yaml:"comment"`      // APRS status text appended to position reports
	BeaconIntervalMinutes int     `yaml:"beacon_interval_minutes"`
	SendOnConnect         bool    `yaml:"send_on_connect"`
	Latitude              float64 `yaml:"latitude"`  // static fallback latitude (decimal degrees, + = N)
	Longitude             float64 `yaml:"longitude"` // static fallback longitude (decimal degrees, + = E)
}

// HasStaticPosition returns true if the user has configured a non-zero
// static latitude/longitude fallback position.
func (c APRSConfig) HasStaticPosition() bool {
	return c.Latitude != 0 || c.Longitude != 0
}

// RadioConfig holds serial port settings for the connected radio.
type RadioConfig struct {
	Port     string `yaml:"port"`
	Protocol string `yaml:"protocol"` // "DV-GW" (ICOM DV Gateway) or "MMDVM" (Kenwood MMDVM)
}

// ReflectorEntry is a saved reflector connection profile.
type ReflectorEntry struct {
	Name     string `yaml:"name"`
	Host     string `yaml:"host"`
	Port     uint16 `yaml:"port"`
	Module   string `yaml:"module"`   // single letter "A"–"Z"
	Protocol string `yaml:"protocol"` // "DExtra", "DPlus", "XLX"

	// RepeaterCall is the repeater's callsign without module (e.g. "W4ABC").
	// Empty for reflector entries.
	RepeaterCall string `yaml:"repeater_call,omitempty"`

	// Label is an optional friendly name shown in the profile list. Name stays
	// the profile's key ("REF001 C", "W4ABC B").
	Label string `yaml:"label,omitempty"`

	// LastUsed is when the profile was last connected, for the "Recent" sort.
	LastUsed time.Time `yaml:"last_used,omitempty"`
}

// UIConfig holds window and display preferences.
type UIConfig struct {
	Theme        string  `yaml:"theme"` // "dark", "light", "system"
	LogMaxLines  int     `yaml:"log_max_lines"`
	WindowWidth  float32 `yaml:"window_width"`
	WindowHeight float32 `yaml:"window_height"`
	// Scale overrides Fyne's UI scale factor (fonts, padding, and the
	// minimum window size). Useful for small screens where the default
	// layout is too large to fit. 0 means "auto" — let Fyne detect the
	// display scale. Typical compact values are 0.6–0.8.
	Scale float32 `yaml:"scale"`
	// ProfileSort orders the saved-profile list: "" (saved order), "name" or "recent".
	ProfileSort string `yaml:"profile_sort,omitempty"`
}

// LogDir returns the directory where timestamped log files are stored.
// It is a "Logs" subdirectory beside the config file.
func LogDir() (string, error) {
	dir, err := Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "Logs"), nil
}

// Dir returns the platform config directory for refconnect.
func Dir() (string, error) {
	base := os.Getenv("XDG_CONFIG_HOME")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		base = filepath.Join(home, ".config")
	}
	return filepath.Join(base, "refconnect"), nil
}

// Load reads the config file from the standard location.
// If the file does not exist, Default() is returned with no error.
func Load() (*Config, error) {
	dir, err := Dir()
	if err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "config.yaml")

	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		c := Default()
		return c, nil
	}
	if err != nil {
		return nil, err
	}

	var c Config
	if err := yaml.Unmarshal(data, &c); err != nil {
		return nil, err
	}
	return &c, nil
}

// Save writes the config to the standard location, creating directories as needed.
func Save(c *Config) error {
	dir, err := Dir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}

	data, err := yaml.Marshal(c)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "config.yaml"), data, 0o644)
}

// GatewayCall constructs the full 8-char D-STAR gateway callsign from the
// stored base callsign and suffix letter (e.g. "KR4GCQ" + "D" → "KR4GCQ D").
func GatewayCall(callsign, suffix string) string {
	s := strings.ToUpper(suffix)
	if len(s) != 1 || (s[0] != ' ' && (s[0] < 'A' || s[0] > 'Z')) {
		s = " "
	}
	base := strings.ToUpper(strings.TrimSpace(callsign))
	if len(base) > 7 {
		base = base[:7]
	}
	return fmt.Sprintf("%-7s%s", base, s)
}
