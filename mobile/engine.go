// Package mobile is the RefConnect core for the Android app, bound to
// Kotlin with `gomobile bind` (see android/README.md). It links a radio,
// whose USB serial port or Bluetooth socket the app opens and passes in as
// a SerialPort, to a reflector or repeater gateway, reusing the desktop app's protocol
// clients, router and Last Heard list.
//
// Only gomobile-friendly types cross the API: strings, bools, int32,
// []byte, and the Listener and SerialPort interfaces implemented in Kotlin.
// Listener methods are called on Go goroutines and must not block.
package mobile

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/S7R4nG3/refconnect/internal/config"
	"github.com/S7R4nG3/refconnect/internal/heard"
	"github.com/S7R4nG3/refconnect/internal/ircddb"
	"github.com/S7R4nG3/refconnect/internal/linkstats"
	"github.com/S7R4nG3/refconnect/internal/protocol"
	"github.com/S7R4nG3/refconnect/internal/protocol/dcs"
	"github.com/S7R4nG3/refconnect/internal/protocol/dextra"
	"github.com/S7R4nG3/refconnect/internal/protocol/dplus"
	"github.com/S7R4nG3/refconnect/internal/protocol/xlx"
	"github.com/S7R4nG3/refconnect/internal/radio"
	"github.com/S7R4nG3/refconnect/internal/router"
)

// Link states passed to Listener.OnLinkState.
const (
	LinkDisconnected int32 = 0
	LinkConnecting   int32 = 1
	LinkConnected    int32 = 2
	LinkError        int32 = 3
)

// Radio states passed to Listener.OnRadioState.
const (
	RadioClosed    int32 = 0
	RadioOpen      int32 = 1 // open, no reply from the radio yet
	RadioAnswering int32 = 2 // the radio is answering polls
	RadioSilent    int32 = 3 // no reply: not in DV Gateway Terminal / Reflector TERM mode?
	RadioLost      int32 = 4 // closed because the port failed or the radio stopped answering
)

// Radio Check states passed to Listener.OnRadioCheck.
const (
	CheckIdle      int32 = 0 // no check: never armed, finished or cancelled
	CheckArmed     int32 = 1 // waiting for the radio's next transmission
	CheckRecording int32 = 2 // recording it (not sent anywhere)
	CheckPlaying   int32 = 3 // playing it back to the radio
)

// txText is the slow-data text message sent with each transmission, as on
// the desktop app.
const txText = "RefConnect by N4VR"

// rxTimeout clears the RX indicator when reflector voice stops without an
// end-of-stream frame.
const rxTimeout = 1500 * time.Millisecond

// statsInterval is how often OnLinkStats reports the link's health, as the
// desktop app refreshes its indicator.
var statsInterval = time.Second

// Listener receives the engine's state changes. Implemented in Kotlin.
type Listener interface {
	// OnLog is an activity log line (no timestamp).
	OnLog(line string)
	// OnLinkState reports the reflector link state (Link*) with a description.
	OnLinkState(state int32, text string)
	// OnRadioState reports the radio state (Radio*) with a description.
	OnRadioState(state int32, text string)
	// OnActivity reports whether voice is arriving from the reflector (rx)
	// and whether the radio is transmitting (tx).
	OnActivity(rx, tx bool)
	// OnHeard passes the Last Heard list, newest first, as a JSON array of
	// {"time","call","target","message","net","active"} objects.
	OnHeard(rowsJSON string)
	// OnLinkStats reports the link's health once a second from link-up
	// until Disconnect, as a JSON object (see linkStatsJSON). A quality of
	// 0 (unknown) means there is no link to measure: hide the indicator.
	OnLinkStats(statsJSON string)
	// OnRadioCheck reports a Radio Check's progress (Check*). It returns to
	// CheckIdle when the check finishes, fails or is cancelled; the log says
	// which.
	OnRadioCheck(state int32)
}

