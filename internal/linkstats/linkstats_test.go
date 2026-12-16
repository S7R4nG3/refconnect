package linkstats

import (
	"math/rand"
	"slices"
	"testing"
	"time"

	"github.com/S7R4nG3/refconnect/internal/dstar"
)

var t0 = time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)

// keepalives records n control packets every iv starting at from, and
// returns the time of the last.
func keepalives(m *Monitor, from time.Time, iv time.Duration, n int) time.Time {
	at := from
	for i := range n {
		at = from.Add(time.Duration(i) * iv)
		m.Control(at)
	}
	return at
}

// voice records a stream of n frames every 20 ms from start, skipping the
// frame indexes in drop, and returns the time of the last frame sent.
func voice(m *Monitor, start time.Time, sid uint16, n int, drop map[int]bool) time.Time {
	at := start
	for i := range n {
		at = start.Add(time.Duration(i) * frameInterval)
		if drop[i] {
			continue
		}
		m.Frame(at, dstar.DVFrame{Seq: uint8(i % seqCycle), StreamID: sid, End: i == n-1})
	}
	return at
}

func TestCleanLinkIsGood(t *testing.T) {
	var m Monitor
	m.Reset(t0)
	end := keepalives(&m, t0.Add(time.Second), time.Second, 10)
	end = voice(&m, end.Add(100*time.Millisecond), 0x1234, 200, nil)

	s := m.Snapshot(end.Add(100 * time.Millisecond))
	if s.Quality != Good || s.Loss != 0 {
		t.Fatalf("got %+v, want Good with no loss", s)
	}
	if s.Expected != 210 {
		t.Errorf("Expected = %d, want 210", s.Expected)
	}
	if s.KeepaliveInterval != time.Second {
		t.Errorf("KeepaliveInterval = %v, want 1s", s.KeepaliveInterval)
	}
}

func TestVoiceLossGrades(t *testing.T) {
	for _, tc := range []struct {
		dropped int
		want    Quality
	}{
		{0, Good},
		{2, Fair}, // 2%
		{5, Poor}, // 5%
		{15, Bad}, // 15%
	} {
		var m Monitor
		m.Reset(t0)
		drop := map[int]bool{}
		for i := range tc.dropped {
			drop[10+i*5] = true // spread out, never two in a row
		}
		end := voice(&m, t0.Add(10*time.Millisecond), 1, 100, drop)
		s := m.Snapshot(end)
		if s.Quality != tc.want {
			t.Errorf("%d of 100 dropped: quality %v (loss %.3f of %d), want %v",
				tc.dropped, s.Quality, s.Loss, s.Expected, tc.want)
		}
		if got := int(s.Loss*float64(s.Expected) + 0.5); got != tc.dropped {
			t.Errorf("%d of 100 dropped: counted %d lost", tc.dropped, got)
		}
	}
}

func TestOutOfOrderAndDuplicateFrames(t *testing.T) {
	var m Monitor
	m.Reset(t0)
	at := t0.Add(10 * time.Millisecond)
	for i, seq := range []uint8{0, 1, 2, 4, 3, 5, 5, 6} {
		m.Frame(at.Add(time.Duration(i)*frameInterval), dstar.DVFrame{Seq: seq, StreamID: 7})
	}
	s := m.Snapshot(at.Add(time.Second))
	if s.Loss != 0 || s.Expected != 7 {
		t.Fatalf("got loss %.3f of %d, want 0 of 7 (late frame 3 not lost, duplicate 5 ignored)", s.Loss, s.Expected)
	}
}

