// Package ui implements the Fyne-based graphical user interface.
package ui

import (
	"context"
	"fmt"
	"log"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/app"
	"fyne.io/fyne/v2/data/binding"

	"github.com/S7R4nG3/refconnect/internal/aprs"
	"github.com/S7R4nG3/refconnect/internal/config"
	"github.com/S7R4nG3/refconnect/internal/heard"
	"github.com/S7R4nG3/refconnect/internal/linkstats"
	"github.com/S7R4nG3/refconnect/internal/protocol/xlx"
	"github.com/S7R4nG3/refconnect/internal/radio"
	"github.com/S7R4nG3/refconnect/internal/session"
	"github.com/S7R4nG3/refconnect/internal/wakelock"
)

// App is the top-level application controller.
type App struct {
	fyneApp fyne.App
	win     fyne.Window
	cfg     *config.Config
	version string // running release tag, e.g. "v0.12.0"

	// sess runs the radio and the reflector link: the router, ircDDB,
	// Last Heard and Radio Check (shared with the Android app). It reports
	// through appListener. nil in tests that build a single panel.
	sess *session.Session

	// radioBusy is set while the radio is opening or open, pausing the
	// background port scanner so its probes never touch a live port.
	// radioInUse mirrors it for widgets: the port selector is locked while
	// set, since swapping radios mid-session would cut off streams.
	radioBusy  atomic.Bool
	radioInUse binding.Bool
	radioPort  string // port the radio was opened on

	// onRadioOpened and onRadioClosed tell the port scanner that the radio
	// opened (in the given protocol) or closed on a port; set by
	// buildPTTPanel and called off the UI thread.
	onRadioOpened func(port, protocol string)
	onRadioClosed func(port string)
	// onRadioResponding reports whether a DV Gateway radio is answering its
	// keepalive polls; set by buildPTTPanel, called off the UI thread.
	onRadioResponding func(port string, responding bool)

	// Shared data bindings updated from any goroutine, consumed by widgets.
	statusText  binding.String
	logLines    binding.StringList
	rxActive    binding.Bool
	txActive    binding.Bool
	linkState   binding.String
	aprsEnabled binding.Bool

	// overlay floats cards over the whole window (the link quality graph);
	// set by buildMainWindow, nil in tests that build a single panel.
	overlay *floatLayer

	// onLinkStats shows the link's health in the status panel; set by
	// buildStatusPanel, called on the UI thread (see linkhealth.go).
	onLinkStats func(linkstats.Snapshot)

	// onHeard shows the Last Heard list in the status panel; set by
	// buildStatusPanel, called on the UI thread.
	onHeard func([]heard.Row)

	// linkActive is set from Connect until Disconnect (connect panel);
	// Radio Check is only offered while it is false.
	linkActive binding.Bool

	// radioCheck is the Radio Check button's state (see radiocheck.go);
	// radioCheckSession is set while the radio is open for a Radio Check.
	radioCheck        binding.String
	radioCheckSession atomic.Bool

	// APRS beacon lifecycle. The ticker runs while a reflector is connected
	// and aprsEnabled is true; stopAPRSCh signals it to exit.
	aprsMu     sync.Mutex
	stopAPRSCh chan struct{}
	aprsIS     *aprs.APRSISClient

	// wake prevents the host from sleeping while a reflector link is up.
	// Taken when the link comes up, released by disconnect(); UI thread only.
	wake wakelock.Lock

	theme *refconnectTheme
}

// setThemeMode swaps the UI between light and dark, persists the choice in
// the config, and forces Fyne to repaint with the new variant.
func (a *App) setThemeMode(mode string) {
	a.cfg.UI.Theme = mode
	if a.theme != nil {
		a.theme.setVariant(mode)
		a.fyneApp.Settings().SetTheme(a.theme)
	}
}