// LinkConfig describes the reflector or repeater gateway to link to. Make
// one with NewLinkConfig and set its fields from Kotlin.
type LinkConfig struct {
	// Name is shown in the log and status, e.g. "REF001 C".
	Name string
	// Protocol is "DPlus", "DExtra", "XLX" or "DCS".
	Protocol string
	Host     string
	Port     int32
	// Module is the module letter, "A"–"Z".
	Module string
	// TargetCall is the reflector or repeater callsign without module,
	// e.g. "REF001" or "W4ABC".
	TargetCall string
	// Repeater links to a repeater's gateway instead of a reflector.
	Repeater bool
	// Callsign and Suffix make the station's gateway callsign, e.g.
	// "N4VR" + "D" = "N4VR    D".
	Callsign string
	Suffix   string
}

// NewLinkConfig returns an empty LinkConfig.
func NewLinkConfig() *LinkConfig { return &LinkConfig{} }

// link is a validated LinkConfig.
type link struct {
	name     string
	proto    protocol.Protocol
	cfg      protocol.Config
	call     string // reflector or repeater callsign, upper case, no module
	module   byte
	repeater bool
}

// Check reports what is wrong with the settings, so the app can refuse
// Connect before opening the radio. Connect checks them again.
func (c *LinkConfig) Check() error {
	_, err := c.validate()
	return err
}

func (c *LinkConfig) validate() (link, error) {
	l := link{
		name:     strings.TrimSpace(c.Name),
		proto:    protocol.Protocol(c.Protocol),
		call:     strings.ToUpper(strings.TrimSpace(c.TargetCall)),
		repeater: c.Repeater,
	}
	switch l.proto {
	case protocol.ProtoDPlus, protocol.ProtoDExtra, protocol.ProtoXLX, protocol.ProtoDCS:
	default:
		return l, fmt.Errorf("unknown protocol %q", c.Protocol)
	}
	host := strings.TrimSpace(c.Host)
	if host == "" {
		return l, errors.New("host is required")
	}
	if c.Port <= 0 || c.Port > 65535 {
		return l, fmt.Errorf("port %d is out of range", c.Port)
	}
	mod := strings.ToUpper(strings.TrimSpace(c.Module))
	if len(mod) != 1 || mod[0] < 'A' || mod[0] > 'Z' {
		return l, fmt.Errorf("module %q must be a letter A–Z", c.Module)
	}
	l.module = mod[0]
	if l.call == "" || len(l.call) > 7 || strings.Contains(l.call, " ") {
		return l, fmt.Errorf("reflector/repeater callsign %q is invalid", c.TargetCall)
	}
	call := strings.TrimSpace(c.Callsign)
	if call == "" || strings.EqualFold(call, "N0CALL") {
		return l, errors.New("set your callsign first")
	}
	if l.name == "" {
		l.name = l.call + " " + mod
	}
	l.cfg = protocol.Config{
		Host:     host,
		Port:     uint16(c.Port),
		Module:   l.module,
		MyCall:   config.GatewayCall(call, c.Suffix),
		Protocol: l.proto,
	}
	if l.repeater {
		l.cfg.TargetCall = l.call
	}
	return l, nil
}

// A reflector that answers BUSY usually still holds our previous link (the
// app was killed, or reconnected straight after unlinking) and drops it
// once its keepalives stop, so Connect waits and tries again. Vars so tests
// can shorten them.
var (
	busyRetryWait = 15 * time.Second
	busyRetries   = 4
)

// newReflector returns the protocol client for p; a var so tests can link
// to a fake reflector.
var newReflector = func(p protocol.Protocol) protocol.Reflector {
	switch p {
	case protocol.ProtoDExtra:
		return dextra.New()
	case protocol.ProtoDPlus:
		return dplus.New()
	case protocol.ProtoXLX:
		return xlx.New()
	case protocol.ProtoDCS:
		return dcs.New()
	}
	return nil
}

