package ui

import (
	"fmt"
	"testing"
	"time"

	"github.com/S7R4nG3/refconnect/internal/dstar"
)

func heardHdr(call string, stream uint16) dstar.DVHeader {
	return dstar.DVHeader{MyCall: call, YourCall: "CQCQCQ  ", StreamID: stream}
}

func calls(l *heardList) []string {
	var out []string
	for _, r := range l.rows() {
		out = append(out, r.Callsign)
	}
	return out
}

func TestHeardListOneRowPerCallsign(t *testing.T) {
	var l heardList
	now := time.Now()
	for i, c := range []string{"AA1A", "BB2B", "CC3C", "AA1A", "DD4D"} {
		l.start(heardHdr(c, uint16(i+1)), true, now.Add(time.Duration(i)*time.Second))
	}
	got := calls(&l)
	want := []string{"DD4D", "AA1A", "CC3C", "BB2B"}
	if len(got) != len(want) {
		t.Fatalf("rows = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("rows = %v, want %v (one row per callsign, newest first)", got, want)
		}
	}
}

func TestHeardListKeepsLatest(t *testing.T) {
	var l heardList
	now := time.Now()
	for i := 0; i <= heardKeep; i++ { // one more than it keeps
		l.start(heardHdr(fmt.Sprintf("K%dAA", i), uint16(i+1)), true, now)
	}
	got := calls(&l)
	if len(got) != heardKeep || got[0] != fmt.Sprintf("K%dAA", heardKeep) || got[heardKeep-1] != "K1AA" {
		t.Fatalf("kept %d rows, first %q last %q; want %d, newest first, K0AA dropped",
			len(got), got[0], got[len(got)-1], heardKeep)
	}
}

func TestHeardListRow(t *testing.T) {
	var l heardList
	start := time.Date(2026, 12, 10, 14, 3, 22, 0, time.Local)
	l.start(dstar.DVHeader{MyCall: "VK5ACX  ", MyCallSuffix: "ID51", YourCall: "CQCQCQ  ",
		RPT1: "VK5ACX B", RPT2: "REF001 C", StreamID: 7}, true, start)
	r := l.rows()[0]
	if r.Time != "14:03:22" || r.Callsign != "VK5ACX" || r.Target != "REF001 C" || !r.Net || !r.Active {
		t.Fatalf("active row = %+v", r)
	}
	l.frame(dstar.DVFrame{StreamID: 7}, true)
	if !l.rows()[0].Active {
		t.Fatal("a voice frame without End ended the row")
	}
	l.frame(dstar.DVFrame{StreamID: 7, End: true}, true)
	if r := l.rows()[0]; r.Active {
		t.Fatalf("ended row = %+v, want inactive", r)
	}

	l.start(heardHdr("KR4GCQ  ", 0), false, start)
	if r := l.rows()[0]; r.Net || !r.Active {
		t.Fatalf("own transmission row = %+v, want not Net, active", r)
	}
}

// Interleaved network streams end by stream ID; our own radio's frames
// never end a network entry.
func TestHeardListMatchesStreams(t *testing.T) {
	var l heardList
	now := time.Now()
	l.start(heardHdr("AA1A", 1), true, now)
	l.start(heardHdr("BB2B", 2), true, now)
	l.start(heardHdr("KR4GCQ", 0), false, now)

	l.frame(dstar.DVFrame{End: true}, false)
	l.frame(dstar.DVFrame{StreamID: 1, End: true}, true)
	active := map[string]bool{}
	for _, r := range l.rows() {
		active[r.Callsign] = r.Active
	}
	if active["AA1A"] || !active["BB2B"] || active["KR4GCQ"] {
		t.Fatalf("active = %v, want only BB2B still active", active)
	}

	l.endAll(true)
	if l.rows()[1].Active {
		t.Fatal("endAll(true) left a network entry active")
	}
}

// A header repeated for the same stream keeps the transmission's start.
func TestHeardListRepeatedHeader(t *testing.T) {
	var l heardList
	start := time.Date(2026, 12, 10, 14, 3, 22, 0, time.Local)
	l.start(heardHdr("AA1A", 1), true, start)
	l.start(heardHdr("AA1A", 1), true, start.Add(time.Second))
	if r := l.rows(); len(r) != 1 || r[0].Time != "14:03:22" {
		t.Fatalf("rows = %+v, want one entry timed from the first header", r)
	}
}

func TestHeardListOnChange(t *testing.T) {
	var l heardList
	n := 0
	l.onChange = func() { n++ }
	l.start(heardHdr("AA1A", 1), true, time.Now())
	l.frame(dstar.DVFrame{StreamID: 1}, true) // not a visible change
	l.frame(dstar.DVFrame{StreamID: 1, End: true}, true)
	if n != 2 {
		t.Fatalf("onChange called %d times, want 2 (start, end)", n)
	}
}

