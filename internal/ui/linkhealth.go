package ui

import (
	"fmt"
	"image/color"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/S7R4nG3/refconnect/internal/linkstats"
	"github.com/S7R4nG3/refconnect/internal/protocol"
)

// colorNameFair is the yellow of a Fair link. The theme has green (success),
// orange (warning) and red (error), but no yellow.
const colorNameFair fyne.ThemeColorName = "refconnectFair"

var fairYellow = color.NRGBA{R: 0xf2, G: 0xc0, B: 0x1e, A: 0xff}

// qualityColor is the dot colour for q: green, yellow, orange or red.
func qualityColor(q linkstats.Quality) fyne.ThemeColorName {
	switch q {
	case linkstats.Good:
		return theme.ColorNameSuccess
	case linkstats.Fair:
		return colorNameFair
	case linkstats.Poor:
		return theme.ColorNameWarning
	default:
		return theme.ColorNameError
	}
}

// linkStatsText is the numbers shown beside the quality, e.g.
// "loss 0.4% · jitter 8 ms · last packet 0.9 s ago".
func linkStatsText(s linkstats.Snapshot) string {
	loss := "loss —" // too few packets yet for a meaningful rate
	if s.Expected >= linkstats.MinSample {
		loss = fmt.Sprintf("loss %.1f%%", s.Loss*100)
	}
	parts := []string{loss}
	if s.Jitter > 0 {
		parts = append(parts, fmt.Sprintf("jitter %d ms", s.Jitter.Round(time.Millisecond).Milliseconds()))
	}
	parts = append(parts, fmt.Sprintf("last packet %.1f s ago", s.Silence.Seconds()))
	return strings.Join(parts, " · ")
}

// linkHealth is the link quality indicator under the link status: a dot in
// the quality's colour, the quality, and the numbers behind it. It hides
// itself while there's no link to measure. Hovering it floats a graph of
// the last 5 minutes' loss on layer (none if nil).
type linkHealth struct {
	widget.BaseWidget
	snap     linkstats.Snapshot
	dot      *canvas.Circle
	text     *widget.RichText
	content  fyne.CanvasObject
	layer    *floatLayer
	graph    *lossGraph
	hovering bool
}

var _ desktop.Hoverable = (*linkHealth)(nil)

func newLinkHealth(layer *floatLayer) *linkHealth {
	h := &linkHealth{dot: canvas.NewCircle(color.Transparent), text: widget.NewRichText(), layer: layer, graph: newLossGraph()}
	h.text.Wrapping = fyne.TextWrapWord
	size := theme.TextSize() * 0.75
	dot := container.NewCenter(container.New(layout.NewGridWrapLayout(fyne.NewSize(size, size)), h.dot))
	// Line the dot up with the link text above it.
	inset := container.New(layout.NewCustomPaddedLayout(0, 0, theme.InnerPadding(), 0), dot)
	h.content = container.NewBorder(nil, nil, inset, nil, h.text)
	h.ExtendBaseWidget(h)
	h.Hide()
	return h
}

// set shows s; call on the UI thread.
func (h *linkHealth) set(s linkstats.Snapshot) {
	h.snap = s
	if s.Quality == linkstats.Unknown {
		h.hovering = false // hidden widgets get no MouseOut
		if h.layer != nil {
			h.layer.hide()
		}
		h.Hide()
		return
	}
	h.Show()
	h.Refresh()
	if h.hovering {
		h.graph.set(s.History)
	}
}

func (h *linkHealth) MouseIn(*desktop.MouseEvent) {
	if h.layer == nil {
		return
	}
	h.hovering = true
	h.graph.set(h.snap.History)
	h.layer.show(h, h.graph.card)
}

func (h *linkHealth) MouseMoved(*desktop.MouseEvent) {}

func (h *linkHealth) MouseOut() {
	h.hovering = false
	if h.layer != nil {
		h.layer.hide()
	}
}

func (h *linkHealth) CreateRenderer() fyne.WidgetRenderer {
	return &linkHealthRenderer{h: h}
}

type linkHealthRenderer struct{ h *linkHealth }

func (r *linkHealthRenderer) Layout(size fyne.Size) { r.h.content.Resize(size) }
func (r *linkHealthRenderer) MinSize() fyne.Size    { return r.h.content.MinSize() }
func (r *linkHealthRenderer) Objects() []fyne.CanvasObject {
	return []fyne.CanvasObject{r.h.content}
}
func (r *linkHealthRenderer) Destroy() {}

func (r *linkHealthRenderer) Refresh() {
	h := r.h
	th := h.Theme()
	h.dot.FillColor = statusColor(th, qualityColor(h.snap.Quality), fyne.CurrentApp().Settings().ThemeVariant())
	h.dot.Refresh()
	h.text.Segments = []widget.RichTextSegment{
		&widget.TextSegment{
			Text:  h.snap.Quality.String() + "   ",
			Style: widget.RichTextStyle{Inline: true, TextStyle: fyne.TextStyle{Bold: true}},
		},
		&widget.TextSegment{
			Text:  linkStatsText(h.snap),
			Style: widget.RichTextStyle{Inline: true, ColorName: theme.ColorNamePlaceHolder},
		},
	}
	h.text.Refresh()
}

// pollLinkStats refreshes the link quality indicator once a second for the
// life of the app.
func (a *App) pollLinkStats() {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for range t.C {
		fyne.Do(a.refreshLinkStats)
	}
}

// refreshLinkStats passes the link's health to the status panel, or an
// Unknown snapshot (hiding the indicator) while there's no link. Call on the
// UI thread, which owns a.reflector.
func (a *App) refreshLinkStats() {
	var s linkstats.Snapshot
	if r, ok := a.reflector.(linkstats.Reporter); ok && a.reflector.State() != protocol.StateDisconnected {
		s = r.LinkStats()
	}
	if a.onLinkStats != nil {
		a.onLinkStats(s)
	}
}
