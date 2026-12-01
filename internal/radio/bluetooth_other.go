//go:build !linux && !windows

package radio

// bluetoothInfo is implemented on Linux (rfcomm + BlueZ) and Windows
// (BTHENUM ports). macOS Bluetooth serial is unusable for radios.
func bluetoothInfo(string) (btDevice, bool) { return btDevice{}, false }
