package mobile

import "time"

// SetTimeZone makes Go's local time the phone's. Go on Android never reads
// the device's zone (time.Local is always UTC), so without this Last Heard
// shows UTC. id is java.util.TimeZone.getDefault().id (e.g.
// "America/New_York"); offsetSeconds is its current UTC offset, used as a
// fixed zone if Go can't find Android's tzdata. Call it once at startup,
// before NewEngine: time.Local isn't safe to change while in use.
func SetTimeZone(id string, offsetSeconds int32) {
	if loc, err := time.LoadLocation(id); err == nil {
		time.Local = loc
		return
	}
	time.Local = time.FixedZone(id, int(offsetSeconds))
}
