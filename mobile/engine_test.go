package mobile

import (
	"bytes"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/S7R4nG3/refconnect/internal/dstar"
	"github.com/S7R4nG3/refconnect/internal/linkstats"
	"github.com/S7R4nG3/refconnect/internal/protocol"
	"github.com/S7R4nG3/refconnect/internal/protocol/dplus"
)

// fakePort records what the engine writes to the radio.
type fakePort struct {
	mu     sync.Mutex
	out    bytes.Buffer
	closed bool
}

func (p *fakePort) Write(b []byte) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.out.Write(b)
	return nil
}

func (p *fakePort) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	return nil
}

func (p *fakePort) written() []byte {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]byte(nil), p.out.Bytes()...)
}

func (p *fakePort) isClosed() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.closed
}

// fakeListener records the engine's callbacks.
type fakeListener struct {
	mu    sync.Mutex
	logs  []string
	link  []int32
	radio []int32
	heard string
	stats []string
	check []int32
}

func (l *fakeListener) OnLog(line string) { l.mu.Lock(); l.logs = append(l.logs, line); l.mu.Unlock() }
func (l *fakeListener) OnLinkState(s int32, _ string) {
	l.mu.Lock()
	l.link = append(l.link, s)
	l.mu.Unlock()
}
func (l *fakeListener) OnRadioState(s int32, _ string) {
	l.mu.Lock()
	l.radio = append(l.radio, s)
	l.mu.Unlock()
}
func (l *fakeListener) OnActivity(_, _ bool) {}
func (l *fakeListener) OnHeard(j string)     { l.mu.Lock(); l.heard = j; l.mu.Unlock() }
func (l *fakeListener) OnRadioCheck(s int32) {
	l.mu.Lock()
	l.check = append(l.check, s)
	l.mu.Unlock()
}

func (l *fakeListener) checks() []int32 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]int32(nil), l.check...)
}

func (l *fakeListener) OnLinkStats(j string) {
	l.mu.Lock()
	l.stats = append(l.stats, j)
	l.mu.Unlock()
}

// linkStats decodes the OnLinkStats reports so far.
func (l *fakeListener) linkStats(t *testing.T) []linkStatsReport {
	t.Helper()
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]linkStatsReport, len(l.stats))
	for i, j := range l.stats {
		if err := json.Unmarshal([]byte(j), &out[i]); err != nil {
			t.Fatalf("OnLinkStats(%s): %v", j, err)
		}
	}
	return out
}

type linkStatsReport struct {
	Quality int32          `json:"quality"`
	Label   string         `json:"label"`
	Summary string         `json:"summary"`
	History []linkStatsBin `json:"history"`
}

func (l *fakeListener) has(get func(*fakeListener) []int32, want int32) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, s := range get(l) {
		if s == want {
			return true
		}
	}
	return false
}

func (l *fakeListener) heardRows(t *testing.T) []heardRow {
	l.mu.Lock()
	defer l.mu.Unlock()
	var rows []heardRow
	if l.heard != "" {
		if err := json.Unmarshal([]byte(l.heard), &rows); err != nil {
			t.Fatalf("OnHeard JSON: %v", err)
		}
	}
	return rows
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// fakeReflector accepts any link (unless connectErr is set) and records the
// headers sent to it.
type fakeReflector struct {
	mu         sync.Mutex
	connectErr error
	state      protocol.LinkState
	cfg        protocol.Config
	hdrs       []dstar.DVHeader
	evCh       chan protocol.Event
	hdrCh      chan dstar.DVHeader
	frmCh      chan dstar.DVFrame
}

func newFakeReflector() *fakeReflector {
	return &fakeReflector{
		evCh:  make(chan protocol.Event, 8),
		hdrCh: make(chan dstar.DVHeader, 8),
		frmCh: make(chan dstar.DVFrame, 8),
	}
}

func (f *fakeReflector) Connect(cfg protocol.Config) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.connectErr != nil {
		f.state = protocol.StateError
		return f.connectErr
	}
	f.cfg, f.state = cfg, protocol.StateConnected
	return nil
}

func (f *fakeReflector) Disconnect() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.state == protocol.StateConnected {
		f.state = protocol.StateDisconnected
		close(f.evCh)
	}
	return nil
}

func (f *fakeReflector) State() protocol.LinkState {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.state
}

func (f *fakeReflector) SendHeader(h dstar.DVHeader) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hdrs = append(f.hdrs, h)
	return nil
}