// Run initialises the application and blocks until the window is closed.
func Run(cfg *config.Config, version string) {
	a := &App{
		cfg:         cfg,
		version:     version,
		statusText:  binding.NewString(),
		logLines:    binding.NewStringList(),
		rxActive:    binding.NewBool(),
		txActive:    binding.NewBool(),
		linkState:   binding.NewString(),
		aprsEnabled: binding.NewBool(),
		radioInUse:  binding.NewBool(),
		radioCheck:  binding.NewString(),
		linkActive:  binding.NewBool(),
	}
	a.sess = a.newSession()
	a.fyneApp = app.NewWithID("org.refconnect.refconnect")

	// Set initial binding values and register listeners after the app is
	// created so Fyne's event loop can dispatch them properly.  The
	// AddListener callback fires immediately on registration, so it must
	// run inside SetOnStarted (not on the main goroutine).
	a.fyneApp.Lifecycle().SetOnStarted(func() {
		a.statusText.Set("Disconnected")    //nolint:errcheck
		a.linkState.Set("Disconnected")     //nolint:errcheck
		a.aprsEnabled.Set(cfg.APRS.Enabled) //nolint:errcheck
		a.aprsEnabled.AddListener(binding.NewDataListener(func() {
			on, _ := a.aprsEnabled.Get()
			a.cfg.APRS.Enabled = on
			if on {
				// Only start the beacon loop if a reflector is already linked
				// (e.g. the user toggled APRS on mid-session). At app startup
				// nothing is connected yet, so starting here would fire the
				// send_on_connect beacon before a router exists and abort it;
				// onLinked starts the loop once the reflector is up instead.
				if a.sess.Linked() {
					a.startAPRS()
				}
			} else {
				a.stopAPRS()
			}
		}))
		go a.checkForUpdate()
	})

	a.theme = newRefconnectTheme(cfg.UI.Theme)
	a.fyneApp.Settings().SetTheme(a.theme)

	a.win = a.fyneApp.NewWindow("RefConnect — D-STAR Reflector Client")
	a.win.SetIcon(resourceAntennaPng)
	a.win.SetContent(buildMainWindow(a))
	// Resize must be called after SetContent so Fyne can reconcile the
	// requested size against the content's minimum size.
	a.win.Resize(fyne.NewSize(cfg.UI.WindowWidth, 0))
	a.win.SetMaster()
	a.win.SetOnClosed(func() {
		a.shutdown()
	})

	a.win.ShowAndRun()
}

// newSession returns the session that runs the radio and link, reporting
// to this App.
func (a *App) newSession() *session.Session {
	return session.New(appListener{a}, session.Options{
		// With APRS enabled, transmissions carry the position as DPRS so the
		// reflector dashboard shows a map pin, without a separate beacon
		// transmission (which would appear twice in Last Heard).
		DPRS: func(gps *aprs.Cache) (string, bool) {
			if on, _ := a.aprsEnabled.Get(); !on {
				return "", false
			}
			tnc2, _, _, ok := a.aprsPacket(gps)
			return tnc2, ok
		},
		// With APRS disabled, no position leaves the station, including
		// the radio's own GPS (an IC-705 with GPS TX on embeds it).
		HidePosition: func() bool {
			on, _ := a.aprsEnabled.Get()
			return !on
		},
		// After a failed link to an XLX reflector, suggest its address in
		// the XLX registry (a proxied hostname may drop its UDP traffic).
		XLXOrigin: func(ctx context.Context, name string) (string, error) {
			rec, err := xlx.LookupOrigin(ctx, name)
			return rec.LastIP, err
		},
	})
}

// appendLog adds a timestamped line to the log binding (safe from any goroutine).
func (a *App) appendLog(msg string) {
	line := fmt.Sprintf("[%s] %s", time.Now().Format("15:04:05"), msg)
	fyne.Do(func() {
		lines, _ := a.logLines.Get()
		maxLines := a.cfg.UI.LogMaxLines
		if maxLines <= 0 {
			maxLines = 500
		}
		lines = append(lines, line)
		if len(lines) > maxLines {
			lines = lines[len(lines)-maxLines:]
		}
		a.logLines.Set(lines) //nolint:errcheck
	})
}

