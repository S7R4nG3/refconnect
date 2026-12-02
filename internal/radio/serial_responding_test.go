//go:build darwin || linux

package radio

import (
	"bytes"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestResponding(t *testing.T) {
	t0 := time.Unix(1000, 0)
	tests := []struct {
		name      string
		lastRx    time.Time
		now       time.Time
		ok, known bool
	}{
		{"grace period, no reply yet", time.Time{}, t0.Add(silenceTimeout - time.Millisecond), false, false},
		{"never replied", time.Time{}, t0.Add(silenceTimeout), false, true},
		{"replied recently", t0.Add(time.Second), t0.Add(2 * time.Second), true, true},
		{"replied, then went quiet", t0.Add(time.Second), t0.Add(time.Second + silenceTimeout), false, true},
	}
	for _, tt := range tests {
		ok, known := responding(t0, tt.lastRx, tt.now)
		if ok != tt.ok || known != tt.known {
			t.Errorf("%s: responding() = %v, %v; want %v, %v", tt.name, ok, known, tt.ok, tt.known)
		}
	}
}

// fakeGateway acks DV Gateway polls on the master side of a pty while
// answering is set, like an Icom radio in Terminal mode. With answering
// clear it stays silent, like a radio that isn't.
type fakeGateway struct {
	master    *os.File
	answering atomic.Bool
}

func newFakeGateway(t *testing.T) (*fakeGateway, string) {
	t.Helper()
	master, slave, err := openPTY()
	if err != nil {
		t.Skipf("no pty available: %v", err)
	}
	g := &fakeGateway{master: master}
	go g.run()
	t.Cleanup(func() { master.Close() })
	return g, slave
}

func (g *fakeGateway) run() {
	buf := make([]byte, 256)
	poll := []byte{0x02, typePoll, frameTerminator}
	for {
		n, err := g.master.Read(buf)
		if err != nil {
			if strings.Contains(err.Error(), "closed") {
				return
			}
			time.Sleep(10 * time.Millisecond)
			continue
		}
		if g.answering.Load() && bytes.Contains(buf[:n], poll) {
			g.master.Write([]byte{0x03, typePollAck, 0x00, frameTerminator}) //nolint:errcheck
		}
	}
}

func TestSerialRadioReportsSilenceAndRecovery(t *testing.T) {
	st, pi := silenceTimeout, pollInterval
	silenceTimeout, pollInterval = 300*time.Millisecond, 50*time.Millisecond
	t.Cleanup(func() { silenceTimeout, pollInterval = st, pi })

	g, slave := newFakeGateway(t)
	events := make(chan bool, 16)
	r := NewSerialRadio()
	r.OnResponding = func(ok bool) { events <- ok }
	if err := r.Open(Config{Port: slave}); err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer r.Close()

	expect := func(want bool) {
		t.Helper()
		select {
		case got := <-events:
			if got != want {
				t.Fatalf("OnResponding(%v), want %v", got, want)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("no OnResponding(%v)", want)
		}
	}

	expect(false) // not in Terminal mode: never answers
	g.answering.Store(true)
	expect(true) // user fixed the radio's settings
	g.answering.Store(false)
	expect(false) // radio went quiet mid-session

	select {
	case ok := <-events:
		t.Fatalf("unexpected repeat OnResponding(%v)", ok)
	case <-time.After(3 * silenceTimeout):
	}
}

func TestSerialRadioReportsAnswerOnce(t *testing.T) {
	st, pi := silenceTimeout, pollInterval
	silenceTimeout, pollInterval = 300*time.Millisecond, 50*time.Millisecond
	t.Cleanup(func() { silenceTimeout, pollInterval = st, pi })

	g, slave := newFakeGateway(t)
	g.answering.Store(true)
	var calls, last atomic.Int32
	r := NewSerialRadio()
	r.OnResponding = func(ok bool) {
		calls.Add(1)
		if ok {
			last.Store(1)
		} else {
			last.Store(-1)
		}
	}
	if err := r.Open(Config{Port: slave}); err != nil {
		t.Fatalf("Open: %v", err)
	}
	time.Sleep(4 * silenceTimeout)
	r.Close()
	if calls.Load() != 1 || last.Load() != 1 {
		t.Errorf("OnResponding called %d times, last %d; want once with true", calls.Load(), last.Load())
	}
}
