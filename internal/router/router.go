// Package router connects a RadioInterface to a Reflector, forwarding DV
// frames in both directions. It is the concurrency hub of the application.
package router

import (
	"bytes"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/S7R4nG3/refconnect/internal/aprs"
	"github.com/S7R4nG3/refconnect/internal/dstar"
	"github.com/S7R4nG3/refconnect/internal/protocol"
	"github.com/S7R4nG3/refconnect/internal/radio"
)

// Direction indicates which way a RouterEvent flowed.
type Direction int

const (
	DirTX Direction = iota // radio → reflector (transmit)
	DirRX                  // reflector → radio (receive)
)

// Event is emitted on the Events channel for every notable routing occurrence.
type Event struct {
	Direction Direction
	Header    *dstar.DVHeader // non-nil when a new transmission starts
	Frame     *dstar.DVFrame  // non-nil for voice frames
	Err       error

	// Delivered (RX only) reports that the header or voice frame was written
	// to the radio, and for a frame, that this transmission's header was
	// too, so the radio should be playing it.
	Delivered bool
	// Note is an informational message for the activity log.
	Note string

	// Check, when set, reports a Radio Check's progress (see CheckState);
	// such events carry no Header or Frame.
	Check CheckState
}

// rxStreamGap is the silence after which the next RX voice frame is treated
// as a new transmission (a stream that ended without an end-of-stream frame),
// unless its stream ID shows it is the same stream resuming after a stall.
var rxStreamGap = time.Second

// noteNoHeader is logged once per transmission when reflector voice reaches
// the radio without a header, e.g. one dropped for a bad CRC.
const noteNoHeader = "Receiving voice from the reflector without a valid header — the radio may not play it."

// noteStreamResumed is logged when a reflector stream stalls mid-transmission
// and then resumes; the router re-sends its header so the radio plays the rest.
const noteStreamResumed = "Reflector audio from %s paused for %.1fs mid-transmission (network delay) — resumed."

// Config controls router behaviour.
type Config struct {
	// MyCall is the local 8-char callsign with module suffix (e.g. "KR4GCQ D").
	// Used to rewrite RPT1 in outbound headers.
	MyCall string

	// ReflectorModule is the target module on the reflector (e.g. 'C').
	ReflectorModule byte

	// ReflectorCall is the reflector's D-STAR callsign (e.g. "REF001").
	// Combined with ReflectorModule to form RPT2 (e.g. "REF001 C").
	ReflectorCall string

	// Repeater means ReflectorCall is a repeater; with Protocol it picks the
	// RPT1/RPT2 layout (see linkRepeaters).
	Repeater bool
	Protocol protocol.Protocol

	// TXText is a D-STAR slow data text message (up to 20 chars) sent in
	// outgoing transmissions whose radio sends no TX message of its own; a
	// radio's own message passes through. It appears as the "User Message"
	// on reflector status pages and ircDDB Last Heard listings.
	TXText string

	// DPRS, if set, returns the TNC2 APRS position packet to embed as DPRS in
	// outgoing transmissions whose radio isn't sending GPS of its own, so
	// reflector dashboards can show the station on a map. ok=false sends
	// none. It is called from the TX goroutine about once a second while
	// transmitting.
	DPRS func() (tnc2 string, ok bool)

	// HidePosition, if set and true, keeps the station's position off the
	// air: the radio's own GPS blocks are replaced with filler and DPRS is
	// not embedded. The radio's GPS is still decoded into the GPS cache.
	// It is read once per transmission, at the header, so toggling it
	// mid-transmission can't leave a partial sentence.
	HidePosition func() bool

	// RadioCheck, if set, is called at each transmission's header and
	// reports whether that transmission is a Radio Check, consuming the
	// request: it is recorded instead of sent to the reflector, and played
	// back to the radio (see radiocheck.go).
	RadioCheck func() bool
}

