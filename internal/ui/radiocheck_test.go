package ui

import (
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/data/binding"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"

	"github.com/S7R4nG3/refconnect/internal/config"
	"github.com/S7R4nG3/refconnect/internal/radio"
)

func newRadioCheckApp(t *testing.T) *App {
	t.Helper()
	test.NewTempApp(t)
	return &App{
		cfg:        config.Default(),
		logLines:   binding.NewStringList(),
		radioInUse: binding.NewBool(),
		radioCheck: binding.NewString(),
		linkActive: binding.NewBool(),
	}
}

// waitFor polls cond until it holds or a second passes.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestRadioCheckOnlyWhileDisconnected(t *testing.T) {
	a := newRadioCheckApp(t)
	btn := buildRadioCheckButton(a)
	if btn.Disabled() {
		t.Fatal("Radio Check disabled while disconnected")
	}
	a.linkActive.Set(true) //nolint:errcheck
	if !btn.Disabled() {
		t.Fatal("Radio Check enabled while connected")
	}
	test.Tap(btn)
	if state, _ := a.radioCheck.Get(); state != checkIdle {
		t.Fatalf("tap while connected started a check (state %q)", state)
	}
	a.linkActive.Set(false) //nolint:errcheck
	if btn.Disabled() {
		t.Fatal("Radio Check still disabled after disconnecting")
	}
}

func TestRadioCheckCancelClosesItsRadio(t *testing.T) {
	a := newRadioCheckApp(t)
	btn := buildRadioCheckButton(a)
	a.radio = radio.NewMockRadio()
	a.radioCheckSession.Store(true)
	a.radioCheckArmed.Store(true)
	a.radioCheck.Set(checkArmed) //nolint:errcheck
	if btn.Disabled() || btn.Importance != widget.HighImportance {
		t.Fatalf("armed button: disabled=%v importance=%v", btn.Disabled(), btn.Importance)
	}

	test.Tap(btn)
	waitFor(t, "Radio Check to end", func() bool {
		var state string
		fyne.DoAndWait(func() { state, _ = a.radioCheck.Get() })
		return state == checkIdle
	})
	if a.radio != nil || a.radioCheckSession.Load() || a.radioCheckArmed.Load() {
		t.Fatalf("after cancel: radio=%v session=%v armed=%v, want radio closed and disarmed",
			a.radio, a.radioCheckSession.Load(), a.radioCheckArmed.Load())
	}
}

func TestRadioCheckArmIsTakenOnce(t *testing.T) {
	a := newRadioCheckApp(t)
	a.radioCheckArmed.Store(true)
	if !a.takeRadioCheck() || a.takeRadioCheck() {
		t.Fatal("takeRadioCheck should report an armed check exactly once")
	}
}

func TestConnectWaitsForRadioCheck(t *testing.T) {
	test.NewTempApp(t)
	a := &App{cfg: config.Default(), logLines: binding.NewStringList(),
		linkActive: binding.NewBool(), radioCheck: binding.NewString()}
	panel := buildConnectPanel(a)
	var connectBtn *widget.Button
	for _, o := range test.LaidOutObjects(panel) {
		if b, ok := o.(*widget.Button); ok && b.Text == "Connect" {
			connectBtn = b
		}
	}
	if connectBtn == nil {
		t.Fatal("no Connect button")
	}
	for _, state := range []string{checkOpening, checkArmed, checkRecording, checkPlaying} {
		a.radioCheck.Set(state) //nolint:errcheck
		if !connectBtn.Disabled() {
			t.Fatalf("Connect enabled during Radio Check state %q", state)
		}
	}
	a.radioCheck.Set(checkIdle) //nolint:errcheck
	if connectBtn.Disabled() {
		t.Fatal("Connect still disabled after the Radio Check ended")
	}
}