func TestHeardTarget(t *testing.T) {
	for _, tc := range []struct{ rpt1, rpt2, want string }{
		{"VK5ACX B", "REF001 C", "REF001 C"}, // reflector and module
		{"KR4GCQ D", "W4ABC  B", "W4ABC B"},  // repeater module, padding collapsed
		{"W4ABC  B", "W4ABC  G", "W4ABC B"},  // gateway RPT2: module from RPT1
		{"N0CALL B", "W4ABC  G", "W4ABC G"},  // RPT1 another callsign: keep RPT2
		{"", "", ""},
	} {
		if got := heardTarget(dstar.DVHeader{RPT1: tc.rpt1, RPT2: tc.rpt2}); got != tc.want {
			t.Errorf("heardTarget(RPT1 %q, RPT2 %q) = %q, want %q", tc.rpt1, tc.rpt2, got, tc.want)
		}
	}
}

// Only network transmissions to the linked reflector/repeater are listed.
// The headers are from a real session linked to REF001 C, and repeater
// links to W4FJ B and W4NYR C.
func TestHeardListOnlyLinkedTarget(t *testing.T) {
	for _, tc := range []struct {
		link   string
		module byte
		rpt1   string
		rpt2   string
		listed bool
	}{
		{"REF001", 'C', "ON4DRX C", "REF001 C", true},
		{"REF001", 'C', "REF001 C", "KK4BXE G", false}, // link command to KK4BXE's gateway
		{"REF001", 'C', "REF001 C", "AC7O   G", false},
		{"REF001", 'C', "M7DQO  B", "REF001 B", false}, // another module
		{"W4FJ", 'B', "WD4MSM D", "W4FJ   B", true},
		{"W4NYR", 'C', "W4NYR  C", "W4NYR  G", true}, // gateway RPT2, module in RPT1
		{"", 0, "REF001 C", "KK4BXE G", true},        // no link: nothing to filter on
	} {
		var l heardList
		l.setLink(tc.link, tc.module)
		l.start(dstar.DVHeader{MyCall: "KK4UDR  ", RPT1: tc.rpt1, RPT2: tc.rpt2, StreamID: 1}, true, time.Now())
		if listed := len(l.rows()) == 1; listed != tc.listed {
			t.Errorf("linked to %s %c, RPT1 %q RPT2 %q: listed = %v, want %v",
				tc.link, tc.module, tc.rpt1, tc.rpt2, listed, tc.listed)
		}
	}

	// Our own transmissions are always listed.
	var l heardList
	l.setLink("REF001", 'C')
	l.start(dstar.DVHeader{MyCall: "KR4GCQ  ", RPT1: "KR4GCQ D", RPT2: "REF001 C"}, false, time.Now())
	if len(l.rows()) != 1 {
		t.Fatal("own transmission not listed")
	}
}

// sendText feeds a station's slow-data text message as one superframe of
// voice frames on stream.
func sendText(l *heardList, msg string, stream uint16, net, end bool) {
	sf := dstar.EncodeTextMessage(msg)
	for seq, sd := range sf {
		l.frame(dstar.DVFrame{StreamID: stream, Seq: uint8(seq), SlowData: sd, End: end && seq == len(sf)-1}, net)
	}
}

// A station's text message is decoded from its slow data, matched to its
// stream, and kept on its next transmission until that one carries a new one.
func TestHeardListMessage(t *testing.T) {
	var l heardList
	now := time.Now()
	l.start(heardHdr("AA1A", 1), true, now)
	l.start(heardHdr("BB2B", 2), true, now)
	sendText(&l, "Dave in Raleigh", 1, true, true)
	rows := map[string]heardRow{}
	for _, r := range l.rows() {
		rows[r.Callsign] = r
	}
	if rows["AA1A"].Message != "Dave in Raleigh" || rows["BB2B"].Message != "" {
		t.Fatalf("messages: AA1A %q BB2B %q", rows["AA1A"].Message, rows["BB2B"].Message)
	}
	if rows["AA1A"].Active {
		t.Error("the End frame didn't end AA1A's transmission")
	}

	l.start(heardHdr("AA1A", 3), true, now)
	if m := l.rows()[0].Message; m != "Dave in Raleigh" {
		t.Fatalf("new transmission without a message shows %q, want the last one kept", m)
	}
	sendText(&l, "Mobile", 3, true, false)
	if m := l.rows()[0].Message; m != "Mobile" {
		t.Fatalf("new message = %q, want Mobile", m)
	}

	l.start(heardHdr("KR4GCQ", 0), false, now)
	sendText(&l, "RefConnect", 0, false, true)
	if r := l.rows()[0]; r.Callsign != "KR4GCQ" || r.Message != "RefConnect" {
		t.Fatalf("own transmission row %+v, want message RefConnect", r)
	}
}

// The Callsign column shows a callsign's first heardCallLen characters, no
// suffix.
func TestHeardListCallsignTrimmed(t *testing.T) {
	var l heardList
	now := time.Now()
	for i, c := range []struct{ mycall, suffix, want string }{
		{"KR4GCQ  ", "705 ", "KR4GCQ"},
		{"W4ABC  B", "", "W4ABC"},
		{"VA3ABCDE", "ID51", "VA3ABC"},
	} {
		l.start(dstar.DVHeader{MyCall: c.mycall, MyCallSuffix: c.suffix, StreamID: uint16(i + 1)}, true, now)
		if got := l.rows()[0].Callsign; got != c.want {
			t.Errorf("MyCall %q / %q shown as %q, want %q", c.mycall, c.suffix, got, c.want)
		}
	}
}
