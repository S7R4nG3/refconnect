package dplus

import (
	"net"
	"testing"
	"time"

	"github.com/S7R4nG3/refconnect/internal/dstar"
	"github.com/S7R4nG3/refconnect/internal/linkstats"
	"github.com/S7R4nG3/refconnect/internal/protocol"
)

// fakeGateway echoes CT_LINK1 and answers CT_LINK2 with the given 4-byte status.
func fakeGateway(t *testing.T, status string) uint16 {
	t.Helper()
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	go func() {
		buf := make([]byte, 64)
		for {
			n, from, err := conn.ReadFromUDP(buf)
			if err != nil {
				return
			}
			switch n {
			case 5:
				conn.WriteToUDP(buf[:n], from) //nolint:errcheck
			case 28:
				conn.WriteToUDP(append([]byte{0x08, 0xC0, 0x04, 0x00}, status...), from) //nolint:errcheck
			}
		}
	}()
	return uint16(conn.LocalAddr().(*net.UDPAddr).Port)
}

func TestConnectLoginStatus(t *testing.T) {
	for _, tc := range []struct {
		status string
		ok     bool
	}{
		{"OKRW", true},
		{"OKRO", true},
		{"BUSY", false},
		{"FAIL", false},
	} {
		t.Run(tc.status, func(t *testing.T) {
			port := fakeGateway(t, tc.status)
			c := New()
			err := c.Connect(protocol.Config{Host: "127.0.0.1", Port: port, Module: 'B', MyCall: "N0CALL  "})
			if tc.ok {
				if err != nil {
					t.Fatalf("Connect: %v", err)
				}
				if c.State() != protocol.StateConnected {
					t.Fatalf("state = %v, want connected", c.State())
				}
				c.Disconnect() //nolint:errcheck
			} else if err == nil {
				c.Disconnect() //nolint:errcheck
				t.Fatal("Connect succeeded, want error")
			}
		})
	}
}

func TestCheckLinkTimeout(t *testing.T) {
	c := New()
	start := time.Now()
	c.lastRX = start
	c.readOnly = true
	c.checkLinkTimeout(start.Add(linkTimeout - time.Second))
	if c.linkLost {
		t.Fatal("link reported lost before timeout")
	}
	c.checkLinkTimeout(start.Add(linkTimeout))
	if !c.linkLost || c.State() != protocol.StateError {
		t.Fatalf("linkLost=%v state=%v, want lost/error", c.linkLost, c.State())
	}
	ev := <-c.Events()
	if ev.State != protocol.StateError {
		t.Fatalf("event state = %v", ev.State)
	}
	c.checkLinkTimeout(start.Add(2 * linkTimeout))
	select {
	case ev := <-c.Events():
		t.Fatalf("duplicate event: %+v", ev)
	default:
	}
}