// Engine links one radio to one reflector. Its methods are safe to call
// from any thread.
type Engine struct {
	l Listener

	mu     sync.Mutex
	radio  radio.RadioInterface // nil when closed
	stream *portStream
	ref    protocol.Reflector // nil when not linking or linked
	linked bool               // ref finished connecting
	link   link
	irc    *ircddb.Client
	ircEnd chan struct{} // closed when irc stops; ends its event forwarder
	rt     *router.Router
	gen    uint64 // bumped by Connect and Disconnect, to spot stale goroutines

	// statsMu orders OnLinkStats calls, so a poll in flight can't report a
	// link after Disconnect has cleared the indicator.
	statsMu sync.Mutex

	// Radio Check: armed is taken by the router at the next transmission's
	// header; check is the state last reported to OnRadioCheck.
	checkArmed atomic.Bool
	checkMu    sync.Mutex
	check      int32

	heard heard.List
}

// NewEngine returns an Engine reporting to l.
func NewEngine(l Listener) *Engine {
	e := &Engine{l: l}
	e.heard.OnChange = e.sendHeard
	return e
}

func (e *Engine) logf(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	log.Print("mobile: " + msg)
	e.l.OnLog(msg)
}

// OpenRadio starts the DV Gateway Terminal protocol on an open serial
// port; name is shown in the log. Feed the bytes read from the port to
// Feed, and call PortGone if it fails or the radio is unplugged.
func (e *Engine) OpenRadio(p SerialPort, name string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.radio != nil {
		return errors.New("radio is already open")
	}
	s := newPortStream(p)
	r := radio.NewSerialRadio()
	r.OnResponding = func(ok bool) {
		if ok {
			e.l.OnRadioState(RadioAnswering, "Radio answering")
		} else {
			e.l.OnRadioState(RadioSilent, "No reply from the radio — is it in DV Gateway Terminal mode?")
			e.logf("No reply from the radio for 5 s. On the IC-705: MENU > 2 > DV GW > Gateway Select = External Gateway (USB (B)), then MENU > 2 > DV GW > <<Terminal Mode>>.")
		}
	}
	// OpenStream writes the init flush, so feed must already be possible:
	// the pipe accepts writes as soon as readLoop starts reading.
	if err := r.OpenStream(s, radio.Config{Port: name}); err != nil {
		s.Close() //nolint:errcheck
		return err
	}
	e.radio, e.stream = r, s
	e.l.OnRadioState(RadioOpen, "Radio open on "+name)
	e.logf("Radio opened on %s", name)
	e.startRouterLocked()
	return nil
}

// OpenMMDVMRadio starts the MMDVM protocol (Kenwood TH-D75 in Reflector
// TERM mode) on an open port: a Bluetooth socket, or a USB serial port at
// 115200 8N1. It returns at once and the handshake runs in the background,
// so start feeding the port's bytes to Feed straight away. If the link
// fails or the radio stops answering, the radio closes with RadioLost and
// the app may open a new port to reconnect.
func (e *Engine) OpenMMDVMRadio(p SerialPort, name string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.radio != nil {
		return errors.New("radio is already open")
	}
	s := newPortStream(p)
	r := radio.NewMMDVMRadio()
	r.Notify = func(msg string) { e.logf("%s", msg) }
	r.OnResponding = func(ok bool) {
		if ok {
			e.l.OnRadioState(RadioAnswering, "Radio answering")
		} else if e.current(r) {
			e.l.OnRadioState(RadioSilent, "No reply from the radio — is it in Reflector TERM mode?")
			e.logf("No reply from the radio. On the TH-D75: Menu 985 (DV Gateway interface) = Bluetooth or USB to match the connection, then Menu 650 = Reflector TERM Mode.")
		}
	}
	r.OnLost = func(reason string) {
		if e.current(r) { // not after PortGone, which closed it already
			e.logf("%s", reason)
			e.closeRadio(RadioLost, "Radio connection lost")
		}
	}
	if err := r.OpenStream(s, radio.Config{Port: name}); err != nil {
		s.Close() //nolint:errcheck
		return err
	}
	e.radio, e.stream = r, s
	e.l.OnRadioState(RadioOpen, "Radio open on "+name)
	e.logf("Radio opened on %s", name)
	e.startRouterLocked()
	return nil
}

// current reports whether r is still the open radio.
func (e *Engine) current(r radio.RadioInterface) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.radio == r
}

