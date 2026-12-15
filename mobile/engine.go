// Package mobile is the RefConnect core for the Android app, bound to
// Kotlin with `gomobile bind` (see android/README.md). It links a radio,
// whose USB serial port or Bluetooth socket the app opens and passes in as
// a SerialPort, to a reflector or repeater gateway. The session itself
// (internal/session) is shared with the desktop app; this package adapts it
// to gomobile.
//
// Only gomobile-friendly types cross the API: strings, bools, int32,
// []byte, and the Listener and SerialPort interfaces implemented in Kotlin.
// Listener methods are called on Go goroutines and must not block.
package mobile

import (
	"encoding/json"
	"errors"
	"io"
	"log"
	"sync"
	"time"

	"github.com/S7R4nG3/refconnect/internal/heard"
	"github.com/S7R4nG3/refconnect/internal/linkstats"
	"github.com/S7R4nG3/refconnect/internal/protocol"
	"github.com/S7R4nG3/refconnect/internal/radio"
	"github.com/S7R4nG3/refconnect/internal/session"
)

// Link states passed to Listener.OnLinkState.
const (
	LinkDisconnected = int32(session.LinkDisconnected)
	LinkConnecting   = int32(session.LinkConnecting)
	LinkConnected    = int32(session.LinkConnected)
	LinkError        = int32(session.LinkError)
)

// Radio states passed to Listener.OnRadioState.
const (
	RadioClosed    = int32(session.RadioClosed)
	RadioOpen      = int32(session.RadioOpen)      // open, no reply from the radio yet
	RadioAnswering = int32(session.RadioAnswering) // the radio is answering polls
	RadioSilent    = int32(session.RadioSilent)    // no reply: not in DV Gateway Terminal / Reflector TERM mode?
	RadioLost      = int32(session.RadioLost)      // closed because the port failed or the radio stopped answering
)

// Radio Check states passed to Listener.OnRadioCheck.
const (
	CheckIdle      = int32(session.CheckIdle)      // no check: never armed, finished or cancelled
	CheckArmed     = int32(session.CheckArmed)     // waiting for the radio's next transmission
	CheckRecording = int32(session.CheckRecording) // recording it (not sent anywhere)
	CheckPlaying   = int32(session.CheckPlaying)   // playing it back to the radio
)

// Session tuning, as vars so tests can link to a fake reflector and
// shorten the waits. Read by NewEngine.
var (
	newReflector  = session.NewReflector
	busyRetryWait = 15 * time.Second
	busyRetries   = 4
	statsInterval = time.Second
)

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
	// Protocol is "DPlus", "DExtra" or "DCS" ("XLX" is DExtra).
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

func (c *LinkConfig) session() session.LinkConfig {
	return session.LinkConfig{
		Name: c.Name, Protocol: c.Protocol, Host: c.Host, Port: int(c.Port),
		Module: c.Module, TargetCall: c.TargetCall, Repeater: c.Repeater,
		Callsign: c.Callsign, Suffix: c.Suffix,
	}
}

// Check reports what is wrong with the settings, so the app can refuse
// Connect before opening the radio. Connect checks them again.
func (c *LinkConfig) Check() error { return c.session().Validate() }

// Engine links one radio to one reflector. Its methods are safe to call
// from any thread.
type Engine struct {
	l Listener
	s *session.Session

	mu     sync.Mutex
	stream *portStream // the open radio's port; nil when closed
}

// NewEngine returns an Engine reporting to l.
func NewEngine(l Listener) *Engine {
	newRef := newReflector
	return &Engine{l: l, s: session.New(listener{l}, session.Options{
		// No APRS on Android yet: keep the radio's own GPS off the air, as
		// the desktop app does with APRS disabled.
		HidePosition:  func() bool { return true },
		NewReflector:  func(p protocol.Protocol) protocol.Reflector { return newRef(p) },
		BusyRetryWait: busyRetryWait,
		BusyRetries:   busyRetries,
		StatsInterval: statsInterval,
	})}
}

// OpenRadio starts the DV Gateway Terminal protocol on an open serial
// port; name is shown in the log. Feed the bytes read from the port to
// Feed, and call PortGone if it fails or the radio is unplugged.
func (e *Engine) OpenRadio(p SerialPort, name string) error {
	r := radio.NewSerialRadio()
	r.OnResponding = func(ok bool) {
		if ok {
			e.l.OnRadioState(RadioAnswering, "Radio answering")
		} else {
			e.l.OnRadioState(RadioSilent, "No reply from the radio — is it in DV Gateway Terminal mode?")
			e.s.Logf("No reply from the radio for 5 s. On the IC-705: MENU > 2 > DV GW > Gateway Select = External Gateway (USB (B)), then MENU > 2 > DV GW > <<Terminal Mode>>.")
		}
	}
	return e.open(p, name, r, r.OpenStream)
}

