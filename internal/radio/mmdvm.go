package radio

import (
	"fmt"
	"io"
	"log"
	"sync"
	"sync/atomic"
	"time"

	"github.com/S7R4nG3/refconnect/internal/dstar"
	"go.bug.st/serial"
)

// handshakeWatchdog bounds how long Open() will wait for the MMDVM handshake
// to complete before it force-closes the serial port and aborts. macOS's
// Bluetooth SPP driver can leave a blocking Read wedged indefinitely,
// ignoring SetReadTimeout; without this bound the handshake (and, previously,
// the whole app) would hang forever. The value comfortably exceeds a normal
// full GET_VERSION retry cycle (~70s) so a slow-but-working radio is not cut off.
const handshakeWatchdog = 90 * time.Second

// MMDVMRadio implements RadioInterface over the MMDVM serial protocol.
// This is used for radios like the Kenwood TH-D75 that act as MMDVM modems,
// over USB serial or Bluetooth SPP (Open), or over a byte stream that the
// Android app opens (OpenStream).
//
// Note: Bluetooth SPP does not work on macOS — the DriverKit-based BT serial
// driver does not establish the RFCOMM channel when the port is opened.
// Use USB-C to connect to the TH-D75.
type MMDVMRadio struct {
	mu           sync.Mutex
	port         mmdvmConn
	cfg          Config
	open         bool
	protoVersion int // MMDVM protocol version (1 or 2), from GET_VERSION

	// dial opens the link to the modem: the serial port (Open), or the
	// stream handed to OpenStream, which can be used only once.
	dial func() (mmdvmConn, error)
	// stream is set by OpenStream: the radio doesn't reopen a lost link
	// itself but reports it through OnLost.
	stream bool

	hdrCh    chan dstar.DVHeader
	frmCh    chan dstar.DVFrame
	stopCh   chan struct{}  // closed by Close(); stops the supervisor
	supDone  chan struct{}  // closed when the supervisor exits
	wg       sync.WaitGroup // tracks the current session's readLoop + statusLoop
	downCh   chan struct{}  // readLoop signals a dead port (buffered, 1)
	sessStop chan struct{}  // closed to stop the current session's loops
	lastRx   atomic.Int64   // UnixNano of the last frame from the radio
	// rxSinceConnect is set once the radio sends anything on the current port.
	rxSinceConnect atomic.Bool

	// responding is 1 once the radio answers on the current link, 0 when
	// it hasn't, -1 before the first handshake ends.
	responding atomic.Int32

	// Notify, if set, receives short user-facing messages about the radio
	// link (lost, reconnected). Called from a background goroutine.
	Notify func(msg string)
	// OnResponding, if set, is called when the radio starts or stops
	// answering: after each handshake, and when a radio that failed the
	// handshake starts sending. Called from a background goroutine.
	OnResponding func(ok bool)
	// OnLost, if set, is called once when an OpenStream link fails or the
	// radio stops answering, with a message for the user. The radio stays
	// open but dead until Close; the owner opens a new stream to reconnect.
	// Called on its own goroutine.
	OnLost func(reason string)
}

// mmdvmConn is the link to the modem: a serial port (go.bug.st/serial), or
// a streamConn over the Android app's port.
type mmdvmConn interface {
	io.ReadWriteCloser
	// SetReadTimeout bounds each Read, which returns (0, nil) when it
	// expires. serial.NoTimeout (-1) blocks; 0 returns at once.
	SetReadTimeout(t time.Duration) error
}

// Link timing; vars so tests can shorten them.
var (
	// linkTimeout is how long the radio may stay silent before the link is
	// treated as lost. A healthy TH-D75 answers GET_STATUS every 250ms.
	linkTimeout = 10 * time.Second
	// reopenInterval is the wait between attempts to reopen a lost port.
	reopenInterval = 2 * time.Second
	// modemInitDelay is the settle time after opening the port (per MMDVMHost).
	modemInitDelay = 2 * time.Second
)

// runReadTimeout bounds reads once the session runs, so the read loop
// notices its stop signal. (A zero timeout would make each read return at
// once and spin the loop.)
const runReadTimeout = 500 * time.Millisecond