// linkConfig is the session's form of a saved reflector or repeater entry,
// with the station's callsign.
func (a *App) linkConfig(entry config.ReflectorEntry) session.LinkConfig {
	// The reflector's callsign is its entry name without the module
	// ("REF001 C" → "REF001"); a repeater's is saved separately.
	target := strings.TrimRight(strings.TrimSuffix(entry.Name, " "+entry.Module), " ")
	if entry.RepeaterCall != "" {
		target = entry.RepeaterCall
	}
	return session.LinkConfig{
		Name:       entry.Name,
		Protocol:   entry.Protocol,
		Host:       entry.Host,
		Port:       int(entry.Port),
		Module:     entry.Module,
		TargetCall: target,
		Repeater:   entry.RepeaterCall != "",
		Callsign:   a.cfg.Callsign,
		Suffix:     a.cfg.CallsignSuffix,
	}
}

// connect starts linking to a reflector or repeater gateway; the session
// reports progress through appListener.
func (a *App) connect(entry config.ReflectorEntry) error {
	return a.sess.Connect(a.linkConfig(entry))
}

// onLinked runs on the UI thread when the link comes up: it keeps the host
// awake so the OS doesn't idle-sleep and drop reflector keepalives, and
// starts the APRS beacon loop if enabled. A link reported up just before a
// Disconnect is ignored.
func (a *App) onLinked(status string) {
	if !a.sess.Linked() {
		return
	}
	if a.wake == nil {
		wl, err := wakelock.Acquire("RefConnect " + strings.TrimPrefix(status, "Connected — "))
		if err != nil {
			a.appendLog("Wakelock unavailable: " + err.Error())
		}
		a.wake = wl
	}
	if a.cfg.APRS.Enabled {
		a.startAPRS()
	}
}

// disconnect unlinks from the reflector and stops what runs with the link.
// Call on the UI thread.
func (a *App) disconnect() {
	a.stopAPRS()
	a.sess.Disconnect()
	if a.aprsIS != nil {
		a.aprsIS.Close()
		a.aprsIS = nil
	}
	if a.wake != nil {
		a.wake.Release()
		a.wake = nil
	}
}

// startAPRS begins a goroutine that sends a DPRS beacon on connect (if
// configured), on the periodic interval, and promptly whenever a fresh GPS
// fix arrives from the radio. It is idempotent.
func (a *App) startAPRS() {
	a.aprsMu.Lock()
	defer a.aprsMu.Unlock()
	if a.stopAPRSCh != nil {
		return // already running
	}
	stop := make(chan struct{})
	a.stopAPRSCh = stop

	interval := time.Duration(a.cfg.APRS.BeaconIntervalMinutes) * time.Minute
	if interval <= 0 {
		interval = 30 * time.Minute
	}
	sendOnConnect := a.cfg.APRS.SendOnConnect

	log.Printf("aprs: beacon loop starting (send_on_connect=%v, interval=%v)", sendOnConnect, interval)
	if !a.cfg.APRS.HasStaticPosition() {
		log.Printf("aprs: WARNING — no static latitude/longitude in config; beacon will only work if a radio GPS fix is cached")
	}

	go func() {
		// The radio only caches a GPS fix while the user is transmitting, so a
		// fix typically lands mid-interval. Rather than wait up to a full
		// interval (and risk the app closing first), poll frequently and beacon
		// as soon as a new fix appears — throttled by minFixGap so a long
		// transmission (which re-caches a fix every superframe) can't spam
		// APRS-IS. The periodic interval still fires for static/unchanged fixes.
		const pollInterval = 15 * time.Second
		const minFixGap = 60 * time.Second

		var lastSentAt time.Time // when we last beaconed
		var lastFixAt time.Time  // Cache.updated of the fix we last beaconed

		if sendOnConnect {
			// Let the link settle before the first (static/available) beacon.
			select {
			case <-stop:
				return
			case <-time.After(5 * time.Second):
			}
		} else {
			// Suppress the initial beacon; the periodic path waits a full
			// interval. A fresh radio fix can still trigger sooner, below.
			lastSentAt = time.Now()
		}

		poll := time.NewTicker(pollInterval)
		defer poll.Stop()
		for {
			if gps := a.sess.GPS(); gps != nil {
				_, fixAt, hasFix := gps.Get()
				now := time.Now()
				newFix := hasFix && fixAt.After(lastFixAt)
				havePosition := hasFix || a.cfg.APRS.HasStaticPosition()
				// Fresh radio fix (throttled), or the periodic interval elapsed.
				if (newFix && now.Sub(lastSentAt) >= minFixGap) ||
					(havePosition && now.Sub(lastSentAt) >= interval) {
					a.sendBeacon(gps)
					lastSentAt = now
					if hasFix {
						lastFixAt = fixAt
					}
				}
			}
			select {
			case <-stop:
				return
			case <-poll.C:
			}
		}
	}()
	a.appendLog("APRS beacon enabled.")
}

