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

// SerialRadio implements RadioInterface over a DV Gateway Terminal serial port.
type SerialRadio struct {
	mu   sync.Mutex
	port io.ReadWriteCloser
	cfg  Config
	open bool

	txVoiceSeq uint8 // absolute TX voice frame counter, reset on each new header

	hdrCh  chan dstar.DVHeader
	frmCh  chan dstar.DVFrame
	stopCh chan struct{}
	wg     sync.WaitGroup // tracks readLoop + pollLoop

	lastRx atomic.Int64 // UnixNano of the last frame from the radio; 0 = none yet

	// OnResponding, if set, is told whether the radio is answering: true
	// once it first replies (or replies again after going quiet), false when
	// it hasn't replied for silenceTimeout. A radio that is plugged in but
	// not in DV Gateway Terminal mode never replies. Set before Open; called
	// from the poll goroutine, so it must not block.
	OnResponding func(responding bool)
}

// silenceTimeout is how long the radio may go without sending a frame
// before it is reported as not answering. Polls go out every second and a
// radio in Terminal mode acks each one; a var so tests can shorten it.
var silenceTimeout = 5 * time.Second

// pollInterval is the keepalive poll period; a var so tests can shorten it.
var pollInterval = time.Second

// responding reports whether a radio is answering at now, given when the
// port opened and when the radio last sent a frame (zero = never). known is
// false during the grace period after opening, before the first reply.
func responding(opened, lastRx, now time.Time) (ok, known bool) {
	if !lastRx.IsZero() && now.Sub(lastRx) < silenceTimeout {
		return true, true
	}
	if lastRx.IsZero() && now.Sub(opened) < silenceTimeout {
		return false, false
	}
	return false, true
}

// NewSerialRadio returns a new, unopened SerialRadio.
func NewSerialRadio() *SerialRadio {
	return &SerialRadio{
		hdrCh: make(chan dstar.DVHeader, 8),
		frmCh: make(chan dstar.DVFrame, 32),
	}
}

func (r *SerialRadio) Open(cfg Config) error {
	waitForProbe(cfg.Port)
	if r.IsOpen() {
		return fmt.Errorf("radio: already open")
	}

	// DV Gateway Terminal protocol always uses 38400 baud (confirmed by RS-MS3W pcap).
	const baud = 38400

	mode := &serial.Mode{
		BaudRate: baud,
		DataBits: 8,
		StopBits: serial.OneStopBit,
		Parity:   serial.NoParity,
	}
	p, err := serial.Open(cfg.Port, mode)
	if err != nil {
		return fmt.Errorf("radio: open %s: %w", cfg.Port, err)
	}
	log.Printf("radio: opened %s at %d baud", cfg.Port, baud)
	if err := r.OpenStream(p, cfg); err != nil {
		p.Close() //nolint:errcheck
		return err
	}
	return nil
}

// OpenStream runs the DV Gateway Terminal protocol over an already open
// byte stream, e.g. a USB serial port opened by the Android app at 38400
// 8N1. The radio owns the stream from here on and closes it in Close. Reads
// returning io.EOF mean the port went away (the radio was unplugged).
func (r *SerialRadio) OpenStream(p io.ReadWriteCloser, cfg Config) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.open {
		return fmt.Errorf("radio: already open")
	}
	r.port = p
	r.cfg = cfg
	r.open = true
	r.stopCh = make(chan struct{})
	r.lastRx.Store(0)

	// Send FF FF FF init/flush sequence. This clears any partial frame state
	// in the radio's DV Gateway Terminal parser and primes the interface.
	// Observed in RS-MS3W pcap — the radio echoes it back, then responds
	// normally to polls. Without this, macOS gets only single FF bytes back.
	if err := writeInit(p); err != nil {
		log.Printf("radio: init flush write error: %v", err)
	} else {
		log.Printf("radio: init flush sent (FF FF FF)")
	}
	// Brief pause to let the radio process the flush before polling begins.
	time.Sleep(100 * time.Millisecond)

	r.wg.Add(2)
	go r.readLoop()
	go r.pollLoop()
	return nil
}