// Router routes DV frames between a radio and a reflector.
type Router struct {
	radio     radio.RadioInterface
	reflector protocol.Reflector
	cfg       Config

	eventCh chan Event
	stopCh  chan struct{}
	wg      sync.WaitGroup // tracks txLoop + rxLoop
	once    sync.Once

	// gps caches the last GPS fix extracted from the radio's outbound
	// slow-data stream. Populated whenever the user keys up a radio with
	// GPS data enabled.
	gps     *aprs.Cache
	dprsDec dstar.DPRSDecoder

	// RX transmission state, owned by rxLoop.
	rxHeaderDelivered bool           // this transmission's header reached the radio
	rxNoHeaderNoted   bool           // noteNoHeader already sent for this transmission
	rxLastFrame       time.Time      // when the last RX header or frame arrived
	rxHeader          dstar.DVHeader // this transmission's header, for re-sending
	rxStreamOpen      bool           // rxHeader's stream has had no End frame yet
	rxStreamID        uint16         // network stream of this transmission; 0 = unknown
	// rxOffModule holds streams whose header named another module of the
	// linked reflector or repeater, with when each was last heard; their voice is
	// dropped (see offModule).
	rxOffModule map[uint16]time.Time

	// TX slow-data state for the current transmission, owned by txLoop (see
	// txSlowData).
	txTextSent   [4]bool   // which of our text blocks have been sent
	txRadioText  bool      // the radio sends its own text message; ours is not sent
	txGPS        gpsSource // whose GPS data this transmission carries
	txHidePos    bool      // Config.HidePosition, read at this transmission's header
	txDPRS       [][6]byte // our DPRS sentence being sent, as blocks
	txDPRSIdx    int       // next block of txDPRS to send
	txDPRSLogged bool
	txPending    [3]byte // second half of the block we're sending
	txPendingSeq uint8   // seq the second half belongs to; 0 = pass through
	txBlocks     txBlockCount

	// txText holds the slow-data blocks of the 20-char D-STAR text message.
	txText [4][6]byte

	// Radio Check state. check and checkCancel are owned by txLoop;
	// checkPlaying is guarded by outMu, which rxLoop holds while writing
	// to the radio. rxHeld/rxHeldNoted are owned by rxLoop.
	check        radioCheck
	checkCancel  func()
	outMu        sync.Mutex
	checkPlaying bool
	rxHeld       bool // reflector audio was held back for playback
	rxHeldNoted  bool // noteCheckHeld already sent for this stream
}

// New creates a Router.  Call Start to begin routing. ref may be nil when no
// reflector is linked: the radio's transmissions are then dropped, except a
// Radio Check.
func New(r radio.RadioInterface, ref protocol.Reflector, cfg Config) *Router {
	rt := &Router{
		radio:     r,
		reflector: ref,
		cfg:       cfg,
		eventCh:   make(chan Event, 16),
		stopCh:    make(chan struct{}),
		gps:       &aprs.Cache{},

		rxOffModule: make(map[uint16]time.Time),
	}
	if cfg.TXText != "" {
		rt.txText = dstar.TextMessageBlocks(cfg.TXText)
		log.Printf("router: default TX text message (when the radio sends none): %q", cfg.TXText)
	}
	return rt
}

// GPS returns the shared GPS cache updated from the radio's outbound
// slow-data stream. Callers should only read from the returned cache.
func (rt *Router) GPS() *aprs.Cache { return rt.gps }

// linkRepeaters returns the RPT1/RPT2 the link target accepts:
//   - reflector, or repeater over DCS: MyCall / target+module ("KR4GCQ D" / "REF001 C")
//   - repeater over DExtra: target+module / target+'G' ("W4ABC  B" / "W4ABC  G")
//   - repeater over DPlus: target+module in both ("W4ABC  B" / "W4ABC  B"). DPlus
//     (AA4RC, on Icom G2 gateways) routes link traffic by RPT2 and logged
//     "W4ABC  G" as TX on G; ircDDBGateway and QnetGateway key on RPT1.
//
// RPT1 = MyCall keeps the suffix sent in the connect packet; XRF reflectors
// drop headers where they differ.
func (rt *Router) linkRepeaters() (rpt1, rpt2 string) {
	target := withModule(rt.cfg.ReflectorCall, rt.cfg.ReflectorModule)
	if rt.cfg.Repeater && rt.cfg.Protocol == protocol.ProtoDPlus {
		return target, target
	}
	if rt.cfg.Repeater && rt.cfg.Protocol != protocol.ProtoDCS {
		return target, withModule(rt.cfg.ReflectorCall, 'G')
	}
	return dstar.PadCallsign(rt.cfg.MyCall, 8), target
}