func (f *fakeReflector) sentHeaders() []dstar.DVHeader {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]dstar.DVHeader(nil), f.hdrs...)
}

func (f *fakeReflector) SendFrame(dstar.DVFrame) error    { return nil }
func (f *fakeReflector) RxHeaders() <-chan dstar.DVHeader { return f.hdrCh }
func (f *fakeReflector) RxFrames() <-chan dstar.DVFrame   { return f.frmCh }
func (f *fakeReflector) Events() <-chan protocol.Event    { return f.evCh }

// rxHeaderFrame is the DV Gateway Terminal frame the radio sends when it
// keys up: [LEN][0x10][41-byte header with CRC][00][FF].
func rxHeaderFrame(t *testing.T, h dstar.DVHeader) []byte {
	t.Helper()
	raw, err := dstar.EncodeHeader(h)
	if err != nil {
		t.Fatal(err)
	}
	frm := []byte{0, 0x10}
	frm = append(frm, raw[:]...)
	frm = append(frm, 0x00, 0xFF)
	frm[0] = byte(len(frm) - 1)
	return frm
}

func TestOpenRadioInitAndAnswer(t *testing.T) {
	l := &fakeListener{}
	e := NewEngine(l)
	p := &fakePort{}
	if err := e.OpenRadio(p, "IC-705"); err != nil {
		t.Fatal(err)
	}
	defer e.Shutdown()
	if err := e.OpenRadio(&fakePort{}, "again"); err == nil {
		t.Error("second OpenRadio succeeded")
	}
	if w := p.written(); !bytes.HasPrefix(w, []byte{0xFF, 0xFF, 0xFF}) {
		t.Errorf("first bytes written = % X, want the FF FF FF init flush", w)
	}
	waitFor(t, "a poll", func() bool { return bytes.Contains(p.written(), []byte{0x02, 0x02, 0xFF}) })

	e.Feed([]byte{0xFF, 0xFF, 0xFF, 0x03, 0x03, 0x00, 0xFF}) // init echo, poll ack
	waitFor(t, "RadioAnswering", func() bool {
		return l.has(func(l *fakeListener) []int32 { return l.radio }, RadioAnswering)
	})
}

func TestPortGoneClosesRadio(t *testing.T) {
	l := &fakeListener{}
	e := NewEngine(l)
	p := &fakePort{}
	if err := e.OpenRadio(p, "IC-705"); err != nil {
		t.Fatal(err)
	}
	e.PortGone()
	if !p.isClosed() {
		t.Error("port not closed after PortGone")
	}
	if !l.has(func(l *fakeListener) []int32 { return l.radio }, RadioLost) {
		t.Error("no RadioLost state")
	}
	e.Feed([]byte{0x03, 0x03, 0x00, 0xFF}) // must not block or panic
	if err := e.OpenRadio(&fakePort{}, "IC-705"); err != nil {
		t.Errorf("reopen after PortGone: %v", err)
	}
	e.Shutdown()
}

// fakeD75 is a TH-D75 in Reflector TERM mode behind the SerialPort the app
// would pass in: it answers the engine's MMDVM commands through Feed.
type fakeD75 struct {
	fakePort
	e  *Engine
	rx []byte
}

func (d *fakeD75) Write(b []byte) error {
	d.fakePort.Write(b) //nolint:errcheck
	d.mu.Lock()
	defer d.mu.Unlock()
	d.rx = append(d.rx, b...)
	for len(d.rx) >= 3 && d.rx[0] == 0xE0 && len(d.rx) >= int(d.rx[1]) {
		cmd := d.rx[2]
		d.rx = d.rx[d.rx[1]:]
		var reply []byte
		switch cmd {
		case 0x00: // GET_VERSION
			reply = append([]byte{0xE0, 0, 0x00, 1}, "TH-D75"...)
			reply[1] = byte(len(reply))
		case 0x01: // GET_STATUS
			reply = []byte{0xE0, 0x07, 0x01, 0x01, 0, 0, 10}
		case 0x02, 0x03, 0x04: // SET_CONFIG, SET_MODE, SET_FREQ
			reply = []byte{0xE0, 0x04, 0x70, cmd}
		}
		if reply != nil {
			go d.e.Feed(reply) // as the app's reader thread would
		}
	}
	return nil
}

