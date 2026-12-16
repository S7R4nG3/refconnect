package session

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/S7R4nG3/refconnect/internal/dstar"
	"github.com/S7R4nG3/refconnect/internal/heard"
	"github.com/S7R4nG3/refconnect/internal/linkstats"
	"github.com/S7R4nG3/refconnect/internal/protocol"
	"github.com/S7R4nG3/refconnect/internal/radio"
)

// recorder records the session's link states.
type recorder struct {
	mu    sync.Mutex
	links []LinkState
	texts []string
}

func (r *recorder) Log(string) {}
func (r *recorder) LinkState(s LinkState, text string) {
	r.mu.Lock()
	r.links = append(r.links, s)
	r.texts = append(r.texts, text)
	r.mu.Unlock()
}
func (r *recorder) RadioState(RadioState, string) {}
func (r *recorder) Activity(bool, bool)           {}
func (r *recorder) Heard([]heard.Row)             {}
func (r *recorder) LinkStats(linkstats.Snapshot)  {}
func (r *recorder) RadioCheck(CheckState)         {}
func (r *recorder) states() []LinkState {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]LinkState(nil), r.links...)
}

// slowReflector's Connect blocks until release is closed, as a real client
// does until the reflector answers or the handshake times out.
type slowReflector struct {
	entered chan struct{} // closed when Connect starts
	release chan struct{}

	mu           sync.Mutex
	state        protocol.LinkState
	disconnected bool
	evCh         chan protocol.Event
}

func newSlowReflector() *slowReflector {
	return &slowReflector{entered: make(chan struct{}), release: make(chan struct{}), evCh: make(chan protocol.Event, 4)}
}

func (f *slowReflector) Connect(protocol.Config) error {
	close(f.entered)
	<-f.release
	f.mu.Lock()
	f.state = protocol.StateConnected
	f.mu.Unlock()
	return nil
}

func (f *slowReflector) Disconnect() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.disconnected {
		f.disconnected = true
		f.state = protocol.StateDisconnected
		close(f.evCh)
	}
	return nil
}

func (f *slowReflector) wasDisconnected() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.disconnected
}

func (f *slowReflector) State() protocol.LinkState {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.state
}
func (f *slowReflector) SendHeader(dstar.DVHeader) error  { return nil }
func (f *slowReflector) SendFrame(dstar.DVFrame) error    { return nil }
func (f *slowReflector) RxHeaders() <-chan dstar.DVHeader { return nil }
func (f *slowReflector) RxFrames() <-chan dstar.DVFrame   { return nil }
func (f *slowReflector) Events() <-chan protocol.Event    { return f.evCh }

var _ radio.RadioInterface = (*radio.MockRadio)(nil)

func repeaterLink() LinkConfig {
	// A repeater link skips ircDDB, so the test makes no network calls.
	return LinkConfig{Protocol: "DPlus", Host: "127.0.0.1", Port: 20001, Module: "B",
		TargetCall: "W4ABC", Repeater: true, Callsign: "N4VR", Suffix: "D"}
}

// Disconnect while a link is still being made must return at once (not
// wait out the handshake), and the link must not be reported up, or left
// up, once the handshake finishes.
func TestDisconnectWhileConnecting(t *testing.T) {
	ref := newSlowReflector()
	rec := &recorder{}
	s := New(rec, Options{NewReflector: func(protocol.Protocol) protocol.Reflector { return ref }})
	if err := s.Connect(repeaterLink()); err != nil {
		t.Fatal(err)
	}
	<-ref.entered // the handshake is under way

	done := make(chan struct{})
	go func() { s.Disconnect(); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Disconnect waited for the handshake")
	}

	close(ref.release) // the handshake succeeds after all
	deadline := time.Now().Add(time.Second)
	for !ref.wasDisconnected() {
		if time.Now().After(deadline) {
			t.Fatal("the late link was never unlinked")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if s.Linked() {
		t.Error("session reports a link after Disconnect")
	}
	states := rec.states()
	if len(states) == 0 || states[len(states)-1] != LinkDisconnected {
		t.Errorf("link states %v, want to end Disconnected", states)
	}
	for _, st := range states {
		if st == LinkConnected {
			t.Errorf("link reported Connected after Disconnect: %v", states)
		}
	}
}

// Every LinkConnected report reads "Connected …": the desktop colours the
// status by that prefix.
func TestConnectedTextPrefix(t *testing.T) {
	ref := newSlowReflector()
	close(ref.release)
	rec := &recorder{}
	s := New(rec, Options{NewReflector: func(protocol.Protocol) protocol.Reflector { return ref }})
	if err := s.Connect(repeaterLink()); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	for !s.Linked() {
		if time.Now().After(deadline) {
			t.Fatal("never linked")
		}
		time.Sleep(5 * time.Millisecond)
	}
	ref.evCh <- protocol.Event{State: protocol.StateConnected, Message: "Link restored"}
	s.Disconnect()

	rec.mu.Lock()
	defer rec.mu.Unlock()
	n := 0
	for i, st := range rec.links {
		if st == LinkConnected {
			n++
			if want := "Connected — W4ABC B"; rec.texts[i] != want {
				t.Errorf("Connected text %q, want %q", rec.texts[i], want)
			}
		}
	}
	if n == 0 {
		t.Error("no Connected report")
	}
}

func TestLinkConfigValidate(t *testing.T) {
	good := LinkConfig{Protocol: "DExtra", Host: "xrf757.openquad.net", Port: 30001, Module: "C", TargetCall: "XRF757", Callsign: "N4VR", Suffix: "D"}
	if lk, err := good.validate(); err != nil || lk.name != "XRF757 C" {
		t.Fatalf("valid config: name %q, err %v", lk.name, err)
	}
	legacy := good
	legacy.Protocol = "XLX"
	if err := legacy.Validate(); err != nil {
		t.Errorf("legacy XLX protocol rejected: %v", err)
	}
	if _, ok := NewReflector(protocol.ProtoXLX).(interface{ LinkStats() linkstats.Snapshot }); !ok {
		t.Error("XLX should link with the DExtra client")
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
		if c.Validate() == nil {
			t.Errorf("%s: invalid config accepted", name)
		}
	}
}

func TestXLXOriginHint(t *testing.T) {
	lk, err := LinkConfig{Protocol: "DExtra", Host: "127.0.0.1", Port: 30001, Module: "A",
		TargetCall: "XLX302", Callsign: "N4VR"}.validate()
	if err != nil {
		t.Fatal(err)
	}
	origin := func(ip string) func(context.Context, string) (string, error) {
		return func(context.Context, string) (string, error) { return ip, nil }
	}
	if hint, _ := New(&recorder{}, Options{}).xlxOriginHint(lk); hint != "" {
		t.Errorf("hint without a registry lookup: %q", hint)
	}
	if hint, _ := New(&recorder{}, Options{XLXOrigin: origin("127.0.0.1")}).xlxOriginHint(lk); hint != "" {
		t.Errorf("suggested the host already tried: %q", hint)
	}
	hint, status := New(&recorder{}, Options{XLXOrigin: origin("192.0.2.7")}).xlxOriginHint(lk)
	if !strings.Contains(hint, "192.0.2.7") || status != "Error: XLX302 may be proxied — try Host 192.0.2.7" {
		t.Errorf("hint %q, status %q", hint, status)
	}
	lk.repeater = true
	if hint, _ := New(&recorder{}, Options{XLXOrigin: origin("192.0.2.7")}).xlxOriginHint(lk); hint != "" {
		t.Errorf("hint on a repeater link: %q", hint)
	}
}