// withModule pads call to 8 chars with mod as the 8th ("REF001" + 'C' → "REF001 C").
func withModule(call string, mod byte) string {
	b := []byte(dstar.PadCallsign(call, 8))
	b[7] = mod
	return string(b)
}

// txAllowed reports whether the radio's transmissions can go to the
// reflector: only while it is linked.
func (rt *Router) txAllowed() bool {
	return rt.reflector != nil && rt.reflector.State() == protocol.StateConnected
}

// Events returns the channel of routing events consumed by the UI.
func (rt *Router) Events() <-chan Event { return rt.eventCh }

// Start spawns the routing goroutines. It is idempotent.
func (rt *Router) Start() {
	rt.once.Do(func() {
		rt.wg.Add(2)
		go rt.txLoop() // radio → reflector
		go rt.rxLoop() // reflector → radio
	})
}

// Stop signals the routing goroutines to exit, waits for them to finish,
// then closes the event channel so consumers (UI) unblock.
func (rt *Router) Stop() {
	select {
	case <-rt.stopCh:
		return // already stopped
	default:
		close(rt.stopCh)
	}
	rt.wg.Wait()
	close(rt.eventCh)
}

// rewriteHeaderForReflector rewrites the routing fields in a header received
// from the radio before forwarding to the reflector. The radio sends headers
// with RPT1/RPT2 set to "DIRECT  " (or local repeater); the reflector needs
// proper gateway routing to register the transmission.
func (rt *Router) rewriteHeaderForReflector(hdr *dstar.DVHeader) {
	if rt.cfg.MyCall == "" {
		return
	}
	hdr.RPT1, hdr.RPT2 = rt.linkRepeaters()
	// URCALL = "CQCQCQ  " for a general call. Gateway commands ("       E"
	// echo etc.) are replaced too: gateways only run them from their own RF
	// (see commandNote).
	hdr.YourCall = dstar.CQCall
	// Flag1 = 0x00 for a forwarded (not TX-direction) header
	hdr.Flag1 = 0x00
	log.Printf("router: rewrite header for reflector: RPT1=%q RPT2=%q URCALL=%q MYCALL=%q",
		hdr.RPT1, hdr.RPT2, hdr.YourCall, hdr.MyCall)
}

// isGatewayCommand reports whether urcall is a one-letter gateway command:
// seven spaces then a letter ("       E").
func isGatewayCommand(urcall string) bool {
	if len(urcall) != 8 || urcall[:7] != "       " {
		return false
	}
	c := urcall[7]
	return c >= 'A' && c <= 'Z'
}

// commandNote explains, for the activity log, that the radio's UR gateway
// command was sent as CQCQCQ. Gateways ignore commands arriving over a link
// (confirmed on DStarGateway and WS4VA's Icom G2 gateway, issue #29), so
// there is no point passing them through.
func commandNote(urcall string) string {
	what := map[byte]string{'E': "echo test", 'I': "info", 'U': "unlink"}[urcall[7]]
	if what == "" {
		what = "gateway command"
	}
	return "Your radio's UR is set to \"" + urcall + "\" (" + what +
		"). Gateway commands only work over RF, so it was sent as CQCQCQ. " +
		"For an echo test, link to an echo module (E) with UR set to CQCQCQ."
}

