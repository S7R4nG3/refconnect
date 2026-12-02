package ui

import (
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"

	"github.com/S7R4nG3/refconnect/internal/config"
	"github.com/S7R4nG3/refconnect/internal/radio"
)

func TestRunProbesParallel(t *testing.T) {
	names := []string{"A", "B", "C", "D"}
	timeouts := []time.Duration{time.Second, time.Second, time.Second, time.Second}
	var running, peak atomic.Int32
	probe := func(name string, _ time.Duration) (bool, error) {
		n := running.Add(1)
		for {
			p := peak.Load()
			if n <= p || peak.CompareAndSwap(p, n) {
				break
			}
		}
		time.Sleep(150 * time.Millisecond)
		running.Add(-1)
		switch name {
		case "B":
			return true, nil
		case "C":
			return false, errors.New("boom")
		}
		return false, nil
	}

	start := time.Now()
	res := runProbes(names, timeouts, 2, probe, func() bool { return false })
	took := time.Since(start)

	if peak.Load() != 2 {
		t.Errorf("peak concurrency = %d, want 2", peak.Load())
	}
	// Two waves of 150 ms, not four in a row.
	if took > 450*time.Millisecond {
		t.Errorf("4 probes with 2 in parallel took %s, want ~300ms", took)
	}
	if res[0].ok || !res[1].ok || res[2].err == nil || res[3].ok {
		t.Errorf("results out of order: %+v", res)
	}
	for i, r := range res {
		if r.elapsed < 150*time.Millisecond {
			t.Errorf("result %d elapsed = %s, want >= 150ms", i, r.elapsed)
		}
	}
}

func TestRunProbesSkip(t *testing.T) {
	var calls atomic.Int32
	probe := func(string, time.Duration) (bool, error) { calls.Add(1); return true, nil }
	res := runProbes([]string{"A", "B"}, []time.Duration{0, 0}, 4, probe, func() bool { return true })
	if calls.Load() != 0 || !res[0].skipped || !res[1].skipped {
		t.Errorf("probes ran while the radio was opening: calls=%d res=%+v", calls.Load(), res)
	}
}

// A radio that is open but not answering polls gets a warning with the
// model's setup steps, in place of the usual "disconnect to change" note.
func TestHintWhenOpenRadioIsSilent(t *testing.T) {
	test.NewTempApp(t)
	const port = "/dev/cu.usbmodem12403"
	a := &App{cfg: config.Default()}
	a.cfg.Radio.Port = port
	s := &portScanner{a: a, hint: widget.NewLabel(""), protoSelect: widget.NewSelect(nil, nil)}
	s.protoRow = container.NewVBox(s.protoSelect)
	s.ports = []radio.DetectedPort{{Name: port, IsUSB: true, Model: "Icom IC-705",
		Protocol: radio.ProtocolDVGateway, Role: radio.RoleDVData}}

	s.locked = true
	s.updateHint()
	if s.hint.Text != "Disconnect from the reflector to change radios." || s.hint.Importance != widget.LowImportance {
		t.Errorf("answering radio: hint %q (importance %v)", s.hint.Text, s.hint.Importance)
	}

	s.silent = port
	s.updateHint()
	if !strings.HasPrefix(s.hint.Text, "Icom IC-705 isn't answering. Set MENU › 2 › DV GW") ||
		s.hint.Importance != widget.WarningImportance {
		t.Errorf("silent radio: hint %q (importance %v)", s.hint.Text, s.hint.Importance)
	}

	// After disconnecting, the failed session reads like a failed probe.
	s.locked, s.silent = false, ""
	s.failed = map[string]bool{port: true}
	s.updateHint()
	if !strings.Contains(s.hint.Text, "found but not answering") || s.hint.Importance != widget.WarningImportance {
		t.Errorf("after disconnect: hint %q (importance %v)", s.hint.Text, s.hint.Importance)
	}

	s.failed = nil
	s.ports[0].Verified = true
	s.updateHint()
	if s.hint.Importance != widget.LowImportance {
		t.Errorf("verified radio: importance %v, want low", s.hint.Importance)
	}

	// A port the user picked by hand gets generic advice.
	if got := s.notAnswering("/dev/cu.usbserial-A10"); !strings.Contains(got, "usbserial-A10") ||
		!strings.Contains(got, "DV Gateway Terminal mode") {
		t.Errorf("unidentified port: %q", got)
	}
}
