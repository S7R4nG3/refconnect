package radio

import (
	"bytes"
	"io"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/S7R4nG3/refconnect/internal/dstar"
)

// mmdvmCommands calls each for every complete MMDVM frame's command byte at
// the start of rx, and returns what's left (a partial frame).
func mmdvmCommands(rx []byte, each func(cmd byte)) []byte {
	for {
		i := bytes.IndexByte(rx, mmdvmFrameStart)
		if i < 0 {
			return rx[:0]
		}
		rx = rx[i:]
		if len(rx) < 3 {
			return rx
		}
		if rx[1] < 3 {
			rx = rx[1:]
			continue
		}
		if len(rx) < int(rx[1]) {
			return rx
		}
		cmd := rx[2]
		rx = rx[rx[1]:]
		each(cmd)
	}
}

// modemReply answers cmd like a TH-D75 in Reflector TERM mode.
func modemReply(w io.Writer, cmd byte) {
	switch cmd {
	case mmdvmGetVersion:
		mmdvmWriteFrame(w, mmdvmGetVersion, append([]byte{1}, "TH-D75 RTM1.00"...)) //nolint:errcheck
	case mmdvmGetStatus:
		mmdvmWriteFrame(w, mmdvmGetStatus, []byte{mmdvmModeDStar, 0, 0, 10}) //nolint:errcheck
	case mmdvmSetConfig, mmdvmSetMode, mmdvmSetFreq:
		mmdvmWriteFrame(w, mmdvmACK, []byte{cmd}) //nolint:errcheck
	}
}

// streamModem is a TH-D75 at the far end of a stream, as the Android app's
// Bluetooth socket would deliver it. While muted it swallows commands.
type streamModem struct {
	conn    net.Conn
	mute    atomic.Bool
	headers atomic.Int32 // D-STAR headers received from the radio
	done    chan struct{}
}

// newStreamModem returns the modem and the radio's end of the stream.
func newStreamModem(t *testing.T) (*streamModem, net.Conn) {
	t.Helper()
	modemEnd, radioEnd := net.Pipe()
	m := &streamModem{conn: modemEnd, done: make(chan struct{})}
	go m.run()
	t.Cleanup(func() {
		modemEnd.Close() //nolint:errcheck
		<-m.done
	})
	return m, radioEnd
}

func (m *streamModem) run() {
	defer close(m.done)
	buf := make([]byte, 256)
	var rx []byte
	for {
		n, err := m.conn.Read(buf)
		if err != nil {
			return
		}
		rx = mmdvmCommands(append(rx, buf[:n]...), func(cmd byte) {
			if cmd == mmdvmDStarHeader {
				m.headers.Add(1)
			}
			if !m.mute.Load() {
				modemReply(m.conn, cmd)
			}
		})
	}
}

// streamCallbacks collects OnResponding and OnLost calls.
type streamCallbacks struct {
	responding chan bool
	lost       chan struct{}
}

func openStreamRadio(t *testing.T, conn net.Conn) (*MMDVMRadio, *streamCallbacks) {
	t.Helper()
	cb := &streamCallbacks{responding: make(chan bool, 8), lost: make(chan struct{}, 8)}
	r := NewMMDVMRadio()
	r.OnResponding = func(ok bool) { cb.responding <- ok }
	r.OnLost = func(string) { cb.lost <- struct{}{} }
	if err := r.OpenStream(conn, Config{Port: "TH-D75 (Bluetooth)"}); err != nil {
		t.Fatalf("OpenStream: %v", err)
	}
	t.Cleanup(func() { r.Close() }) //nolint:errcheck
	return r, cb
}