// txLoop reads from the radio and forwards to the reflector (TX path).
// It also sniffs slow-data for DPRS position reports and feeds them into
// the shared GPS cache.
func (rt *Router) txLoop() {
	defer rt.wg.Done()
	for {
		select {
		case <-rt.stopCh:
			rt.discardCheck()
			return
		case <-rt.check.idleC():
			log.Printf("router: Radio Check — radio went quiet without an end-of-stream frame")
			rt.finishCheck()
		case hdr, ok := <-rt.radio.RxHeaders():
			if !ok {
				return
			}
			// Keying up stops a Radio Check playback, and ends a recording
			// whose End frame was lost.
			rt.cancelCheck()
			if rt.check.recording {
				rt.discardCheck()
			}
			if rt.cfg.RadioCheck != nil && rt.cfg.RadioCheck() {
				rt.startCheck(hdr)
				continue
			}
			if !rt.txAllowed() {
				continue
			}
			rt.dprsDec.Reset()
			rt.txTextSent, rt.txRadioText, rt.txGPS = [4]bool{}, false, gpsNone
			rt.txHidePos = rt.cfg.HidePosition != nil && rt.cfg.HidePosition()
			rt.txDPRS, rt.txDPRSIdx, rt.txDPRSLogged = nil, 0, false
			rt.txPendingSeq = 0
			rt.txBlocks = txBlockCount{}
			var note string
			if rt.cfg.MyCall != "" && isGatewayCommand(hdr.YourCall) {
				note = commandNote(hdr.YourCall)
				log.Printf("router: radio sent gateway command URCALL=%q; replaced with CQCQCQ", hdr.YourCall)
			}
			rt.rewriteHeaderForReflector(&hdr)
			if err := rt.reflector.SendHeader(hdr); err != nil {
				rt.emit(Event{Direction: DirTX, Err: err})
				continue
			}
			h := hdr
			evt := Event{Direction: DirTX, Header: &h, Note: note}
			if note != "" {
				rt.emitWait(evt) // don't let a full queue drop the note
			} else {
				rt.emit(evt)
			}

		case frm, ok := <-rt.radio.RxFrames():
			if !ok {
				return
			}
			if rt.check.recording {
				rt.recordCheck(frm)
				continue
			}
			if !rt.txAllowed() {
				continue // link went down mid-transmission
			}
			// Sniff slow-data for DPRS sentences before forwarding.
			for _, sentence := range rt.dprsDec.Feed(frm.SlowData, frm.Seq) {
				rt.handleDPRSSentence(sentence)
			}
			frm.SlowData = rt.txSlowData(frm)
			if frm.End {
				log.Printf("router: TX end-of-stream (seq=%d)", frm.Seq)
				rt.logTXBlocks()
			}
			if err := rt.reflector.SendFrame(frm); err != nil {
				rt.emit(Event{Direction: DirTX, Err: err})
				continue
			}
			f := frm
			rt.emit(Event{Direction: DirTX, Frame: &f})
		}
	}
}

// gpsSource records whose GPS data a transmission carries, so the radio's
// and our DPRS sentences are never interleaved (receivers concatenate GPS
// blocks into one sentence).
type gpsSource int

const (
	gpsNone  gpsSource = iota
	gpsRadio           // the radio's own GPS passes through
	gpsOurs            // we embed the position from Config.DPRS
)

