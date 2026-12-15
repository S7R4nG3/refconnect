package ui

import (
	"net/url"

	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/widget"

	"fyne.io/fyne/v2"
)

func parseURL(raw string) *url.URL {
	u, _ := url.Parse(raw)
	return u
}

// buildMainWindow assembles the full window content from the four panels.
//
// Layout:
//
//	┌──────────────────┬──────────────────┐
//	│  Connect panel   │  Status panel    │  ← top row (HSplit)
//	│                  ├──────────────────┤  ← draggable (VSplit): more Last Heard
//	│                  │  Radio/PTT panel │
//	├──────────────────┴──────────────────┤
//	│  log (collapsed; draggable divider) │  ← VSplit under the panels when open
//	├─────────────────────────────────────┤
//	│   Need help? [Logs]                 │  ← footer: help link, log toggle
//	└─────────────────────────────────────┘
func buildMainWindow(a *App) fyne.CanvasObject {
	a.overlay = newFloatLayer()
	connect := buildConnectPanel(a)
	status := buildStatusPanel(a)
	ptt := buildPTTPanel(a)

	// Drag the divider between Status and Radio down to see more of the
	// Last Heard list. It starts with Status at its minimum height.
	right := container.NewVSplit(container.NewPadded(status), container.NewPadded(ptt))
	right.Offset = 0
	top := container.NewHSplit(container.NewPadded(connect), right)
	top.SetOffset(0.6)
	logSplit, logToggleBtn := buildLogPanel(a, top)

	repoURL := parseURL("https://github.com/S7R4nG3/refconnect")
	ghBtn := widget.NewButtonWithIcon("", resourceGithubMarkSvg, func() {
		a.fyneApp.OpenURL(repoURL)
	})

	qrzURL := parseURL("https://www.qrz.com/db/N4VR")

	centeredNotice := container.NewCenter(container.NewHBox(
		widget.NewLabel("© 2026 Dave Streng"),
		widget.NewHyperlink("N4VR", qrzURL),
		ghBtn,
	))

	darkSwitch := newToggleSwitch(a.cfg.UI.Theme == "dark", func(on bool) {
		if on {
			a.setThemeMode("dark")
		} else {
			a.setThemeMode("light")
		}
	})
	darkControls := container.NewHBox(widget.NewLabel("Dark mode"), darkSwitch)

	helpLink := widget.NewHyperlink("Need help? Check the docs!",
		parseURL("https://github.com/S7R4nG3/refconnect/wiki/Connecting-Radios"))

	footer := container.NewBorder(nil, nil, darkControls, container.NewHBox(helpLink, logToggleBtn), centeredNotice)

	return a.overlay.wrap(container.NewBorder(nil, footer, nil, nil, logSplit))
}
