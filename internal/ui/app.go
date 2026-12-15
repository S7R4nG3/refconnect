// Package ui implements the Fyne-based graphical user interface.
package ui

import (
	"context"
	"fmt"
	"log"
	"net"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/app"
	"fyne.io/fyne/v2/data/binding"

	"github.com/S7R4nG3/refconnect/internal/aprs"
	"github.com/S7R4nG3/refconnect/internal/config"
	"github.com/S7R4nG3/refconnect/internal/ircddb"
	"github.com/S7R4nG3/refconnect/internal/linkstats"
	"github.com/S7R4nG3/refconnect/internal/protocol"
	"github.com/S7R4nG3/refconnect/internal/protocol/dcs"
	"github.com/S7R4nG3/refconnect/internal/protocol/dextra"
	"github.com/S7R4nG3/refconnect/internal/protocol/dplus"
	"github.com/S7R4nG3/refconnect/internal/protocol/xlx"
	"github.com/S7R4nG3/refconnect/internal/radio"
	"github.com/S7R4nG3/refconnect/internal/router"
	"github.com/S7R4nG3/refconnect/internal/wakelock"
)

// App is the top-level application controller.
type App struct {
	fyneApp fyne.App
	win     fyne.Window
	cfg     *config.Config
	version string // running release tag, e.g. "v0.12.0"

	radio          radio.RadioInterface
	reflector       protocol.Reflector
	reflectorModule byte   // target module on the reflector (e.g. 'C')
	reflectorCall   string // reflector D-STAR callsign (e.g. "REF001")
	repeaterLink    bool   // reflectorCall is a repeater's (e.g. "W4ABC")
	linkProtocol    protocol.Protocol
	rt              *router.Router
	irc             *ircddb.Client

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

	// heard is the Last Heard list shown in the status panel.
	heard heardList

	// linkActive is set from Connect until Disconnect (connect panel);
	// Radio Check is only offered while it is false.
	linkActive binding.Bool

	// radioCheck is the Radio Check button's state (see radiocheck.go);
	// radioCheckArmed is set while armed, and taken by the router at the
	// next transmission's header; radioCheckSession is set while the radio
	// is open for a Radio Check.
	radioCheck        binding.String
	radioCheckArmed   atomic.Bool
	radioCheckSession atomic.Bool

	// APRS beacon lifecycle. The ticker runs while a reflector is connected
	// and aprsEnabled is true; stopAPRSCh signals it to exit.
	aprsMu      sync.Mutex
	stopAPRSCh  chan struct{}
	aprsIS      *aprs.APRSISClient

	// wake prevents the host from sleeping while a reflector link is up.
	// Held between connect() and disconnect().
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
	a.fyneApp = app.NewWithID("org.refconnect.refconnect")

	// Set initial binding values and register listeners after the app is
	// created so Fyne's event loop can dispatch them properly.  The
	// AddListener callback fires immediately on registration, so it must
	// run inside SetOnStarted (not on the main goroutine).
	a.fyneApp.Lifecycle().SetOnStarted(func() {
		a.statusText.Set("Disconnected")     //nolint:errcheck
		a.linkState.Set("Disconnected")      //nolint:errcheck
		a.aprsEnabled.Set(cfg.APRS.Enabled) //nolint:errcheck
		a.aprsEnabled.AddListener(binding.NewDataListener(func() {
			on, _ := a.aprsEnabled.Get()
			a.cfg.APRS.Enabled = on
			if on {
				// Only start the beacon loop if a reflector is already linked
				// (e.g. the user toggled APRS on mid-session). At app startup
				// nothing is connected yet, so starting here would fire the
				// send_on_connect beacon before a router exists and abort it;
				// connect() starts the loop once the reflector is up instead.
				if a.reflector != nil && a.reflector.State() == protocol.StateConnected {
					a.startAPRS()
				}
			} else {
				a.stopAPRS()
			}
		}))
		go a.checkForUpdate()
		go a.pollLinkStats()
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

// connect establishes a reflector link using the current UI settings.
func (a *App) connect(entry config.ReflectorEntry) {
	var ref protocol.Reflector
	switch protocol.Protocol(entry.Protocol) {
	case protocol.ProtoDExtra:
		ref = dextra.New()
	case protocol.ProtoDPlus:
		ref = dplus.New()
	case protocol.ProtoXLX:
		ref = xlx.New()
	case protocol.ProtoDCS:
		ref = dcs.New()
	default:
		a.appendLog("Unknown protocol: " + entry.Protocol)
		return
	}
	a.reflector = ref

	myCall := buildMyCall(a.cfg.Callsign, a.cfg.CallsignSuffix)

	// Restart ircDDB if the callsign changed so the new callsign gets registered.
	ircRestarted := false
	if a.irc == nil || a.irc.Nick() != ircddb.New(myCall).Nick() {
		if a.irc != nil {
			a.irc.Stop()
		}
		a.irc = ircddb.New(myCall)
		a.irc.Start()
		ircRestarted = true
		go func() {
			for evt := range a.irc.Events() {
				a.appendLog("ircDDB: " + evt.Message)
			}
		}()
	}

	a.reflectorModule = entry.Module[0]
	// Extract reflector callsign from entry name (e.g. "REF001 C" → "REF001").
	a.reflectorCall = strings.TrimRight(strings.TrimSuffix(entry.Name, " "+entry.Module), " ")
	a.repeaterLink = entry.RepeaterCall != ""
	if a.repeaterLink {
		a.reflectorCall = strings.ToUpper(strings.TrimSpace(entry.RepeaterCall))
	}
	a.linkProtocol = protocol.Protocol(entry.Protocol)

	cfg := protocol.Config{
		Host:     entry.Host,
		Port:     entry.Port,
		Module:   entry.Module[0],
		MyCall:   myCall,
		Protocol: protocol.Protocol(entry.Protocol),
	}
	if a.repeaterLink {
		cfg.TargetCall = a.reflectorCall
	}

	a.appendLog(fmt.Sprintf("Connecting to %s (%s:%d module %s) via %s…",
		entry.Name, entry.Host, entry.Port, entry.Module, entry.Protocol))
	fyne.Do(func() { a.linkState.Set("Connecting…") }) //nolint:errcheck

	irc := a.irc
	go func() {
		if ircRestarted && irc != nil {
			if !irc.WaitRegistered(30 * time.Second) {
				log.Printf("connect: ircDDB did not register within 30s, proceeding anyway")
			}
		}
		if err := ref.Connect(cfg); err != nil {
			log.Printf("connect: failed to %s: %v", entry.Host, err)
			a.appendLog("Connect failed: " + err.Error())
			fyne.Do(func() { a.linkState.Set("Error: " + err.Error()) }) //nolint:errcheck
			a.suggestXLXOrigin(entry)
			return
		}
		log.Printf("connect: linked to %s", entry.Host)
		a.appendLog("Linked to " + entry.Name)
		fyne.Do(func() { a.linkState.Set("Connected — " + entry.Name) }) //nolint:errcheck

		// Keep the host awake for the duration of the link so the OS
		// doesn't idle-sleep and drop reflector keepalives.
		if a.wake == nil {
			wl, err := wakelock.Acquire("RefConnect linked to " + entry.Name)
			if err != nil {
				a.appendLog("Wakelock unavailable: " + err.Error())
			}
			a.wake = wl
		}

		// If a radio is already open, start routing.
		if a.radio != nil && a.radio.IsOpen() {
			a.startRouter()
		}

		// Start the APRS beacon loop if the user has it enabled.
		if a.cfg.APRS.Enabled {
			a.startAPRS()
		}

		// Forward reflector events to the log.
		go func() {
			for evt := range ref.Events() {
				a.appendLog(evt.Message)
				fyne.Do(func() { a.linkState.Set(evt.State.String()) }) //nolint:errcheck
			}
		}()
	}()
}

// suggestXLXOrigin runs after a failed connect to an XLX reflector. It queries
// the XLX central registry for the reflector's real origin IP and, if that
// differs from the address we just tried, tells the user how to reach it. A
// proxied hostname (e.g. one fronted by Cloudflare) answers DNS but silently
// drops the reflector's UDP traffic, so the registry IP is often the address
// that actually works. This is advisory only — it does not retry.
func (a *App) suggestXLXOrigin(entry config.ReflectorEntry) {
	name := strings.ToUpper(strings.TrimSpace(a.reflectorCall))
	if a.repeaterLink || !strings.HasPrefix(name, "XLX") {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	rec, err := xlx.LookupOrigin(ctx, name)
	if err != nil {
		log.Printf("connect: XLX registry lookup for %s failed: %v", name, err)
		return
	}

	// Don't suggest an address we're already using — that would just be noise
	// if the reflector is genuinely down or the origin IP itself is unreachable.
	if sameHost(entry.Host, rec.LastIP) {
		return
	}

	a.appendLog(fmt.Sprintf(
		"%s may be behind a proxy — %q resolves in DNS but its UDP ports may be unreachable. "+
			"Try setting the Host field to the reflector's registry IP: %s",
		name, entry.Host, rec.LastIP))
	// Surface the actionable suggestion in the link status too — a concise
	// variant, since that field is far smaller than the log.
	fyne.Do(func() { //nolint:errcheck
		a.linkState.Set(fmt.Sprintf("Error: %s may be proxied — try Host %s", name, rec.LastIP))
	})
}

// sameHost reports whether host is, or resolves to, the given IP. It lets
// suggestXLXOrigin avoid recommending an address the user is already connected
// through.
func sameHost(host, ip string) bool {
	if strings.TrimSpace(host) == ip {
		return true
	}
	addrs, err := net.LookupHost(host)
	if err != nil {
		return false
	}
	return slices.Contains(addrs, ip)
}

// disconnect gracefully unlinks from the current reflector and de-registers from ircDDB.
func (a *App) disconnect() {
	a.stopAPRS()
	if a.rt != nil {
		a.rt.Stop()
		a.rt = nil
	}
	if a.reflector != nil {
		if err := a.reflector.Disconnect(); err != nil {
			a.appendLog("Disconnect error: " + err.Error())
		}
		a.reflector = nil
	}
	if a.irc != nil {
		a.irc.Stop()
		a.irc = nil
	}
	if a.aprsIS != nil {
		a.aprsIS.Close()
		a.aprsIS = nil
	}
	if a.wake != nil {
		a.wake.Release()
		a.wake = nil
	}
	fyne.Do(func() {
		a.linkState.Set("Disconnected") //nolint:errcheck
		a.rxActive.Set(false)           //nolint:errcheck
		a.txActive.Set(false)           //nolint:errcheck
		a.refreshLinkStats()
	})
	a.heard.endAll(true)
	a.heard.endAll(false)
	a.appendLog("Disconnected.")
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
			if rt := a.rt; rt != nil {
				_, fixAt, hasFix := rt.GPS().Get()
				now := time.Now()
				newFix := hasFix && fixAt.After(lastFixAt)
				havePosition := hasFix || a.cfg.APRS.HasStaticPosition()
				// Fresh radio fix (throttled), or the periodic interval elapsed.
				if (newFix && now.Sub(lastSentAt) >= minFixGap) ||
					(havePosition && now.Sub(lastSentAt) >= interval) {
					a.sendBeacon()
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

// sendBeacon constructs a DPRS position packet and transmits it via the
// router (to the reflector) and via APRS-IS (to aprs.fi). Position comes
// from the radio's GPS cache when available, falling back to the static
// latitude/longitude in the config.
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

func (a *App) sendBeacon() {
	log.Printf("aprs: sendBeacon called")
	if a.rt == nil {
		log.Printf("aprs: sendBeacon aborted — no router")
		return
	}

	tnc2, pos, fromRadio, ok := a.aprsPacket(a.rt.GPS())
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

// openRadio opens the serial port for the radio.
func (a *App) openRadio(portName string) {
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
	cfg := radio.Config{
		Port: portName,
	}
	if err := r.Open(cfg); err != nil {
		a.setRadioBusy(false)
		a.appendLog("Radio open error: " + err.Error())
		return
	}
	a.radio = r
	a.radioPort = portName
	a.appendLog("Radio opened on " + portName)
	if a.onRadioOpened != nil {
		go a.onRadioOpened(portName, a.cfg.Radio.Protocol)
	}

	// Route even without a reflector link (a Radio Check, or Connect before
	// the link is up): the router drains the radio and runs Radio Check; it
	// is restarted with the reflector once linked.
	a.startRouter()
}

// closeRadio releases the serial port.
func (a *App) closeRadio() {
	a.radioCheckArmed.Store(false)
	if a.rt != nil {
		a.rt.Stop()
		a.rt = nil
	}
	if a.radio != nil {
		a.radio.Close() //nolint:errcheck
		a.radio = nil
		a.appendLog("Radio closed.")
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

// ptt asserts or releases PTT.
func (a *App) ptt(on bool) {
	if a.radio == nil || !a.radio.IsOpen() {
		return
	}
	if err := a.radio.PTT(on); err != nil {
		a.appendLog("PTT error: " + err.Error())
	}
	a.txActive.Set(on) //nolint:errcheck
}

// startRouter wires up the router between the open radio and the reflector,
// or the radio alone when no reflector is linked (a.reflector nil).
func (a *App) startRouter() {
	if a.rt != nil {
		a.rt.Stop()
	}
	myCall := buildMyCall(a.cfg.Callsign, a.cfg.CallsignSuffix)
	var rt *router.Router
	rt = router.New(a.radio, a.reflector, router.Config{
		DropTXWhenDisconnected: true,
		MyCall:                 myCall,
		ReflectorModule:        a.reflectorModule,
		ReflectorCall:          a.reflectorCall,
		Repeater:               a.repeaterLink,
		Protocol:               a.linkProtocol,
		TXText:                 "RefConnect by N4VR",
		RadioCheck:             a.takeRadioCheck,
		// With APRS enabled, transmissions carry the position as DPRS so the
		// reflector dashboard shows a map pin, without a separate beacon
		// transmission (which would appear twice in Last Heard).
		DPRS: func() (string, bool) {
			if on, _ := a.aprsEnabled.Get(); !on {
				return "", false
			}
			tnc2, _, _, ok := a.aprsPacket(rt.GPS())
			return tnc2, ok
		},
		// With APRS disabled, no position leaves the station, including
		// the radio's own GPS (an IC-705 with GPS TX on embeds it).
		HidePosition: func() bool {
			on, _ := a.aprsEnabled.Get()
			return !on
		},
	})
	a.rt = rt
	if a.reflector != nil {
		a.heard.setLink(a.reflectorCall, a.reflectorModule)
	} else {
		a.heard.setLink("", 0)
	}
	rt.Start()

	go func() {
		// The RX indicator means "voice is arriving from the reflector",
		// whether or not it reaches the radio: a lit indicator with a silent
		// radio points at the radio path (the router also logs a note when
		// voice arrives without a usable header). rxTimeout clears it when
		// frames stop without an end-of-stream frame.
		const rxTimeoutDur = 1500 * time.Millisecond
		rxTimer := time.NewTimer(rxTimeoutDur)
		rxTimer.Stop() // not active until RX starts
		defer rxTimer.Stop()
		rxOn := false
		setRX := func(on bool) {
			if on != rxOn {
				rxOn = on
				fyne.Do(func() { a.rxActive.Set(on) }) //nolint:errcheck
			}
		}

		for {
			select {
			case evt, ok := <-rt.Events():
				if !ok {
					return
				}
				if evt.Check != router.CheckNone {
					a.onRadioCheckEvent(evt)
					continue
				}
				if evt.Err != nil {
					a.appendLog("Router error: " + evt.Err.Error())
					continue
				}
				if evt.Note != "" {
					a.appendLog(evt.Note)
				}
				if evt.Header != nil {
					who := evt.Header.MyCall
					a.heard.start(*evt.Header, evt.Direction == router.DirRX, time.Now())
					dir := "RX"
					if evt.Direction == router.DirTX {
						dir = "TX"
						// On a repeater link the repeater's gateway announces.
						if a.irc != nil && !a.repeaterLink {
							a.irc.AnnounceUser(*evt.Header, "RefConnect by N4VR")
						}
					}
					a.appendLog(fmt.Sprintf("%s header: %s → %s", dir, who, evt.Header.YourCall))
					if evt.Direction == router.DirTX {
						fyne.Do(func() { a.txActive.Set(true) }) //nolint:errcheck
					}
				}
				if evt.Frame != nil {
					a.heard.frame(*evt.Frame, evt.Direction == router.DirRX)
					if evt.Direction == router.DirRX {
						setRX(true)
						rxTimer.Reset(rxTimeoutDur)
					}
					if evt.Frame.End {
						if evt.Direction == router.DirRX {
							rxTimer.Stop()
							setRX(false)
						} else {
							fyne.Do(func() { a.txActive.Set(false) }) //nolint:errcheck
						}
					}
				}

			case <-rxTimer.C:
				log.Printf("ui: RX audio stopped — clearing indicator")
				setRX(false)
				a.heard.endAll(true)
			}
		}
	}()
}

func (a *App) shutdown() {
	a.disconnect()
	a.closeRadio()
	if a.irc != nil {
		a.irc.Stop()
	}
	if err := config.Save(a.cfg); err != nil {
		_ = err // best-effort save on exit
	}
}

// buildMyCall constructs the full 8-char D-STAR gateway callsign from the
// stored base callsign and suffix letter (e.g. "KR4GCQ" + "D" → "KR4GCQ D").
func buildMyCall(callsign, suffix string) string {
	s := strings.ToUpper(suffix)
	if len(s) != 1 || (s[0] != ' ' && (s[0] < 'A' || s[0] > 'Z')) {
		s = " "
	}
	base := strings.ToUpper(strings.TrimSpace(callsign))
	if len(base) > 7 {
		base = base[:7]
	}
	return fmt.Sprintf("%-7s%s", base, s)
}
