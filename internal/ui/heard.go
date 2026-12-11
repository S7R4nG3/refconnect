package ui

import (
	"strings"
	"sync"
	"time"

	"github.com/S7R4nG3/refconnect/internal/dstar"
)

// heardKeep is how many stations the Last Heard list keeps. The table shows
// as many as fit (at least heardMinRows); drag the divider under it to see
// more.
const heardKeep = 50

// heardCallLen is how many characters of a callsign the list shows; the
// rest (e.g. a module letter) and the MyCall suffix are left off.
const heardCallLen = 6

// heardEntry is one station in the Last Heard list.
type heardEntry struct {
	call     string // MyCall, trimmed
	target   string // reflector or repeater and module it went to (heardTarget)
	net      bool   // heard from the network (reflector), not our own radio
	streamID uint16 // network stream ID; 0 for our radio
	start    time.Time
	active   bool               // still transmitting
	msg      string             // the station's text message (User Message), once decoded
	dec      *dstar.TextDecoder // decodes msg from this transmission's slow data
}

// heardRow is a Last Heard entry formatted for display, in the Time,
// Callsign, Message and Target columns of a D-STAR last heard list. Net and
// Active pick the colour of a station still transmitting.
type heardRow struct {
	Time, Callsign, Target, Message string
	Net, Active                     bool
}

// heardTarget is the reflector or repeater, with module, a transmission went
// to: RPT2 ("REF001 C"), or for a gateway RPT2 ("W4ABC  G") the module RPT1
// names on the same callsign ("W4ABC  B"). Runs of padding are shown as one
// space ("W4ABC B").
func heardTarget(h dstar.DVHeader) string {
	t := h.RPT2
	if len(h.RPT2) == 8 && h.RPT2[7] == 'G' && len(h.RPT1) == 8 &&
		strings.EqualFold(h.RPT1[:7], h.RPT2[:7]) && h.RPT1[7] >= 'A' && h.RPT1[7] <= 'Z' {
		t = h.RPT1
	}
	return strings.Join(strings.Fields(t), " ")
}

// heardList is the Last Heard list: one entry per callsign, newest first,
// at most heardKeep. It is fed from the router's event goroutine; onChange
// (if set) is called after every change, off the UI thread.
type heardList struct {
	mu       sync.Mutex
	entries  []heardEntry
	link     string // linked reflector/repeater and module ("REF001 C"); "" = none
	onChange func()
}

// setLink sets the reflector or repeater (call, module) the station is
// linked to. Only network transmissions to it are listed; others, such as
// a link command a user sends their own gateway through the reflector
// (RPT2 "KK4BXE  G", URCALL "REF077CL"), are left out.
func (l *heardList) setLink(call string, module byte) {
	link := ""
	if call = strings.TrimSpace(call); call != "" && module != 0 {
		link = strings.ToUpper(call) + " " + string(module)
	}
	l.mu.Lock()
	l.link = link
	l.mu.Unlock()
}

// start records a transmission's header. A repeated header for a stream
// already being heard keeps its start time. A station's last message is
// kept until its new transmission carries one. A network transmission to
// anywhere but the linked reflector/repeater is ignored.
func (l *heardList) start(h dstar.DVHeader, net bool, now time.Time) {
	call := strings.TrimSpace(h.MyCall)
	if call == "" {
		return
	}
	target := heardTarget(h)
	l.mu.Lock()
	if net && l.link != "" && !strings.EqualFold(target, l.link) {
		l.mu.Unlock()
		return
	}
	e := heardEntry{
		call:     call,
		target:   target,
		net:      net,
		streamID: h.StreamID,
		start:    now,
		active:   true,
		dec:      &dstar.TextDecoder{},
	}
	kept := make([]heardEntry, 0, heardKeep)
	for _, old := range l.entries {
		if old.call == call {
			e.msg = old.msg
			if old.active && old.net == net && old.streamID == h.StreamID {
				e.start = old.start // same transmission, header repeated
				e.dec = old.dec
			}
			continue
		}
		kept = append(kept, old)
	}
	l.entries = append([]heardEntry{e}, kept...)
	if len(l.entries) > heardKeep {
		l.entries = l.entries[:heardKeep]
	}
	l.mu.Unlock()
	l.changed()
}

// frame records a voice frame: its slow data feeds the station's text
// message, and an End frame ends its transmission. A network frame is
// matched to its entry by stream ID when it has one.
func (l *heardList) frame(f dstar.DVFrame, net bool) {
	l.mu.Lock()
	changed := false
	for i := range l.entries {
		e := &l.entries[i]
		if !e.active || e.net != net || (net && f.StreamID != 0 && e.streamID != 0 && e.streamID != f.StreamID) {
			continue
		}
		if e.dec != nil {
			if msg, ok := e.dec.Feed(f.SlowData); ok && msg != "" && msg != e.msg {
				e.msg = msg
				changed = true
			}
		}
		if f.End {
			e.active = false
			e.dec = nil
			changed = true
		}
		break
	}
	l.mu.Unlock()
	if changed {
		l.changed()
	}
}

// endAll ends every transmission still marked active from the network
// (net true) or our radio (net false), e.g. when voice stops without an
// End frame or the link goes down.
func (l *heardList) endAll(net bool) {
	l.mu.Lock()
	ended := false
	for i := range l.entries {
		if l.entries[i].active && l.entries[i].net == net {
			l.entries[i].active = false
			l.entries[i].dec = nil
			ended = true
		}
	}
	l.mu.Unlock()
	if ended {
		l.changed()
	}
}

func (l *heardList) changed() {
	if l.onChange != nil {
		l.onChange()
	}
}

// rows returns the list formatted for display, newest first.
func (l *heardList) rows() []heardRow {
	l.mu.Lock()
	defer l.mu.Unlock()
	rows := make([]heardRow, len(l.entries))
	for i, e := range l.entries {
		r := heardRow{
			Time:     e.start.Format("15:04:05"),
			Callsign: e.call,
			Target:   e.target,
			Message:  e.msg,
			Net:      e.net,
			Active:   e.active,
		}
		if c := []rune(r.Callsign); len(c) > heardCallLen {
			r.Callsign = strings.TrimSpace(string(c[:heardCallLen]))
		}
		rows[i] = r
	}
	return rows
}