// NewMMDVMRadio returns a new, unopened MMDVMRadio.
func NewMMDVMRadio() *MMDVMRadio {
	m := &MMDVMRadio{
		hdrCh:  make(chan dstar.DVHeader, 8),
		frmCh:  make(chan dstar.DVFrame, 32),
		downCh: make(chan struct{}, 1),
	}
	m.responding.Store(-1)
	return m
}

// mmdvmPortReader wraps the link to handle timeout detection.
// go.bug.st/serial returns (0, nil) on timeout; this converts that to errMmdvmTimeout.
type mmdvmPortReader struct {
	port mmdvmConn
}

func (r *mmdvmPortReader) Read(p []byte) (int, error) {
	n, err := r.port.Read(p)
	if n == 0 && err == nil {
		return 0, errMmdvmTimeout
	}
	return n, err
}

// errMmdvmTimeout is returned when a read times out with no data.
var errMmdvmTimeout = fmt.Errorf("mmdvm: read timeout")

func (m *MMDVMRadio) Open(cfg Config) error {
	waitForProbe(cfg.Port)
	m.mu.Lock()
	if m.open {
		m.mu.Unlock()
		return fmt.Errorf("mmdvm: already open")
	}
	m.cfg = cfg
	m.open = true
	m.stream = false
	m.dial = m.openSerial
	m.stopCh = make(chan struct{})
	m.mu.Unlock()

	// The first connection's errors go back to the caller; after that the
	// supervisor keeps the link alive across radio power cycles and
	// Bluetooth/USB disconnects.
	if err := m.connect(); err != nil {
		m.mu.Lock()
		m.open = false
		m.mu.Unlock()
		return err
	}
	m.supDone = make(chan struct{})
	go m.supervise()
	return nil
}

// OpenStream runs the MMDVM protocol over an already open byte stream, e.g.
// a TH-D75's Bluetooth socket or USB serial port opened by the Android app
// (115200 8N1 on USB). It returns at once; the handshake runs in the
// background and OnResponding reports how it went. Reads returning io.EOF
// mean the link went away. The radio owns the stream and closes it in
// Close, or when the link is lost; it never reopens it, but calls OnLost.
func (m *MMDVMRadio) OpenStream(p io.ReadWriteCloser, cfg Config) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.open {
		return fmt.Errorf("mmdvm: already open")
	}
	conn := newStreamConn(p)
	used := false
	m.cfg = cfg
	m.open = true
	m.stream = true
	m.dial = func() (mmdvmConn, error) {
		if used {
			return nil, fmt.Errorf("mmdvm: stream already used")
		}
		used = true
		return conn, nil
	}
	m.stopCh = make(chan struct{})
	m.supDone = make(chan struct{})
	go m.runStream()
	return nil
}

// runStream connects over the stream and watches it until it fails or the
// radio is closed.
func (m *MMDVMRadio) runStream() {
	defer close(m.supDone)
	if err := m.connect(); err != nil {
		log.Printf("mmdvm: %v", err)
		m.lost(fmt.Sprintf("Radio connection failed (%v) — reconnecting…", err))
		return
	}
	down := false
	msg := m.waitForLoss(&down)
	if msg == "" {
		return // closed
	}
	m.endSession()
	m.lost(msg)
}

// lost reports a dead stream link to OnLost, unless the radio was closed.
func (m *MMDVMRadio) lost(reason string) {
	m.setResponding(false)
	select {
	case <-m.stopCh:
		return
	default:
	}
	if m.OnLost != nil {
		go m.OnLost(reason) // it may Close the radio, which waits for runStream
	}
}

// setResponding records whether the radio answers and reports changes.
func (m *MMDVMRadio) setResponding(ok bool) {
	v := int32(0)
	if ok {
		v = 1
	}
	if m.responding.Swap(v) != v && m.OnResponding != nil {
		m.OnResponding(ok)
	}
}

// openSerial opens the serial port named in the config.
func (m *MMDVMRadio) openSerial() (mmdvmConn, error) {
	m.mu.Lock()
	cfg := m.cfg
	m.mu.Unlock()

	// MMDVM protocol always uses 115200 baud (confirmed by BlueDV pcap).
	mode := &serial.Mode{
		BaudRate: 115200,
		DataBits: 8,
		StopBits: serial.OneStopBit,
		Parity:   serial.NoParity,
	}
	p, err := serial.Open(cfg.Port, mode)
	if err != nil {
		return nil, fmt.Errorf("mmdvm: open %s: %w", cfg.Port, err)
	}
	// Set DTR high — required for TH-D75 (confirmed by BlueDV docs).
	if err := p.SetDTR(true); err != nil {
		log.Printf("mmdvm: warning: SetDTR failed: %v", err)
	}
	// Set RTS high (DroidStar does this).
	if err := p.SetRTS(true); err != nil {
		log.Printf("mmdvm: warning: SetRTS failed: %v", err)
	}
	return p, nil
}