// txSlowData picks the slow data forwarded to the reflector for one TX frame,
// working in 6-byte blocks (an odd/even frame pair), the way radios mix their
// TX message and GPS:
//
//   - the radio's text-message blocks pass through, and from the first one
//     our own text message (Config.TXText) is no longer sent in this
//     transmission: a radio with a TX message set keeps it. Receivers keep
//     the last copy of each of the four blocks, so the radio's complete
//     message replaces any of ours sent before it;
//   - the radio's GPS blocks pass through unchanged, from the first frame,
//     unless the position is hidden (then they carry our text message if
//     it is not yet sent, else filler);
//   - idle blocks carry our text message (if not yet sent this transmission
//     and the radio sends none), then our DPRS position when the radio
//     isn't sending GPS of its own and the position isn't hidden;
//   - anything else passes through.
func (rt *Router) txSlowData(frm dstar.DVFrame) [3]byte {
	rt.txBlocks.frames++
	seq := frm.Seq % (dstar.MaxSeq + 1)
	if seq == 0 {
		return frm.SlowData // sync
	}
	if seq%2 == 0 {
		if rt.txPendingSeq == seq {
			rt.txPendingSeq = 0
			return dstar.ScrambleSlowData(rt.txPending, seq)
		}
		return frm.SlowData
	}
	radioType := dstar.ScrambleSlowData(frm.SlowData, seq)[0]
	rt.txBlocks.count(radioType)
	block, replace := rt.txBlock(radioType)
	if !replace {
		rt.txPendingSeq = 0
		return frm.SlowData
	}
	copy(rt.txPending[:], block[3:])
	rt.txPendingSeq = seq + 1
	return dstar.ScrambleSlowData([3]byte{block[0], block[1], block[2]}, seq)
}

// txBlock decides what replaces the radio's slow-data block of the given
// type (its first, unscrambled byte). replace=false passes the radio's block.
func (rt *Router) txBlock(radioType byte) (block [6]byte, replace bool) {
	switch radioType & 0xF0 {
	case dstar.BlockTypeMessage:
		if !rt.txRadioText {
			rt.txRadioText = true
			log.Printf("router: radio sends its own TX message; passing it through")
		}
		return block, false
	case dstar.BlockTypeGPS:
		if rt.txHidePos {
			// The radio's position stays off the air; its blocks carry our
			// text if that is still unsent (a radio with GPS on and no TX
			// message may leave no other room for it).
			if b, ok := rt.nextTextBlock(); ok {
				return b, true
			}
			return dstar.FillerBlock, true
		}
		if rt.txGPS == gpsOurs {
			return dstar.FillerBlock, true // ours is in progress
		}
		rt.txGPS = gpsRadio
		return block, false
	case dstar.BlockTypeFiller, 0x00:
		if b, ok := rt.nextTextBlock(); ok {
			return b, true
		}
		if rt.txGPS != gpsRadio && !rt.txHidePos {
			if b, ok := rt.nextDPRSBlock(); ok {
				rt.txGPS = gpsOurs
				return b, true
			}
		}
	}
	return block, false
}

// nextTextBlock returns the next block of our text message not yet sent in
// this transmission, unless the radio sends a message of its own.
func (rt *Router) nextTextBlock() ([6]byte, bool) {
	if rt.cfg.TXText == "" || rt.txRadioText {
		return [6]byte{}, false
	}
	for n, sent := range rt.txTextSent {
		if !sent {
			rt.txTextSent[n] = true
			return rt.txText[n], true
		}
	}
	return [6]byte{}, false
}

// txBlockCount tallies the frames and slow-data blocks the radio sent in
// one transmission, blocks by type, for the end-of-stream log line.
type txBlockCount struct {
	frames, text, gps, idle, other int
	otherTypes                     []byte // distinct first bytes of the other blocks
}

func (c *txBlockCount) count(radioType byte) {
	switch radioType & 0xF0 {
	case dstar.BlockTypeMessage:
		c.text++
	case dstar.BlockTypeGPS:
		c.gps++
	case dstar.BlockTypeFiller, 0x00:
		c.idle++
	default:
		c.other++
		if !bytes.Contains(c.otherTypes, []byte{radioType}) && len(c.otherTypes) < 8 {
			c.otherTypes = append(c.otherTypes, radioType)
		}
	}
}

// logTXBlocks logs, once per transmission, what slow data the radio sent
// and whether its own text message or our whole one went out with it.
func (rt *Router) logTXBlocks() {
	sent := 0
	for _, s := range rt.txTextSent {
		if s {
			sent++
		}
	}
	c := rt.txBlocks
	text := fmt.Sprintf("our text message %d/4 blocks sent", sent)
	if rt.txRadioText {
		text = "radio's text message passed through"
	}
	other := ""
	if c.other > 0 {
		other = fmt.Sprintf(" (types % X)", c.otherTypes)
	}
	log.Printf("router: TX slow data from radio: %d frames; %d text, %d GPS, %d idle, %d other%s blocks; %s (position hidden: %v)",
		c.frames, c.text, c.gps, c.idle, c.other, other, text, rt.txHidePos)
}

