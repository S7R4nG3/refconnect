package ui

import (
	"strings"
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/data/binding"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/S7R4nG3/refconnect/internal/linkstats"
)

func TestLinkStatsText(t *testing.T) {
	for _, tc := range []struct {
		s    linkstats.Snapshot
		want string
	}{
		{
			linkstats.Snapshot{Loss: 0.004, Expected: 1000, Jitter: 8200 * time.Microsecond, Silence: 900 * time.Millisecond},
			"loss 0.4% · jitter 8 ms · last packet 0.9 s ago",
		},
		{
			// Idle: no voice, so no jitter; too few keepalives for a rate.
			linkstats.Snapshot{Expected: 12, Silence: 3200 * time.Millisecond},
			"loss — · last packet 3.2 s ago",
		},
	} {
		if got := linkStatsText(tc.s); got != tc.want {
			t.Errorf("got %q, want %q", got, tc.want)
		}
	}
}

// The indicator is hidden without a link, and shows the quality's colour
// and numbers with one.
func TestStatusPanelLinkHealth(t *testing.T) {
	test.NewTempApp(t)
	a := &App{linkState: binding.NewString(), rxActive: binding.NewBool(), txActive: binding.NewBool()}
	panel := buildStatusPanel(a)
	test.NewTempWindow(t, panel)

	var h *linkHealth
	for _, o := range test.LaidOutObjects(panel) {
		if w, ok := o.(*linkHealth); ok {
			h = w
		}
	}
	if h == nil {
		t.Fatal("no link health indicator in the status panel")
	}
	if h.Visible() {
		t.Fatal("indicator visible before any link")
	}

	a.refreshLinkStats() // no reflector
	if h.Visible() {
		t.Fatal("indicator visible with no reflector")
	}

	th := fyne.CurrentApp().Settings().Theme()
	v := fyne.CurrentApp().Settings().ThemeVariant()
	for _, tc := range []struct {
		q    linkstats.Quality
		want fyne.ThemeColorName
	}{
		{linkstats.Good, theme.ColorNameSuccess},
		{linkstats.Fair, colorNameFair},
		{linkstats.Poor, theme.ColorNameWarning},
		{linkstats.Bad, theme.ColorNameError},
	} {
		a.onLinkStats(linkstats.Snapshot{Quality: tc.q, Loss: 0.05, Expected: 100, Silence: time.Second})
		if !h.Visible() {
			t.Fatalf("%v: indicator hidden", tc.q)
		}
		if h.dot.FillColor != statusColor(th, tc.want, v) {
			t.Errorf("%v: dot %v, want %s", tc.q, h.dot.FillColor, tc.want)
		}
		if txt := h.text.String(); !strings.HasPrefix(txt, tc.q.String()) || !strings.Contains(txt, "loss 5.0%") {
			t.Errorf("%v: text %q", tc.q, txt)
		}
	}

	// Showing it pushes Last Heard down rather than overlapping it.
	d := fyne.CurrentApp().Driver()
	below := d.AbsolutePositionForObject(h).Y + h.Size().Height
	for _, o := range test.LaidOutObjects(panel) {
		switch w := o.(type) {
		case *widget.Label:
			if w.Text == "Last Heard" && d.AbsolutePositionForObject(w).Y < below {
				t.Errorf("Last Heard label at y=%v overlaps the indicator ending at %v", d.AbsolutePositionForObject(w).Y, below)
			}
		case *heardTable:
			if d.AbsolutePositionForObject(w).Y < below {
				t.Errorf("Last Heard table at y=%v overlaps the indicator ending at %v", d.AbsolutePositionForObject(w).Y, below)
			}
		}
	}

	a.onLinkStats(linkstats.Snapshot{})
	if h.Visible() {
		t.Fatal("indicator still visible after the link went away")
	}
}

// Hovering the indicator floats the loss graph, updated while hovered.
func TestLinkHealthHoverGraph(t *testing.T) {
	test.NewTempApp(t)
	defer func(d time.Duration) { tipDelay = d }(tipDelay)
	tipDelay = 0

	a := &App{linkState: binding.NewString(), rxActive: binding.NewBool(), txActive: binding.NewBool()}
	a.overlay = newFloatLayer()
	w := test.NewTempWindow(t, a.overlay.wrap(buildStatusPanel(a)))
	w.Resize(fyne.NewSize(560, 400))

	var hist [linkstats.HistoryBins]linkstats.Sample
	hist[10] = linkstats.Sample{Expected: 500, Lost: 25} // 5%: Poor
	hist[29] = linkstats.Sample{Expected: 500}           // clean
	hist[20] = linkstats.Sample{Expected: 2, Lost: 1}    // too few packets: faded
	a.onLinkStats(linkstats.Snapshot{Quality: linkstats.Good, Expected: 100, Silence: time.Second, History: hist})

	var h *linkHealth
	for _, o := range test.LaidOutObjects(w.Content()) {
		if x, ok := o.(*linkHealth); ok {
			h = x
		}
	}
	if h == nil {
		t.Fatal("no indicator")
	}
	g := h.graph
	if g.card.Visible() {
		t.Fatal("graph visible before hovering")
	}

	h.MouseIn(&desktop.MouseEvent{})
	if !g.card.Visible() {
		t.Fatal("graph not shown on hover")
	}
	d := fyne.CurrentApp().Driver()
	if d.AbsolutePositionForObject(g.card).Y < d.AbsolutePositionForObject(h).Y+h.Size().Height {
		t.Error("graph covers the indicator instead of sitting below it")
	}
	th, v := fyne.CurrentApp().Settings().Theme(), fyne.CurrentApp().Settings().ThemeVariant()
	if b := g.bars[10]; !b.Visible() || b.FillColor != statusColor(th, theme.ColorNameWarning, v) {
		t.Errorf("5%% bar: visible %v colour %v, want orange", b.Visible(), b.FillColor)
	}
	if g.bars[10].Size().Height <= g.bars[29].Size().Height || g.bars[29].Size().Height <= 0 {
		t.Errorf("bar heights: 5%% %v, clean %v", g.bars[10].Size().Height, g.bars[29].Size().Height)
	}
	if b := g.bars[20]; b.FillColor != faded(statusColor(th, theme.ColorNameError, v)) {
		t.Errorf("few-packet bar colour %v, want faded red", b.FillColor)
	}
	if g.bars[0].Visible() {
		t.Error("bar shown for a bin with no data")
	}

	// Updates while hovered.
	hist[0] = linkstats.Sample{Expected: 100, Lost: 2}
	a.onLinkStats(linkstats.Snapshot{Quality: linkstats.Fair, Expected: 100, Silence: time.Second, History: hist})
	if !g.bars[0].Visible() {
		t.Error("graph not updated while hovered")
	}

	h.MouseOut()
	if g.card.Visible() {
		t.Fatal("graph still shown after the pointer left")
	}

	// Losing the link while hovered hides it too.
	h.MouseIn(&desktop.MouseEvent{})
	a.onLinkStats(linkstats.Snapshot{})
	if g.card.Visible() {
		t.Fatal("graph still shown after the link went away")
	}
}