// connect opens the port, runs the MMDVM handshake and starts the session's
// read and status loops.
//
// Port setup runs under the lock, but the lock is released before the slow
// handshake. Holding m.mu across the handshake would let a wedged Read (see
// handshakeWatchdog) block Close() forever, freezing the whole app with no
// way to cancel.
func (m *MMDVMRadio) connect() error {
	m.mu.Lock()
	if !m.open {
		m.mu.Unlock()
		return fmt.Errorf("mmdvm: closed")
	}
	cfg := m.cfg
	dial := m.dial
	m.mu.Unlock()

	p, err := dial()
	if err != nil {
		return err
	}

	m.mu.Lock()
	if !m.open { // Close() ran while the port was opening
		m.mu.Unlock()
		p.Close() //nolint:errcheck
		return fmt.Errorf("mmdvm: closed")
	}
	m.port = p
	m.mu.Unlock()
	log.Printf("mmdvm: opened %s", cfg.Port)

	// Give the modem time to initialize after port opens (per MMDVMHost).
	log.Printf("mmdvm: waiting %s for modem to initialize…", modemInitDelay)
	time.Sleep(modemInitDelay)

	// Drain any bytes the modem may have sent during the init delay.
	m.rxSinceConnect.Store(false)
	m.drainPort()

	// Watchdog: if the handshake wedges (macOS BT SPP can block Read forever),
	// force-close the port to unblock the stuck read and abort the connection
	// attempt instead of hanging. Also fires if the user hits Close mid-handshake.
	var watchdogFired atomic.Bool
	handshakeDone := make(chan struct{})
	go func() {
		select {
		case <-handshakeDone:
		case <-time.After(handshakeWatchdog):
			watchdogFired.Store(true)
			log.Printf("mmdvm: handshake watchdog (%s) expired — force-closing port to abort", handshakeWatchdog)
			m.mu.Lock()
			if m.port != nil {
				m.port.Close() //nolint:errcheck
			}
			m.mu.Unlock()
		}
	}()

	// Attempt MMDVM handshake: GET_VERSION → SET_FREQ → SET_CONFIG.
	// If the handshake fails, log the error but continue anyway —
	// the radio may not require a full handshake and might start
	// responding once we begin sending status polls. If it stays silent,
	// the supervisor reopens the port after linkTimeout.
	hsErr := m.handshake()
	close(handshakeDone)

	// If the watchdog fired (or the user closed the port during the
	// handshake), the port is already closed. Abort cleanly so the UI can
	// re-enable Connect instead of leaving loops running on a dead port.
	m.mu.Lock()
	if watchdogFired.Load() || !m.open {
		if m.port == p {
			m.port = nil
		}
		m.mu.Unlock()
		p.Close() //nolint:errcheck
		return fmt.Errorf("mmdvm: radio did not respond within %s — aborted (check the radio is in Reflector TERM mode and reachable, or connect via USB-C; macOS Bluetooth SPP can stall)", handshakeWatchdog)
	}
	m.mu.Unlock()

	p.SetReadTimeout(runReadTimeout) //nolint:errcheck // also after a failed handshake
	if hsErr != nil {
		log.Printf("mmdvm: handshake failed: %v — continuing with status polling", hsErr)
	} else {
		m.rxSinceConnect.Store(true)
	}
	m.setResponding(hsErr == nil)

	// Count the silence timeout from the start of the session, and discard
	// a stale dead-port signal from a previous one.
	m.lastRx.Store(time.Now().UnixNano())
	select {
	case <-m.downCh:
	default:
	}

	// Register the session under the lock so a concurrent Close() either
	// sees it (and stops it) or we see the radio closed.
	sessStop := make(chan struct{})
	m.mu.Lock()
	if !m.open {
		m.mu.Unlock()
		p.Close() //nolint:errcheck
		return fmt.Errorf("mmdvm: closed")
	}
	m.sessStop = sessStop
	m.wg.Add(2)
	m.mu.Unlock()
	go m.readLoop(p, sessStop)
	go m.statusLoop(p, sessStop)

	// After starting the read/status loops, log what we're doing so the user
	// knows the radio is being polled even if the handshake failed.
	log.Printf("mmdvm: readLoop and statusLoop started — listening for radio data")
	return nil
}