func TestRXStreamIDIsPassedOn(t *testing.T) {
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	sid := [2]byte{0x81, 0x39}
	go func() {
		buf := make([]byte, 64)
		for {
			n, from, err := conn.ReadFromUDP(buf)
			if err != nil {
				return
			}
			switch n {
			case 5:
				conn.WriteToUDP(buf[:n], from) //nolint:errcheck
			case 28:
				conn.WriteToUDP([]byte{0x08, 0xC0, 0x04, 0x00, 'O', 'K', 'R', 'W'}, from) //nolint:errcheck
				hdr, _ := encodeHeader(sid, dstar.DVHeader{MyCall: "M7GSV   ", YourCall: "CQCQCQ  ", RPT1: "M7GSV  B", RPT2: "W4FJ   B"})
				conn.WriteToUDP(hdr, from)                                     //nolint:errcheck
				conn.WriteToUDP(encodeVoice(sid, dstar.DVFrame{Seq: 3}), from) //nolint:errcheck
			}
		}
	}()

	c := New()
	port := uint16(conn.LocalAddr().(*net.UDPAddr).Port)
	if err := c.Connect(protocol.Config{Host: "127.0.0.1", Port: port, Module: 'B', MyCall: "N0CALL  "}); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer c.Disconnect() //nolint:errcheck

	const want = 0x8139
	select {
	case h := <-c.RxHeaders():
		if h.StreamID != want {
			t.Fatalf("header StreamID = %04X, want %04X", h.StreamID, want)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no header")
	}
	select {
	case f := <-c.RxFrames():
		if f.StreamID != want {
			t.Fatalf("frame StreamID = %04X, want %04X", f.StreamID, want)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no frame")
	}
}

// A gateway that still has us linked streams its traffic ahead of the login
// ACK (seen on W4FJ); the voice packets must not be read as the ACK.
func TestConnectSkipsTrafficBeforeLoginAck(t *testing.T) {
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	go func() {
		buf := make([]byte, 64)
		voice := encodeVoice([2]byte{0xFD, 0x6A}, dstar.DVFrame{Seq: 5})
		for {
			n, from, err := conn.ReadFromUDP(buf)
			if err != nil {
				return
			}
			switch n {
			case 5:
				conn.WriteToUDP(buf[:n], from) //nolint:errcheck
				conn.WriteToUDP(voice, from)   //nolint:errcheck
			case 28:
				conn.WriteToUDP(voice, from)                                              //nolint:errcheck
				conn.WriteToUDP(voice, from)                                              //nolint:errcheck
				conn.WriteToUDP([]byte{0x08, 0xC0, 0x04, 0x00, 'O', 'K', 'R', 'W'}, from) //nolint:errcheck
			}
		}
	}()

	c := New()
	port := uint16(conn.LocalAddr().(*net.UDPAddr).Port)
	if err := c.Connect(protocol.Config{Host: "127.0.0.1", Port: port, Module: 'B', MyCall: "N0CALL  "}); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	c.Disconnect() //nolint:errcheck
}

// Two interleaved streams (a REF reflector sends a dongle link every
// module's traffic) must each have their header forwarded once, not on every
// repeat.
func TestRXInterleavedStreamHeadersForwardedOnce(t *testing.T) {
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	a, b := [2]byte{0xAA, 0x01}, [2]byte{0xBB, 0x02}
	go func() {
		buf := make([]byte, 64)
		for {
			n, from, err := conn.ReadFromUDP(buf)
			if err != nil {
				return
			}
			switch n {
			case 5:
				conn.WriteToUDP(buf[:n], from) //nolint:errcheck
			case 28:
				conn.WriteToUDP([]byte{0x08, 0xC0, 0x04, 0x00, 'O', 'K', 'R', 'W'}, from) //nolint:errcheck
				ha, _ := encodeHeader(a, dstar.DVHeader{MyCall: "N1GMV   ", YourCall: "CQCQCQ  ", RPT1: "N1GMV  D", RPT2: "REF054 A"})
				hb, _ := encodeHeader(b, dstar.DVHeader{MyCall: "N4NNX  Z", YourCall: "CQCQCQ  ", RPT1: "N4NNX  Z", RPT2: "REF054 C"})
				for i := 0; i < 3; i++ {
					conn.WriteToUDP(ha, from) //nolint:errcheck
					conn.WriteToUDP(hb, from) //nolint:errcheck
				}
				conn.WriteToUDP(encodeVoice(a, dstar.DVFrame{Seq: 1, End: true}), from) //nolint:errcheck
				conn.WriteToUDP(ha, from)                                               //nolint:errcheck
			}
		}
	}()

	c := New()
	port := uint16(conn.LocalAddr().(*net.UDPAddr).Port)
	if err := c.Connect(protocol.Config{Host: "127.0.0.1", Port: port, Module: 'C', MyCall: "N0CALL  "}); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer c.Disconnect() //nolint:errcheck

	// A, B, then A again once A's End frame closed it.
	var got []uint16
	timeout := time.After(time.Second)
	for {
		select {
		case h := <-c.RxHeaders():
			got = append(got, h.StreamID)
			continue
		case <-timeout:
		}
		break
	}
	want := []uint16{0xAA01, 0xBB02, 0xAA01}
	if len(got) != len(want) {
		t.Fatalf("headers forwarded for streams %04X, want %04X", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("headers forwarded for streams %04X, want %04X", got, want)
		}
	}
}

// LinkStats counts the voice frames a reflector's stream skips.
func TestLinkStatsCountsLostFrames(t *testing.T) {
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	sid := [2]byte{0x12, 0x34}
	go func() {
		buf := make([]byte, 64)
		for {
			n, from, err := conn.ReadFromUDP(buf)
			if err != nil {
				return
			}
			switch n {
			case 5:
				conn.WriteToUDP(buf[:n], from) //nolint:errcheck
			case 28:
				conn.WriteToUDP([]byte{0x08, 0xC0, 0x04, 0x00, 'O', 'K', 'R', 'W'}, from) //nolint:errcheck
				conn.WriteToUDP([]byte{0x03, 0x60, 0x00}, from)                           //nolint:errcheck
				hdr, _ := encodeHeader(sid, dstar.DVHeader{MyCall: "M7GSV   ", YourCall: "CQCQCQ  ", RPT1: "REF001 C", RPT2: "REF001 G"})
				conn.WriteToUDP(hdr, from) //nolint:errcheck
				for seq := range uint8(dstar.MaxSeq + 1) {
					if seq == 3 || seq == 4 {
						continue // lost
					}
					conn.WriteToUDP(encodeVoice(sid, dstar.DVFrame{Seq: seq}), from) //nolint:errcheck
				}
			}
		}
	}()

	c := New()
	port := uint16(conn.LocalAddr().(*net.UDPAddr).Port)
	if err := c.Connect(protocol.Config{Host: "127.0.0.1", Port: port, Module: 'C', MyCall: "N0CALL  "}); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer c.Disconnect() //nolint:errcheck

	// 19 frames and a keepalive received, 2 frames lost.
	deadline := time.Now().Add(2 * time.Second)
	var s linkstats.Snapshot
	for time.Now().Before(deadline) {
		if s = c.LinkStats(); s.Expected >= 22 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if s.Expected != 22 {
		t.Fatalf("Expected = %d, want 22 (%+v)", s.Expected, s)
	}
	if lost := int(s.Loss*float64(s.Expected) + 0.5); lost != 2 {
		t.Errorf("lost %d, want 2", lost)
	}
	if s.Quality != linkstats.Poor {
		t.Errorf("quality %v, want Poor (2 of 22 ≈ 9%%)", s.Quality)
	}
}