func TestStallCountsWholeSuperframes(t *testing.T) {
	var m Monitor
	m.Reset(t0)
	at := t0.Add(10 * time.Millisecond)
	m.Frame(at, dstar.DVFrame{Seq: 3, StreamID: 9})
	// Seq 4 arrives 43 frame times later, on schedule after two whole
	// superframes: 42 were lost, not 0.
	m.Frame(at.Add(43*frameInterval), dstar.DVFrame{Seq: 4, StreamID: 9})
	s := m.Snapshot(at.Add(time.Second))
	if lost := int(s.Loss*float64(s.Expected) + 0.5); lost != 42 {
		t.Fatalf("lost %d, want 42", lost)
	}

	// A short stall delivers late but complete frames: no loss.
	var n Monitor
	n.Reset(t0)
	n.Frame(at, dstar.DVFrame{Seq: 3, StreamID: 9})
	n.Frame(at.Add(300*time.Millisecond), dstar.DVFrame{Seq: 4, StreamID: 9})
	if s := n.Snapshot(at.Add(time.Second)); s.Loss != 0 {
		t.Fatalf("short stall: loss %.3f, want 0", s.Loss)
	}
}

func TestNewStreamAfterIdleIsNotLoss(t *testing.T) {
	var m Monitor
	m.Reset(t0)
	at := t0.Add(10 * time.Millisecond)
	m.Frame(at, dstar.DVFrame{Seq: 3, StreamID: 9})
	// Same ID long after (its end frame was lost): starts over.
	m.Frame(at.Add(3*time.Second), dstar.DVFrame{Seq: 10, StreamID: 9})
	if s := m.Snapshot(at.Add(3 * time.Second)); s.Expected != 2 || s.Loss != 0 {
		t.Fatalf("got loss %.3f of %d, want 0 of 2", s.Loss, s.Expected)
	}
}

func TestSilenceGrades(t *testing.T) {
	var m Monitor
	m.Reset(t0)
	last := keepalives(&m, t0.Add(time.Second), time.Second, 5) // learns 1 s
	for _, tc := range []struct {
		after time.Duration
		want  Quality
	}{
		// A 1 s cadence's own thresholds (1.5 s, 2.5 s) give way to the
		// floors (3 s, 6 s).
		{time.Second, Good},
		{2 * time.Second, Good},
		{4 * time.Second, Fair},
		{7 * time.Second, Poor},
		{11 * time.Second, Bad},
	} {
		s := m.Snapshot(last.Add(tc.after))
		if s.Quality != tc.want {
			t.Errorf("silent %v: %v, want %v", tc.after, s.Quality, tc.want)
		}
	}
}

// A far end keepaliving every 0.5 s on a link that holds packets back for
// a second now and then, delivering them all late: no loss, so the rating
// must stay Good rather than flicker Fair or Poor on each hold-up.
func TestFastKeepalivesHeldBackStayGood(t *testing.T) {
	var m Monitor
	m.Reset(t0)
	const iv = 500 * time.Millisecond
	var arrivals []time.Time
	var held time.Time
	for i := 1; i <= 240; i++ {
		sent := t0.Add(time.Duration(i) * iv)
		if i%10 == 0 {
			held = sent.Add(time.Second)
		}
		at := sent
		if at.Before(held) {
			at = held
		}
		arrivals = append(arrivals, at)
	}
	next := 0
	for now := t0.Add(10 * time.Second); now.Before(arrivals[len(arrivals)-1]); now = now.Add(100 * time.Millisecond) {
		for ; next < len(arrivals) && !arrivals[next].After(now); next++ {
			m.Control(arrivals[next])
		}
		if s := m.Snapshot(now); s.Quality != Good {
			t.Fatalf("at %v (silent %v, interval %v): %v with loss %.3f, want Good",
				now.Sub(t0), s.Silence, s.KeepaliveInterval, s.Quality, s.Loss)
		}
	}
}

func TestDefaultIntervalBeforeLearning(t *testing.T) {
	var m Monitor
	m.Reset(t0)
	if s := m.Snapshot(t0.Add(6 * time.Second)); s.Quality != Good {
		t.Errorf("6 s with the 5 s default: %v, want Good", s.Quality)
	}
	if s := m.Snapshot(t0.Add(8 * time.Second)); s.Quality != Fair {
		t.Errorf("8 s with the 5 s default: %v, want Fair", s.Quality)
	}
	if s := m.Snapshot(t0.Add(18 * time.Second)); s.Quality != Bad {
		t.Errorf("18 s with the 5 s default: %v, want Bad", s.Quality)
	}
}

