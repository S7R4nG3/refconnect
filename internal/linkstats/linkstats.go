// Package linkstats measures the health of a reflector or repeater link from
// the packets it receives, for the link quality indicator.
//
// Two kinds of loss are counted over a rolling window:
//
//   - Voice frames: each carries a sequence number 0–20 (one every 20 ms), so
//     a skipped number is a lost frame. This counts loss anywhere between the
//     transmitting station and us, not only on our own link.
//   - Keepalives: the far end sends them on a steady cadence, learned from
//     the gaps between them; a gap of several intervals with nothing at all
//     received means keepalives were lost, unless they turn up late (phone
//     networks often hold packets back for a second or more), so a gap's
//     loss is only counted once the keepalives after it show how many
//     really went missing.
//
// Loss of what we send can't be measured: none of the protocols acknowledge
// voice frames.
package linkstats

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/S7R4nG3/refconnect/internal/dstar"
)

const (
	// Window is the period loss and jitter are reported over.
	Window = 60 * time.Second

	// History covers HistoryBins bins of HistoryBin each: the last 5 minutes.
	HistoryBins = 30
	HistoryBin  = 10 * time.Second

	// MinSample is the fewest packets expected in the window before the loss
	// rate counts towards the quality; fewer gives a meaningless percentage.
	MinSample = 20

	frameInterval = 20 * time.Millisecond
	seqCycle      = dstar.MaxSeq + 1 // 21 frames per superframe

	// streamIdle forgets a voice stream with no frames for this long; its
	// next frame starts a new count rather than reporting the gap as loss.
	streamIdle = 2 * time.Second

	// A frame's sequence number only says where it falls in a superframe,
	// so whole missing superframes (21 frames, 420 ms) are counted from its
	// arrival time, allowing it to arrive earlyTolerance early. A frame held
	// up by a network stall of less than a superframe minus that still
	// arrives, so it isn't counted as loss.
	earlyTolerance = 2 * frameInterval

	defaultKeepalive = 5 * time.Second
	minKeepalive     = 500 * time.Millisecond
	maxKeepalive     = 30 * time.Second
	keepaliveSamples = 15
	minGapSamples    = 3
	gapRun           = 3 // gaps averaged per sample of the cadence

	// settleAfter is how many keepalive intervals after a silence its
	// missed keepalives may still turn up late before they count as lost.
	settleAfter = 2

	// fairSilence, poorSilence and badSilence are the shortest silences
	// rated Fair, Poor and Bad, whatever the keepalive interval (links are
	// declared lost after 30 s). Without them a far end keepaliving every
	// 0.5 s would go Fair after 0.75 s, so an ordinary hold-up on Wi-Fi or
	// mobile data, whose keepalives then all arrive, would change the
	// colour with no loss to show for it.
	fairSilence = 3 * time.Second
	poorSilence = 6 * time.Second
	badSilence  = 10 * time.Second
)

// Quality rates a link, from Unknown (no data) through Good to Bad.
type Quality int

const (
	Unknown Quality = iota
	Good            // green
	Fair            // yellow
	Poor            // orange
	Bad             // red
)

func (q Quality) String() string {
	switch q {
	case Good:
		return "Good"
	case Fair:
		return "Fair"
	case Poor:
		return "Poor"
	case Bad:
		return "Bad"
	default:
		return "Unknown"
	}
}

// Snapshot is a link's health at one moment.
type Snapshot struct {
	Quality Quality

	// Loss is the fraction of the Expected packets that were lost in the
	// last Window. It only counts towards Quality once Expected reaches
	// MinSample.
	Loss     float64
	Expected int

	// Jitter is the smoothed variation in voice frame arrival times (as in
	// RFC 3550); zero when no voice arrived in the last Window.
	Jitter time.Duration

	// Silence is how long ago the last packet of any kind arrived; negative
	// before the first.
	Silence time.Duration

	// KeepaliveInterval is the far end's keepalive cadence as learned so far.
	KeepaliveInterval time.Duration

	// History is the loss in each of the last HistoryBins HistoryBins of
	// clock time (:00–:10, :10–:20, …), oldest first; the last bin is the
	// one in progress, and bins before it no longer change. A silence still
	// going on isn't in it yet: its missed keepalives are counted, in the
	// second it ended, once it settles a few seconds later.
	History [HistoryBins]Sample
}

// Summary is the numbers behind the quality, e.g.
// "loss 0.4% · jitter 8 ms · last packet 0.9 s ago". The loss reads "—"
// until there are MinSample packets for a meaningful rate.
func (s Snapshot) Summary() string {
	loss := "loss —"
	if s.Expected >= MinSample {
		loss = fmt.Sprintf("loss %.1f%%", s.Loss*100)
	}
	parts := []string{loss}
	if s.Jitter > 0 {
		parts = append(parts, fmt.Sprintf("jitter %d ms", s.Jitter.Round(time.Millisecond).Milliseconds()))
	}
	parts = append(parts, fmt.Sprintf("last packet %.1f s ago", s.Silence.Seconds()))
	return strings.Join(parts, " · ")
}