func TestOpenMMDVMRadioAnswersAndReopens(t *testing.T) {
	l := &fakeListener{}
	e := NewEngine(l)
	defer e.Shutdown()
	radioStates := func(l *fakeListener) []int32 { return l.radio }
	waitLong := func(what string, cond func() bool) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for !cond() {
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for %s", what)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}

	d := &fakeD75{e: e}
	if err := e.OpenMMDVMRadio(d, "TH-D75 (Bluetooth)"); err != nil {
		t.Fatal(err)
	}
	if err := e.OpenRadio(&fakePort{}, "again"); err == nil {
		t.Error("OpenRadio succeeded with the D75 open")
	}
	waitLong("RadioAnswering", func() bool { return l.has(radioStates, RadioAnswering) })

	e.PortGone() // Bluetooth dropped
	waitLong("RadioLost", func() bool { return l.has(radioStates, RadioLost) })
	if !d.isClosed() {
		t.Error("port not closed after PortGone")
	}

	// The app reconnects with a new socket.
	d2 := &fakeD75{e: e}
	if err := e.OpenMMDVMRadio(d2, "TH-D75 (Bluetooth)"); err != nil {
		t.Fatalf("reopen: %v", err)
	}
	waitLong("polls on the new port", func() bool { return bytes.Contains(d2.written(), []byte{0xE0, 0x03, 0x01}) })
}

func TestLinkedTransmissionReachesReflectorAndHeard(t *testing.T) {
	var refs []*fakeReflector
	old := newReflector
	newReflector = func(protocol.Protocol) protocol.Reflector {
		refs = append(refs, newFakeReflector())
		return refs[len(refs)-1]
	}
	defer func() { newReflector = old }()

	l := &fakeListener{}
	e := NewEngine(l)
	if err := e.OpenRadio(&fakePort{}, "IC-705"); err != nil {
		t.Fatal(err)
	}
	defer e.Shutdown()

	c := NewLinkConfig()
	c.Protocol, c.Host, c.Port, c.Module = "DPlus", "w4abc.example.org", 20001, "b"
	c.TargetCall, c.Repeater = "w4abc", true // a repeater link skips ircDDB
	c.Callsign, c.Suffix = "kr4gcq", "d"
	if err := e.Connect(c); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "LinkConnected", func() bool {
		return l.has(func(l *fakeListener) []int32 { return l.link }, LinkConnected)
	})
	if err := e.Connect(c); err == nil {
		t.Error("Connect while linked succeeded")
	}
	ref := refs[0]
	if ref.cfg.MyCall != "KR4GCQ D" || ref.cfg.Module != 'B' || ref.cfg.TargetCall != "W4ABC" {
		t.Errorf("reflector config = %+v", ref.cfg)
	}

	e.Feed(rxHeaderFrame(t, dstar.DVHeader{
		Flag1: 0x00, RPT2: "DIRECT  ", RPT1: "DIRECT  ",
		YourCall: "CQCQCQ  ", MyCall: "KR4GCQ  ", MyCallSuffix: "705 ",
	}))
	waitFor(t, "header at the reflector", func() bool { return len(ref.sentHeaders()) == 1 })
	if h := ref.sentHeaders()[0]; h.RPT1 != "W4ABC  B" || h.RPT2 != "W4ABC  B" {
		t.Errorf("DPlus repeater header RPT1/RPT2 = %q/%q, want W4ABC  B both", h.RPT1, h.RPT2)
	}
	waitFor(t, "Last Heard row", func() bool { return len(l.heardRows(t)) == 1 })
	if r := l.heardRows(t)[0]; r.Call != "KR4GCQ" || r.Net || !r.Active {
		t.Errorf("heard row = %+v, want our own active TX", r)
	}

	e.Disconnect()
	if !l.has(func(l *fakeListener) []int32 { return l.link }, LinkDisconnected) {
		t.Error("no LinkDisconnected state")
	}
	if err := e.Connect(c); err != nil {
		t.Fatalf("Connect after Disconnect: %v", err)
	}
	waitFor(t, "second link", func() bool { return len(refs) == 2 && refs[1].State() == protocol.StateConnected })
}