// stopAPRS halts the beacon goroutine if it is running.
func (a *App) stopAPRS() {
	a.aprsMu.Lock()
	defer a.aprsMu.Unlock()
	if a.stopAPRSCh == nil {
		return
	}
	close(a.stopAPRSCh)
	a.stopAPRSCh = nil
}

// aprsPacket builds the TNC2 APRS position report for this station. The
// position is the radio's cached GPS fix if there is one (fromRadio), else
// the static position from config; ok is false if neither is available.
func (a *App) aprsPacket(gps *aprs.Cache) (tnc2 string, pos aprs.Position, fromRadio, ok bool) {
	if p, _, has := gps.Get(); has {
		pos, fromRadio = p, true
	} else if a.cfg.APRS.HasStaticPosition() {
		pos = aprs.Position{Lat: a.cfg.APRS.Latitude, Lon: a.cfg.APRS.Longitude}
	} else {
		return "", aprs.Position{}, false, false
	}

	call := strings.ToUpper(strings.TrimSpace(a.cfg.Callsign))
	symTable := byte('/')
	if len(a.cfg.APRS.SymbolTable) > 0 {
		symTable = a.cfg.APRS.SymbolTable[0]
	}
	// Default to the APRS "person" symbol (/[) when unset — RefConnect targets
	// portable/handheld operators. Config Symbol/SymbolTable override it.
	symChar := byte('[')
	if len(a.cfg.APRS.Symbol) > 0 {
		symChar = a.cfg.APRS.Symbol[0]
	}
	return aprs.BuildPositionPacket(call, pos, symTable, symChar, a.cfg.APRS.Comment), pos, fromRadio, true
}

// sendBeacon sends this station's position to APRS-IS (aprs.fi): the
// radio's latest fix in gps if there is one, else the static position from
// the config.
func (a *App) sendBeacon(gps *aprs.Cache) {
	log.Printf("aprs: sendBeacon called")
	tnc2, pos, fromRadio, ok := a.aprsPacket(gps)
	switch {
	case !ok:
		log.Printf("aprs: no position available (no radio GPS fix, no static lat/lon in config)")
		a.appendLog("APRS: no position available — set latitude/longitude in config or transmit to cache a GPS fix.")
		return
	case fromRadio:
		log.Printf("aprs: using GPS fix from radio: %.5f, %.5f", pos.Lat, pos.Lon)
		a.appendLog("APRS: using GPS fix from radio.")
	default:
		log.Printf("aprs: using static position from config: %.5f, %.5f", pos.Lat, pos.Lon)
		a.appendLog("APRS: using static position from config.")
	}
	log.Printf("aprs: TNC2 packet: %s", tnc2)
	call := strings.ToUpper(strings.TrimSpace(a.cfg.Callsign))

	// Periodic beacons go to APRS-IS (aprs.fi) only. They are intentionally
	// NOT transmitted over the reflector: a reflector beacon is a separate
	// D-STAR transmission that would show the operator a second time in the
	// reflector's "Last Heard" (and ircDDB) right after each voice key-up.
	// The reflector gets the position inside voice transmissions instead
	// (router.Config.DPRS).
	if a.aprsIS == nil {
		a.aprsIS = aprs.NewAPRSISClient(call, "RefConnect", "0.7.0")
	}
	if err := a.aprsIS.Send(tnc2); err != nil {
		log.Printf("aprs: APRS-IS send failed: %v", err)
		a.appendLog("APRS-IS send failed: " + err.Error())
		return
	}
	log.Printf("aprs: APRS-IS send OK")
	a.appendLog(fmt.Sprintf("APRS position sent to aprs.fi (%.5f, %.5f).", pos.Lat, pos.Lon))
}

