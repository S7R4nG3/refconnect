package radio

import (
	"fmt"
	"strconv"
	"strings"
)

// Windows Bluetooth serial ports. The Microsoft Bluetooth stack creates a
// "Standard Serial over Bluetooth link" COM port per SPP service, and its
// device instance ID ends with the remote device address, e.g.
//
//	BTHENUM\{00001101-0000-1000-8000-00805F9B34FB}\7&1D80ECD3&0&00803A686519_C00000003
//	BTHENUM\{00001101-0000-1000-8000-00805F9B34FB}_LOCALMFG&0000\8&829E717&0&000000000000_0000000C
//
// The second form, with an all-zero address, has no remote device. These
// appear to be the incoming (listening) ports Windows creates alongside the
// outgoing ones, though that is inferred from real port listings, not documented.
// This lives outside bluetooth_windows.go so it is tested on every platform.

// parseBTHENUMAddr returns the remote address from a Bluetooth COM port's
// device instance ID. ok is false if the ID isn't a BTHENUM ID or has no
// parsable address. addr is 0 when the address is all zeros (no remote device).
func parseBTHENUMAddr(instanceID string) (addr uint64, ok bool) {
	if !strings.HasPrefix(strings.ToUpper(instanceID), `BTHENUM\`) {
		return 0, false
	}
	// The address is the first _-separated field of the last &-separated
	// field of the instance-specific part (after the last backslash).
	inst := instanceID[strings.LastIndex(instanceID, `\`)+1:]
	last := inst[strings.LastIndex(inst, "&")+1:]
	hex, _, _ := strings.Cut(last, "_")
	if len(hex) != 12 {
		return 0, false
	}
	addr, err := strconv.ParseUint(hex, 16, 64)
	if err != nil {
		return 0, false
	}
	return addr, true
}

// formatBTAddr formats a 48-bit Bluetooth address as AA:BB:CC:DD:EE:FF,
// most significant byte first, matching how Windows and BlueZ display it.
func formatBTAddr(addr uint64) string {
	return fmt.Sprintf("%02X:%02X:%02X:%02X:%02X:%02X",
		byte(addr>>40), byte(addr>>32), byte(addr>>24), byte(addr>>16), byte(addr>>8), byte(addr))
}