func TestMissedKeepalivesCounted(t *testing.T) {
	var m Monitor
	m.Reset(t0)
	last := keepalives(&m, t0.Add(time.Second), time.Second, 30)
	// Three keepalives lost: the next arrives 4 s later, and the ones
	// after it on time, so none of the three was only late.
	end := last.Add(4 * time.Second)
	m.Control(end)
	if s := m.Snapshot(end); s.Loss != 0 {
		t.Errorf("loss %.3f as the silence ends, want 0 until it settles", s.Loss)
	}
	last = keepalives(&m, end.Add(time.Second), time.Second, 2)
	s := m.Snapshot(last)
	if lost := int(s.Loss*float64(s.Expected) + 0.5); lost != 3 {
		t.Fatalf("lost %d, want 3 (of %d)", lost, s.Expected)
	}
	if s.Quality != Poor { // 3 of 36 ≈ 8.3%
		t.Errorf("quality %v, want Poor", s.Quality)
	}
	if s.KeepaliveInterval != time.Second {
		t.Errorf("interval %v, want 1s (one long gap doesn't move the median)", s.KeepaliveInterval)
	}
}

func TestVoiceGapsDontTeachKeepaliveInterval(t *testing.T) {
	var m Monitor
	m.Reset(t0)
	at := keepalives(&m, t0.Add(time.Second), time.Second, 5)
	// A 3 s transmission, then keepalives resume: the 3 s between them
	// isn't a keepalive interval, and no keepalives were missed.
	end := voice(&m, at.Add(500*time.Millisecond), 2, 150, nil)
	m.Control(end.Add(500 * time.Millisecond))
	keepalives(&m, end.Add(1500*time.Millisecond), time.Second, 3)
	s := m.Snapshot(end.Add(4 * time.Second))
	if s.KeepaliveInterval != time.Second || s.Loss != 0 {
		t.Fatalf("interval %v loss %.3f, want 1s and 0", s.KeepaliveInterval, s.Loss)
	}
}

func TestSmallSampleLossDoesNotGrade(t *testing.T) {
	var m Monitor
	m.Reset(t0)
	// 5 s keepalives: one lost in a minute is 1 of 12, too few to grade.
	last := keepalives(&m, t0.Add(5*time.Second), 5*time.Second, 10)
	m.Control(last.Add(10 * time.Second))
	s := m.Snapshot(last.Add(10 * time.Second))
	if s.Expected >= MinSample || s.Quality != Good {
		t.Fatalf("got %+v, want Good below MinSample", s)
	}
}

func TestLossAgesOutOfWindow(t *testing.T) {
	var m Monitor
	m.Reset(t0)
	end := voice(&m, t0.Add(10*time.Millisecond), 1, 100, map[int]bool{50: true, 51: true, 52: true, 53: true, 54: true})
	if s := m.Snapshot(end); s.Quality != Poor {
		t.Fatalf("just after: %v, want Poor", s.Quality)
	}
	// Keepalives keep the link alive for the next minute.
	last := keepalives(&m, end.Add(time.Second), time.Second, 65)
	if s := m.Snapshot(last); s.Loss != 0 || s.Quality != Good || s.Jitter != 0 {
		t.Fatalf("a minute later: %+v, want Good, no loss, no jitter", s)
	}
}

func TestJitter(t *testing.T) {
	var m Monitor
	m.Reset(t0)
	at := t0.Add(10 * time.Millisecond)
	for i := range 200 {
		wobble := time.Duration(0)
		if i%2 == 1 {
			wobble = 10 * time.Millisecond
		}
		m.Frame(at.Add(time.Duration(i)*frameInterval+wobble), dstar.DVFrame{Seq: uint8(i % seqCycle), StreamID: 3})
	}
	s := m.Snapshot(at.Add(5 * time.Second))
	if s.Jitter < 8*time.Millisecond || s.Jitter > 11*time.Millisecond {
		t.Fatalf("jitter %v, want about 10ms", s.Jitter)
	}
}

func TestNoPacketsIsUnknown(t *testing.T) {
	var m Monitor
	if s := m.Snapshot(t0); s.Quality != Unknown || s.Silence >= 0 {
		t.Fatalf("got %+v, want Unknown with negative Silence", s)
	}
}