// nextDPRSBlock returns the next block of our DPRS position sentence,
// starting a fresh sentence (with the current position) after the last one.
func (rt *Router) nextDPRSBlock() ([6]byte, bool) {
	if rt.txDPRSIdx >= len(rt.txDPRS) {
		rt.txDPRS, rt.txDPRSIdx = nil, 0
		if rt.cfg.DPRS == nil {
			return [6]byte{}, false
		}
		tnc2, ok := rt.cfg.DPRS()
		if !ok {
			return [6]byte{}, false
		}
		rt.txDPRS = dstar.DPRSBlocks(aprs.WrapDPRS(tnc2))
		if !rt.txDPRSLogged {
			rt.txDPRSLogged = true
			log.Printf("router: embedding DPRS position in TX: %s", tnc2)
		}
	}
	b := rt.txDPRS[rt.txDPRSIdx]
	rt.txDPRSIdx++
	return b, true
}

// handleDPRSSentence validates a slow-data DPRS sentence, parses the
// embedded position if possible, and updates the GPS cache.
func (rt *Router) handleDPRSSentence(sentence string) {
	log.Printf("router: DPRS candidate sentence: %q", sentence)
	payload, ok := aprs.ValidateDPRS(sentence)
	if !ok {
		// Accept NMEA-only sentences too — some radios emit raw $GPRMC/$GPGGA
		// without the $$CRC wrapper.
		log.Printf("router: DPRS $$CRC framing/checksum not valid — trying raw payload as NMEA/TNC2")
		payload = sentence
	}
	pos, ok := aprs.ParsePosition(payload)
	if !ok {
		log.Printf("router: DPRS position parse failed for %q", payload)
		return
	}
	rt.gps.Set(pos)
	log.Printf("router: GPS fix from radio: %.5f, %.5f", pos.Lat, pos.Lon)
}

