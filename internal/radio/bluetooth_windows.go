//go:build windows

package radio

import (
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// Windows Bluetooth COM ports carry no USB VID/PID, so they are identified
// from their device instance ID (BTHENUM\…, see bthenum.go), and the remote
// device's name is looked up from Windows' list of paired devices. Neither
// step opens the port, so neither starts a Bluetooth connection.

var (
	bthprops              = windows.NewLazySystemDLL("bthprops.cpl")
	procFindFirstBTDevice = bthprops.NewProc("BluetoothFindFirstDevice")
	procFindNextBTDevice  = bthprops.NewProc("BluetoothFindNextDevice")
	procFindBTDeviceClose = bthprops.NewProc("BluetoothFindDeviceClose")
	btPortsMu             sync.Mutex
	btPortsAt             time.Time
	btPortsByName         map[string]string // upper-case COM name → BTHENUM instance ID
	btNamesMu             sync.Mutex
	btNames               = map[uint64]string{} // address → name, successful lookups only
)

// btPortsTTL lets one detection scan, which calls bluetoothInfo once per
// port, share a single SetupAPI enumeration.
const btPortsTTL = 2 * time.Second

// bluetoothInfo reports whether a COM port is a Bluetooth serial port and,
// if so, the paired device behind it.
func bluetoothInfo(port string) (btDevice, bool) {
	id, ok := bluetoothPorts()[strings.ToUpper(port)]
	if !ok {
		return btDevice{}, false
	}
	addr, ok := parseBTHENUMAddr(id)
	if !ok {
		// Still a Bluetooth port, just without details.
		return btDevice{}, true
	}
	if addr == 0 {
		return btDevice{Incoming: true}, true
	}
	return btDevice{Addr: formatBTAddr(addr), Name: pairedDeviceName(addr)}, true
}

// bluetoothPorts maps each present Bluetooth COM port to its instance ID.
func bluetoothPorts() map[string]string {
	btPortsMu.Lock()
	defer btPortsMu.Unlock()
	if btPortsByName != nil && time.Since(btPortsAt) < btPortsTTL {
		return btPortsByName
	}
	btPortsByName = enumBluetoothPorts()
	btPortsAt = time.Now()
	return btPortsByName
}

func enumBluetoothPorts() map[string]string {
	ports := map[string]string{}
	guids, err := windows.SetupDiClassGuidsFromNameEx("Ports", "")
	if err != nil {
		return ports
	}
	for i := range guids {
		set, err := windows.SetupDiGetClassDevsEx(&guids[i], "", 0, windows.DIGCF_PRESENT, 0, "")
		if err != nil {
			continue
		}
		for j := 0; ; j++ {
			data, err := set.EnumDeviceInfo(j)
			if err != nil {
				break // ERROR_NO_MORE_ITEMS
			}
			id, err := windows.SetupDiGetDeviceInstanceId(set, data)
			if err != nil || !strings.HasPrefix(strings.ToUpper(id), `BTHENUM\`) {
				continue
			}
			if name := portName(set, data); name != "" {
				ports[strings.ToUpper(name)] = id
			}
		}
		set.Close() //nolint:errcheck
	}
	return ports
}

// portName reads a device's COM port name (e.g. "COM7") from its device key.
func portName(set windows.DevInfo, data *windows.DevInfoData) string {
	h, err := windows.SetupDiOpenDevRegKey(set, data, windows.DICS_FLAG_GLOBAL, 0, windows.DIREG_DEV, windows.KEY_READ)
	if err != nil {
		return ""
	}
	k := registry.Key(h)
	defer k.Close() //nolint:errcheck
	name, _, err := k.GetStringValue("PortName")
	if err != nil {
		return ""
	}
	return name
}

// btDeviceSearchParams is BLUETOOTH_DEVICE_SEARCH_PARAMS (bluetoothapis.h).
// Go's natural alignment matches the C layout on 386, amd64 and arm64.
type btDeviceSearchParams struct {
	size                uint32
	returnAuthenticated int32
	returnRemembered    int32
	returnUnknown       int32
	returnConnected     int32
	issueInquiry        int32
	timeoutMultiplier   uint8
	radio               windows.Handle // 0 = all local radios
}

// btDeviceInfo is BLUETOOTH_DEVICE_INFO (bluetoothapis.h). Address is a
// ULONGLONG, which MSVC aligns to 8 bytes on every architecture; the explicit
// padding keeps that layout on 386, where Go aligns uint64 to 4.
type btDeviceInfo struct {
	size          uint32
	_             uint32
	address       uint64 // BLUETOOTH_ADDRESS.ullLong
	classOfDevice uint32
	connected     int32
	remembered    int32
	authenticated int32
	lastSeen      windows.Systemtime
	lastUsed      windows.Systemtime
	name          [248]uint16 // BLUETOOTH_MAX_NAME_SIZE
}

// Compile-time check that btDeviceInfo has the C struct's size (560 bytes).
var _ [560]byte = [unsafe.Sizeof(btDeviceInfo{})]byte{}

// pairedDeviceName returns the name Windows has for a paired (or connected)
// classic Bluetooth device, or "" if it isn't known. It issues no inquiry,
// so it is quick and doesn't disturb the radio.
func pairedDeviceName(addr uint64) string {
	btNamesMu.Lock()
	name, ok := btNames[addr]
	btNamesMu.Unlock()
	if ok {
		return name
	}
	if procFindFirstBTDevice.Find() != nil {
		return "" // no Bluetooth API (stripped-down Windows, no stack)
	}

	params := btDeviceSearchParams{
		returnAuthenticated: 1,
		returnRemembered:    1,
		returnConnected:     1,
	}
	params.size = uint32(unsafe.Sizeof(params))
	var info btDeviceInfo
	info.size = uint32(unsafe.Sizeof(info))

	h, _, _ := procFindFirstBTDevice.Call(uintptr(unsafe.Pointer(&params)), uintptr(unsafe.Pointer(&info)))
	if h == 0 {
		return "" // no devices, no radio, or an error
	}
	defer procFindBTDeviceClose.Call(h) //nolint:errcheck

	for {
		if info.address == addr {
			name = windows.UTF16ToString(info.name[:])
			if name != "" {
				btNamesMu.Lock()
				btNames[addr] = name
				btNamesMu.Unlock()
			}
			return name
		}
		info = btDeviceInfo{size: info.size}
		if r, _, _ := procFindNextBTDevice.Call(h, uintptr(unsafe.Pointer(&info))); r == 0 {
			return ""
		}
	}
}
