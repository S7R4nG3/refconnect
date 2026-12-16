package mobile

import (
	"io"
	"log"
	"sync"
	"time"

	"github.com/S7R4nG3/refconnect/internal/logfile"
)

var (
	logFileOnce sync.Once
	logFile     io.Closer // the open log file, for tests to close
)

// StartLogFile copies Go's log to a new timestamped file in dir, pruning old
// ones (package logfile), while it keeps going to logcat too. Call it once at
// startup, after SetTimeZone so file names and line times are local. Later
// calls do nothing.
func StartLogFile(dir string) error {
	var err error
	logFileOnce.Do(func() {
		f, e := logfile.Open(dir, time.Now())
		if e != nil {
			err = e
			return
		}
		// The file stays open for the life of the process. gomobile drops
		// the date and time from log lines, since logcat adds its own; the
		// file needs them.
		logFile = f
		log.SetOutput(io.MultiWriter(log.Writer(), f))
		log.SetFlags(log.LstdFlags)
	})
	return err
}

// AppLog writes a line from the app's own code (not the Go core) to Go's
// log, so the log file holds the whole activity log.
func AppLog(line string) { log.Print("app: " + line) }
