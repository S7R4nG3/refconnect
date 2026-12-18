// Package session runs a RefConnect session: one radio linked to a reflector
// or repeater gateway. It owns the protocol client, ircDDB registration, the
// router, the Last Heard list, link-health polling and Radio Check, and is
// shared by the desktop UI (internal/ui) and the Android core (mobile), which
// each adapt its Listener to their own front end.
//
// The front end opens the radio (a serial port, or a stream handed in from
// Android) and passes it to AttachRadio; the session closes it.
package session

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/S7R4nG3/refconnect/internal/aprs"
	"github.com/S7R4nG3/refconnect/internal/config"
	"github.com/S7R4nG3/refconnect/internal/dstar"
	"github.com/S7R4nG3/refconnect/internal/heard"
	"github.com/S7R4nG3/refconnect/internal/ircddb"
	"github.com/S7R4nG3/refconnect/internal/linkstats"
	"github.com/S7R4nG3/refconnect/internal/protocol"
	"github.com/S7R4nG3/refconnect/internal/protocol/dcs"
	"github.com/S7R4nG3/refconnect/internal/protocol/dextra"
	"github.com/S7R4nG3/refconnect/internal/protocol/dplus"
	"github.com/S7R4nG3/refconnect/internal/radio"
	"github.com/S7R4nG3/refconnect/internal/router"
)

// LinkState is the reflector link's state, as reported to Listener.LinkState.
type LinkState int

const (
	LinkDisconnected LinkState = iota
	LinkConnecting
	LinkConnected
	LinkError
)

// RadioState is the radio's state, as reported to Listener.RadioState. The
// session reports Open, Closed and Lost; front ends that watch the radio's
// replies report Answering and Silent themselves.
type RadioState int

const (
	RadioClosed    RadioState = iota
	RadioOpen                 // open, no reply from the radio yet
	RadioAnswering            // the radio is answering
	RadioSilent               // no reply: not in gateway/terminal mode?
	RadioLost                 // closed because the port failed or the radio stopped answering
)

// CheckState is a Radio Check's progress, as reported to Listener.RadioCheck.
type CheckState int

const (
	CheckIdle      CheckState = iota // no check: never armed, finished or cancelled
	CheckArmed                       // waiting for the radio's next transmission
	CheckRecording                   // recording it (not sent anywhere)
	CheckPlaying                     // playing it back to the radio
)

// DefaultTXText is the slow-data text message sent with each transmission
// whose radio sends no TX message of its own.
const DefaultTXText = "RefConnect by N4VR"

// rxTimeout clears the RX indicator when reflector voice stops without an
// end-of-stream frame.
const rxTimeout = 1500 * time.Millisecond

// Listener receives the session's state changes. Its methods are called on
// the session's goroutines and must not block or call back into the
// Session synchronously.
type Listener interface {
	// Log is an activity log line (no timestamp).
	Log(msg string)
	// LinkState reports the reflector link's state with a description. A
	// LinkConnected description always starts with "Connected".
	LinkState(state LinkState, text string)
	// RadioState reports the radio's state with a description.
	RadioState(state RadioState, text string)
	// Activity reports whether voice is arriving from the reflector (rx)
	// and whether the radio is transmitting (tx).
	Activity(rx, tx bool)
	// Heard passes the Last Heard list, newest first, after every change.
	Heard(rows []heard.Row)
	// LinkStats reports the link's health every Options.StatsInterval from
	// link-up until Disconnect, which reports an Unknown snapshot (no link:
	// hide the indicator).
	LinkStats(s linkstats.Snapshot)
	// RadioCheck reports a Radio Check's progress. It returns to CheckIdle
	// when the check finishes, fails or is cancelled; the log says which.
	RadioCheck(state CheckState)
}