// busyReflectors makes newReflector return fakes whose first `busy` links
// are answered BUSY, with a short retry wait; it returns the fakes made.
func busyReflectors(t *testing.T, busy int) *[]*fakeReflector {
	t.Helper()
	var refs []*fakeReflector
	var mu sync.Mutex
	oldNew, oldWait := newReflector, busyRetryWait
	newReflector = func(protocol.Protocol) protocol.Reflector {
		mu.Lock()
		defer mu.Unlock()
		f := newFakeReflector()
		if len(refs) < busy {
			f.connectErr = dplus.ErrModuleBusy
		}
		refs = append(refs, f)
		return f
	}
	busyRetryWait = 20 * time.Millisecond
	t.Cleanup(func() { newReflector, busyRetryWait = oldNew, oldWait })
	return &refs
}

func repeaterLink() *LinkConfig {
	c := NewLinkConfig()
	c.Protocol, c.Host, c.Port, c.Module = "DPlus", "w4abc.example.org", 20001, "b"
	c.TargetCall, c.Repeater = "w4abc", true // a repeater link skips ircDDB
	c.Callsign, c.Suffix = "kr4gcq", "d"
	return c
}

func TestModuleBusyRetriesThenLinks(t *testing.T) {
	refs := busyReflectors(t, 2)
	l := &fakeListener{}
	e := NewEngine(l)
	defer e.Shutdown()
	if err := e.Connect(repeaterLink()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "LinkConnected", func() bool {
		return l.has(func(l *fakeListener) []int32 { return l.link }, LinkConnected)
	})
	if n := len(*refs); n != 3 {
		t.Errorf("made %d reflector clients, want 3 (two BUSY, then linked)", n)
	}
	if l.has(func(l *fakeListener) []int32 { return l.link }, LinkError) {
		t.Error("BUSY retries reported LinkError")
	}
}

func TestModuleBusyGivesUp(t *testing.T) {
	refs := busyReflectors(t, 1000)
	l := &fakeListener{}
	e := NewEngine(l)
	defer e.Shutdown()
	if err := e.Connect(repeaterLink()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "LinkError", func() bool {
		return l.has(func(l *fakeListener) []int32 { return l.link }, LinkError)
	})
	if n := len(*refs); n != busyRetries+1 {
		t.Errorf("made %d reflector clients, want %d", n, busyRetries+1)
	}
	if err := e.Connect(repeaterLink()); err != nil {
		t.Errorf("Connect after giving up: %v", err)
	}
}

func TestDisconnectDuringBusyWait(t *testing.T) {
	refs := busyReflectors(t, 1000)
	busyRetryWait = time.Hour
	l := &fakeListener{}
	e := NewEngine(l)
	defer e.Shutdown()
	if err := e.Connect(repeaterLink()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "first BUSY", func() bool { return len(*refs) == 1 && (*refs)[0].State() == protocol.StateError })
	e.Disconnect()
	waitFor(t, "LinkDisconnected", func() bool {
		return l.has(func(l *fakeListener) []int32 { return l.link }, LinkDisconnected)
	})
	time.Sleep(200 * time.Millisecond) // the wait loop polls every 100ms
	if n := len(*refs); n != 1 {
		t.Errorf("made %d reflector clients after Disconnect, want 1", n)
	}
}

func TestLinkConfigValidate(t *testing.T) {
	good := LinkConfig{Protocol: "DExtra", Host: "xrf757.openquad.net", Port: 30001, Module: "C", TargetCall: "XRF757", Callsign: "KR4GCQ", Suffix: "D"}
	if err := good.Check(); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
	for name, mut := range map[string]func(*LinkConfig){
		"protocol": func(c *LinkConfig) { c.Protocol = "Foo" },
		"host":     func(c *LinkConfig) { c.Host = " " },
		"port":     func(c *LinkConfig) { c.Port = 0 },
		"module":   func(c *LinkConfig) { c.Module = "1" },
		"target":   func(c *LinkConfig) { c.TargetCall = "TOOLONGCALL" },
		"callsign": func(c *LinkConfig) { c.Callsign = "N0CALL" },
	} {
		c := good
		mut(&c)
		if c.Check() == nil {
			t.Errorf("%s: invalid config accepted", name)
		}
	}
}

// Tests zoneFor rather than SetTimeZone: changing time.Local races with
// goroutines earlier tests' engines leave winding down.
func TestSetTimeZone(t *testing.T) {
	if got := zoneFor("America/New_York", -5*3600).String(); got != "America/New_York" {
		t.Errorf("zone = %q, want America/New_York", got)
	}
	loc := zoneFor("Nowhere/Special", 3600) // unknown: fixed offset
	if _, off := time.Date(2026, 1, 1, 0, 0, 0, 0, loc).Zone(); off != 3600 {
		t.Errorf("fallback offset = %d, want 3600", off)
	}
}

