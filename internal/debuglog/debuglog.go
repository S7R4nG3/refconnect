// Package debuglog holds the runtime switch for verbose protocol logging:
// per-packet hex dumps from the reflector clients, every frame written to an
// MMDVM radio, and all of ircDDB's #dstar traffic. It is off by default, so
// the log carries only what is needed to follow a session; turn it on to
// capture full detail for a bug report.
package debuglog

import (
	"log"
	"sync/atomic"
)

var on atomic.Bool

// Enabled reports whether verbose logging is on.
func Enabled() bool { return on.Load() }

// Set turns verbose logging on or off, noting a change in the log.
func Set(v bool) {
	if on.Swap(v) != v {
		if v {
			log.Printf("debug logging on")
		} else {
			log.Printf("debug logging off")
		}
	}
}