// rxLoop reads from the reflector and forwards to the radio (RX path).
func (rt *Router) rxLoop() {
	defer rt.wg.Done()
	// Without a reflector the channels stay nil and never deliver.
	var rxHdrs <-chan dstar.DVHeader
	var rxFrms <-chan dstar.DVFrame
	if rt.reflector != nil {
		rxHdrs, rxFrms = rt.reflector.RxHeaders(), rt.reflector.RxFrames()
	}
	for {
		select {
		case <-rt.stopCh:
			return
		case hdr, ok := <-rxHdrs:
			if !ok {
				return
			}
			if mod, off := rt.offModule(hdr); off {
				log.Printf("router: RX header for module %c, not %c — dropping stream %04X: MYCALL=%q RPT1=%q RPT2=%q",
					mod, rt.cfg.ReflectorModule, hdr.StreamID, hdr.MyCall, hdr.RPT1, hdr.RPT2)
				rt.dropStream(hdr.StreamID)
				continue
			}
			if gw, other := rt.otherGateway(hdr); other {
				log.Printf("router: RX header addressed to %s's gateway, not %s — dropping stream %04X: MYCALL=%q URCALL=%q RPT1=%q RPT2=%q",
					gw, rt.cfg.ReflectorCall, hdr.StreamID, hdr.MyCall, hdr.YourCall, hdr.RPT1, hdr.RPT2)
				rt.dropStream(hdr.StreamID)
				continue
			}
			delete(rt.rxOffModule, hdr.StreamID)
			log.Printf("router: RX header from reflector: MYCALL=%q URCALL=%q RPT1=%q RPT2=%q",
				hdr.MyCall, hdr.YourCall, hdr.RPT1, hdr.RPT2)
			rt.rxHeld, rt.rxHeldNoted = false, false
			delivered := rt.deliverRX(func() error { return rt.radio.SendHeader(hdr) })
			rt.rxHeaderDelivered = delivered
			rt.rxNoHeaderNoted = false
			rt.rxLastFrame = time.Now()
			rt.rxHeader = hdr
			rt.rxStreamOpen = true
			rt.rxStreamID = hdr.StreamID
			h := hdr
			evt := Event{Direction: DirRX, Header: &h, Delivered: delivered, Note: rt.heldNote()}
			if evt.Note != "" {
				rt.emitWait(evt)
			} else {
				rt.emit(evt)
			}

		case frm, ok := <-rxFrms:
			if !ok {
				return
			}
			if _, off := rt.rxOffModule[frm.StreamID]; off && frm.StreamID != 0 {
				if frm.End {
					delete(rt.rxOffModule, frm.StreamID)
				} else {
					rt.rxOffModule[frm.StreamID] = time.Now()
				}
				continue
			}
			var note string
			gap := time.Since(rt.rxLastFrame)
			sameStream := rt.rxStreamOpen && frm.StreamID != 0 && frm.StreamID == rt.rxStreamID
			otherStream := frm.StreamID != 0 && rt.rxStreamID != 0 && frm.StreamID != rt.rxStreamID
			switch {
			case sameStream && gap > rxStreamGap:
				// The stream stalled and resumed. The radio has likely
				// closed RX in the gap, so give it the header again.
				log.Printf("router: RX stream %04X resumed after %v gap — re-sending header", frm.StreamID, gap.Round(time.Millisecond))
				hdr := rt.rxHeader
				rt.rxHeaderDelivered = rt.deliverRX(func() error { return rt.radio.SendHeader(hdr) })
				note = fmt.Sprintf(noteStreamResumed, strings.TrimSpace(hdr.MyCall), gap.Seconds())
			case sameStream:
			case gap > rxStreamGap, otherStream:
				// A new transmission whose header never arrived.
				rt.rxHeaderDelivered = false
				rt.rxNoHeaderNoted = false
				rt.rxStreamOpen = false
				rt.rxStreamID = frm.StreamID
			}
			rt.rxLastFrame = time.Now()

			// A stream held back during a Radio Check playback gets its
			// header again once playback is over.
			if rt.rxHeld && rt.rxStreamOpen {
				rt.rxHeld = false
				hdr := rt.rxHeader
				rt.rxHeaderDelivered = rt.deliverRX(func() error { return rt.radio.SendHeader(hdr) })
				if rt.rxHeaderDelivered {
					log.Printf("router: Radio Check playback over — re-sent RX header for %q", hdr.MyCall)
				}
			}

			sent := rt.deliverRX(func() error { return rt.radio.SendFrame(frm) })
			f := frm
			evt := Event{Direction: DirRX, Frame: &f, Delivered: sent && rt.rxHeaderDelivered, Note: note}
			if held := rt.heldNote(); held != "" {
				evt.Note = held
			}
			if sent && !rt.rxHeaderDelivered && !rt.rxNoHeaderNoted {
				rt.rxNoHeaderNoted = true
				log.Printf("router: RX voice reaching radio without a delivered header")
				evt.Note = noteNoHeader
			}
			if frm.End {
				rt.rxHeaderDelivered = false
				rt.rxNoHeaderNoted = false
				rt.rxStreamOpen = false
				rt.rxHeld, rt.rxHeldNoted = false, false
			}
			if evt.Note != "" {
				rt.emitWait(evt) // don't let a full queue drop the note
			} else {
				rt.emit(evt)
			}
		}
	}
}

// offModuleExpiry: a dropped off-module stream not heard from for this long
// is forgotten.
const offModuleExpiry = 5 * time.Second

