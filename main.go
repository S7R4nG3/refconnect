package main

import (
	_ "embed"
	"encoding/json"
	"log"
	"os"
	"strconv"
	"time"

	"github.com/S7R4nG3/refconnect/internal/config"
	"github.com/S7R4nG3/refconnect/internal/debuglog"
	"github.com/S7R4nG3/refconnect/internal/logfile"
	"github.com/S7R4nG3/refconnect/internal/ui"
	"github.com/S7R4nG3/refconnect/internal/update"
)

// versionJSON is kept in sync with the release tag by commitizen (.cz.yaml).
//
//go:embed version.json
var versionJSON []byte

// appVersion returns the embedded release tag, e.g. "v0.12.0".
func appVersion() string {
	var v struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(versionJSON, &v); err != nil {
		log.Printf("version.json parse error: %v", err)
	}
	return v.Version
}

func main() {
	// Open a timestamped log file in the user's config Logs/ directory,
	// pruning old ones. Falls back to stderr on any error so logging is
	// never silently lost.
	if logDir, err := config.LogDir(); err == nil {
		if f, err := logfile.Open(logDir, time.Now()); err == nil {
			defer f.Close()
			log.SetOutput(f)
		}
	}

	version := appVersion()
	log.Printf("RefConnect %s", version)

	// Remove the previous executable left behind by an auto-update.
	update.CleanupOld()

	cfg, err := config.Load()
	if err != nil {
		log.Printf("config load error (using defaults): %v", err)
		cfg = config.Default()
	}
	debuglog.Set(cfg.DebugLog)

	// Apply the configured UI scale via FYNE_SCALE before the Fyne app is
	// created (Fyne reads the env var only at startup). A value already set
	// in the environment takes precedence so an explicit
	// `FYNE_SCALE=... ./refconnect` still wins. A config scale of 0 means
	// "auto" — leave detection to Fyne.
	if cfg.UI.Scale > 0 {
		if _, ok := os.LookupEnv("FYNE_SCALE"); !ok {
			os.Setenv("FYNE_SCALE", strconv.FormatFloat(float64(cfg.UI.Scale), 'f', -1, 32))
		}
	}

	ui.Run(cfg, version)
}