// Feed passes bytes read from the serial port to the radio. It blocks
// until they are taken, and is a no-op when the radio is closed.
func (e *Engine) Feed(data []byte) {
	e.mu.Lock()
	s := e.stream
	e.mu.Unlock()
	if s != nil {
		s.feed(data) //nolint:errcheck // closed: the radio is going away
	}
}

// PortGone reports that the serial port failed or the radio was
// unplugged, and closes the radio.
func (e *Engine) PortGone() {
	e.mu.Lock()
	s := e.stream
	e.mu.Unlock()
	if s == nil {
		return
	}
	s.gone()
	e.logf("Radio disconnected.")
	e.closeRadio(RadioLost, "Radio disconnected")
}

// CloseRadio stops routing and closes the radio and its port.
func (e *Engine) CloseRadio() { e.closeRadio(RadioClosed, "Radio closed") }

// closeRadio closes the radio, reporting state (RadioClosed or RadioLost).
func (e *Engine) closeRadio(state int32, text string) {
	e.mu.Lock()
	if e.radio == nil {
		e.mu.Unlock()
		return
	}
	if e.rt != nil {
		e.rt.Stop()
		e.rt = nil
	}
	r := e.radio
	e.radio, e.stream = nil, nil
	e.mu.Unlock()

	r.Close() //nolint:errcheck
	e.checkArmed.Store(false)
	e.setCheck(CheckIdle) // a check can't outlive its radio
	e.heard.EndAll(false)
	e.l.OnActivity(false, false)
	e.l.OnRadioState(state, text)
	if state == RadioClosed {
		e.logf("Radio closed.")
	}
}

// Connect starts linking to a reflector or repeater gateway and returns at
// once; progress is reported through OnLinkState. It fails if the config is
// invalid or a link is already up or in progress.
func (e *Engine) Connect(c *LinkConfig) error {
	if c == nil {
		return errors.New("no link config")
	}
	lk, err := c.validate()
	if err != nil {
		return err
	}

	e.mu.Lock()
	if e.ref != nil {
		e.mu.Unlock()
		return errors.New("already linked; disconnect first")
	}
	e.gen++
	gen := e.gen
	ref := newReflector(lk.proto)
	disarmed := e.checkArmed.Swap(false) // Radio Check runs unlinked only
	e.ref, e.linked, e.link = ref, false, lk

	// ircDDB registration is what makes the callsign show as heard on
	// reflector dashboards. On a repeater link the repeater's gateway does
	// it instead.
	var irc *ircddb.Client
	if !lk.repeater {
		irc = ircddb.New(lk.cfg.MyCall)
		end := make(chan struct{})
		e.irc, e.ircEnd = irc, end
		irc.Start()
		go func() { // irc never closes Events
			for {
				select {
				case evt := <-irc.Events():
					e.logf("ircDDB: %s", evt.Message)
				case <-end:
					return
				}
			}
		}()
	}
	e.mu.Unlock()
	if disarmed {
		e.setCheck(CheckIdle)
	}

	e.logf("Connecting to %s (%s:%d module %c) via %s…", lk.name, lk.cfg.Host, lk.cfg.Port, lk.module, lk.proto)
	e.l.OnLinkState(LinkConnecting, "Connecting to "+lk.name+"…")

	go func() {
		if irc != nil && !irc.WaitRegistered(30*time.Second) {
			log.Printf("mobile: ircDDB did not register within 30s, proceeding anyway")
		}
		if e.stale(gen) {
			return
		}
		err := ref.Connect(lk.cfg)
		for attempt := 1; errors.Is(err, dplus.ErrModuleBusy) && attempt <= busyRetries; attempt++ {
			if !e.waitBusy(gen, lk.name, attempt) {
				return // Disconnect ran while waiting
			}
			// A fresh client: the failed one's event queue still holds
			// its error, which would be reported once linked.
			ref = newReflector(lk.proto)
			e.mu.Lock()
			if e.gen != gen {
				e.mu.Unlock()
				return
			}
			e.ref = ref
			e.mu.Unlock()
			err = ref.Connect(lk.cfg)
		}
		if err != nil {
			e.mu.Lock()
			current := e.gen == gen
			if current {
				e.ref = nil
				e.stopIRCLocked()
			}
			e.mu.Unlock()
			if current {
				e.logf("Connect failed: %v", err)
				e.l.OnLinkState(LinkError, "Error: "+err.Error())
			}
			return
		}

		e.mu.Lock()
		if e.gen != gen { // Disconnect ran while connecting
			e.mu.Unlock()
			ref.Disconnect() //nolint:errcheck
			return
		}
		e.linked = true
		if e.radio != nil {
			e.startRouterLocked()
		}
		e.mu.Unlock()

		e.logf("Linked to %s", lk.name)
		e.l.OnLinkState(LinkConnected, "Connected — "+lk.name)
		go e.pollLinkStats(gen, ref)

		// The client queued its own Connecting/Connected events during
		// Connect; the two lines above already reported those, so skip
		// them. Later events (link lost, traffic resumed) go through.
		handshake := true
		for evt := range ref.Events() {
			if e.stale(gen) {
				continue // drain until Disconnect closes the channel
			}
			if handshake {
				if evt.State == protocol.StateConnecting {
					continue
				}
				handshake = false
				if evt.State == protocol.StateConnected {
					continue
				}
			}
			e.logf("%s", evt.Message)
			e.l.OnLinkState(linkState(evt.State), evt.Message)
		}
	}()
	return nil
}

