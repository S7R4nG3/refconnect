package ui

import (
	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/data/binding"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/S7R4nG3/refconnect/internal/session"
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

// checkStates maps the session's Radio Check states to button states.
var checkStates = map[session.CheckState]string{
	session.CheckArmed:     checkArmed,
	session.CheckRecording: checkRecording,
	session.CheckPlaying:   checkPlaying,
}

// setRadioCheck updates the Radio Check button state (safe from any goroutine).
func (a *App) setRadioCheck(state string) {
	fyne.Do(func() { a.radioCheck.Set(state) }) //nolint:errcheck
}

// onRadioCheck shows the session's Radio Check progress; called off the UI
// thread. A check that has ended (finished, failed or cancelled) closes the
// radio it opened.
func (a *App) onRadioCheck(state session.CheckState) {
	if state == session.CheckIdle {
		if a.radioCheckSession.Load() {
			go a.endRadioCheck("")
		}
		return
	}
	a.setRadioCheck(checkStates[state])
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
		if !a.openRadio(port) {
			a.setRadioCheck(checkIdle) // openRadio logged why
			return
		}
		a.radioCheckSession.Store(true)
		// The session logs the instructions and reports CheckArmed.
		if err := a.sess.ArmRadioCheck(); err != nil {
			a.endRadioCheck("Radio Check: " + err.Error())
		}
	}()
}

// endRadioCheck disarms Radio Check and closes the radio it opened, logging
// msg if set. Safe to call when no check is running.
func (a *App) endRadioCheck(msg string) {
	if a.radioCheckSession.CompareAndSwap(true, false) {
		a.sess.CancelRadioCheck()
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
