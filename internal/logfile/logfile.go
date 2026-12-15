// Package logfile keeps the per-launch log files: one timestamped .log file
// per run in a log directory, with old ones pruned. The desktop app keeps
// them in config.LogDir(); the Android app in its private storage.
package logfile

import (
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Keep is how long a log file is kept after it was last written.
const Keep = 10 * 24 * time.Hour

// Open prunes dir (see Prune) and creates this run's log file in it, named
// for now ("2006-01-02_15-04-05.log").
func Open(dir string, now time.Time) (*os.File, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	Prune(dir, now)
	name := filepath.Join(dir, now.Format("2006-01-02_15-04-05")+".log")
	return os.OpenFile(name, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
}

// Prune removes .log files from dir that are empty or were last written more
// than Keep before now. Open runs it before creating the new file, so the
// current run's log is never touched.
func Prune(dir string, now time.Time) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".log") {
			continue
		}
		if info, err := e.Info(); err == nil && (info.Size() == 0 || now.Sub(info.ModTime()) > Keep) {
			os.Remove(filepath.Join(dir, e.Name())) //nolint:errcheck
		}
	}
}
