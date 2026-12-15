package ui

import (
	"image/color"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/data/binding"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/S7R4nG3/refconnect/internal/heard"
	"github.com/S7R4nG3/refconnect/internal/linkstats"
)

// buildStatusPanel returns the link status, with backlit RX/TX lights on
// its right, and the Last Heard list, which fills the rest of the panel.
func buildStatusPanel(a *App) fyne.CanvasObject {
	linkRich := widget.NewRichText()
	linkRich.Wrapping = fyne.TextWrapWord // let longer error/suggestion text wrap
	updateLinkText := func(state string) {
		color := theme.ColorNameError // red — disconnected / error
		if strings.HasPrefix(state, "Connected") {
			color = theme.ColorNameSuccess // green
		}
		linkRich.Segments = []widget.RichTextSegment{
			&widget.TextSegment{
				Text:  "Link: " + state,
				Style: widget.RichTextStyle{ColorName: color, TextStyle: fyne.TextStyle{Bold: true}},
			},
		}
		linkRich.Refresh()
	}
	a.linkState.AddListener(binding.NewDataListener(func() {
		v, _ := a.linkState.Get()
		updateLinkText(v)
	}))
	updateLinkText("Disconnected") // set initial state

	lights := container.NewHBox(
		newActivityLight("RX", colorNameRX, colorNameOnRX, a.rxActive),
		newActivityLight("TX", theme.ColorNameError, theme.ColorNameForegroundOnError, a.txActive),
	)
	// Level with the link text's first line, so the lights stay put when
	// a long error message wraps.
	lineH := fyne.MeasureText("Mg", theme.TextSize(), fyne.TextStyle{Bold: true}).Height
	top := theme.InnerPadding() + (lineH-lights.MinSize().Height)/2
	linkRow := container.NewBorder(nil, nil, nil,
		container.NewVBox(container.New(layout.NewCustomPaddedLayout(top, 0, 0, 0), lights)),
		linkRich)

	health := newLinkHealth(a.overlay)

	table := newHeardTable()
	a.heard.OnChange = func() {
		rows := a.heard.Rows()
		fyne.Do(func() { table.setRows(rows) })
	}
	table.setRows(a.heard.Rows())
	// Inset to line up with the labels' text.
	pad := theme.InnerPadding()
	tableInset := container.New(layout.NewCustomPaddedLayout(0, theme.Padding(), pad, pad), table)

	header := container.NewVBox(widget.NewLabel("Status"), linkRow, health, widget.NewLabel("Last Heard"))
	// The table takes any extra height, showing more stations.
	panel := container.NewBorder(header, nil, nil, nil, tableInset)
	a.onLinkStats = func(s linkstats.Snapshot) {
		shown, height := health.Visible(), health.MinSize().Height
		health.set(s)
		if health.Visible() != shown || health.MinSize().Height != height {
			panel.Refresh() // make room for it (wrapped text too), or close the gap
		}
	}
	return panel
}

// colorNameRX is the blue of the RX light and of network stations still
// transmitting in Last Heard, with colorNameOnRX for text on it. It is
// Fyne's stock blue, fixed rather than the theme's primary colour (which a
// user can change in the Fyne settings). Look these up with statusColor.
const (
	colorNameRX   fyne.ThemeColorName = "refconnectRX"
	colorNameOnRX fyne.ThemeColorName = "refconnectOnRX"
)

var (
	rxBlue   = color.NRGBA{R: 0x29, G: 0x6f, B: 0xf6, A: 0xff}
	onRXBlue = color.NRGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff}
)

// statusColor resolves colorNameRX and colorNameOnRX, and any other name
// from th.
func statusColor(th fyne.Theme, n fyne.ThemeColorName, v fyne.ThemeVariant) color.Color {
	switch n {
	case colorNameRX:
		return rxBlue
	case colorNameOnRX:
		return onRXBlue
	case colorNameFair:
		return fairYellow
	}
	return th.Color(n, v)
}

// activityLight is a small backlit indicator, like a lit button on a radio:
// dim while its binding is false, lit in its colour while true.
type activityLight struct {
	widget.BaseWidget
	label   string
	onColor fyne.ThemeColorName // background when lit
	onText  fyne.ThemeColorName // label colour when lit
	on      bool
}

func newActivityLight(label string, onColor, onText fyne.ThemeColorName, active binding.Bool) *activityLight {
	l := &activityLight{label: label, onColor: onColor, onText: onText}
	l.ExtendBaseWidget(l)
	active.AddListener(binding.NewDataListener(func() {
		v, _ := active.Get()
		if v != l.on {
			l.on = v
			l.Refresh()
		}
	}))
	return l
}

