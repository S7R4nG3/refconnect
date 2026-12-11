package ui

import (
	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/data/binding"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/S7R4nG3/refconnect/internal/router"
)

// Radio Check is only offered while disconnected: it opens the radio itself
// (the radio is otherwise open only from Connect to Disconnect), arms a
// check, and closes the radio once the check is over or cancelled. Connect
// is disabled while a check runs.

// Radio Check states shown by the button (App.radioCheck).
const (
	checkIdle      = ""
	checkOpening   = "opening"
	checkArmed     = "armed"
	checkRecording = "recording"
	checkPlaying   = "playing"
)

// checkStates maps the router's Radio Check events to button states.
var checkStates = map[router.CheckState]string{
	router.CheckRecording: checkRecording,
	router.CheckPlaying:   checkPlaying,
	router.CheckDone:      checkIdle,
}

// setRadioCheck updates the Radio Check button state (safe from any goroutine).
func (a *App) setRadioCheck(state string) {
	fyne.Do(func() { a.radioCheck.Set(state) }) //nolint:errcheck
}

// takeRadioCheck is the router's Config.RadioCheck: it reports whether a
// Radio Check is armed, and disarms it.
func (a *App) takeRadioCheck() bool {
	return a.radioCheckArmed.CompareAndSwap(true, false)
}

// onRadioCheckEvent handles a router Radio Check event; called off the UI
// thread. A finished check closes the radio it opened.
func (a *App) onRadioCheckEvent(evt router.Event) {
	if evt.Note != "" {
		a.appendLog(evt.Note)
	}
	if evt.Check == router.CheckDone {
		go a.endRadioCheck("")
		return
	}
	a.setRadioCheck(checkStates[evt.Check])
}

// startRadioCheck opens the selected radio and arms a Radio Check.
func (a *App) startRadioCheck() {
	if linked, _ := a.linkActive.Get(); linked {
		return
	}
	port := a.cfg.Radio.Port
	if port == "" || port == "(no ports found)" {
		a.appendLog("Radio Check: no serial port selected.")
		return
	}
	a.radioCheck.Set(checkOpening) //nolint:errcheck
	go func() {
		a.openRadio(port)
		if a.radio == nil || !a.radio.IsOpen() {
			a.setRadioCheck(checkIdle) // openRadio logged why
			return
		}
		a.radioCheckSession.Store(true)
		a.radioCheckArmed.Store(true)
		a.setRadioCheck(checkArmed)
		a.appendLog("Radio Check armed: key up and talk. Your transmission plays back on your radio as soon as you unkey.")
	}()
}

// endRadioCheck disarms Radio Check and closes the radio it opened, logging
// msg if set. Safe to call when no check is running.
func (a *App) endRadioCheck(msg string) {
	a.radioCheckArmed.Store(false)
	if a.radioCheckSession.CompareAndSwap(true, false) {
		a.closeRadio()
	}
	a.setRadioCheck(checkIdle)
	if msg != "" {
		a.appendLog(msg)
	}
}

// toggleRadioCheck starts a Radio Check, or cancels the one running.
func (a *App) toggleRadioCheck() {
	switch state, _ := a.radioCheck.Get(); state {
	case checkIdle:
		a.startRadioCheck()
	case checkOpening:
		// wait for the radio to open
	default:
		go a.endRadioCheck("Radio Check cancelled.")
	}
}

// buildRadioCheckButton returns the compact Radio Check button. It is
// usable only while no reflector or repeater link is up, and shows the
// check's progress while it runs, with a cancel icon: tapping it then
// cancels the check.
func buildRadioCheckButton(a *App) *widget.Button {
	btn := widget.NewButtonWithIcon("Radio Check", theme.MediaReplayIcon(), a.toggleRadioCheck)
	update := func() {
		state, _ := a.radioCheck.Get()
		linked, _ := a.linkActive.Get()
		btn.Importance = widget.MediumImportance
		btn.Icon = theme.CancelIcon()
		switch state {
		case checkOpening:
			btn.SetText("Opening…")
			btn.Icon = theme.MediaReplayIcon()
		case checkArmed:
			btn.SetText("Key up now")
			btn.Importance = widget.HighImportance
		case checkRecording:
			btn.SetText("Recording…")
		case checkPlaying:
			btn.SetText("Playing back…")
		default:
			btn.SetText("Radio Check")
			btn.Icon = theme.MediaReplayIcon()
		}
		if linked || state == checkOpening {
			btn.Disable()
		} else {
			btn.Enable()
		}
		btn.Refresh()
	}
	a.radioCheck.AddListener(binding.NewDataListener(update))
	a.linkActive.AddListener(binding.NewDataListener(update))
	return btn
}
