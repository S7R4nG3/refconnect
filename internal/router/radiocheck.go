package router

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/S7R4nG3/refconnect/internal/dstar"
	"github.com/S7R4nG3/refconnect/internal/radio"
)

// Radio Check lets the user hear how they sound. Once armed (Config.RadioCheck),
// the radio's next transmission is recorded instead of being sent to the
// reflector, then played back to the radio checkSettle after it ends. It
// needs no reflector link.

// CheckState is a Radio Check's progress, reported on Event.Check.
type CheckState int

const (
	CheckNone      CheckState = iota // not a Radio Check event
	CheckRecording                   // the armed transmission started and is being recorded
	CheckPlaying                     // the recording is playing back on the radio
	CheckDone                        // finished, cancelled or nothing recorded; Note says which
)

// checkSettle is the pause between the end of the transmission and playback,
// so the radio has dropped back to receive before the first frame arrives
// and doesn't clip the start.
var checkSettle = 250 * time.Millisecond

// checkTailFrames is the silence (13 frames ≈ 250 ms) played after the
// recording, before its End frame. A radio drops the voice it still has
// buffered when a stream ends, which would cut off the last words.
const checkTailFrames = 13

// checkFrameInterval paces playback at the D-STAR voice frame rate.
var checkFrameInterval = 20 * time.Millisecond

// checkIdleTimeout ends a recording whose End frame never arrived.
var checkIdleTimeout = time.Second

// maxCheckFrames caps a recording at 60 s; later frames are not kept.
const maxCheckFrames = 60 * 50

// noteCheckHeld is logged once per reflector stream held back by playback.
const noteCheckHeld = "Reflector audio isn't played while your Radio Check plays back."

// radioCheck is the recording in progress, owned by txLoop.
type radioCheck struct {
	recording bool
	header    dstar.DVHeader
	frames    []dstar.DVFrame
	truncated bool
	idle      *time.Timer // fires when the radio goes quiet without an End frame
}

// idleC is the idle timer's channel, or nil (never ready) when not recording.
func (c *radioCheck) idleC() <-chan time.Time {
	if c.idle == nil {
		return nil
	}
	return c.idle.C
}

// startCheck begins recording an armed Radio Check transmission.
func (rt *Router) startCheck(hdr dstar.DVHeader) {
	rt.check = radioCheck{
		recording: true,
		header:    hdr,
		frames:    make([]dstar.DVFrame, 0, 10*50),
		idle:      time.NewTimer(checkIdleTimeout),
	}
	log.Printf("router: Radio Check — recording transmission from %q (not sent to the reflector)", hdr.MyCall)
	rt.emitWait(Event{Direction: DirTX, Check: CheckRecording,
		Note: "Radio Check: recording. Unkey when you're done."})
}

// recordCheck adds a radio frame to the Radio Check recording.
func (rt *Router) recordCheck(f dstar.DVFrame) {
	c := &rt.check
	c.idle.Reset(checkIdleTimeout)
	if len(c.frames) < maxCheckFrames {
		c.frames = append(c.frames, f)
	} else {
		c.truncated = true
	}
	if f.End {
		rt.finishCheck()
	}
}

// discardCheck drops a recording in progress.
func (rt *Router) discardCheck() {
	if rt.check.idle != nil {
		rt.check.idle.Stop()
	}
	rt.check = radioCheck{}
}

// finishCheck ends the recording and starts its playback.
func (rt *Router) finishCheck() {
	hdr, frames, truncated := rt.check.header, rt.check.frames, rt.check.truncated
	rt.discardCheck()
	if n := len(frames); n > 0 && frames[n-1].End && frames[n-1].AMBE == ([9]byte{}) {
		frames = frames[:n-1] // a bare end marker (MMDVM), not audio
	}
	if len(frames) == 0 {
		rt.emitWait(Event{Direction: DirTX, Check: CheckDone,
			Note: "Radio Check: no audio was recorded."})
		return
	}

	secs := float64(len(frames)) * 0.02 // 20 ms per D-STAR voice frame
	log.Printf("router: Radio Check — recorded %d frames (%.1fs); playing back", len(frames), secs)
	note := fmt.Sprintf("Radio Check: recorded %.1f s. Playing it back.", secs)
	if truncated {
		note += fmt.Sprintf(" Only the first %d s were kept.", maxCheckFrames/50)
	}

	ctx, cancel := context.WithCancel(context.Background())
	rt.checkCancel = cancel
	rt.wg.Add(1)
	go rt.playCheck(ctx, hdr, padCheck(frames), note)
}

