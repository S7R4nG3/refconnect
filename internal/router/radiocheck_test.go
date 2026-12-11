package router

import (
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/S7R4nG3/refconnect/internal/dstar"
)

// recRadio is a fakeRadio that also records what was written to it.
type recRadio struct {
	*fakeRadio
	recMu  sync.Mutex
	hdrs   []dstar.DVHeader
	frames []dstar.DVFrame
}

func newRecRadio() *recRadio { return &recRadio{fakeRadio: newFakeRadio()} }

func (r *recRadio) SendHeader(h dstar.DVHeader) error {
	r.recMu.Lock()
	r.hdrs = append(r.hdrs, h)
	r.recMu.Unlock()
	return r.fakeRadio.SendHeader(h)
}

func (r *recRadio) SendFrame(f dstar.DVFrame) error {
	r.recMu.Lock()
	r.frames = append(r.frames, f)
	r.recMu.Unlock()
	return r.fakeRadio.SendFrame(f)
}

func (r *recRadio) written() ([]dstar.DVHeader, []dstar.DVFrame) {
	r.recMu.Lock()
	defer r.recMu.Unlock()
	return append([]dstar.DVHeader(nil), r.hdrs...), append([]dstar.DVFrame(nil), r.frames...)
}

// fastCheck shortens Radio Check timing for a test, with no settle pause.
func fastCheck(t *testing.T, interval, idle time.Duration) {
	t.Helper()
	s, i, q := checkSettle, checkFrameInterval, checkIdleTimeout
	checkSettle, checkFrameInterval, checkIdleTimeout = 0, interval, idle
	t.Cleanup(func() { checkSettle, checkFrameInterval, checkIdleTimeout = s, i, q })
}

// armOnce returns a Config.RadioCheck armed for one transmission.
func armOnce() func() bool {
	var armed atomic.Bool
	armed.Store(true)
	return func() bool { return armed.CompareAndSwap(true, false) }
}

// nextCheck returns the next Radio Check event, skipping others.
func nextCheck(t *testing.T, rt *Router) Event {
	t.Helper()
	timeout := time.After(2 * time.Second)
	for {
		select {
		case e := <-rt.Events():
			if e.Check != CheckNone {
				return e
			}
		case <-timeout:
			t.Fatal("no Radio Check event")
		}
	}
}

var radioHeader = dstar.DVHeader{Flag1: 0x40, MyCall: "KR4GCQ  ", YourCall: "       E", RPT1: "DIRECT  ", RPT2: "DIRECT  "}

// keyUp sends a transmission of n frames from the radio; withEnd marks the last.
func keyUp(rad *fakeRadio, n int, withEnd bool) {
	rad.hdrCh <- radioHeader
	for i := 0; i < n; i++ {
		rad.frmCh <- dstar.DVFrame{Seq: uint8(i % 21), AMBE: [9]byte{byte(i)}, End: withEnd && i == n-1}
	}
}

func TestRadioCheckPlaysBackWithoutReflector(t *testing.T) {
	fastCheck(t, time.Millisecond, time.Second)
	rad := newRecRadio()
	rt := New(rad, nil, Config{RadioCheck: armOnce()})
	rt.Start()
	t.Cleanup(rt.Stop)

	keyUp(rad.fakeRadio, 5, true)
	if e := nextCheck(t, rt); e.Check != CheckRecording {
		t.Fatalf("first event = %v, want CheckRecording", e.Check)
	}
	if e := nextCheck(t, rt); e.Check != CheckPlaying || !strings.Contains(e.Note, "Playing it back") {
		t.Fatalf("second event = %v %q, want CheckPlaying straight after the transmission", e.Check, e.Note)
	}
	if e := nextCheck(t, rt); e.Check != CheckDone || !strings.Contains(e.Note, "finished") {
		t.Fatalf("last event = %v %q, want CheckDone finished", e.Check, e.Note)
	}

	hdrs, frames := rad.written()
	if len(hdrs) != 1 || hdrs[0].MyCall != radioHeader.MyCall || hdrs[0].YourCall != dstar.CQCall || hdrs[0].Flag1 != 0 {
		t.Fatalf("playback headers = %+v, want one CQ header from %q with no flags", hdrs, radioHeader.MyCall)
	}
	if len(frames) != 5+checkTailFrames {
		t.Fatalf("played %d frames, want 5 + %d of silence", len(frames), checkTailFrames)
	}
	last := len(frames) - 1
	for i, f := range frames {
		wantAMBE := dstar.SilenceAMBE
		if i < 5 {
			wantAMBE = [9]byte{byte(i)}
		}
		if f.AMBE != wantAMBE || f.Seq != uint8(i%21) || f.End != (i == last) {
			t.Fatalf("frame %d = %+v, want AMBE % X seq %d End=%v", i, f, wantAMBE, i%21, i == last)
		}
	}
}