// Disconnect unlinks from the reflector. The radio stays open.
func (e *Engine) Disconnect() {
	e.mu.Lock()
	ref := e.ref
	if ref == nil {
		e.mu.Unlock()
		return
	}
	e.gen++
	gen := e.gen
	e.ref, e.linked = nil, false
	if e.rt != nil {
		e.rt.Stop()
		e.rt = nil
	}
	e.stopIRCLocked()
	if e.radio != nil {
		e.startRouterLocked() // keep draining the radio, unlinked
	}
	e.mu.Unlock()

	if err := ref.Disconnect(); err != nil {
		e.logf("Disconnect error: %v", err)
	}
	e.heard.EndAll(true)
	e.l.OnActivity(false, false)
	e.sendLinkStats(gen, linkstats.Snapshot{}) // hides the indicator
	e.l.OnLinkState(LinkDisconnected, "Disconnected")
	e.logf("Disconnected.")
}

// Shutdown disconnects and closes the radio.
func (e *Engine) Shutdown() {
	e.Disconnect()
	e.CloseRadio()
}

// waitBusy reports a BUSY answer and waits busyRetryWait before retry
// attempt (of busyRetries). It returns false if Disconnect ran meanwhile.
// The link stays Connecting throughout, so the app keeps the session.
func (e *Engine) waitBusy(gen uint64, name string, attempt int) bool {
	secs := int(busyRetryWait.Round(time.Second) / time.Second)
	e.logf("%s module busy — the reflector may still hold an earlier link. Retrying in %ds (%d of %d)…", name, secs, attempt, busyRetries)
	e.l.OnLinkState(LinkConnecting, fmt.Sprintf("%s busy — retrying in %ds (%d of %d)…", name, secs, attempt, busyRetries))
	deadline := time.Now().Add(busyRetryWait)
	for time.Now().Before(deadline) {
		if e.stale(gen) {
			return false
		}
		time.Sleep(min(100*time.Millisecond, time.Until(deadline)))
	}
	return !e.stale(gen)
}

// pollLinkStats reports ref's health every statsInterval until the link
// generation gen ends. It keeps going while the link is lost and the client
// retries, so the indicator turns red rather than vanishing.
func (e *Engine) pollLinkStats(gen uint64, ref protocol.Reflector) {
	r, ok := ref.(linkstats.Reporter)
	if !ok {
		return
	}
	t := time.NewTicker(statsInterval)
	defer t.Stop()
	for {
		var s linkstats.Snapshot // Unknown once the client gives up
		if ref.State() != protocol.StateDisconnected {
			s = r.LinkStats()
		}
		e.sendLinkStats(gen, s)
		<-t.C
		if e.stale(gen) {
			return
		}
	}
}