// dropStream drops the rest of an RX stream whose header was rejected:
// its voice frames are recognised by stream ID until End or offModuleExpiry.
func (rt *Router) dropStream(id uint16) {
	if id == 0 {
		return
	}
	now := time.Now()
	for old, seen := range rt.rxOffModule {
		if now.Sub(seen) > offModuleExpiry {
			delete(rt.rxOffModule, old)
		}
	}
	rt.rxOffModule[id] = now
}

// otherGateway reports whether an RX header is addressed to another
// station's gateway (RPT2 "<call>  G" for a call that isn't the linked
// reflector's or repeater's), and whose. A reflector relays such streams,
// e.g. a user's link command to their own gateway (RPT1 "REF001 C",
// RPT2 "KK4BXE G", URCALL "REF077CL"), but they aren't traffic on the
// link, so they aren't played or listed.
func (rt *Router) otherGateway(hdr dstar.DVHeader) (string, bool) {
	if rt.cfg.ReflectorCall == "" || len(hdr.RPT2) != 8 || hdr.RPT2[7] != 'G' {
		return "", false
	}
	call := strings.TrimRight(hdr.RPT2[:7], " ")
	if call == "" || strings.EqualFold(call, rt.cfg.ReflectorCall) {
		return "", false
	}
	return call, true
}

// offModule reports whether an RX header belongs to a module of the linked
// reflector or repeater other than ours, and which. A REF reflector or a
// repeater gateway sends a DPlus link every module's traffic (its login
// names no module), tagging each stream's module in RPT2 ("REF001 B",
// "W4FJ   B") or, with RPT2 "<call>  G", in RPT1 ("W4NYR  C"). Only a header
// that names our target with a different module is off-module: 'G' (a
// gateway suffix) and headers naming other callsigns say nothing about the
// module, so they pass.
func (rt *Router) offModule(hdr dstar.DVHeader) (byte, bool) {
	if rt.cfg.ReflectorCall == "" || rt.cfg.ReflectorModule == 0 {
		return 0, false
	}
	want := rt.cfg.ReflectorModule
	moduleOf := func(call string) byte {
		if len(call) != 8 {
			return 0
		}
		if !strings.EqualFold(strings.TrimRight(call[:7], " "), rt.cfg.ReflectorCall) {
			return 0
		}
		m := call[7]
		if m < 'A' || m > 'Z' || (m == 'G' && want != 'G') {
			return 0
		}
		return m
	}
	m2, m1 := moduleOf(hdr.RPT2), moduleOf(hdr.RPT1)
	if m2 == want || m1 == want {
		return 0, false
	}
	if m2 != 0 {
		return m2, true
	}
	if m1 != 0 {
		return m1, true
	}
	return 0, false
}

// deliverRX sends to the radio if it is open, reporting whether the write
// happened. A temporarily unusable link (radio.ErrLinkDown) isn't an error:
// the radio reports its own link state. While a Radio Check plays back,
// nothing is written and rxHeld is set.
func (rt *Router) deliverRX(send func() error) bool {
	rt.outMu.Lock()
	defer rt.outMu.Unlock()
	if rt.checkPlaying {
		rt.rxHeld = true
		return false
	}
	if !rt.radio.IsOpen() {
		return false
	}
	err := send()
	if err != nil && !errors.Is(err, radio.ErrLinkDown) {
		rt.emit(Event{Direction: DirRX, Err: err})
	}
	return err == nil
}

// heldNote returns noteCheckHeld the first time a stream is held back for a
// Radio Check playback, else "".
func (rt *Router) heldNote() string {
	if !rt.rxHeld || rt.rxHeldNoted {
		return ""
	}
	rt.rxHeldNoted = true
	return noteCheckHeld
}

// emitWait is emit for events that must not be dropped; it blocks until the
// UI takes the event or the router stops.
func (rt *Router) emitWait(e Event) {
	select {
	case <-rt.stopCh:
	case rt.eventCh <- e:
	}
}

func (rt *Router) emit(e Event) {
	select {
	case <-rt.stopCh:
		return // stopped; eventCh is closed
	case rt.eventCh <- e:
	default: // drop if UI is not consuming fast enough
	}
}