// Options tune a Session. The zero value is usable.
type Options struct {
	// TXText is the slow-data text message sent with each transmission
	// whose radio sends no TX message of its own (see router.Config.TXText);
	// "" sends DefaultTXText.
	TXText string
	// DPRS, if set, returns the TNC2 APRS position packet to embed in
	// transmissions (see router.Config.DPRS), given the GPS cache the radio's
	// own fixes are decoded into.
	DPRS func(gps *aprs.Cache) (tnc2 string, ok bool)
	// HidePosition reports whether to keep the station's position off the
	// air (router.Config.HidePosition). nil hides it always.
	HidePosition func() bool

	// NewReflector returns the protocol client for a link; nil uses
	// NewReflector. Tests link to fakes through it.
	NewReflector func(protocol.Protocol) protocol.Reflector
	// A reflector that answers BUSY usually still holds our previous link
	// (the app was killed, or reconnected straight after unlinking) and
	// drops it once its keepalives stop, so Connect waits BusyRetryWait
	// (default 15 s) and tries again, up to BusyRetries (default 4) times.
	BusyRetryWait time.Duration
	BusyRetries   int
	// StatsInterval is how often LinkStats reports the link's health
	// (default 1 s).
	StatsInterval time.Duration

	// XLXOrigin, if set, looks up an XLX reflector's address in the XLX
	// registry (xlx.LookupOrigin), to suggest it after a failed link (see
	// xlxOriginHint). It's an option because the registry client links Go's
	// HTTP and TLS stacks, several MB the Android app does without.
	XLXOrigin func(ctx context.Context, reflector string) (ip string, err error)
}

// NewReflector returns the protocol client for p, or nil for an unknown
// protocol. "XLX" is a legacy name: XLX reflectors are linked with DExtra.
func NewReflector(p protocol.Protocol) protocol.Reflector {
	switch p {
	case protocol.ProtoDExtra, protocol.ProtoXLX:
		return dextra.New()
	case protocol.ProtoDPlus:
		return dplus.New()
	case protocol.ProtoDCS:
		return dcs.New()
	}
	return nil
}

// LinkConfig describes the reflector or repeater gateway to link to.
type LinkConfig struct {
	// Name is shown in the log and status, e.g. "REF001 C"; "" uses
	// TargetCall and Module.
	Name string
	// Protocol is "DPlus", "DExtra", "DCS" or the legacy "XLX" (DExtra).
	Protocol string
	Host     string
	Port     int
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

// link is a validated LinkConfig.
type link struct {
	name     string
	proto    protocol.Protocol
	cfg      protocol.Config
	call     string // reflector or repeater callsign, upper case, no module
	module   byte
	repeater bool
}

// Validate reports what is wrong with the settings, so a front end can
// refuse Connect before opening the radio. Connect checks them again.
func (c LinkConfig) Validate() error {
	_, err := c.validate()
	return err
}

func (c LinkConfig) validate() (link, error) {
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

// Session links one radio to one reflector. Its methods are safe to call
// from any goroutine.
type Session struct {
	l Listener
	o Options

	mu     sync.Mutex
	radio  radio.RadioInterface // nil when closed
	ref    protocol.Reflector   // nil when not linking or linked
	linked bool                 // ref finished connecting
	link   link
	irc    *ircddb.Client
	ircEnd chan struct{} // closed when irc stops; ends its event forwarder
	rt     *router.Router
	gen    uint64 // bumped by Connect and Disconnect, to spot stale goroutines

	// notifyMu orders a link generation's reports (link state, link stats
	// and its log lines) against Disconnect's, so a goroutine of a link
	// that has been disconnected can't report it afterwards.
	notifyMu sync.Mutex

	// Radio Check: armed is taken by the router at the next transmission's
	// header; check is the state last reported to RadioCheck.
	checkArmed atomic.Bool
	checkMu    sync.Mutex
	check      CheckState

	heard heard.List
}

// New returns a Session reporting to l.
func New(l Listener, o Options) *Session {
	if o.TXText == "" {
		o.TXText = DefaultTXText
	}
	if o.NewReflector == nil {
		o.NewReflector = NewReflector
	}
	if o.BusyRetryWait <= 0 {
		o.BusyRetryWait = 15 * time.Second
	}
	if o.BusyRetries <= 0 {
		o.BusyRetries = 4
	}
	if o.StatsInterval <= 0 {
		o.StatsInterval = time.Second
	}
	s := &Session{l: l, o: o}
	s.heard.OnChange = func() { s.l.Heard(s.heard.Rows()) }
	return s
}

// Logf writes an activity log line, to the listener and the log file.
func (s *Session) Logf(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	log.Print("session: " + msg)
	s.l.Log(msg)
}

// AttachRadio takes over an open radio, named in the log (e.g. its port),
// and starts routing it: to the reflector once linked, until then on its
// own (its transmissions are dropped, except a Radio Check). The session
// closes the radio in CloseRadio or LoseRadio.
func (s *Session) AttachRadio(r radio.RadioInterface, name string) error {
	s.mu.Lock()
	if s.radio != nil {
		s.mu.Unlock()
		return errors.New("radio is already open")
	}
	s.radio = r
	s.startRouterLocked()
	s.mu.Unlock()
	s.l.RadioState(RadioOpen, "Radio open on "+name)
	s.Logf("Radio opened on %s", name)
	return nil
}

// RadioOpen reports whether a radio is attached.
func (s *Session) RadioOpen() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.radio != nil
}

// CurrentRadio reports whether r is the attached radio.
func (s *Session) CurrentRadio(r radio.RadioInterface) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.radio == r
}