// statsReflector is a fakeReflector that measures its link like the real
// protocol clients.
type statsReflector struct {
	*fakeReflector
	mon linkstats.Monitor
}

func (r *statsReflector) LinkStats() linkstats.Snapshot { return r.mon.Snapshot(time.Now()) }

// The link quality is reported from link-up, carries the loss graph, and is
// cleared by Disconnect with no stale report after it.
func TestLinkStatsReported(t *testing.T) {
	oldIv := statsInterval
	statsInterval = 10 * time.Millisecond
	defer func() { statsInterval = oldIv }()
	var ref *statsReflector
	old := newReflector
	newReflector = func(protocol.Protocol) protocol.Reflector {
		ref = &statsReflector{fakeReflector: newFakeReflector()}
		return ref
	}
	defer func() { newReflector = old }()

	l := &fakeListener{}
	e := NewEngine(l)
	defer e.Shutdown()
	c := NewLinkConfig()
	c.Protocol, c.Host, c.Port, c.Module = "DPlus", "w4abc.example.org", 20001, "B"
	c.TargetCall, c.Repeater = "W4ABC", true
	c.Callsign = "N4VR"
	if err := e.Connect(c); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "LinkConnected", func() bool {
		return l.has(func(l *fakeListener) []int32 { return l.link }, LinkConnected)
	})

	// A voice stream that skipped 2 of 42 frames: 4.8% loss, Poor. It
	// ended a moment ago, inside the graph's current 10 s bin (bins follow
	// the clock), with a few seconds of that bin left to report it.
	bin := time.Now().Truncate(linkstats.HistoryBin)
	if time.Since(bin) > linkstats.HistoryBin-3*time.Second {
		bin = bin.Add(linkstats.HistoryBin)
	}
	time.Sleep(time.Until(bin.Add(time.Second)))
	now := bin
	ref.mon.Reset(now)

	for i := 0; i < 42; i++ {
		if i == 10 || i == 11 {
			continue
		}
		ref.mon.Frame(now.Add(time.Duration(i)*20*time.Millisecond), dstar.DVFrame{StreamID: 7, Seq: uint8(i % 21)})
	}
	var last linkStatsReport
	waitFor(t, "a Poor report", func() bool {
		r := l.linkStats(t)
		if len(r) == 0 {
			return false
		}
		last = r[len(r)-1]
		return last.Quality == int32(linkstats.Poor)
	})
	if last.Label != "Poor" || !strings.HasPrefix(last.Summary, "loss 4.8% · last packet") {
		t.Errorf("report = %q %q, want Poor, loss 4.8%%", last.Label, last.Summary)
	}
	if len(last.History) != linkstats.HistoryBins {
		t.Fatalf("history has %d bins, want %d", len(last.History), linkstats.HistoryBins)
	}
	if b := last.History[linkstats.HistoryBins-1]; b.Expected != 42 || b.Lost != 2 || b.Quality != int32(linkstats.Poor) || b.Sparse {
		t.Errorf("current bin = %+v, want 42 expected, 2 lost, Poor, not sparse", b)
	}
	if b := last.History[0]; b.Expected != 0 || b.Quality != 0 {
		t.Errorf("oldest bin = %+v, want empty", b)
	}

	e.Disconnect()
	n := len(l.linkStats(t))
	if r := l.linkStats(t)[n-1]; r.Quality != 0 || len(r.History) != 0 {
		t.Errorf("report after Disconnect = %+v, want unknown", r)
	}
	time.Sleep(5 * statsInterval)
	if r := l.linkStats(t); len(r) != n {
		t.Errorf("%d reports after Disconnect, last %+v", len(r)-n, r[len(r)-1])
	}
}

// rxVoiceFrame is the DV Gateway Terminal frame for a voice frame from the
// radio: [LEN][0x12][seq1][seq2 (|0x40 at the end)][9 AMBE][3 slow data][FF].
func rxVoiceFrame(seq uint8, end bool) []byte {
	seq2 := seq
	if end {
		seq2 |= 0x40
	}
	frm := []byte{16, 0x12, seq, seq2, 1, 2, 3, 4, 5, 6, 7, 8, 9, 0x66, 0x66, 0x66, 0xFF}
	return frm
}