// endSession stops the current session's loops and closes its port.
func (m *MMDVMRadio) endSession() {
	m.mu.Lock()
	if m.sessStop != nil {
		close(m.sessStop)
		m.sessStop = nil
	}
	if m.port != nil {
		m.port.Close() //nolint:errcheck
		m.port = nil
	}
	m.mu.Unlock()
	// Wait for goroutines to exit after releasing the lock (they need it).
	m.wg.Wait()
}

// supervise watches the link and reconnects when the port dies (radio
// unplugged, Bluetooth dropped) or the radio stops answering status polls.
// The link only counts as restored once the radio actually sends data, so a
// radio that stays silent after a reopen produces one message, not a stream.
func (m *MMDVMRadio) supervise() {
	defer close(m.supDone)
	down := false
	for {
		msg := m.waitForLoss(&down)
		if msg == "" {
			return // closed
		}

		m.endSession()
		if !down {
			down = true
			m.notify(msg)
		}
		for attempt := 1; ; attempt++ {
			select {
			case <-m.stopCh:
				return
			case <-time.After(reopenInterval):
			}
			err := m.connect()
			if err == nil {
				break
			}
			if attempt == 1 || attempt%15 == 0 {
				log.Printf("mmdvm: reconnect attempt %d: %v", attempt, err)
			}
		}
		log.Printf("mmdvm: port reopened")
	}
}

// waitForLoss blocks until the session's port dies or the radio stops
// answering, and returns the message for the user; "" means the radio was
// closed. While *down (reconnecting), the radio's first data is announced
// and clears it.
func (m *MMDVMRadio) waitForLoss(down *bool) string {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-m.stopCh:
			return ""
		case <-m.downCh:
			log.Printf("mmdvm: port lost")
			return "Radio disconnected — reconnecting…"
		case <-ticker.C:
			if *down && m.rxSinceConnect.Load() {
				*down = false
				log.Printf("mmdvm: radio responding again")
				m.notify("Radio reconnected.")
			}
			silent := time.Since(time.Unix(0, m.lastRx.Load()))
			if silent < linkTimeout {
				continue
			}
			log.Printf("mmdvm: no data from radio for %s — reopening port", silent.Round(time.Second))
			return "Radio not responding — reconnecting…"
		}
	}
}

func (m *MMDVMRadio) notify(msg string) {
	if m.Notify != nil {
		m.Notify(msg)
	}
}

// reader returns a timeout-aware io.Reader wrapping the serial port.
func (m *MMDVMRadio) reader() io.Reader {
	return &mmdvmPortReader{port: m.port}
}

// drainPort reads and logs any bytes sitting in the serial buffer.
func (m *MMDVMRadio) drainPort() {
	m.port.SetReadTimeout(500 * time.Millisecond) //nolint:errcheck
	buf := make([]byte, 256)
	total := 0
	// Bound the drain: a radio that keeps talking (e.g. answering "?" to
	// stray bytes in CAT mode) would otherwise keep it going forever.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		n, err := m.port.Read(buf)
		if n > 0 {
			log.Printf("mmdvm: drain: read %d bytes: % 02X", n, buf[:n])
			total += n
		}
		if n == 0 || err != nil {
			break
		}
	}
	if total == 0 {
		log.Printf("mmdvm: drain: no data from radio during init period")
	} else {
		log.Printf("mmdvm: drain: %d total bytes drained", total)
	}
}