func TestHistory(t *testing.T) {
	var m Monitor
	m.Reset(t0)
	// Clean voice, keepalives for 2 minutes, then a transmission with two
	// lost frames.
	first := voice(&m, t0.Add(10*time.Millisecond), 1, 100, nil)
	kas := keepalives(&m, first.Add(time.Second), time.Second, 115)
	start := kas.Add(time.Second)
	end := voice(&m, start, 2, 100, map[int]bool{40: true, 41: true})
	now := end.Add(50 * time.Millisecond)
	s := m.Snapshot(now)

	nowBin := HistoryBins - 1
	agoBins := func(at time.Time) int {
		bin := int64(HistoryBin / time.Second)
		return nowBin - int(now.Unix()/bin-at.Unix()/bin)
	}
	var total Sample
	for i, h := range s.History {
		total.Expected += h.Expected
		total.Lost += h.Lost
		if h.Lost > 0 && i != agoBins(start) && i != agoBins(end) {
			t.Errorf("bin %d has loss %+v", i, h)
		}
	}
	if total.Expected != 315 || total.Lost != 2 {
		t.Fatalf("history totals %+v, want 315 expected (200 frames, 115 keepalives), 2 lost", total)
	}
	if h := s.History[agoBins(t0)]; h.Expected == 0 || h.Lost != 0 {
		t.Errorf("first transmission's bin %+v, want clean traffic", h)
	}

	// After 5 minutes it has all aged out.
	later := m.Snapshot(now.Add(HistoryBins * HistoryBin))
	for i, h := range later.History {
		if h.Expected != 0 {
			t.Fatalf("bin %d still %+v after 5 minutes", i, h)
		}
	}
}

func TestLossQuality(t *testing.T) {
	for loss, want := range map[float64]Quality{0: Good, 0.009: Good, 0.01: Fair, 0.029: Fair, 0.03: Poor, 0.099: Poor, 0.1: Bad, 1: Bad} {
		if got := LossQuality(loss); got != want {
			t.Errorf("LossQuality(%v) = %v, want %v", loss, got, want)
		}
	}
}

func TestSnapshotSummary(t *testing.T) {
	for _, tc := range []struct {
		s    Snapshot
		want string
	}{
		{
			Snapshot{Loss: 0.004, Expected: 1000, Jitter: 8200 * time.Microsecond, Silence: 900 * time.Millisecond},
			"loss 0.4% · jitter 8 ms · last packet 0.9 s ago",
		},
		{
			// Idle: no voice, so no jitter; too few keepalives for a rate.
			Snapshot{Expected: 12, Silence: 3200 * time.Millisecond},
			"loss — · last packet 3.2 s ago",
		},
	} {
		if got := tc.s.Summary(); got != tc.want {
			t.Errorf("got %q, want %q", got, tc.want)
		}
	}
}

// lossAt is the loss counted by at, after a snapshot settles what's due.
func lossAt(m *Monitor, at time.Time) (lost, expected int) {
	s := m.Snapshot(at)
	return int(s.Loss*float64(s.Expected) + 0.5), s.Expected
}

// A keepalive held back by the network (phones often hold packets for a
// second or more) is late, not lost: the silence before it settles with
// no loss once the next one arrives on time.
func TestLateKeepaliveNotLost(t *testing.T) {
	var m Monitor
	m.Reset(t0)
	last := keepalives(&m, t0.Add(2*time.Second), 2*time.Second, 10)
	m.Control(last.Add(3500 * time.Millisecond)) // due at +2 s, 1.5 s late
	keepalives(&m, last.Add(4*time.Second), 2*time.Second, 5)
	if lost, exp := lossAt(&m, last.Add(13*time.Second)); lost != 0 || exp != 16 {
		t.Errorf("lost %d of %d, want 0 of 16", lost, exp)
	}
}

