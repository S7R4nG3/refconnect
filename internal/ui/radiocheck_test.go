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
	"github.com/S7R4nG3/refconnect/internal/session"
)

func newRadioCheckApp(t *testing.T) *App {
	t.Helper()
	test.NewTempApp(t)
	a := &App{
		cfg:        config.Default(),
		logLines:   binding.NewStringList(),
		radioInUse: binding.NewBool(),
		radioCheck: binding.NewString(),
		linkActive: binding.NewBool(),
		linkState:  binding.NewString(),
		rxActive:   binding.NewBool(),
		txActive:   binding.NewBool(),
	}
	a.sess = session.New(appListener{a}, session.Options{})
	return a
}

// checkState reads the Radio Check button state on the UI thread.
func checkState(a *App) string {
	var state string
	fyne.DoAndWait(func() { state, _ = a.radioCheck.Get() })
	return state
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
	r := radio.NewMockRadio()
	if err := r.Open(radio.Config{}); err != nil {
		t.Fatal(err)
	}
	if err := a.sess.AttachRadio(r, "mock"); err != nil {
		t.Fatal(err)
	}
	a.radioCheckSession.Store(true)
	if err := a.sess.ArmRadioCheck(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the check to arm", func() bool { return checkState(a) == checkArmed })
	if btn.Disabled() || btn.Importance != widget.HighImportance {
		t.Fatalf("armed button: disabled=%v importance=%v", btn.Disabled(), btn.Importance)
	}

	test.Tap(btn)
	waitFor(t, "Radio Check to end", func() bool { return checkState(a) == checkIdle })
	if a.sess.RadioOpen() || a.radioCheckSession.Load() || r.IsOpen() {
		t.Fatalf("after cancel: session radio open=%v, check session=%v, mock open=%v; want all false",
			a.sess.RadioOpen(), a.radioCheckSession.Load(), r.IsOpen())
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