// padCheck ends a recording with checkTailFrames of silence, continuing its
// D-STAR sequence, the last of them marked End.
func padCheck(frames []dstar.DVFrame) []dstar.DVFrame {
	frames[len(frames)-1].End = false
	seq := frames[len(frames)-1].Seq
	for i := 0; i < checkTailFrames; i++ {
		seq = (seq + 1) % (dstar.MaxSeq + 1)
		frames = append(frames, dstar.DVFrame{Seq: seq, AMBE: dstar.SilenceAMBE, SlowData: dstar.NullSlowData(seq)})
	}
	frames[len(frames)-1].End = true
	return frames
}

// cancelCheck stops a pending or playing Radio Check playback.
func (rt *Router) cancelCheck() {
	if rt.checkCancel != nil {
		rt.checkCancel()
		rt.checkCancel = nil
	}
}

// playCheck plays a recording back to the radio, paced at the voice frame
// rate, announcing it with note. Reflector audio is held back meanwhile (see
// deliverRX) so the two streams never interleave. A cancelled playback ends
// with an End frame so the radio closes the stream at once.
func (rt *Router) playCheck(ctx context.Context, hdr dstar.DVHeader, frames []dstar.DVFrame, note string) {
	defer rt.wg.Done()
	const cancelNote = "Radio Check cancelled: you keyed up again."

	settle := time.NewTimer(checkSettle)
	defer settle.Stop()
	select {
	case <-rt.stopCh:
		return
	case <-ctx.Done():
		log.Printf("router: Radio Check cancelled before playback — radio keyed up")
		rt.emitWait(Event{Direction: DirRX, Check: CheckDone, Note: cancelNote})
		return
	case <-settle.C:
	}

	rt.setCheckPlaying(true)
	defer rt.setCheckPlaying(false) // on stop
	rt.emitWait(Event{Direction: DirRX, Check: CheckPlaying, Note: note})

	// done ends playback before reporting it, so reflector audio flows again
	// by the time anyone hears the check is over.
	done := func(note string) {
		rt.setCheckPlaying(false)
		rt.emitWait(Event{Direction: DirRX, Check: CheckDone, Note: note})
	}
	failed := func(err error) {
		log.Printf("router: Radio Check playback failed: %v", err)
		note := "Radio Check: playback failed: " + err.Error()
		if errors.Is(err, radio.ErrLinkDown) {
			note = "Radio Check: the radio link is down, so the recording couldn't be played."
		}
		done(note)
	}

	// Played back like reflector traffic: a CQ to the radio, no flags.
	hdr.Flag1, hdr.Flag2, hdr.Flag3 = 0, 0, 0
	hdr.YourCall = dstar.CQCall
	hdr.StreamID = 0
	if err := rt.radio.SendHeader(hdr); err != nil {
		failed(err)
		return
	}
	tick := time.NewTicker(checkFrameInterval)
	defer tick.Stop()
	for _, f := range frames {
		select {
		case <-rt.stopCh:
			return
		case <-ctx.Done():
			f.End = true
			rt.radio.SendFrame(f) //nolint:errcheck // best effort: close the stream
			log.Printf("router: Radio Check cancelled — radio keyed up")
			done(cancelNote)
			return
		case <-tick.C:
		}
		if err := rt.radio.SendFrame(f); err != nil {
			failed(err)
			return
		}
	}
	log.Printf("router: Radio Check playback finished (%d frames)", len(frames))
	done("Radio Check: playback finished.")
}

// setCheckPlaying marks playback as running or over. Under outMu, so a
// reflector frame is never written to the radio once playback has begun.
func (rt *Router) setCheckPlaying(on bool) {
	rt.outMu.Lock()
	rt.checkPlaying = on
	rt.outMu.Unlock()
}