// Sample is the packets expected and lost in one period.
type Sample struct {
	Expected, Lost int
}

// Loss is the fraction of the expected packets lost; 0 with none expected.
func (s Sample) Loss() float64 {
	if s.Expected == 0 {
		return 0
	}
	return float64(s.Lost) / float64(s.Expected)
}

// Reporter is implemented by reflector clients that measure their link.
type Reporter interface {
	LinkStats() Snapshot
}

// Monitor accumulates one link's packet arrivals. The zero value is ready to
// use; methods are safe for concurrent use.
type Monitor struct {
	mu sync.Mutex

	last          time.Time // last packet of any kind
	lastControl   time.Time
	voiceSinceCtl bool
	gaps          []time.Duration // recent keepalive gaps, oldest first

	gap pendingGap // the last silence's loss, until settled

	streams   map[uint16]*stream
	jitter    float64 // ns
	lastVoice time.Time

	buckets [int(HistoryBins * HistoryBin / time.Second)]bucket
}

// pendingGap is a silence whose missed keepalives may yet turn up late.
// Its loss is counted only when it settles: settleAfter keepalive intervals
// after it ended, or sooner if voice or another silence comes first.
type pendingGap struct {
	from, end time.Time // the last packet before it, and the one ending it
	sec       int64     // the bucket its loss goes in: the second it ended
	lost      int       // keepalives still missing; 0 = nothing pending
	got       int       // keepalives received since it ended, that one included
}

type stream struct {
	seq uint8
	at  time.Time
}

// bucket holds one second's counts; sec identifies the second (Unix time).
type bucket struct {
	sec       int64
	got, lost int
}

// Reset clears all history, as at the start of a link whose handshake just
// succeeded at now.
func (m *Monitor) Reset(now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.last, m.lastControl, m.voiceSinceCtl = now, now, false
	m.gaps = nil
	m.streams = nil
	m.jitter, m.lastVoice = 0, time.Time{}
	m.buckets = [len(m.buckets)]bucket{}
	m.gap = pendingGap{}
}

// Control records a keepalive or other non-voice packet.
func (m *Monitor) Control(now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.arrived(now)
	m.reconcile(now)
	if !m.lastControl.IsZero() && !m.voiceSinceCtl {
		if g := now.Sub(m.lastControl); g > 0 {
			m.gaps = append(m.gaps, g)
			if len(m.gaps) > keepaliveSamples {
				m.gaps = m.gaps[1:]
			}
		}
	}
	m.lastControl = now
	m.voiceSinceCtl = false
	m.count(now, 1, 0)
}

// Header records a DV header. Reflectors repeat headers through a
// transmission, so they count as signs of life but not towards loss.
func (m *Monitor) Header(now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.arrived(now)
	m.settle() // keepalives can't be told apart from voice timing
}

// Frame records a voice frame; its StreamID must be set.
func (m *Monitor) Frame(now time.Time, f dstar.DVFrame) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.arrived(now)
	m.settle() // keepalives can't be told apart from voice timing
	m.voiceSinceCtl = true
	m.lastVoice = now

	if m.streams == nil {
		m.streams = make(map[uint16]*stream)
	}
	for id, s := range m.streams {
		if now.Sub(s.at) > streamIdle {
			delete(m.streams, id)
		}
	}

	seq := f.Seq % seqCycle
	s := m.streams[f.StreamID]
	if s == nil {
		// Frames lost before the first one seen can't be counted.
		m.streams[f.StreamID] = &stream{seq: seq, at: now}
		m.count(now, 1, 0)
	} else {
		m.advance(now, s, seq)
	}
	if f.End {
		delete(m.streams, f.StreamID)
	}
}

// advance records frame seq of stream s, counting the frames it skipped.
func (m *Monitor) advance(now time.Time, s *stream, seq uint8) {
	diff := int(seq+seqCycle-s.seq) % seqCycle
	switch {
	case diff == 0: // duplicate
	case diff >= seqCycle-2:
		// One or two behind: a frame arriving out of order, which was
		// counted as lost when the frame after it arrived.
		m.count(now, 1, -1)
	default:
		elapsed := now.Sub(s.at)
		cycles := 0
		if extra := elapsed - time.Duration(diff)*frameInterval + earlyTolerance; extra > 0 {
			cycles = int(extra / (seqCycle * frameInterval))
		}
		m.count(now, 1, diff-1+cycles*seqCycle)
		if cycles == 0 {
			d := math.Abs(float64(elapsed - time.Duration(diff)*frameInterval))
			m.jitter += (d - m.jitter) / 16
		}
		s.seq, s.at = seq, now
	}
}

// arrived notes the keepalives missed during the silence that now ends,
// pending until the keepalives after it show whether they were only late.
func (m *Monitor) arrived(now time.Time) {
	m.settleDue(now)
	if !m.last.IsZero() {
		iv := m.interval()
		if g := now.Sub(m.last); g > iv*3/2 {
			m.settle()
			m.gap = pendingGap{
				from: m.last, end: now, sec: now.Unix(),
				lost: int(math.Round(float64(g)/float64(iv))) - 1,
			}
		}
	}
	if now.After(m.last) {
		m.last = now
	}
}