// CloseRadio stops routing and closes the radio. The link stays up.
func (s *Session) CloseRadio() { s.closeRadio(nil, RadioClosed, "Radio closed") }

// LoseRadio closes r, reporting RadioLost with text, because its port
// failed or it stopped answering; nil means the attached radio. It is a
// no-op if r has already been closed.
func (s *Session) LoseRadio(r radio.RadioInterface, text string) {
	s.closeRadio(r, RadioLost, text)
}

func (s *Session) closeRadio(want radio.RadioInterface, state RadioState, text string) {
	s.mu.Lock()
	if s.radio == nil || (want != nil && s.radio != want) {
		s.mu.Unlock()
		return
	}
	if s.rt != nil {
		s.rt.Stop()
		s.rt = nil
	}
	r := s.radio
	s.radio = nil
	s.mu.Unlock()

	r.Close() //nolint:errcheck
	s.checkArmed.Store(false)
	s.setCheck(CheckIdle) // a check can't outlive its radio
	s.heard.EndAll(false)
	s.l.Activity(false, false)
	s.l.RadioState(state, text)
	if state == RadioClosed {
		s.Logf("Radio closed.")
	}
}

// Linked reports whether a link is up (connected, not still connecting).
func (s *Session) Linked() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.linked
}

// GPS returns the cache of GPS fixes decoded from the radio's transmissions,
// or nil while no radio is open.
func (s *Session) GPS() *aprs.Cache {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.rt == nil {
		return nil
	}
	return s.rt.GPS()
}

// HeardRows returns the Last Heard list, newest first.
func (s *Session) HeardRows() []heard.Row { return s.heard.Rows() }

// Connect starts linking to a reflector or repeater gateway and returns at
// once; progress is reported through LinkState. It fails if the config is
// invalid or a link is already up or in progress.
func (s *Session) Connect(c LinkConfig) error {
	lk, err := c.validate()
	if err != nil {
		return err
	}

	s.mu.Lock()
	if s.ref != nil {
		s.mu.Unlock()
		return errors.New("already linked; disconnect first")
	}
	s.gen++
	gen := s.gen
	ref := s.o.NewReflector(lk.proto)
	disarmed := s.checkArmed.Swap(false) // Radio Check runs unlinked only
	s.ref, s.linked, s.link = ref, false, lk

	// ircDDB registration is what makes the callsign show as heard on
	// reflector dashboards. On a repeater link the repeater's gateway does
	// it instead.
	var irc *ircddb.Client
	if !lk.repeater {
		irc = ircddb.New(lk.cfg.MyCall)
		end := make(chan struct{})
		s.irc, s.ircEnd = irc, end
		irc.Start()
		go func() { // irc never closes Events
			for {
				select {
				case evt := <-irc.Events():
					s.Logf("ircDDB: %s", evt.Message)
				case <-end:
					return
				}
			}
		}()
	}
	s.mu.Unlock()
	if disarmed {
		s.setCheck(CheckIdle)
	}

	s.logGen(gen, "Connecting to %s (%s:%d module %c) via %s…", lk.name, lk.cfg.Host, lk.cfg.Port, lk.module, lk.proto)
	s.linkState(gen, LinkConnecting, "Connecting to "+lk.name+"…")
	go s.run(gen, lk, ref, irc)
	return nil
}