// sendLinkStats passes s to the listener unless a newer link generation
// than gen has started; Disconnect passes its own generation.
func (e *Engine) sendLinkStats(gen uint64, s linkstats.Snapshot) {
	e.statsMu.Lock()
	defer e.statsMu.Unlock()
	if e.stale(gen) {
		return
	}
	e.l.OnLinkStats(linkStatsJSON(s))
}

// linkStatsBin is one bar of the loss graph: the packets expected and lost
// in a linkstats.HistoryBin, the quality of that loss rate (0 with nothing
// expected), and whether it rests on too few packets to trust (drawn faded).
type linkStatsBin struct {
	Expected int   `json:"expected"`
	Lost     int   `json:"lost"`
	Quality  int32 `json:"quality"`
	Sparse   bool  `json:"sparse"`
}

// linkStatsJSON is the OnLinkStats form of s: {"quality" (0 unknown, then
// 1 good to 4 bad), "label" ("Good"…), "summary" (the numbers behind it),
// "history" (linkstats.HistoryBins linkStatsBins, oldest first)}.
func linkStatsJSON(s linkstats.Snapshot) string {
	out := struct {
		Quality int32          `json:"quality"`
		Label   string         `json:"label"`
		Summary string         `json:"summary"`
		History []linkStatsBin `json:"history"`
	}{Quality: int32(s.Quality), Label: s.Quality.String(), History: []linkStatsBin{}}
	if s.Quality == linkstats.Unknown {
		b, _ := json.Marshal(out)
		return string(b)
	}
	out.Summary = s.Summary()
	for _, h := range s.History {
		bin := linkStatsBin{Expected: h.Expected, Lost: h.Lost}
		if h.Expected > 0 {
			bin.Quality = int32(linkstats.LossQuality(h.Loss()))
			bin.Sparse = h.Expected < linkstats.MinSample
		}
		out.History = append(out.History, bin)
	}
	b, _ := json.Marshal(out)
	return string(b)
}

func (e *Engine) stale(gen uint64) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.gen != gen
}

func (e *Engine) stopIRCLocked() {
	if e.irc != nil {
		e.irc.Stop()
		close(e.ircEnd)
		e.irc, e.ircEnd = nil, nil
	}
}

func linkState(s protocol.LinkState) int32 {
	switch s {
	case protocol.StateConnecting:
		return LinkConnecting
	case protocol.StateConnected:
		return LinkConnected
	case protocol.StateError:
		return LinkError
	}
	return LinkDisconnected
}

// startRouterLocked (re)starts the router between the open radio and the
// reflector, or the radio alone while unlinked (its transmissions are then
// dropped). e.mu must be held.
func (e *Engine) startRouterLocked() {
	if e.rt != nil {
		e.rt.Stop()
	}
	var ref protocol.Reflector
	cfg := router.Config{
		DropTXWhenDisconnected: true,
		TXText:                 txText,
		// No APRS on Android yet: keep the radio's own GPS off the air,
		// as the desktop app does with APRS disabled.
		HidePosition: func() bool { return true },
		RadioCheck:   func() bool { return e.checkArmed.CompareAndSwap(true, false) },
	}
	if e.linked {
		ref = e.ref
		cfg.MyCall = e.link.cfg.MyCall
		cfg.ReflectorModule = e.link.module
		cfg.ReflectorCall = e.link.call
		cfg.Repeater = e.link.repeater
		cfg.Protocol = e.link.proto
		e.heard.SetLink(e.link.call, e.link.module)
	} else {
		e.heard.SetLink("", 0)
	}
	rt := router.New(e.radio, ref, cfg)
	e.rt = rt
	rt.Start()
	go e.routerEvents(rt, e.irc)
}