func (l *activityLight) CreateRenderer() fyne.WidgetRenderer {
	r := &activityLightRenderer{
		light: l,
		bg:    canvas.NewRectangle(color.Transparent),
		text:  canvas.NewText(l.label, color.Transparent),
	}
	r.text.TextStyle = fyne.TextStyle{Bold: true}
	r.text.Alignment = fyne.TextAlignCenter
	r.Refresh()
	return r
}

type activityLightRenderer struct {
	light *activityLight
	bg    *canvas.Rectangle
	text  *canvas.Text
}

func (r *activityLightRenderer) Layout(size fyne.Size) {
	r.bg.Resize(size)
	th := r.text.MinSize()
	r.text.Move(fyne.NewPos(0, (size.Height-th.Height)/2))
	r.text.Resize(fyne.NewSize(size.Width, th.Height))
}

func (r *activityLightRenderer) MinSize() fyne.Size {
	p := theme.Padding()
	t := r.text.MinSize()
	return fyne.NewSize(t.Width+6*p, t.Height+2*p)
}

func (r *activityLightRenderer) Refresh() {
	l := r.light
	th := l.Theme()
	v := fyne.CurrentApp().Settings().ThemeVariant()
	r.bg.CornerRadius = th.Size(theme.SizeNameInputRadius)
	r.text.TextSize = th.Size(theme.SizeNameText)
	if l.on {
		r.bg.FillColor = statusColor(th, l.onColor, v)
		r.bg.StrokeWidth = 0
		r.text.Color = statusColor(th, l.onText, v)
	} else {
		r.bg.FillColor = th.Color(theme.ColorNameDisabledButton, v)
		r.bg.StrokeColor = th.Color(theme.ColorNameSeparator, v)
		r.bg.StrokeWidth = 1
		r.text.Color = th.Color(theme.ColorNamePlaceHolder, v)
	}
	r.bg.Refresh()
	r.text.Refresh()
}

func (r *activityLightRenderer) Objects() []fyne.CanvasObject {
	return []fyne.CanvasObject{r.bg, r.text}
}

func (r *activityLightRenderer) Destroy() {}

// heardColumns are the Last Heard list's columns, as on a D-STAR last heard
// list, with sample text that sizes each one. Message (the station's User
// Message) takes the width left over, and a message too long for it is cut
// short with an ellipsis.
var heardColumns = [4]struct{ title, sample string }{
	{"Time", "88:88:88"},
	{"Callsign", "WW8WWW"}, // heard.CallLen of the widest characters
	{"Message", ""},
	{"Target", "REF001 C"},
}

// heardMessageCol is the Message column's index in heardColumns.
const heardMessageCol = 2

// heardMinRows is how many Last Heard rows the table always has room for.
const heardMinRows = 5

// heardTable shows the Last Heard list: a header row and as many stations as
// fit (at least heardMinRows, at most heard.Keep), newest first. A station still transmitting is drawn bold in the
// colour of its RX (blue) or TX (red) light.
type heardTable struct {
	widget.BaseWidget
	rows []heard.Row
}

func newHeardTable() *heardTable {
	t := &heardTable{}
	t.ExtendBaseWidget(t)
	return t
}

// setRows replaces the rows shown; call on the UI thread.
func (t *heardTable) setRows(rows []heard.Row) {
	t.rows = rows
	t.Refresh()
}

func (t *heardTable) CreateRenderer() fyne.WidgetRenderer {
	r := &heardTableRenderer{table: t, empty: canvas.NewText("No stations heard yet", color.Transparent)}
	r.empty.TextStyle = fyne.TextStyle{Italic: true}
	for c := range heardColumns {
		r.header[c] = canvas.NewText(heardColumns[c].title, color.Transparent)
		r.header[c].TextStyle = fyne.TextStyle{Bold: true}
		for i := range r.cells {
			r.cells[i][c] = canvas.NewText("", color.Transparent)
		}
	}
	r.Refresh()
	return r
}

type heardTableRenderer struct {
	table  *heardTable
	header [len(heardColumns)]*canvas.Text
	cells  [heard.Keep][len(heardColumns)]*canvas.Text
	empty  *canvas.Text
}

// columnWidths sizes each column for its title and sample text; any extra
// width goes to the Message column.
func (r *heardTableRenderer) columnWidths(width float32) (widths [len(heardColumns)]float32, gap float32) {
	gap = 2 * theme.Padding()
	textSize := theme.TextSize()
	total := gap * float32(len(heardColumns)-1)
	for c, col := range heardColumns {
		w := fyne.MeasureText(col.sample, textSize, fyne.TextStyle{Bold: true}).Width
		if h := fyne.MeasureText(col.title, theme.CaptionTextSize(), fyne.TextStyle{Bold: true}).Width; h > w {
			w = h
		}
		widths[c] = w
		total += w
	}
	if extra := width - total; extra > 0 {
		widths[heardMessageCol] += extra
	}
	return widths, gap
}