// An armed Radio Check records the next transmission instead of routing
// it, plays it back to the radio, and reports each step.
func TestRadioCheckRecordsAndPlaysBack(t *testing.T) {
	l := &fakeListener{}
	e := NewEngine(l)
	if err := e.ArmRadioCheck(); err == nil {
		t.Error("ArmRadioCheck with no radio succeeded")
	}
	p := &fakePort{}
	if err := e.OpenRadio(p, "IC-705"); err != nil {
		t.Fatal(err)
	}
	defer e.Shutdown()
	if err := e.ArmRadioCheck(); err != nil {
		t.Fatal(err)
	}

	e.Feed(rxHeaderFrame(t, dstar.DVHeader{
		RPT2: "DIRECT  ", RPT1: "DIRECT  ", YourCall: "CQCQCQ  ", MyCall: "N4VR    ", MyCallSuffix: "705 ",
	}))
	for i := uint8(0); i < 10; i++ {
		e.Feed(rxVoiceFrame(i, i == 9))
	}
	waitFor(t, "the check to finish", func() bool {
		c := l.checks()
		return len(c) > 0 && c[len(c)-1] == CheckIdle
	})
	if got, want := l.checks(), []int32{CheckArmed, CheckRecording, CheckPlaying, CheckIdle}; !slices.Equal(got, want) {
		t.Errorf("check states %v, want %v", got, want)
	}
	// Played back: a TX header to the radio (type 0x20), then the recorded
	// voice and the silent tail (type 0x22).
	w := p.written()
	if !bytes.Contains(w, []byte{41, 0x20}) {
		t.Error("no TX header written to the radio")
	}
	if n := bytes.Count(w, []byte{1, 2, 3, 4, 5, 6, 7, 8, 9}); n != 10 {
		t.Errorf("%d recorded frames played back, want 10", n)
	}
	if rows := l.heardRows(t); len(rows) != 0 {
		t.Errorf("Last Heard has %+v, want nothing from a Radio Check", rows)
	}
}

// Closing the radio ends an armed check, and Connect disarms one.
func TestRadioCheckEndedByCloseAndConnect(t *testing.T) {
	old := newReflector
	newReflector = func(protocol.Protocol) protocol.Reflector { return newFakeReflector() }
	defer func() { newReflector = old }()

	l := &fakeListener{}
	e := NewEngine(l)
	defer e.Shutdown()
	if err := e.OpenRadio(&fakePort{}, "IC-705"); err != nil {
		t.Fatal(err)
	}
	if err := e.ArmRadioCheck(); err != nil {
		t.Fatal(err)
	}
	e.CloseRadio()
	if got := l.checks(); !slices.Equal(got, []int32{CheckArmed, CheckIdle}) {
		t.Errorf("after CloseRadio: %v, want armed then idle", got)
	}

	if err := e.OpenRadio(&fakePort{}, "IC-705"); err != nil {
		t.Fatal(err)
	}
	if err := e.ArmRadioCheck(); err != nil {
		t.Fatal(err)
	}
	if err := e.Connect(repeaterLink()); err != nil {
		t.Fatal(err)
	}
	if c := l.checks(); c[len(c)-1] != CheckIdle {
		t.Errorf("after Connect: %v, want idle", c)
	}
	if err := e.ArmRadioCheck(); err == nil {
		t.Error("ArmRadioCheck while linking succeeded")
	}
}

func TestStartLogFile(t *testing.T) {
	prev, flags := log.Writer(), log.Flags()
	t.Cleanup(func() { log.SetOutput(prev); log.SetFlags(flags) })
	log.SetFlags(0) // as gomobile leaves it
	dir := t.TempDir()
	// Runs before TempDir's cleanup: Windows can't delete an open file.
	t.Cleanup(func() {
		log.SetOutput(prev)
		logFile.Close() //nolint:errcheck
		logFile, logFileOnce = nil, sync.Once{}
	})
	if err := StartLogFile(dir); err != nil {
		t.Fatal(err)
	}
	AppLog("hello from Kotlin")
	files, _ := filepath.Glob(filepath.Join(dir, "*.log"))
	if len(files) != 1 {
		t.Fatalf("log files %v, want one", files)
	}
	b, _ := os.ReadFile(files[0])
	if !regexp.MustCompile(`^\d{4}/\d\d/\d\d \d\d:\d\d:\d\d app: hello from Kotlin\n$`).Match(b) {
		t.Errorf("log file holds %q, want the app line with its date and time", b)
	}
}