// After a stall the held-back keepalives arrive together: none was lost.
func TestStallBurstNotLost(t *testing.T) {
	var m Monitor
	m.Reset(t0)
	last := keepalives(&m, t0.Add(2*time.Second), 2*time.Second, 10)
	burst := last.Add(5100 * time.Millisecond) // +2 s and +4 s, both held to +5.1 s
	m.Control(burst)
	m.Control(burst.Add(5 * time.Millisecond))
	keepalives(&m, last.Add(6*time.Second), 2*time.Second, 5)
	if lost, exp := lossAt(&m, last.Add(15*time.Second)); lost != 0 || exp != 17 {
		t.Errorf("lost %d of %d, want 0 of 17", lost, exp)
	}
}

// Keepalives arriving up to 1.4 s late at random (on a 2 s cadence), none
// lost, never count as loss. With up to 0.6 s of jitter a keepalive really
// lost still counts; much beyond that a single loss can't be told from a
// late arrival, and no loss is reported rather than false ones.
func TestJitteryKeepalives(t *testing.T) {
	for _, tc := range []struct {
		jitter time.Duration
		drop   int // the keepalive lost; 0 for none
	}{
		{1400 * time.Millisecond, 0},
		{600 * time.Millisecond, 40},
	} {
		var m Monitor
		m.Reset(t0)
		r := rand.New(rand.NewSource(1))
		var at time.Time
		for i := 1; i <= 60; i++ {
			at = t0.Add(time.Duration(i)*2*time.Second + time.Duration(r.Int63n(int64(tc.jitter))))
			if i != tc.drop {
				m.Control(at)
			}
			if s := m.Snapshot(at); s.Loss > 0 && (tc.drop == 0 || i < tc.drop) {
				t.Fatalf("%+v: loss %.3f at keepalive %d, want none", tc, s.Loss, i)
			}
		}
		want := 0
		if tc.drop > 0 {
			want = 1
		}
		if lost, exp := lossAt(&m, at); lost != want {
			t.Errorf("%+v: lost %d of %d, want %d", tc, lost, exp, want)
		}
	}
}

// A silence still pending when voice resumes is counted then: voice timing
// can't tell late keepalives from lost ones.
func TestPendingSilenceSettledByVoice(t *testing.T) {
	var m Monitor
	m.Reset(t0)
	last := keepalives(&m, t0.Add(time.Second), time.Second, 30)
	m.Control(last.Add(4 * time.Second))
	m.Frame(last.Add(4100*time.Millisecond), dstar.DVFrame{StreamID: 1})
	if lost, _ := lossAt(&m, last.Add(4100*time.Millisecond)); lost != 3 {
		t.Errorf("lost %d, want 3", lost)
	}
}

// A finished bar keeps its value as time goes on: bins are fixed to the
// clock, so only the one in progress changes.
func TestHistoryBinsStayPut(t *testing.T) {
	var m Monitor
	m.Reset(t0)
	// Keepalives every 2 s for a minute, with loss in the bin :20–:30.
	at := t0
	for i := 1; i <= 30; i++ {
		at = t0.Add(time.Duration(i) * 2 * time.Second)
		if i == 11 || i == 12 {
			continue // two lost
		}
		m.Control(at)
	}
	first := m.Snapshot(at)
	for sec := 1; sec <= 9; sec++ { // the same minute, a second at a time
		now := at.Add(time.Duration(sec) * time.Second)
		s := m.Snapshot(now)
		if !slices.Equal(s.History[:HistoryBins-1], first.History[:HistoryBins-1]) {
			t.Fatalf("%d s on, finished bins changed:\n%v\nwas\n%v", sec, s.History, first.History)
		}
	}
	// :20–:30 is the 4th bin back from :60–:70, the one in progress.
	if h := first.History[HistoryBins-1-4]; h.Lost != 2 || h.Expected != 5 {
		t.Errorf("bin :20–:30 = %+v, want 2 of 5 lost", h)
	}
	// Ten seconds on, everything has moved exactly one bin left.
	next := m.Snapshot(at.Add(HistoryBin))
	if !slices.Equal(next.History[:HistoryBins-1], first.History[1:]) {
		t.Errorf("after one bin:\n%v\nwant\n%v", next.History[:HistoryBins-1], first.History[1:])
	}
}