func (r *heardTableRenderer) lineHeight() float32 {
	return fyne.MeasureText("Mg", theme.TextSize(), fyne.TextStyle{}).Height
}

// rowGap is the space between rows.
func rowGap() float32 { return theme.Padding() / 2 }

// rowsFit is how many rows fit in a table height, at most heard.Keep.
func (r *heardTableRenderer) rowsFit(height float32) int {
	top := r.header[0].MinSize().Height + theme.Padding()
	n := int((height-top+rowGap())/(r.lineHeight()+rowGap()) + 0.01) // + rounding slack
	return max(0, min(n, heard.Keep))
}

func (r *heardTableRenderer) Layout(size fyne.Size) {
	widths, gap := r.columnWidths(size.Width)
	line := r.lineHeight()
	headH := r.header[0].MinSize().Height
	shown := r.rowsFit(size.Height)
	place := func(cells [len(heardColumns)]*canvas.Text, y, h float32) {
		x := float32(0)
		for c, t := range cells {
			t.Move(fyne.NewPos(x, y))
			t.Resize(fyne.NewSize(widths[c], h))
			x += widths[c] + gap
		}
	}
	place(r.header, 0, headH)
	y := headH + theme.Padding()
	r.empty.Move(fyne.NewPos(0, y))
	r.empty.Resize(fyne.NewSize(size.Width, line))
	for i := range r.cells {
		for _, t := range r.cells[i] {
			t.Hidden = i >= shown // rows past the bottom aren't drawn
		}
		if i < shown {
			place(r.cells[i], y, line)
			y += line + rowGap()
		}
		if i < len(r.table.rows) {
			t := r.cells[i][heardMessageCol]
			if fit := fitText(r.table.rows[i].Message, widths[heardMessageCol], t.TextSize, t.TextStyle); fit != t.Text {
				t.Text = fit
				t.Refresh()
			}
		}
	}
}

// fitText returns s, or as much of it as fits in width followed by "…".
func fitText(s string, width, size float32, style fyne.TextStyle) string {
	if s == "" || fyne.MeasureText(s, size, style).Width <= width {
		return s
	}
	r := []rune(s)
	for len(r) > 0 {
		r = r[:len(r)-1]
		t := strings.TrimRight(string(r), " ") + "…"
		if fyne.MeasureText(t, size, style).Width <= width {
			return t
		}
	}
	return ""
}

func (r *heardTableRenderer) MinSize() fyne.Size {
	widths, gap := r.columnWidths(0)
	w := gap * float32(len(widths)-1)
	for _, cw := range widths {
		w += cw
	}
	line := r.lineHeight()
	h := r.header[0].MinSize().Height + theme.Padding() + heardMinRows*line + (heardMinRows-1)*rowGap()
	return fyne.NewSize(w, h)
}

func (r *heardTableRenderer) Refresh() {
	th := r.table.Theme()
	v := fyne.CurrentApp().Settings().ThemeVariant()
	textSize := th.Size(theme.SizeNameText)
	muted := th.Color(theme.ColorNamePlaceHolder, v)

	for _, t := range r.header {
		t.TextSize = th.Size(theme.SizeNameCaptionText)
		t.Color = muted
		t.Refresh()
	}
	r.empty.TextSize = textSize
	r.empty.Color = muted
	if len(r.table.rows) == 0 {
		r.empty.Show()
	} else {
		r.empty.Hide()
	}
	r.empty.Refresh()

	for i := range r.cells {
		var row heard.Row
		if i < len(r.table.rows) {
			row = r.table.rows[i]
		}
		fg := th.Color(theme.ColorNameForeground, v)
		if row.Active && row.Net {
			fg = statusColor(th, colorNameRX, v)
		} else if row.Active {
			fg = th.Color(theme.ColorNameError, v)
		}
		texts := [len(heardColumns)]string{row.Time, row.Callsign, row.Message, row.Target}
		for c, t := range r.cells[i] {
			t.Text = texts[c]
			t.TextSize = textSize
			t.Color = fg
			t.TextStyle = fyne.TextStyle{Bold: c == 1 || row.Active}
			t.Refresh()
		}
	}
	r.Layout(r.table.Size()) // fit each message to its column
}

func (r *heardTableRenderer) Objects() []fyne.CanvasObject {
	objs := []fyne.CanvasObject{r.empty}
	for _, t := range r.header {
		objs = append(objs, t)
	}
	for i := range r.cells {
		for _, t := range r.cells[i] {
			objs = append(objs, t)
		}
	}
	return objs
}

func (r *heardTableRenderer) Destroy() {}