// routerEvents feeds router events to the Last Heard list and listener
// until rt stops. It must not take e.mu (Stop is called with it held while
// the router may be waiting to hand over an event).
func (e *Engine) routerEvents(rt *router.Router, irc *ircddb.Client) {
	rxTimer := time.NewTimer(rxTimeout)
	rxTimer.Stop()
	defer rxTimer.Stop()
	var rx, tx bool
	set := func(r, t bool) {
		if r != rx || t != tx {
			rx, tx = r, t
			e.l.OnActivity(rx, tx)
		}
	}
	for {
		select {
		case evt, ok := <-rt.Events():
			if !ok {
				return
			}
			if evt.Check != router.CheckNone {
				if evt.Note != "" {
					e.logf("%s", evt.Note)
				}
				e.setCheck(checkStates[evt.Check])
				continue
			}
			if evt.Err != nil {
				e.logf("Router error: %v", evt.Err)
				continue
			}
			if evt.Note != "" {
				e.logf("%s", evt.Note)
			}
			isRX := evt.Direction == router.DirRX
			if h := evt.Header; h != nil {
				e.heard.Start(*h, isRX, time.Now())
				dir := "RX"
				if !isRX {
					dir = "TX"
					if irc != nil {
						irc.AnnounceUser(*h, txText)
					}
					set(rx, true)
				}
				e.logf("%s header: %s → %s", dir, strings.TrimSpace(h.MyCall), strings.TrimSpace(h.YourCall))
			}
			if f := evt.Frame; f != nil {
				e.heard.Frame(*f, isRX)
				if isRX {
					set(true, tx)
					rxTimer.Reset(rxTimeout)
				}
				if f.End {
					if isRX {
						rxTimer.Stop()
						set(false, tx)
					} else {
						set(rx, false)
					}
				}
			}
		case <-rxTimer.C:
			set(false, tx)
			e.heard.EndAll(true)
		}
	}
}

// checkStates maps the router's Radio Check events to Check* states.
var checkStates = map[router.CheckState]int32{
	router.CheckRecording: CheckRecording,
	router.CheckPlaying:   CheckPlaying,
	router.CheckDone:      CheckIdle,
}

// ArmRadioCheck arms a Radio Check: the radio's next transmission is
// recorded instead of sent anywhere, then played back to the radio so the
// user hears how they sound. The radio must be open and no link up or in
// progress. Progress is reported through OnRadioCheck; the app closes the
// radio again when the check returns to CheckIdle.
func (e *Engine) ArmRadioCheck() error {
	e.mu.Lock()
	switch {
	case e.radio == nil:
		e.mu.Unlock()
		return errors.New("the radio isn't open")
	case e.ref != nil:
		e.mu.Unlock()
		return errors.New("disconnect first: Radio Check runs without a link")
	}
	e.checkArmed.Store(true)
	e.mu.Unlock()
	e.setCheck(CheckArmed)
	e.logf("Radio Check armed: key up and talk. Your transmission plays back on your radio as soon as you unkey.")
	return nil
}

// CancelRadioCheck disarms a Radio Check. One already recording or playing
// back stops when the app closes the radio.
func (e *Engine) CancelRadioCheck() {
	e.checkArmed.Store(false)
	e.setCheck(CheckIdle)
}

// setCheck reports a Radio Check state, unless it is the one last reported.
func (e *Engine) setCheck(state int32) {
	e.checkMu.Lock()
	defer e.checkMu.Unlock()
	if e.check == state {
		return
	}
	e.check = state
	e.l.OnRadioCheck(state)
}

// heardRow is the JSON form of a Last Heard row passed to OnHeard.
type heardRow struct {
	Time    string `json:"time"`
	Call    string `json:"call"`
	Target  string `json:"target"`
	Message string `json:"message"`
	Net     bool   `json:"net"`
	Active  bool   `json:"active"`
}

func (e *Engine) sendHeard() {
	rows := e.heard.Rows()
	out := make([]heardRow, len(rows))
	for i, r := range rows {
		out[i] = heardRow{r.Time, r.Callsign, r.Target, r.Message, r.Net, r.Active}
	}
	b, err := json.Marshal(out)
	if err != nil {
		return
	}
	e.l.OnHeard(string(b))
}