// run links ref and then reports its events until Disconnect closes them.
func (s *Session) run(gen uint64, lk link, ref protocol.Reflector, irc *ircddb.Client) {
	if irc != nil && !irc.WaitRegistered(30*time.Second) {
		log.Printf("session: ircDDB did not register within 30s, proceeding anyway")
	}
	if s.stale(gen) {
		return
	}
	err := ref.Connect(lk.cfg)
	for attempt := 1; errors.Is(err, dplus.ErrModuleBusy) && attempt <= s.o.BusyRetries; attempt++ {
		if !s.waitBusy(gen, lk.name, attempt) {
			return // Disconnect ran while waiting
		}
		// A fresh client: the failed one's event queue still holds its
		// error, which would be reported once linked.
		ref = s.o.NewReflector(lk.proto)
		s.mu.Lock()
		if s.gen != gen {
			s.mu.Unlock()
			return
		}
		s.ref = ref
		s.mu.Unlock()
		err = ref.Connect(lk.cfg)
	}
	if err != nil {
		s.mu.Lock()
		if s.gen != gen {
			s.mu.Unlock()
			return
		}
		s.ref = nil
		s.stopIRCLocked()
		s.mu.Unlock()
		s.logGen(gen, "Connect failed: %v", err)
		status := "Error: " + err.Error()
		if hint, short := s.xlxOriginHint(lk); hint != "" {
			s.logGen(gen, "%s", hint)
			status = short
		}
		s.linkState(gen, LinkError, status)
		return
	}

	s.mu.Lock()
	if s.gen != gen { // Disconnect ran while connecting
		s.mu.Unlock()
		ref.Disconnect() //nolint:errcheck
		return
	}
	s.linked = true
	if s.radio != nil {
		s.startRouterLocked()
	}
	s.mu.Unlock()

	connected := "Connected — " + lk.name
	s.logGen(gen, "Linked to %s", lk.name)
	s.linkState(gen, LinkConnected, connected)
	go s.pollLinkStats(gen, ref)

	// The client queued its own Connecting/Connected events during Connect;
	// the two lines above already reported those, so skip them. Later
	// events (link lost, traffic resumed) go through.
	handshake := true
	for evt := range ref.Events() {
		if s.stale(gen) {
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
		s.logGen(gen, "%s", evt.Message)
		text := evt.Message
		if evt.State == protocol.StateConnected {
			text = connected
		}
		s.linkState(gen, linkState(evt.State), text)
	}
}

// Disconnect unlinks from the reflector. The radio stays open. A link still
// being made is dropped when its handshake ends, without waiting for it.
func (s *Session) Disconnect() {
	s.mu.Lock()
	ref := s.ref
	if ref == nil {
		s.mu.Unlock()
		return
	}
	wasLinked := s.linked
	s.gen++
	gen := s.gen
	s.ref, s.linked = nil, false
	if s.rt != nil {
		s.rt.Stop()
		s.rt = nil
	}
	s.stopIRCLocked()
	if s.radio != nil {
		s.startRouterLocked() // keep draining the radio, unlinked
	}
	s.mu.Unlock()

	// A client still connecting holds its lock until the handshake ends
	// (up to its timeout); run disconnects it then.
	if wasLinked {
		if err := ref.Disconnect(); err != nil {
			s.Logf("Disconnect error: %v", err)
		}
	}
	s.heard.EndAll(true)
	s.l.Activity(false, false)
	s.notifyMu.Lock()
	s.l.LinkStats(linkstats.Snapshot{}) // hides the indicator
	s.l.LinkState(LinkDisconnected, "Disconnected")
	s.notifyMu.Unlock()
	s.logGen(gen, "Disconnected.")
}

// Shutdown disconnects and closes the radio.
func (s *Session) Shutdown() {
	s.Disconnect()
	s.CloseRadio()
}

// waitBusy reports a BUSY answer and waits BusyRetryWait before retry
// attempt. It returns false if Disconnect ran meanwhile. The link stays
// Connecting throughout.
func (s *Session) waitBusy(gen uint64, name string, attempt int) bool {
	wait, retries := s.o.BusyRetryWait, s.o.BusyRetries
	secs := int(wait.Round(time.Second) / time.Second)
	s.logGen(gen, "%s module busy — the reflector may still hold an earlier link. Retrying in %ds (%d of %d)…", name, secs, attempt, retries)
	s.linkState(gen, LinkConnecting, fmt.Sprintf("%s busy — retrying in %ds (%d of %d)…", name, secs, attempt, retries))
	deadline := time.Now().Add(wait)
	for time.Now().Before(deadline) {
		if s.stale(gen) {
			return false
		}
		time.Sleep(min(100*time.Millisecond, time.Until(deadline)))
	}
	return !s.stale(gen)
}

// pollLinkStats reports ref's health every StatsInterval until the link
// generation gen ends. It keeps going while the link is lost and the client
// retries, so the indicator turns red rather than vanishing.
func (s *Session) pollLinkStats(gen uint64, ref protocol.Reflector) {
	r, ok := ref.(linkstats.Reporter)
	if !ok {
		return
	}
	t := time.NewTicker(s.o.StatsInterval)
	defer t.Stop()
	for {
		var snap linkstats.Snapshot // Unknown once the client gives up
		if ref.State() != protocol.StateDisconnected {
			snap = r.LinkStats()
		}
		s.notifyMu.Lock()
		if s.stale(gen) {
			s.notifyMu.Unlock()
			return
		}
		s.l.LinkStats(snap)
		s.notifyMu.Unlock()
		<-t.C
	}
}

// linkState reports a link state unless a newer link generation than gen
// has started.
func (s *Session) linkState(gen uint64, state LinkState, text string) {
	s.notifyMu.Lock()
	defer s.notifyMu.Unlock()
	if !s.stale(gen) {
		s.l.LinkState(state, text)
	}
}

// logGen is Logf for a link generation's own lines, dropped once a newer
// generation has started.
func (s *Session) logGen(gen uint64, format string, args ...any) {
	s.notifyMu.Lock()
	defer s.notifyMu.Unlock()
	if !s.stale(gen) {
		s.Logf(format, args...)
	}
}

func (s *Session) stale(gen uint64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.gen != gen
}

func (s *Session) stopIRCLocked() {
	if s.irc != nil {
		s.irc.Stop()
		close(s.ircEnd)
		s.irc, s.ircEnd = nil, nil
	}
}

func linkState(st protocol.LinkState) LinkState {
	switch st {
	case protocol.StateConnecting:
		return LinkConnecting
	case protocol.StateConnected:
		return LinkConnected
	case protocol.StateError:
		return LinkError
	}
	return LinkDisconnected
}

// xlxOriginHint runs after a failed link to an XLX reflector. A proxied
// hostname (e.g. one fronted by Cloudflare) answers DNS but drops the
// reflector's UDP traffic, so the reflector's address in the XLX registry
// is often the one that works. If it differs from the host just tried, it
// returns a log line suggesting it and a shorter status; otherwise "".
func (s *Session) xlxOriginHint(lk link) (hint, status string) {
	if s.o.XLXOrigin == nil || lk.repeater || !strings.HasPrefix(lk.call, "XLX") {
		return "", ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	ip, err := s.o.XLXOrigin(ctx, lk.call)
	if err != nil {
		log.Printf("session: XLX registry lookup for %s failed: %v", lk.call, err)
		return "", ""
	}
	// Don't suggest the address already tried: that's noise if the
	// reflector is down or its origin unreachable.
	if sameHost(lk.cfg.Host, ip) {
		return "", ""
	}
	hint = fmt.Sprintf("%s may be behind a proxy — %q resolves in DNS but its UDP ports may be unreachable. "+
		"Try setting the Host field to the reflector's registry IP: %s", lk.call, lk.cfg.Host, ip)
	return hint, fmt.Sprintf("Error: %s may be proxied — try Host %s", lk.call, ip)
}

// sameHost reports whether host is, or resolves to, ip.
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

// startRouterLocked (re)starts the router between the open radio and the
// reflector, or the radio alone while unlinked (its transmissions are then
// dropped). s.mu must be held.
func (s *Session) startRouterLocked() {
	if s.rt != nil {
		s.rt.Stop()
	}
	var rt *router.Router
	var ref protocol.Reflector
	cfg := router.Config{
		TXText:       s.o.TXText,
		HidePosition: s.o.HidePosition,
		RadioCheck:   func() bool { return s.checkArmed.CompareAndSwap(true, false) },
	}
	if cfg.HidePosition == nil {
		cfg.HidePosition = func() bool { return true }
	}
	if s.o.DPRS != nil {
		cfg.DPRS = func() (string, bool) { return s.o.DPRS(rt.GPS()) }
	}
	if s.linked {
		ref = s.ref
		cfg.MyCall = s.link.cfg.MyCall
		cfg.ReflectorModule = s.link.module
		cfg.ReflectorCall = s.link.call
		cfg.Repeater = s.link.repeater
		cfg.Protocol = s.link.proto
		s.heard.SetLink(s.link.call, s.link.module)
	} else {
		s.heard.SetLink("", 0)
	}
	rt = router.New(s.radio, ref, cfg)
	s.rt = rt
	rt.Start()
	go s.routerEvents(rt, s.irc)
}

// checkStates maps the router's Radio Check events to CheckStates.
var checkStates = map[router.CheckState]CheckState{
	router.CheckRecording: CheckRecording,
	router.CheckPlaying:   CheckPlaying,
	router.CheckDone:      CheckIdle,
}

// routerEvents feeds router events to the Last Heard list and listener
// until rt stops. It must not take s.mu (Stop is called with it held while
// the router may be waiting to hand over an event).
func (s *Session) routerEvents(rt *router.Router, irc *ircddb.Client) {
	rxTimer := time.NewTimer(rxTimeout)
	rxTimer.Stop()
	defer rxTimer.Stop()
	var rx, tx bool
	set := func(r, t bool) {
		if r != rx || t != tx {
			rx, tx = r, t
			s.l.Activity(rx, tx)
		}
	}
	// Our transmission is announced to ircDDB with the text message it
	// carries, the radio's own or our default, so the announcement waits
	// until that has been decoded from the frames sent (see announceTX).
	var announce txAnnounce
	for {
		select {
		case evt, ok := <-rt.Events():
			if !ok {
				return
			}
			if evt.Note != "" {
				s.Logf("%s", evt.Note)
			}
			if evt.Check != router.CheckNone {
				s.setCheck(checkStates[evt.Check])
				continue
			}
			if evt.Err != nil {
				s.Logf("Router error: %v", evt.Err)
				continue
			}
			isRX := evt.Direction == router.DirRX
			if h := evt.Header; h != nil {
				s.heard.Start(*h, isRX, time.Now())
				dir := "RX"
				if !isRX {
					dir = "TX"
					if irc != nil {
						announce.start(irc, *h)
					}
					set(rx, true)
				}
				s.Logf("%s header: %s → %s", dir, strings.TrimSpace(h.MyCall), strings.TrimSpace(h.YourCall))
			}
			if f := evt.Frame; f != nil {
				s.heard.Frame(*f, isRX)
				if !isRX {
					announce.frame(*f)
				}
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
			s.heard.EndAll(true)
		}
	}
}

// txAnnounceFrames is how many frames of our transmission (two superframes)
// announceTX waits for its text message before announcing it without one.
const txAnnounceFrames = 2 * (dstar.MaxSeq + 1)

// txAnnounce defers the ircDDB announcement of our transmission until its
// slow-data text message, the radio's own or the router's default, has been
// decoded from the frames sent, the transmission ends, or
// txAnnounceFrames have gone by without one. It is owned by routerEvents.
type txAnnounce struct {
	irc    *ircddb.Client
	hdr    dstar.DVHeader
	dec    dstar.TextDecoder
	frames int
}

// start begins a transmission, first announcing one still pending (its End
// frame was lost) without a text message.
func (a *txAnnounce) start(irc *ircddb.Client, hdr dstar.DVHeader) {
	a.flush("")
	*a = txAnnounce{irc: irc, hdr: hdr}
}

// frame feeds one frame of our transmission.
func (a *txAnnounce) frame(f dstar.DVFrame) {
	if a.irc == nil {
		return
	}
	if text, ok := a.dec.Feed(f.SlowData); ok {
		a.flush(text)
		return
	}
	a.frames++
	if f.End || a.frames >= txAnnounceFrames {
		a.flush("")
	}
}

// flush announces the pending transmission, if any, with text.
func (a *txAnnounce) flush(text string) {
	if a.irc == nil {
		return
	}
	a.irc.AnnounceUser(a.hdr, text)
	a.irc = nil
}

// ArmRadioCheck arms a Radio Check: the radio's next transmission is
// recorded instead of sent anywhere, then played back to the radio so the
// user hears how they sound. The radio must be open and no link up or in
// progress. Progress is reported through RadioCheck.
func (s *Session) ArmRadioCheck() error {
	s.mu.Lock()
	switch {
	case s.radio == nil:
		s.mu.Unlock()
		return errors.New("the radio isn't open")
	case s.ref != nil:
		s.mu.Unlock()
		return errors.New("disconnect first: Radio Check runs without a link")
	}
	s.checkArmed.Store(true)
	s.mu.Unlock()
	s.setCheck(CheckArmed)
	s.Logf("Radio Check armed: key up and talk. Your transmission plays back on your radio as soon as you unkey.")
	return nil
}

// CancelRadioCheck disarms a Radio Check. One already recording or playing
// back stops when the radio closes.
func (s *Session) CancelRadioCheck() {
	s.checkArmed.Store(false)
	s.setCheck(CheckIdle)
}

// setCheck reports a Radio Check state, unless it is the one last reported.
func (s *Session) setCheck(state CheckState) {
	s.checkMu.Lock()
	defer s.checkMu.Unlock()
	if s.check == state {
		return
	}
	s.check = state
	s.l.RadioCheck(state)
}