// openRadio opens the radio on the given serial port and hands it to the
// session, reporting whether it opened. It blocks while the port opens, so
// call it off the UI thread.
func (a *App) openRadio(portName string) bool {
	a.setRadioBusy(true)
	var r radio.RadioInterface
	if a.cfg.Radio.Protocol == "MMDVM" {
		m := radio.NewMMDVMRadio()
		m.Notify = a.appendLog
		r = m
	} else {
		sr := radio.NewSerialRadio()
		sr.OnResponding = func(ok bool) {
			if a.onRadioResponding != nil {
				go a.onRadioResponding(portName, ok)
			}
		}
		r = sr
	}
	if err := r.Open(radio.Config{Port: portName}); err != nil {
		a.setRadioBusy(false)
		a.appendLog("Radio open error: " + err.Error())
		return false
	}
	// The session routes it even without a reflector link (a Radio Check,
	// or Connect before the link is up), and to the reflector once linked.
	if err := a.sess.AttachRadio(r, portName); err != nil {
		r.Close() //nolint:errcheck
		a.setRadioBusy(false)
		a.appendLog("Radio open error: " + err.Error())
		return false
	}
	a.radioPort = portName
	if a.onRadioOpened != nil {
		go a.onRadioOpened(portName, a.cfg.Radio.Protocol)
	}
	return true
}

// closeRadio releases the serial port.
func (a *App) closeRadio() {
	if a.sess.RadioOpen() {
		a.sess.CloseRadio()
		if a.onRadioClosed != nil {
			go a.onRadioClosed(a.radioPort)
		}
	}
	a.setRadioBusy(false)
}

// setRadioBusy records whether the radio is opening or open, for the port
// scanner and the port selector.
func (a *App) setRadioBusy(busy bool) {
	a.radioBusy.Store(busy)
	fyne.Do(func() { a.radioInUse.Set(busy) }) //nolint:errcheck
}

func (a *App) shutdown() {
	a.disconnect()
	a.closeRadio()
	if err := config.Save(a.cfg); err != nil {
		log.Printf("config save on exit: %v", err)
	}
}

// appListener shows the session's reports in the UI. Its methods are called
// off the UI thread, so widget state changes go through fyne.Do.
type appListener struct{ a *App }

var _ session.Listener = appListener{}

func (l appListener) Log(msg string) { l.a.appendLog(msg) }

func (l appListener) LinkState(st session.LinkState, text string) {
	fyne.Do(func() {
		l.a.linkState.Set(text) //nolint:errcheck
		if st == session.LinkConnected {
			l.a.onLinked(text)
		}
	})
}

// RadioState needs no handling: the session logs the radio opening and
// closing, and the port scanner watches its replies (onRadioResponding).
func (l appListener) RadioState(session.RadioState, string) {}

func (l appListener) Activity(rx, tx bool) {
	fyne.Do(func() {
		l.a.rxActive.Set(rx) //nolint:errcheck
		l.a.txActive.Set(tx) //nolint:errcheck
	})
}

func (l appListener) Heard(rows []heard.Row) {
	fyne.Do(func() {
		if l.a.onHeard != nil {
			l.a.onHeard(rows)
		}
	})
}

func (l appListener) LinkStats(s linkstats.Snapshot) {
	fyne.Do(func() {
		if l.a.onLinkStats != nil {
			l.a.onLinkStats(s)
		}
	})
}

func (l appListener) RadioCheck(st session.CheckState) { l.a.onRadioCheck(st) }
