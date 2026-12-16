package mobile

import "github.com/S7R4nG3/refconnect/internal/debuglog"

// SetDebugLog turns verbose protocol logging on or off (see package
// debuglog). On Android Go's log goes to logcat: adb logcat GoLog:I *:S
func SetDebugLog(on bool) { debuglog.Set(on) }