// OpenMMDVMRadio starts the MMDVM protocol (Kenwood TH-D75 in Reflector
// TERM mode) on an open port: a Bluetooth socket, or a USB serial port at
// 115200 8N1. It returns at once and the handshake runs in the background,
// so start feeding the port's bytes to Feed straight away. If the link
// fails or the radio stops answering, the radio closes with RadioLost and
// the app may open a new port to reconnect.
func (e *Engine) OpenMMDVMRadio(p SerialPort, name string) error {
	r := radio.NewMMDVMRadio()
	r.Notify = func(msg string) { e.s.Logf("%s", msg) }
	r.OnResponding = func(ok bool) {
		if ok {
			e.l.OnRadioState(RadioAnswering, "Radio answering")
		} else if e.s.CurrentRadio(r) {
			e.l.OnRadioState(RadioSilent, "No reply from the radio — is it in Reflector TERM mode?")
			e.s.Logf("No reply from the radio. On the TH-D75: Menu 985 (DV Gateway interface) = Bluetooth or USB to match the connection, then Menu 650 = Reflector TERM Mode.")
		}
	}
	r.OnLost = func(reason string) {
		if e.s.CurrentRadio(r) { // not after PortGone, which closed it already
			e.s.Logf("%s", reason)
			e.s.LoseRadio(r, "Radio connection lost")
		}
	}
	return e.open(p, name, r, r.OpenStream)
}

// open runs radio r over port p (openStream is r's OpenStream) and hands
// it to the session.
func (e *Engine) open(p SerialPort, name string, r radio.RadioInterface,
	openStream func(io.ReadWriteCloser, radio.Config) error) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.s.RadioOpen() {
		return errors.New("radio is already open")
	}
	s := newPortStream(p)
	// openStream writes the init flush, so feed must already be possible:
	// the pipe accepts writes as soon as the radio starts reading.
	if err := openStream(s, radio.Config{Port: name}); err != nil {
		s.Close() //nolint:errcheck
		return err
	}
	if err := e.s.AttachRadio(r, name); err != nil {
		r.Close() //nolint:errcheck
		return err
	}
	e.stream = s
	return nil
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
	e.stream = nil
	e.mu.Unlock()
	if s == nil {
		return
	}
	s.gone()
	e.s.Logf("Radio disconnected.")
	e.s.LoseRadio(nil, "Radio disconnected")
}

// CloseRadio stops routing and closes the radio and its port.
func (e *Engine) CloseRadio() {
	e.mu.Lock()
	e.stream = nil
	e.mu.Unlock()
	e.s.CloseRadio()
}

// Connect starts linking to a reflector or repeater gateway and returns at
// once; progress is reported through OnLinkState. It fails if the config is
// invalid or a link is already up or in progress.
func (e *Engine) Connect(c *LinkConfig) error {
	if c == nil {
		return errors.New("no link config")
	}
	return e.s.Connect(c.session())
}

// Disconnect unlinks from the reflector. The radio stays open.
func (e *Engine) Disconnect() { e.s.Disconnect() }

// Shutdown disconnects and closes the radio.
func (e *Engine) Shutdown() {
	e.Disconnect()
	e.CloseRadio()
}

// ArmRadioCheck arms a Radio Check: the radio's next transmission is
// recorded instead of sent anywhere, then played back to the radio so the
// user hears how they sound. The radio must be open and no link up or in
// progress. Progress is reported through OnRadioCheck; the app closes the
// radio again when the check returns to CheckIdle.
func (e *Engine) ArmRadioCheck() error { return e.s.ArmRadioCheck() }

// CancelRadioCheck disarms a Radio Check. One already recording or playing
// back stops when the app closes the radio.
func (e *Engine) CancelRadioCheck() { e.s.CancelRadioCheck() }

// listener adapts the Kotlin Listener to session.Listener.
type listener struct{ l Listener }

var _ session.Listener = listener{}

func (a listener) Log(msg string)                   { a.l.OnLog(msg) }
func (a listener) Activity(rx, tx bool)             { a.l.OnActivity(rx, tx) }
func (a listener) Heard(rows []heard.Row)           { a.l.OnHeard(heardJSON(rows)) }
func (a listener) LinkStats(s linkstats.Snapshot)   { a.l.OnLinkStats(linkStatsJSON(s)) }
func (a listener) RadioCheck(st session.CheckState) { a.l.OnRadioCheck(int32(st)) }
func (a listener) LinkState(st session.LinkState, text string) {
	a.l.OnLinkState(int32(st), text)
}
func (a listener) RadioState(st session.RadioState, text string) {
	a.l.OnRadioState(int32(st), text)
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

// heardRow is the JSON form of a Last Heard row passed to OnHeard.
type heardRow struct {
	Time    string `json:"time"`
	Call    string `json:"call"`
	Target  string `json:"target"`
	Message string `json:"message"`
	Net     bool   `json:"net"`
	Active  bool   `json:"active"`
}

func heardJSON(rows []heard.Row) string {
	out := make([]heardRow, len(rows))
	for i, r := range rows {
		out[i] = heardRow{r.Time, r.Callsign, r.Target, r.Message, r.Net, r.Active}
	}
	b, err := json.Marshal(out)
	if err != nil {
		log.Printf("mobile: heard JSON: %v", err)
		return "[]"
	}
	return string(b)
}