func TestRadioCheckIsNotSentToReflector(t *testing.T) {
	fastCheck(t, time.Millisecond, time.Second)
	rad := newRecRadio()
	ref := newFakeReflector()
	rt := New(rad, ref, Config{RadioCheck: armOnce()})
	rt.Start()
	t.Cleanup(rt.Stop)

	keyUp(rad.fakeRadio, 3, true)
	for e := nextCheck(t, rt); e.Check != CheckDone; e = nextCheck(t, rt) {
	}
	select {
	case f := <-ref.txCh:
		t.Fatalf("Radio Check frame reached the reflector: %+v", f)
	default:
	}

	// The arm is used up: the next transmission goes to the reflector.
	keyUp(rad.fakeRadio, 3, true)
	for i := 0; i < 3; i++ {
		select {
		case <-ref.txCh:
		case <-time.After(2 * time.Second):
			t.Fatalf("frame %d of the next transmission didn't reach the reflector", i)
		}
	}
}

func TestRadioCheckEndsWhenRadioGoesQuiet(t *testing.T) {
	fastCheck(t, time.Millisecond, 30*time.Millisecond)
	rad := newRecRadio()
	rt := New(rad, nil, Config{RadioCheck: armOnce()})
	rt.Start()
	t.Cleanup(rt.Stop)

	keyUp(rad.fakeRadio, 4, false) // End frame lost
	for e := nextCheck(t, rt); e.Check != CheckDone; e = nextCheck(t, rt) {
	}
	_, frames := rad.written()
	if len(frames) != 4+checkTailFrames || !frames[len(frames)-1].End {
		t.Fatalf("played %d frames (last End=%v), want 4 + %d of silence ending with End",
			len(frames), len(frames) > 0 && frames[len(frames)-1].End, checkTailFrames)
	}
}

func TestRadioCheckCancelledByKeyingUp(t *testing.T) {
	fastCheck(t, 50*time.Millisecond, time.Second)
	rad := newRecRadio()
	rt := New(rad, nil, Config{RadioCheck: armOnce()})
	rt.Start()
	t.Cleanup(rt.Stop)

	keyUp(rad.fakeRadio, 20, true) // 1 s of playback
	for e := nextCheck(t, rt); e.Check != CheckPlaying; e = nextCheck(t, rt) {
	}
	rad.hdrCh <- radioHeader
	if e := nextCheck(t, rt); e.Check != CheckDone || !strings.Contains(e.Note, "cancelled") {
		t.Fatalf("event = %v %q, want CheckDone cancelled", e.Check, e.Note)
	}
	_, frames := rad.written()
	if len(frames) == 0 || len(frames) >= 20+checkTailFrames || !frames[len(frames)-1].End {
		t.Fatalf("cancelled playback wrote %d frames (last End=%v), want a cut-short stream closed with End",
			len(frames), len(frames) > 0 && frames[len(frames)-1].End)
	}
}