func waitResponding(t *testing.T, cb *streamCallbacks, want bool) {
	t.Helper()
	select {
	case got := <-cb.responding:
		if got != want {
			t.Fatalf("OnResponding(%v), want %v", got, want)
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("no OnResponding(%v)", want)
	}
}

func waitLost(t *testing.T, cb *streamCallbacks, within time.Duration) {
	t.Helper()
	select {
	case <-cb.lost:
	case <-time.After(within):
		t.Fatal("OnLost not called")
	}
}

// shortenLinkTimings speeds up the supervisor for tests.
func shortenLinkTimings(t *testing.T) {
	t.Helper()
	lt, ri, mi := linkTimeout, reopenInterval, modemInitDelay
	linkTimeout, reopenInterval, modemInitDelay = time.Second, 100*time.Millisecond, 50*time.Millisecond
	t.Cleanup(func() { linkTimeout, reopenInterval, modemInitDelay = lt, ri, mi })
}

func TestMMDVMStreamHandshakeRxTx(t *testing.T) {
	shortenLinkTimings(t)
	modem, conn := newStreamModem(t)
	r, cb := openStreamRadio(t, conn)
	waitResponding(t, cb, true)

	// The radio's transmission reaches RxHeaders.
	want := dstar.DVHeader{RPT1: "DIRECT  ", RPT2: "DIRECT  ", YourCall: "CQCQCQ  ", MyCall: "N4VR    ", MyCallSuffix: "D75 "}
	if err := mmdvmWriteDStarHeader(modem.conn, want); err != nil {
		t.Fatal(err)
	}
	select {
	case h := <-r.RxHeaders():
		if h.MyCall != want.MyCall {
			t.Fatalf("RX header from %q, want %q", h.MyCall, want.MyCall)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no RX header")
	}

	// And a reflector's reaches the radio.
	if err := r.SendHeader(want); err != nil {
		t.Fatalf("SendHeader: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for modem.headers.Load() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("header never reached the modem")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestMMDVMStreamLostWhenLinkDrops(t *testing.T) {
	shortenLinkTimings(t)
	modem, conn := newStreamModem(t)
	r, cb := openStreamRadio(t, conn)
	waitResponding(t, cb, true)

	modem.conn.Close() //nolint:errcheck // Bluetooth dropped
	waitLost(t, cb, 5*time.Second)
	waitResponding(t, cb, false)
	if err := r.SendFrame(dstar.DVFrame{}); err == nil {
		t.Fatal("SendFrame succeeded on a lost link")
	}
}

func TestMMDVMStreamLostWhenSilent(t *testing.T) {
	shortenLinkTimings(t)
	modem, conn := newStreamModem(t)
	_, cb := openStreamRadio(t, conn)
	waitResponding(t, cb, true)

	modem.mute.Store(true) // radio left Reflector TERM mode
	waitLost(t, cb, 5*time.Second)
	// The radio closed its end; the modem sees the stream end.
	select {
	case <-modem.done:
	case <-time.After(5 * time.Second):
		t.Fatal("stream not closed after the link was lost")
	}
}

func TestMMDVMStreamCloseIsNotLost(t *testing.T) {
	shortenLinkTimings(t)
	_, conn := newStreamModem(t)
	r, cb := openStreamRadio(t, conn)
	waitResponding(t, cb, true)

	done := make(chan struct{})
	go func() {
		r.Close() //nolint:errcheck
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Close hung")
	}
	select {
	case <-cb.lost:
		t.Fatal("OnLost called after Close")
	case <-time.After(300 * time.Millisecond):
	}
}

func TestStreamConnReadTimeout(t *testing.T) {
	a, b := net.Pipe()
	defer b.Close() //nolint:errcheck
	c := newStreamConn(a)
	defer c.Close() //nolint:errcheck

	c.SetReadTimeout(50 * time.Millisecond) //nolint:errcheck
	start := time.Now()
	if n, err := c.Read(make([]byte, 8)); n != 0 || err != nil {
		t.Fatalf("Read = %d, %v; want a timeout (0, nil)", n, err)
	}
	if time.Since(start) < 40*time.Millisecond {
		t.Fatal("Read returned before its timeout")
	}

	go b.Write([]byte("abcdef")) //nolint:errcheck
	buf := make([]byte, 4)
	n, err := c.Read(buf)
	if err != nil || string(buf[:n]) != "abcd" {
		t.Fatalf("Read = %q, %v", buf[:n], err)
	}
	n, err = c.Read(buf)
	if err != nil || string(buf[:n]) != "ef" {
		t.Fatalf("second Read = %q, %v", buf[:n], err)
	}

	b.Close() //nolint:errcheck
	if _, err := c.Read(buf); err != io.EOF {
		t.Fatalf("Read after the far end closed = %v, want EOF", err)
	}
}
