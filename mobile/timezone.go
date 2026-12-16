package mobile

import "time"

// SetTimeZone makes Go's local time the phone's. Go on Android never reads
// the device's zone (time.Local is always UTC), so without this Last Heard
// shows UTC. id is java.util.TimeZone.getDefault().id (e.g.
// "America/New_York"); offsetSeconds is its current UTC offset, used as a
// fixed zone if Go can't find Android's tzdata. Call it once at startup,
// before NewEngine: time.Local isn't safe to change while in use.
func SetTimeZone(id string, offsetSeconds int32) {
	time.Local = zoneFor(id, offsetSeconds)
}

// zoneFor is the zone SetTimeZone installs.
func zoneFor(id string, offsetSeconds int32) *time.Location {
	if loc, err := time.LoadLocation(id); err == nil {
		return loc
	}
	return time.FixedZone(id, int(offsetSeconds))
}
