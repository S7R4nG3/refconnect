package radio

import (
	"runtime"
	"testing"
	"time"
)

func TestProbeKind(t *testing.T) {
	nonUSB := ProbeNone
	if runtime.GOOS == "windows" {
		nonUSB = ProbeUnknown // Windows drivers can hide a radio's USB IDs
	}
	tests := []struct {
		name string
		p    DetectedPort
		want ProbeKind
	}{
		{"IC-705 DV data", DetectedPort{IsUSB: true, VID: "0C26", PID: "0036", Protocol: ProtocolDVGateway, Role: RoleDVData}, ProbeKnown},
		{"IC-705 role unknown (Windows)", DetectedPort{IsUSB: true, VID: "0C26", PID: "0036", Protocol: ProtocolDVGateway}, ProbeKnown},
		{"IC-705 CI-V", DetectedPort{IsUSB: true, Protocol: ProtocolDVGateway, Role: RoleCIV}, ProbeNone},
		{"verified", DetectedPort{IsUSB: true, Protocol: ProtocolDVGateway, Verified: true}, ProbeNone},
		{"TH-D75 USB", DetectedPort{IsUSB: true, VID: "2166", PID: "9023", Protocol: ProtocolMMDVM}, ProbeNone},
		{"IC-9700 (labelled, not a gateway)", DetectedPort{IsUSB: true, VID: "10C4", PID: "EA60", Model: "Icom IC-9700"}, ProbeNone},
		{"unknown USB serial", DetectedPort{IsUSB: true, VID: "0403", PID: "6001"}, ProbeUnknown},
		{"Arduino", DetectedPort{IsUSB: true, VID: "2341", PID: "0043"}, ProbeNone},
		{"Bluetooth", DetectedPort{Bluetooth: true}, ProbeNone},
		{"Bluetooth by friendly name", DetectedPort{Name: "COM7", Product: "Standard Serial over Bluetooth link (COM7)"}, ProbeNone},
		{"non-USB, no details", DetectedPort{Name: "COM5", Product: "IC-705 Serial Port (COM5)"}, nonUSB},
	}
	for _, tt := range tests {
		if got := tt.p.ProbeKind(); got != tt.want {
			t.Errorf("%s: ProbeKind() = %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestMarkVerifiedIdentifiesUnknownPort(t *testing.T) {
	p := DetectedPort{Name: "COM5"}
	p.MarkVerified()
	if !p.IsRadio() || p.Protocol != ProtocolDVGateway || p.Role != RoleDVData {
		t.Fatalf("verified unknown port = %+v, want a DV Gateway DV data port", p)
	}
	if got, want := p.Label(), "✓ Icom radio · DV data (COM5)"; got != want {
		t.Errorf("Label() = %q, want %q", got, want)
	}

	// A recognised radio keeps its model; Windows (no interface number)
	// learns the role from the probe.
	k := DetectedPort{Name: "COM6", Model: "Icom IC-705", Protocol: ProtocolDVGateway}
	k.MarkVerified()
	if k.Model != "Icom IC-705" || k.Role != RoleDVData {
		t.Errorf("verified IC-705 = %+v", k)
	}
}

func TestPortLocksAreIndependent(t *testing.T) {
	a := portLock("/dev/test-a")
	a.Lock()
	done := make(chan struct{})
	go func() {
		waitForProbe("/dev/test-b") // a different port: must not block
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("waitForProbe blocked on another port's probe")
	}

	waited := make(chan struct{})
	go func() {
		waitForProbe("/dev/test-a")
		close(waited)
	}()
	select {
	case <-waited:
		t.Fatal("waitForProbe didn't wait for the same port's probe")
	case <-time.After(50 * time.Millisecond):
	}
	a.Unlock()
	select {
	case <-waited:
	case <-time.After(time.Second):
		t.Fatal("waitForProbe didn't return after the probe released the port")
	}
}
