package ui

import (
	"log"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/data/binding"
	"fyne.io/fyne/v2/widget"

	"github.com/S7R4nG3/refconnect/internal/config"
	"github.com/S7R4nG3/refconnect/internal/debuglog"
)

// buildLogPanel puts the scrollable log (hidden by default) under body in a
// newLogSplit, and returns the split with a small toggle button intended for
// placement in the window footer. Clicking the button shows or hides the log,
// which has the debug logging switch above it.
func buildLogPanel(a *App, body fyne.CanvasObject) (split *container.Split, toggleBtn *widget.Button) {
	list := widget.NewListWithData(
		a.logLines,
		func() fyne.CanvasObject {
			return widget.NewLabel("")
		},
		func(di binding.DataItem, o fyne.CanvasObject) {
			s, _ := di.(binding.String).Get()
			o.(*widget.Label).SetText(s)
		},
	)

	// Auto-scroll to the newest entry when the list changes.
	a.logLines.AddListener(binding.NewDataListener(func() {
		lines, _ := a.logLines.Get()
		if n := len(lines); n > 0 {
			list.ScrollToBottom()
		}
	}))

	scroll := container.NewVScroll(list)
	scroll.SetMinSize(fyne.NewSize(0, 200))
	debugRow, _ := debugLogRow(a)
	logContent := container.NewBorder(debugRow, nil, nil, nil, scroll)
	logContent.Hide()

	split = newLogSplit(body, logContent)
	var g logGrowth
	btn := widget.NewButton("Logs", func() {
		if logContent.Visible() {
			logContent.Hide()
			split.Refresh() // re-lay out: the split skips hidden children
			g.collapse(a.win)
		} else {
			logContent.Show()
			split.Refresh()
			g.expand(a.win)
		}
	})

	return split, btn
}

// debugLogRow is the switch for verbose protocol logging (package debuglog),
// styled like the footer's Dark mode switch. The detail goes to the log file,
// not the activity log below it.
func debugLogRow(a *App) (fyne.CanvasObject, *toggleSwitch) {
	sw := newToggleSwitch(a.cfg.DebugLog, func(on bool) {
		debuglog.Set(on)
		a.cfg.DebugLog = on
		if err := config.Save(a.cfg); err != nil {
			log.Printf("config save: %v", err)
		}
	})
	hint := widget.NewLabel("detailed, to the log file")
	hint.Importance = widget.LowImportance
	return container.NewHBox(widget.NewLabel("Debug logging"), sw, hint), sw
}

// newLogSplit stacks body above the log with a draggable divider between
// them, so the log can be made taller (e.g. in a maximized window). The log
// opens at its minimum height; the divider stays where the user left it
// while the log is closed and reopened. While the log is hidden, body fills
// the split and no divider shows.
func newLogSplit(body, logContent fyne.CanvasObject) *container.Split {
	s := container.NewVSplit(body, logContent)
	s.Offset = 1 // as far down as the log's minimum height allows
	return s
}

// logGrowth grows the window to make room for the log, and shrinks it back
// when the log is closed. A window that already has room (e.g. maximized)
// is left alone: growing a maximized window past the screen pushed the
// footer, and the Logs button with it, off the bottom of the screen.
type logGrowth struct {
	grew  float32 // height added when the log opened; 0 if none
	setTo float32 // window height after growing, to spot a later user resize
}

// expand runs after the log is shown.
func (g *logGrowth) expand(win fyne.Window) {
	sz := win.Canvas().Size()
	need := win.Content().MinSize().Height
	g.grew = 0
	if sz.Height >= need {
		return
	}
	g.grew, g.setTo = need-sz.Height, need
	win.Resize(fyne.NewSize(sz.Width, need))
}

// collapse runs after the log is hidden. The window shrinks back only if it
// grew for the log and hasn't been resized since (by the user, or by
// maximizing it).
func (g *logGrowth) collapse(win fyne.Window) {
	grew := g.grew
	g.grew = 0
	sz := win.Canvas().Size()
	if grew == 0 || sz.Height-g.setTo > 1 || g.setTo-sz.Height > 1 {
		return
	}
	win.Resize(fyne.NewSize(sz.Width, sz.Height-grew))
}
