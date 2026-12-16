package ui

import (
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/data/binding"
	"fyne.io/fyne/v2/test"

	"github.com/S7R4nG3/refconnect/internal/config"
	"github.com/S7R4nG3/refconnect/internal/debuglog"
)

// logWindow builds a window holding a fixed-height body above the log
// panel, the way the main window stacks them.
func logWindow(t *testing.T) (*App, fyne.Window, func()) {
	t.Helper()
	test.NewTempApp(t)
	a := &App{logLines: binding.NewStringList(), cfg: config.Default()}
	body := canvas.NewRectangle(nil)
	body.SetMinSize(fyne.NewSize(400, 300))
	split, btn := buildLogPanel(a, body)
	a.win = test.NewTempWindow(t, container.NewBorder(nil, btn, nil, nil, split))
	return a, a.win, func() { test.Tap(btn) }
}

// In a large window the log opens at its minimum height, and dragging the
// divider makes it taller; closing it gives the body the whole window again.
func TestLogsResizable(t *testing.T) {
	test.NewTempApp(t)
	a := &App{logLines: binding.NewStringList(), cfg: config.Default()}
	body := canvas.NewRectangle(nil)
	body.SetMinSize(fyne.NewSize(400, 300))
	split, btn := buildLogPanel(a, body)
	logContent := split.Trailing
	a.win = test.NewTempWindow(t, container.NewBorder(nil, btn, nil, nil, split))
	a.win.Resize(fyne.NewSize(1400, 1000))

	test.Tap(btn)
	if h, min := logContent.Size().Height, logContent.MinSize().Height; h < min-5 || h > min+5 {
		t.Fatalf("log opened %v tall, want its %v minimum", h, min)
	}
	split.SetOffset(0.4) // drag the divider up
	if h := logContent.Size().Height; h < 500 {
		t.Fatalf("log %v tall after dragging the divider up, want over 500", h)
	}
	test.Tap(btn)
	if bh, sh := body.Size().Height, split.Size().Height; bh != sh {
		t.Fatalf("closed log: body %v tall in a %v split, want all of it", bh, sh)
	}
	test.Tap(btn)
	if h := logContent.Size().Height; h < 500 {
		t.Fatalf("reopened log %v tall, want the dragged height kept", h)
	}
}

// At its minimum height the window grows for the log and shrinks back.
func TestLogsGrowAndShrinkSmallWindow(t *testing.T) {
	_, w, toggle := logWindow(t)
	w.Resize(w.Content().MinSize())
	start := w.Canvas().Size().Height

	toggle()
	if h := w.Canvas().Size().Height; h < w.Content().MinSize().Height || h <= start {
		t.Fatalf("height with log = %v, want room for the log (min %v)", h, w.Content().MinSize().Height)
	}
	toggle()
	if h := w.Canvas().Size().Height; h != start {
		t.Fatalf("height after closing the log = %v, want %v", h, start)
	}
}

// A window with room to spare (e.g. maximized) keeps its size, so the
// footer and its Logs button stay on screen.
func TestLogsLeaveLargeWindowAlone(t *testing.T) {
	_, w, toggle := logWindow(t)
	w.Resize(fyne.NewSize(1400, 1000))
	for i := 0; i < 2; i++ {
		toggle()
		if h := w.Canvas().Size().Height; h != 1000 {
			t.Fatalf("toggle %d: height = %v, want 1000 unchanged", i+1, h)
		}
	}
}

// A window resized (or maximized) after the log opened isn't shrunk when it
// closes.
func TestLogsKeepUserResize(t *testing.T) {
	_, w, toggle := logWindow(t)
	w.Resize(w.Content().MinSize())
	toggle()
	w.Resize(fyne.NewSize(1400, 1000))
	toggle()
	if h := w.Canvas().Size().Height; h != 1000 {
		t.Fatalf("height after closing the log = %v, want the user's 1000", h)
	}
}

// The debug logging switch turns verbose logging on and saves the choice.
func TestDebugLogSwitch(t *testing.T) {
	test.NewTempApp(t)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir()) // config.Save writes here, not the real config
	t.Cleanup(func() { debuglog.Set(false) })
	a := &App{cfg: config.Default()}
	_, sw := debugLogRow(a)
	if sw.checked {
		t.Fatal("checked by default")
	}
	test.Tap(sw)
	if !debuglog.Enabled() || !a.cfg.DebugLog {
		t.Fatalf("after tap: debuglog %v, cfg %v; want both on", debuglog.Enabled(), a.cfg.DebugLog)
	}
	saved, err := config.Load()
	if err != nil || !saved.DebugLog {
		t.Fatalf("saved config DebugLog = %v (err %v), want true", saved != nil && saved.DebugLog, err)
	}
	if _, sw := debugLogRow(&App{cfg: saved}); !sw.checked {
		t.Fatal("a saved true doesn't start checked")
	}
}
