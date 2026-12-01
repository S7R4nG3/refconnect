package radio

import "testing"

func TestParseBTHENUMAddr(t *testing.T) {
	tests := []struct {
		id       string
		wantAddr string // "" with wantOK means all-zero address
		wantOK   bool
	}{
		// Outgoing port (32feet wiki example).
		{`BTHENUM\{00001101-0000-1000-8000-00805F9B34FB}\7&1D80ECD3&0&00803A686519_C00000003`, "00:80:3A:68:65:19", true},
		// Newer form with a vendor/LOCALMFG suffix on the service GUID.
		{`BTHENUM\{00001101-0000-1000-8000-00805F9B34FB}_VID&00010059_PID&0000\8&2D4F1A5B&0&A0B1C2D3E4F5_C00000000`, "A0:B1:C2:D3:E4:F5", true},
		// Lower-case, as some tools print it.
		{`bthenum\{00001101-0000-1000-8000-00805f9b34fb}\7&1d80ecd3&0&00803a686519_c00000003`, "00:80:3A:68:65:19", true},
		// All-zero address: no remote device (incoming port).
		{`BTHENUM\{00001101-0000-1000-8000-00805F9B34FB}_LOCALMFG&0000\8&829E717&0&000000000000_0000000C`, "", true},
		// Not Bluetooth.
		{`USB\VID_0C26&PID_0036&MI_02\6&1A2B3C4D&0&0002`, "", false},
		{`FTDIBUS\VID_0403+PID_6001+A50285BIA\0000`, "", false},
		// Bluetooth, but no address where expected.
		{`BTHENUM\{00001101-0000-1000-8000-00805F9B34FB}\7&1D80ECD3&0&XYZ`, "", false},
		{`BTHENUM\{00001101-0000-1000-8000-00805F9B34FB}\7&1D80ECD3&0&00803A68651_C00000003`, "", false},
	}
	for _, tt := range tests {
		addr, ok := parseBTHENUMAddr(tt.id)
		if ok != tt.wantOK {
			t.Errorf("parseBTHENUMAddr(%q) ok = %v, want %v", tt.id, ok, tt.wantOK)
			continue
		}
		if !ok {
			continue
		}
		got := ""
		if addr != 0 {
			got = formatBTAddr(addr)
		}
		if got != tt.wantAddr {
			t.Errorf("parseBTHENUMAddr(%q) = %q, want %q", tt.id, got, tt.wantAddr)
		}
	}
}

func TestBluetoothIncomingPort(t *testing.T) {
	p := DetectedPort{Name: "COM8", Bluetooth: true, BTIncoming: true}
	classifyBluetooth(&p)
	if p.IsRadio() {
		t.Errorf("incoming port classified as a radio: %+v", p)
	}
	if got, want := p.Label(), "Bluetooth incoming (COM8)"; got != want {
		t.Errorf("Label() = %q, want %q", got, want)
	}

	// The radio's outgoing port sorts above the incoming one.
	out := DetectedPort{Name: "COM9", Bluetooth: true, BTAddr: "A0:B1:C2:D3:E4:F5", BTName: "TH-D75"}
	classifyBluetooth(&out)
	ports := []DetectedPort{p, out}
	SortPorts(ports)
	if ports[0].Name != "COM9" {
		t.Errorf("best port = %s, want outgoing COM9", ports[0].Name)
	}
	if got, want := out.Label(), "Kenwood TH-D75 · Bluetooth (COM9)"; got != want {
		t.Errorf("Label() = %q, want %q", got, want)
	}
}
