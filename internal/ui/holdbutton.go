package ui

import (
	"image/color"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/theme"
)

// holdDuration is how long a holdButton must be pressed before it fires.
var holdDuration = time.Second

// holdButton is a tipButton for destructive actions: it fires only after the
// mouse button is held down on it for holdDuration, while a fill sweeps
// across it. Releasing or leaving early cancels. A plain tap (or Space) calls
// onShortTap instead, e.g. to tell the user to hold.
type holdButton struct {
	*tipButton
	onHold     func()
	onShortTap func()

	fill  *canvas.Rectangle
	anim  *fyne.Animation
	gen   int  // bumped on every press/cancel so a stale timer is dropped
	fired bool // the last press completed, so its trailing tap is not a short tap
}

var _ desktop.Mouseable = (*holdButton)(nil)

// newHoldButton returns the button and the object to place in the layout
// (the button with its progress fill stacked on top).
func newHoldButton(icon fyne.Resource, tip string, layer *tipLayer, onHold, onShortTap func()) (*holdButton, fyne.CanvasObject) {
	b := &holdButton{onHold: onHold, onShortTap: onShortTap, fill: canvas.NewRectangle(color.Transparent)}
	b.tipButton = &tipButton{tip: tip, layer: layer}
	b.Icon = icon
	b.OnTapped = func() {
		if b.fired {
			return
		}
		if b.onShortTap != nil {
			b.onShortTap()
		}
	}
	b.ExtendBaseWidget(b)
	b.fill.Hide()
	return b, container.NewStack(b, container.NewWithoutLayout(b.fill))
}

func (b *holdButton) MouseDown(e *desktop.MouseEvent) {
	b.cancel()
	b.fired = false
	if e.Button != desktop.MouseButtonPrimary || b.Disabled() {
		return
	}
	gen := b.gen

	c := theme.Color(theme.ColorNameError)
	r, g, bl, _ := c.RGBA()
	b.fill.FillColor = color.NRGBA{R: uint8(r >> 8), G: uint8(g >> 8), B: uint8(bl >> 8), A: 0x70}
	b.fill.CornerRadius = theme.InputRadiusSize()
	b.fill.Move(fyne.NewPos(0, 0))
	b.fill.Resize(fyne.NewSize(0, b.Size().Height))
	b.fill.Show()
	b.anim = fyne.NewAnimation(holdDuration, func(p float32) {
		if gen == b.gen {
			b.fill.Resize(fyne.NewSize(b.Size().Width*p, b.Size().Height))
		}
	})
	b.anim.Curve = fyne.AnimationLinear
	b.anim.Start()

	time.AfterFunc(holdDuration, func() { fyne.Do(func() { b.complete(gen) }) })
}

// complete fires the press numbered gen if it is still held.
func (b *holdButton) complete(gen int) {
	if gen != b.gen {
		return
	}
	b.cancel()
	b.fired = true
	if b.onHold != nil {
		b.onHold()
	}
}

func (b *holdButton) MouseUp(*desktop.MouseEvent) { b.cancel() }

func (b *holdButton) MouseOut() {
	b.cancel()
	b.tipButton.MouseOut()
}

// cancel stops a press in progress and clears the fill.
func (b *holdButton) cancel() {
	b.gen++
	if b.anim != nil {
		b.anim.Stop()
		b.anim = nil
	}
	b.fill.Hide()
}
