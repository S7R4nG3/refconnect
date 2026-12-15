package ui

import (
	"image/color"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"

	"github.com/S7R4nG3/refconnect/internal/linkstats"
)

// floatLayer floats a card over the whole window, like tipLayer does
// tooltips: it sits on top of the content in a Stack and holds only canvas
// objects, so it never takes pointer events from the widgets below (a PopUp
// would, and the hovered widget would lose the pointer).
type floatLayer struct {
	box  *fyne.Container // no layout: the card is placed by hand
	card fyne.CanvasObject
	gen  int // bumped on every show/hide so a stale delayed show is dropped
}

func newFloatLayer() *floatLayer {
	return &floatLayer{box: container.NewWithoutLayout()}
}

// wrap returns content with the layer stacked on top.
func (l *floatLayer) wrap(content fyne.CanvasObject) fyne.CanvasObject {
	return container.NewStack(content, l.box)
}

// show floats card under anchor (above it if there's no room below),
// left-aligned with it, after tipDelay.
func (l *floatLayer) show(anchor, card fyne.CanvasObject) {
	l.gen++
	gen := l.gen
	place := func() {
		if gen != l.gen {
			return
		}
		if l.card != card {
			l.box.Objects = []fyne.CanvasObject{card}
			l.card = card
		}
		d := fyne.CurrentApp().Driver()
		pos := d.AbsolutePositionForObject(anchor).Subtract(d.AbsolutePositionForObject(l.box))
		size := card.MinSize()
		bounds := l.box.Size()

		x := min(pos.X, bounds.Width-size.Width)
		y := pos.Y + anchor.Size().Height + theme.Padding()
		if y+size.Height > bounds.Height {
			y = pos.Y - size.Height - theme.Padding()
		}
		card.Resize(size)
		card.Move(fyne.NewPos(max(x, 0), max(y, 0)))
		card.Show()
		l.box.Refresh()
	}
	if tipDelay <= 0 {
		place()
		return
	}
	time.AfterFunc(tipDelay, func() { fyne.Do(place) })
}

func (l *floatLayer) hide() {
	l.gen++
	if l.card != nil {
		l.card.Hide()
	}
}

// Loss graph geometry, in Fyne units.
const (
	graphBarWidth   = 6
	graphBarGap     = 2
	graphPlotHeight = 64
	graphScale      = 0.10 // loss at the top of the plot; higher is clipped
)

// graphLines are the loss rates marked across the plot: the Poor and Bad
// thresholds (the top of the scale).
var graphLines = [...]struct {
	loss  float64
	label string
}{{0.03, "3%"}, {0.10, "10%"}}

// lossGraph is the hover card under the link quality indicator: a bar per
// linkstats.HistoryBin of the last 5 minutes' packet loss, in the quality
// colours on a fixed 0–10% scale. Bars from fewer than linkstats.MinSample
// packets (an idle link's keepalives) are faded: one lost keepalive among a
// handful is a big percentage of very little.
type lossGraph struct {
	card   *fyne.Container
	bg     *canvas.Rectangle
	title  *canvas.Text
	bars   [linkstats.HistoryBins]*canvas.Rectangle
	lines  [len(graphLines)]*canvas.Line
	labels [len(graphLines)]*canvas.Text
	from   *canvas.Text
	now    *canvas.Text
	labelW float32
	headW  float32 // room above the plot for the top line's label
}

func newLossGraph() *lossGraph {
	g := &lossGraph{
		bg:    canvas.NewRectangle(nil),
		title: canvas.NewText("Packet loss · last 5 minutes", nil),
		from:  canvas.NewText("5 min ago", nil),
		now:   canvas.NewText("now", nil),
	}
	g.title.TextStyle.Bold = true
	plot := container.NewWithoutLayout()
	for i, gl := range graphLines {
		g.lines[i] = canvas.NewLine(nil)
		g.labels[i] = canvas.NewText(gl.label, nil)
		g.labels[i].Alignment = fyne.TextAlignTrailing
		plot.Add(g.lines[i])
		plot.Add(g.labels[i])
	}
	for i := range g.bars {
		g.bars[i] = canvas.NewRectangle(nil)
		plot.Add(g.bars[i])
	}
	label := fyne.MeasureText("10%", theme.CaptionTextSize(), fyne.TextStyle{})
	g.labelW = label.Width + theme.Padding()
	g.headW = label.Height / 2
	barsW := float32(linkstats.HistoryBins*(graphBarWidth+graphBarGap) - graphBarGap)
	sized := container.New(layout.NewGridWrapLayout(fyne.NewSize(g.labelW+barsW, g.headW+graphPlotHeight)), plot)
	g.now.Alignment = fyne.TextAlignTrailing
	axis := container.NewBorder(nil, nil,
		container.New(layout.NewCustomPaddedLayout(0, 0, g.labelW, 0), g.from), g.now)
	body := container.NewVBox(g.title, sized, axis)
	g.card = container.NewStack(g.bg, container.NewPadded(body))
	g.card.Hide()
	return g
}

// set draws history; call on the UI thread.
func (g *lossGraph) set(history [linkstats.HistoryBins]linkstats.Sample) {
	v := fyne.CurrentApp().Settings().ThemeVariant()
	th := fyne.CurrentApp().Settings().Theme()
	faint := th.Color(theme.ColorNamePlaceHolder, v)
	small := theme.CaptionTextSize()

	g.bg.FillColor = th.Color(theme.ColorNameOverlayBackground, v)
	g.bg.StrokeColor = th.Color(theme.ColorNameInputBorder, v)
	g.bg.StrokeWidth = 1
	g.bg.CornerRadius = theme.InputRadiusSize()
	g.title.Color = th.Color(theme.ColorNameForeground, v)
	g.title.TextSize = small
	for _, t := range []*canvas.Text{g.from, g.now} {
		t.Color, t.TextSize = faint, small
	}

	y := func(loss float64) float32 {
		return g.headW + graphPlotHeight*(1-float32(min(loss/graphScale, 1)))
	}
	bottom := g.headW + graphPlotHeight
	right := g.labelW + float32(linkstats.HistoryBins*(graphBarWidth+graphBarGap)-graphBarGap)
	for i, gl := range graphLines {
		l, t := g.lines[i], g.labels[i]
		l.StrokeColor, l.StrokeWidth = th.Color(theme.ColorNameSeparator, v), 1
		l.Position1 = fyne.NewPos(g.labelW, y(gl.loss))
		l.Position2 = fyne.NewPos(right, y(gl.loss))
		t.Color, t.TextSize = faint, small
		h := t.MinSize().Height
		t.Resize(fyne.NewSize(g.labelW-theme.Padding(), h))
		t.Move(fyne.NewPos(0, y(gl.loss)-h/2))
	}
	for i, s := range history {
		b := g.bars[i]
		if s.Expected == 0 {
			b.Hide() // no data: before the link, or nothing received
			continue
		}
		loss := s.Loss()
		c := statusColor(th, qualityColor(linkstats.LossQuality(loss)), v)
		if s.Expected < linkstats.MinSample {
			c = faded(c)
		}
		top := min(y(loss), bottom-2) // a sliver for no loss
		b.FillColor = c
		b.Move(fyne.NewPos(g.labelW+float32(i*(graphBarWidth+graphBarGap)), top))
		b.Resize(fyne.NewSize(graphBarWidth, bottom-top))
		b.Show()
	}
	g.card.Refresh()
}

// faded is c at 40% opacity.
func faded(c color.Color) color.Color {
	n := color.NRGBAModel.Convert(c).(color.NRGBA)
	n.A = uint8(uint16(n.A) * 2 / 5)
	return n
}