// reconcile takes a keepalive arriving at now off the pending silence's
// loss if it shows one of the missed keepalives was only late: more have
// now arrived since the silence began than its keepalive slots allow.
func (m *Monitor) reconcile(now time.Time) {
	if m.gap.lost == 0 {
		return
	}
	m.gap.got++
	slots := int(math.Round(float64(now.Sub(m.gap.from)) / float64(m.interval())))
	m.gap.lost = min(m.gap.lost, max(slots-m.gap.got, 0))
}

// settleDue settles the pending silence once its late keepalives have had
// settleAfter intervals to turn up.
func (m *Monitor) settleDue(now time.Time) {
	if m.gap.lost > 0 && now.Sub(m.gap.end) >= settleAfter*m.interval() {
		m.settle()
	}
}

// settle counts the pending silence's missed keepalives as lost, in the
// second it ended (if that is still in the history).
func (m *Monitor) settle() {
	if m.gap.lost == 0 {
		return
	}
	b := &m.buckets[m.gap.sec%int64(len(m.buckets))]
	if b.sec < m.gap.sec { // an older second's: start this one
		*b = bucket{sec: m.gap.sec}
	}
	if b.sec == m.gap.sec { // not yet reused for a newer second
		b.lost += m.gap.lost
	}
	m.gap.lost = 0
}

// count adds to the current second's bucket. lost may be negative to undo
// a loss counted earlier.
func (m *Monitor) count(now time.Time, got, lost int) {
	sec := now.Unix()
	b := &m.buckets[sec%int64(len(m.buckets))]
	if b.sec != sec {
		*b = bucket{sec: sec}
	}
	b.got += got
	b.lost = max(b.lost+lost, 0)
}

// interval is the far end's keepalive cadence: the median recent gap,
// each averaged over a run of gapRun gaps. A keepalive held up by the
// network makes one gap long and the next short; averaging the run evens
// that out, where single gaps from a jittery link (a phone's) skew the
// median short.
func (m *Monitor) interval() time.Duration {
	if len(m.gaps) < minGapSamples {
		return defaultKeepalive
	}
	run := min(gapRun, len(m.gaps))
	g := make([]time.Duration, 0, len(m.gaps)-run+1)
	for i := 0; i+run <= len(m.gaps); i++ {
		var sum time.Duration
		for _, d := range m.gaps[i : i+run] {
			sum += d
		}
		g = append(g, sum/time.Duration(run))
	}
	slices.Sort(g)
	return min(max(g[len(g)/2], minKeepalive), maxKeepalive)
}

// Snapshot reports the link's health at now.
func (m *Monitor) Snapshot(now time.Time) Snapshot {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.settleDue(now)
	s := Snapshot{Silence: -1, KeepaliveInterval: m.interval()}
	if m.last.IsZero() {
		return s
	}
	s.Silence = now.Sub(m.last)

	got, lost := 0, 0
	nowSec := now.Unix()
	from := now.Add(-Window).Unix()
	// Bins are fixed to the clock, not counted back from now, so a past
	// bar keeps its value rather than shifting a second at a time.
	binSecs := int64(HistoryBin / time.Second)
	nowBin := nowSec / binSecs
	for _, b := range m.buckets {
		if b.sec > nowSec {
			continue
		}
		if b.sec > from {
			got += b.got
			lost += b.lost
		}
		age := nowBin - b.sec/binSecs
		if age >= HistoryBins {
			continue
		}
		h := &s.History[HistoryBins-1-age]
		h.Expected += b.got + b.lost
		h.Lost += b.lost
	}
	s.Expected = got + lost
	if s.Expected > 0 {
		s.Loss = float64(lost) / float64(s.Expected)
	}
	if !m.lastVoice.IsZero() && now.Sub(m.lastVoice) < Window {
		s.Jitter = time.Duration(m.jitter)
	}
	s.Quality = rate(s)
	return s
}

// rate grades a snapshot by the worse of its silence and its loss.
func rate(s Snapshot) Quality {
	q := Good
	iv := s.KeepaliveInterval
	switch {
	case s.Silence > max(iv*7/2, badSilence):
		q = Bad
	case s.Silence > max(iv*5/2, poorSilence):
		q = Poor
	case s.Silence > max(iv*3/2, fairSilence):
		q = Fair
	}
	if s.Expected >= MinSample {
		q = max(q, LossQuality(s.Loss))
	}
	return q
}

// LossQuality grades a loss rate alone: under 1% Good, under 3% Fair,
// under 10% Poor, else Bad.
func LossQuality(loss float64) Quality {
	switch {
	case loss >= 0.10:
		return Bad
	case loss >= 0.03:
		return Poor
	case loss >= 0.01:
		return Fair
	default:
		return Good
	}
}