func TestRadioCheckHoldsReflectorAudio(t *testing.T) {
	fastCheck(t, 30*time.Millisecond, time.Second)
	rad := newRecRadio()
	ref := newFakeReflector()
	rt := New(rad, ref, Config{RadioCheck: armOnce()})
	rt.Start()
	t.Cleanup(rt.Stop)

	keyUp(rad.fakeRadio, 10, true) // ~300 ms of playback
	for e := nextCheck(t, rt); e.Check != CheckPlaying; e = nextCheck(t, rt) {
	}

	// A reflector stream arriving mid-playback is held back, with one note.
	ref.hdrCh <- testHeader
	if e := nextRX(t, rt); e.Delivered || e.Note != noteCheckHeld {
		t.Fatalf("header during playback: Delivered=%v Note=%q, want held with note", e.Delivered, e.Note)
	}
	ref.frmCh <- dstar.DVFrame{Seq: 1}
	if e := nextRX(t, rt); e.Delivered || e.Note != "" {
		t.Fatalf("frame during playback: Delivered=%v Note=%q, want held, no second note", e.Delivered, e.Note)
	}

	for e := nextCheck(t, rt); e.Check != CheckDone; e = nextCheck(t, rt) {
	}
	// After playback the stream's header is re-sent before its next frame.
	ref.frmCh <- dstar.DVFrame{Seq: 2}
	if e := nextRX(t, rt); !e.Delivered {
		t.Fatalf("frame after playback not delivered: %+v", e)
	}
	hdrs, _ := rad.written()
	if len(hdrs) != 2 || hdrs[1].MyCall != testHeader.MyCall {
		t.Fatalf("radio headers = %+v, want the playback header then %q re-sent", hdrs, testHeader.MyCall)
	}
}

func TestNoReflectorDropsTransmission(t *testing.T) {
	rad := newRecRadio()
	rt := New(rad, nil, Config{DropTXWhenDisconnected: true})
	rt.Start()
	t.Cleanup(rt.Stop)

	keyUp(rad.fakeRadio, 3, true) // must not block or panic
	select {
	case e := <-rt.Events():
		t.Fatalf("unexpected event without a reflector: %+v", e)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestRadioCheckPausesBeforePlayback(t *testing.T) {
	fastCheck(t, time.Millisecond, time.Second)
	checkSettle = 100 * time.Millisecond
	rad := newRecRadio()
	rt := New(rad, nil, Config{RadioCheck: armOnce()})
	rt.Start()
	t.Cleanup(rt.Stop)

	keyUp(rad.fakeRadio, 3, true)
	ended := time.Now()
	for e := nextCheck(t, rt); e.Check != CheckPlaying; e = nextCheck(t, rt) {
	}
	if d := time.Since(ended); d < 80*time.Millisecond {
		t.Fatalf("playback started %v after the transmission ended, want about checkSettle", d)
	}
}

func TestRadioCheckKeyUpDuringPauseCancels(t *testing.T) {
	fastCheck(t, time.Millisecond, time.Second)
	checkSettle = time.Hour
	rad := newRecRadio()
	rt := New(rad, nil, Config{RadioCheck: armOnce()})
	rt.Start()
	t.Cleanup(rt.Stop)

	keyUp(rad.fakeRadio, 3, true)
	if e := nextCheck(t, rt); e.Check != CheckRecording {
		t.Fatalf("event = %v, want CheckRecording", e.Check)
	}
	rad.hdrCh <- radioHeader
	if e := nextCheck(t, rt); e.Check != CheckDone || !strings.Contains(e.Note, "cancelled") {
		t.Fatalf("event = %v %q, want CheckDone cancelled", e.Check, e.Note)
	}
	if hdrs, frames := rad.written(); len(hdrs)+len(frames) != 0 {
		t.Fatalf("cancelled check wrote %d headers, %d frames to the radio", len(hdrs), len(frames))
	}
}

func TestRadioCheckDropsBareEndMarker(t *testing.T) {
	fastCheck(t, time.Millisecond, time.Second)
	rad := newRecRadio()
	rt := New(rad, nil, Config{RadioCheck: armOnce()})
	rt.Start()
	t.Cleanup(rt.Stop)

	// An MMDVM radio ends a transmission with an empty End frame.
	keyUp(rad.fakeRadio, 3, false)
	rad.frmCh <- dstar.DVFrame{End: true}
	for e := nextCheck(t, rt); e.Check != CheckDone; e = nextCheck(t, rt) {
	}
	_, frames := rad.written()
	if len(frames) != 3+checkTailFrames {
		t.Fatalf("played %d frames, want 3 + %d of silence (end marker dropped)", len(frames), checkTailFrames)
	}
	for _, f := range frames {
		if f.AMBE == ([9]byte{}) && f.End {
			t.Fatal("the empty end marker was played back")
		}
	}
}