// handshake performs the MMDVM initialization:
// GET_VERSION → SET_FREQ → SET_CONFIG (per MMDVMHost and DroidStar ordering).
// Retries GET_VERSION up to 6 times with 1.5s gaps (matching MMDVMHost behavior).
func (m *MMDVMRadio) handshake() error {
	log.Printf("mmdvm: starting handshake")
	// A working modem answers GET_VERSION on the first poll within a few
	// hundred ms, so the budget below is kept tight: an unresponsive radio
	// (common over Bluetooth) now fails in ~11s instead of ~69s, while a
	// live modem still connects on the first poll of the first attempt.
	const (
		maxRetries    = 3
		pollsPerTry   = 3
		readTimeout   = 1 * time.Second
		retryInterval = 500 * time.Millisecond
	)
	m.port.SetReadTimeout(readTimeout) //nolint:errcheck

	for attempt := range maxRetries {
		log.Printf("mmdvm: sending GET_VERSION (attempt %d/%d)", attempt+1, maxRetries)
		if err := mmdvmWriteGetVersion(m.port); err != nil {
			return fmt.Errorf("write GET_VERSION: %w", err)
		}

		// Poll for response: up to pollsPerTry reads, each bounded by readTimeout.
		r := m.reader()
		for i := range pollsPerTry {
			log.Printf("mmdvm: reading frame (poll %d/%d)…", i+1, pollsPerTry)
			frm, err := mmdvmReadFrame(r)
			if err != nil {
				if err != errMmdvmTimeout {
					log.Printf("mmdvm: read error: %v", err)
				} else {
					log.Printf("mmdvm: read timeout")
				}
				continue
			}
			log.Printf("mmdvm: got frame cmd=0x%02X (%d payload bytes)", frm.cmd, len(frm.payload))
			if frm.cmd == mmdvmGetVersion {
				ver, desc := mmdvmParseVersionResponse(frm.payload)
				m.protoVersion = ver
				log.Printf("mmdvm: modem version %d — %s", ver, desc)
				return m.handshakeConfigSequence()
			}
			log.Printf("mmdvm: handshake: skipping frame cmd=0x%02X", frm.cmd)
		}

		if attempt < maxRetries-1 {
			log.Printf("mmdvm: no GET_VERSION response, retrying in %s…", retryInterval)
			time.Sleep(retryInterval)
		}
	}

	return fmt.Errorf("timeout waiting for GET_VERSION response after %d attempts — check: (1) radio in Reflector TERM Mode (Menu 650), (2) Menu 985 set to Bluetooth", maxRetries)
}

// handshakeConfigSequence sends SET_MODE(idle) → SET_FREQ → SET_CONFIG → SET_MODE(D-STAR).
// This sequence matches the BlueDV pcap captured against a TH-D75.
func (m *MMDVMRadio) handshakeConfigSequence() error {
	r := m.reader()

	// SET_MODE(idle) — BlueDV sends this before SET_FREQ.
	log.Printf("mmdvm: sending SET_MODE(idle)")
	if err := mmdvmWriteSetMode(m.port, mmdvmModeIdle); err != nil {
		return fmt.Errorf("write SET_MODE(idle): %w", err)
	}
	if err := m.waitForACK(r, "SET_MODE(idle)"); err != nil {
		log.Printf("mmdvm: %v — continuing", err)
	}

	log.Printf("mmdvm: sending SET_FREQ")
	if err := mmdvmWriteSetFreq(m.port); err != nil {
		return fmt.Errorf("write SET_FREQ: %w", err)
	}
	if err := m.waitForACK(r, "SET_FREQ"); err != nil {
		log.Printf("mmdvm: %v — continuing", err)
	}

	log.Printf("mmdvm: sending SET_CONFIG (D-STAR, protocol v%d)", m.protoVersion)
	if err := mmdvmWriteSetConfig(m.port, m.protoVersion); err != nil {
		return fmt.Errorf("write SET_CONFIG: %w", err)
	}
	if err := m.waitForACK(r, "SET_CONFIG"); err != nil {
		log.Printf("mmdvm: %v — continuing anyway", err)
	}

	// SET_MODE(D-STAR) — activates D-STAR mode on the modem.
	// BlueDV pcap confirms this is sent after SET_CONFIG and is required
	// for the TH-D75 to start processing D-STAR data.
	log.Printf("mmdvm: sending SET_MODE(D-STAR)")
	if err := mmdvmWriteSetMode(m.port, mmdvmModeDStar); err != nil {
		return fmt.Errorf("write SET_MODE(D-STAR): %w", err)
	}
	if err := m.waitForACK(r, "SET_MODE(D-STAR)"); err != nil {
		log.Printf("mmdvm: %v — continuing anyway", err)
	}

	return nil
}