func (r *SerialRadio) Close() error {
	r.mu.Lock()
	if !r.open {
		r.mu.Unlock()
		return nil
	}
	close(r.stopCh)
	err := r.port.Close()
	r.open = false
	r.mu.Unlock()
	// Wait for goroutines to exit after releasing the lock (they need it).
	r.wg.Wait()
	return err
}

func (r *SerialRadio) IsOpen() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.open
}

func (r *SerialRadio) SendHeader(hdr dstar.DVHeader) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.open {
		return fmt.Errorf("radio: port not open")
	}
	r.txVoiceSeq = 0 // reset voice sequence counter for the new transmission
	return writeHeader(r.port, hdr)
}

func (r *SerialRadio) SendFrame(f dstar.DVFrame) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.open {
		return fmt.Errorf("radio: port not open")
	}
	seq := r.txVoiceSeq
	r.txVoiceSeq++
	return writeFrame(r.port, seq, f)
}

func (r *SerialRadio) RxHeaders() <-chan dstar.DVHeader { return r.hdrCh }
func (r *SerialRadio) RxFrames() <-chan dstar.DVFrame   { return r.frmCh }

func (r *SerialRadio) PTT(on bool) error {
	return nil
}

// readLoop runs in a background goroutine, parsing DV Gateway Terminal frames
// and dispatching headers and voice frames to their respective channels.
func (r *SerialRadio) readLoop() {
	defer r.wg.Done()
	log.Printf("radio: readLoop started")
	pollAckLogged := false

	for {
		frm, err := readFrame(r.port)
		if err != nil {
			select {
			case <-r.stopCh:
				return
			default:
			}
			if err == io.EOF || err == io.ErrUnexpectedEOF {
				log.Printf("radio: port closed")
				return
			}
			log.Printf("radio: read error: %v", err)
			continue
		}

		if frm.ftype == 0xFF {
			// Init flush echo or inter-frame noise — silently skip.
			continue
		}
		r.lastRx.Store(time.Now().UnixNano())

		switch frm.ftype {
		case typePollAck:
			if !pollAckLogged {
				log.Printf("radio: first poll ACK received — radio is communicating")
				pollAckLogged = true
			}
		case typeTXHeaderAck:
			log.Printf("radio: TX header ACK")
		case typeTXVoiceAck:
			// voice frame ACK — no action needed
		case typeRXHeader:
			if frm.header != nil {
				// Give up if Close runs while nobody is draining the
				// channel (the router already stopped), or Close's
				// wg.Wait would never return.
				select {
				case r.hdrCh <- *frm.header:
				case <-r.stopCh:
					return
				}
			}
		case typeRXVoice:
			if frm.voice != nil {
				select {
				case r.frmCh <- *frm.voice:
				case <-r.stopCh:
					return
				}
			}
		}
	}
}

// pollLoop sends a poll keepalive to the radio every second.
// The radio requires regular polls or it stops sending DV data.
// It also watches for replies, and reports through OnResponding when the
// radio starts or stops answering.
func (r *SerialRadio) pollLoop() {
	defer r.wg.Done()
	log.Printf("radio: pollLoop started")
	pollCount := 0
	opened := time.Now()
	var reported, wasOK bool // whether OnResponding has been called, and with what
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-r.stopCh:
			return
		case <-ticker.C:
			var last time.Time
			if ns := r.lastRx.Load(); ns != 0 {
				last = time.Unix(0, ns)
			}
			if ok, known := responding(opened, last, time.Now()); known && (!reported || ok != wasOK) {
				reported, wasOK = true, ok
				if ok {
					log.Printf("radio: radio is answering")
				} else {
					log.Printf("radio: WARNING — no reply from radio for %s; check the port and that the radio is in DV Gateway Terminal mode", silenceTimeout)
				}
				if r.OnResponding != nil {
					r.OnResponding(ok)
				}
			}

			r.mu.Lock()
			if r.open {
				if err := writePoll(r.port); err != nil {
					log.Printf("radio: poll error: %v", err)
				} else {
					pollCount++
					if pollCount <= 5 || pollCount%10 == 0 {
						log.Printf("radio: poll sent (#%d)", pollCount)
					}
				}
			}
			r.mu.Unlock()
		}
	}
}