// waitForACK reads frames until an ACK or NAK is received, with a 5s timeout.
func (m *MMDVMRadio) waitForACK(r io.Reader, cmdName string) error {
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		frm, err := mmdvmReadFrame(r)
		if err != nil {
			continue
		}
		if frm.cmd == mmdvmACK {
			log.Printf("mmdvm: %s ACK received", cmdName)
			return nil
		}
		if frm.cmd == mmdvmNAK {
			reason := byte(0)
			if len(frm.payload) >= 2 {
				reason = frm.payload[1]
			}
			return fmt.Errorf("%s NAK (reason=%d)", cmdName, reason)
		}
		log.Printf("mmdvm: handshake: skipping frame cmd=0x%02X while waiting for %s ACK", frm.cmd, cmdName)
	}
	return fmt.Errorf("timeout waiting for %s ACK", cmdName)
}

func (m *MMDVMRadio) Close() error {
	m.mu.Lock()
	if !m.open {
		m.mu.Unlock()
		return nil
	}
	close(m.stopCh)
	m.open = false
	m.mu.Unlock()
	m.endSession()
	// The supervisor may be inside a blocking serial.Open (macOS Bluetooth
	// can stall there for a minute). It notices m.open == false and closes
	// that port itself, so wait only briefly rather than freeze the caller.
	if m.supDone != nil {
		select {
		case <-m.supDone:
		case <-time.After(3 * time.Second):
			log.Printf("mmdvm: close: supervisor still reconnecting; leaving it to exit")
		}
	}
	return nil
}

func (m *MMDVMRadio) IsOpen() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.open
}

func (m *MMDVMRadio) SendHeader(hdr dstar.DVHeader) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.open {
		return fmt.Errorf("mmdvm: port not open")
	}
	if m.port == nil || m.sessStop == nil {
		// Link down, or a reconnect is still mid-handshake: the radio isn't
		// in D-STAR mode yet. Drop the frame rather than send it audio it
		// can't use.
		return ErrLinkDown
	}
	return mmdvmWriteDStarHeader(m.port, hdr)
}

func (m *MMDVMRadio) SendFrame(f dstar.DVFrame) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.open {
		return fmt.Errorf("mmdvm: port not open")
	}
	if m.port == nil || m.sessStop == nil {
		// Link down, or a reconnect is still mid-handshake: the radio isn't
		// in D-STAR mode yet. Drop the frame rather than send it audio it
		// can't use.
		return ErrLinkDown
	}
	if err := mmdvmWriteDStarData(m.port, f); err != nil {
		return err
	}
	if f.End {
		if err := mmdvmWriteDStarEOT(m.port); err != nil {
			log.Printf("mmdvm: EOT write error: %v", err)
		}
	}
	return nil
}

func (m *MMDVMRadio) RxHeaders() <-chan dstar.DVHeader { return m.hdrCh }
func (m *MMDVMRadio) RxFrames() <-chan dstar.DVFrame   { return m.frmCh }

// PTT is a no-op for MMDVM — the modem handles TX/RX state transitions
// based on data flow (sending header starts TX, EOT ends it).
func (m *MMDVMRadio) PTT(bool) error {
	return nil
}

// readLoop runs in a background goroutine, reading MMDVM frames and
// dispatching D-STAR headers/voice to the RX channels.
func (m *MMDVMRadio) readLoop(port mmdvmConn, stop <-chan struct{}) {
	defer m.wg.Done()
	log.Printf("mmdvm: readLoop started")
	r := &mmdvmPortReader{port: port}
	firstStatus := false

	// dstarSeq tracks the D-STAR slow-data sequence number (0–20) within the
	// current transmission. MMDVM data frames — unlike the Icom DV-Gateway
	// protocol — don't carry the seq inline, so we count it ourselves: reset
	// to 0 on each header, increment (mod 21) per data frame. The DPRS decoder
	// needs this to unscramble slow data and locate sync frames; without it,
	// the radio's embedded GPS position never decodes.
	var dstarSeq uint8

	for {
		select {
		case <-stop:
			return
		default:
		}

		frm, err := mmdvmReadFrame(r)
		if err != nil {
			select {
			case <-stop:
				return
			default:
			}
			if err == errMmdvmTimeout {
				continue
			}
			if err == io.EOF || err == io.ErrUnexpectedEOF {
				log.Printf("mmdvm: port closed")
			} else {
				// Disconnects surface as a PortClosed error from the serial
				// library; retrying the read would spin on a dead port.
				log.Printf("mmdvm: read error: %v", err)
			}
			select {
			case m.downCh <- struct{}{}:
			default:
			}
			return
		}
		m.lastRx.Store(time.Now().UnixNano())
		m.rxSinceConnect.Store(true)
		if m.responding.Load() != 1 {
			m.setResponding(true)
		}

		switch frm.cmd {
		case mmdvmGetStatus:
			status := mmdvmParseStatusResponse(frm.payload)
			if !firstStatus {
				log.Printf("mmdvm: first status — modes=0x%02X state=%d dstarSpace=%d",
					status.enabledModes, status.modemState, status.dstarSpace)
				firstStatus = true
			}

		case mmdvmGetVersion:
			ver, desc := mmdvmParseVersionResponse(frm.payload)
			log.Printf("mmdvm: version response — v%d %s", ver, desc)

		case mmdvmDStarHeader:
			if len(frm.payload) < dstar.HeaderBytes {
				log.Printf("mmdvm: D-STAR header too short (%d bytes)", len(frm.payload))
				continue
			}
			var raw [dstar.HeaderBytes]byte
			copy(raw[:], frm.payload[:dstar.HeaderBytes])
			h, err := dstar.DecodeHeader(raw)
			if err != nil {
				log.Printf("mmdvm: header decode error: %v", err)
				continue
			}
			log.Printf("mmdvm: RX header: %s → %s", h.MyCall, h.YourCall)
			// New transmission — restart the slow-data sequence counter so the
			// DPRS decoder aligns to the superframe (frame 0 = sync).
			dstarSeq = 0
			m.hdrCh <- h

		case mmdvmDStarData:
			if len(frm.payload) < dstar.FrameBytes {
				log.Printf("mmdvm: D-STAR voice frame too short (%d bytes)", len(frm.payload))
				continue
			}
			var slow [3]byte
			copy(slow[:], frm.payload[9:12])
			// Re-sync the synthesized counter on the D-STAR sync triplet
			// (55 2D 16, sent unscrambled every 21 frames). MMDVM data frames
			// carry no inline seq, so counting from the header alone drifts
			// permanently if any frame is dropped or the first frame isn't the
			// sync frame. Locking onto the self-identifying sync pattern keeps
			// DVFrame.Seq honest for downstream consumers. (The DPRS decoder
			// self-syncs the same way and no longer relies on this seq.)
			if slow == dstar.SyncSlowData {
				dstarSeq = 0
			}
			f := dstar.DVFrame{Seq: dstarSeq, SlowData: slow}
			copy(f.AMBE[:], frm.payload[:9])
			dstarSeq = (dstarSeq + 1) % (dstar.MaxSeq + 1)
			m.frmCh <- f

		case mmdvmDStarLost:
			log.Printf("mmdvm: D-STAR signal lost")
			m.frmCh <- dstar.DVFrame{End: true}

		case mmdvmDStarEOT:
			log.Printf("mmdvm: D-STAR end of transmission")
			m.frmCh <- dstar.DVFrame{End: true}

		case mmdvmACK:
			if len(frm.payload) >= 1 {
				log.Printf("mmdvm: ACK for cmd 0x%02X", frm.payload[0])
			}

		case mmdvmNAK:
			reason := byte(0)
			if len(frm.payload) >= 2 {
				reason = frm.payload[1]
			}
			log.Printf("mmdvm: NAK cmd=0x%02X reason=%d", frm.payload[0], reason)

		default:
			log.Printf("mmdvm: unhandled frame cmd=0x%02X (%d payload bytes)", frm.cmd, len(frm.payload))
		}
	}
}

// statusLoop sends GET_STATUS every 250ms as a keepalive.
func (m *MMDVMRadio) statusLoop(port mmdvmConn, stop <-chan struct{}) {
	defer m.wg.Done()
	log.Printf("mmdvm: statusLoop started")
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	failures := 0
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			m.mu.Lock()
			err := mmdvmWriteGetStatus(port)
			m.mu.Unlock()
			if err != nil {
				// Log the first failure only; the supervisor handles recovery.
				if failures == 0 {
					log.Printf("mmdvm: status poll error: %v", err)
				}
				failures++
			} else {
				failures = 0
			}
		}
	}
}
