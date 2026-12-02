package ui

import (
	"log"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/data/binding"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/S7R4nG3/refconnect/internal/radio"
)

const noPortsLabel = "(no ports found)"

const (
	scanInterval = 3 * time.Second
	// busyHintAfter is how long a port may stay busy before we blame
	// another program; ModemManager holds new ports for up to ~30s.
	busyHintAfter = 30 * time.Second

	// A recognised Icom port gets a patient probe and frequent retries; an
	// unidentified port (a radio behind a driver that hides its USB IDs, or
	// more likely something else) a shorter probe and rarer retries.
	knownProbeTimeout   = 1500 * time.Millisecond
	unknownProbeTimeout = 1000 * time.Millisecond // init + 3 polls
	knownReprobeAfter   = 15 * time.Second
	unknownReprobeAfter = 30 * time.Second

	// maxParallelProbes bounds how many ports are probed at once.
	maxParallelProbes = 4
)

// probeTimeout and reprobeAfter return the probe settings for a port kind.
func probeTimeout(k radio.ProbeKind) time.Duration {
	if k == radio.ProbeKnown {
		return knownProbeTimeout
	}
	return unknownProbeTimeout
}

func reprobeAfter(k radio.ProbeKind) time.Duration {
	if k == radio.ProbeKnown {
		return knownReprobeAfter
	}
	return unknownReprobeAfter
}

// probeResult is the outcome of one DV Gateway probe.
type probeResult struct {
	ok      bool
	err     error
	elapsed time.Duration
	skipped bool // not run: the radio was being opened
}

// runProbes probes the named ports concurrently, at most maxParallel at a
// time, and returns the results in the same order. Probes of different
// ports don't share a lock, so the batch takes about as long as its slowest
// probe rather than the sum. skip is checked before each probe starts.
func runProbes(names []string, timeouts []time.Duration, maxParallel int,
	probe func(string, time.Duration) (bool, error), skip func() bool) []probeResult {
	results := make([]probeResult, len(names))
	sem := make(chan struct{}, maxParallel)
	var wg sync.WaitGroup
	for i := range names {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			if skip() {
				results[i].skipped = true
				return
			}
			start := time.Now()
			ok, err := probe(names[i], timeouts[i])
			results[i] = probeResult{ok: ok, err: err, elapsed: time.Since(start)}
		}()
	}
	wg.Wait()
	return results
}

// portScanner keeps the port selector in sync with attached radios: it
// labels known radios, selects the most likely DV data port (and sets the
// radio protocol to match, so users never choose it), confirms Icom
// ports with a DV Gateway poll, and picks up radios plugged in later.
type portScanner struct {
	a          *App
	portSelect *widget.Select
	hint       *widget.Label
	// protoRow lets the user choose the protocol for a port that isn't a
	// recognised radio (e.g. Windows Bluetooth COM ports); hidden otherwise.
	protoRow    *fyne.Container
	protoSelect *widget.Select

	// Scan goroutine state, guarded by scanMu.
	scanMu    sync.Mutex
	verified  map[string]string    // port → protocol it answered in (probe, or MMDVM open)
	probed    map[string]time.Time // last failed probe per port
	busySince map[string]time.Time // ports another program had open at last probe
	denied    map[string]bool      // ports we lack permission to open
	lastLog   string               // port list last written to the log

	// UI-thread state.
	ports      []radio.DetectedPort
	failed     map[string]bool // ports whose last probe got no answer
	busyLong   map[string]bool // ports busy for longer than busyHintAfter
	deniedUI   map[string]bool // ports we lack permission to open
	userPicked string          // port the user chose by hand this session
	locked     bool            // radio in use; selection disabled until disconnect
	silent     string          // port of the open radio while it isn't answering polls
	updating   bool            // suppresses OnChanged during programmatic updates

	// mmdvmPort is the selected port when the user has set it to MMDVM by
	// hand; the scan goroutine never sends DV Gateway polls to it.
	mmdvmPort atomic.Value // string
}

// noteProtocol records, for the scan goroutine, whether the selected port
// is configured for MMDVM. Call on the UI thread after the port or protocol changes.
func (s *portScanner) noteProtocol() {
	port := ""
	if s.a.cfg.Radio.Protocol == radio.ProtocolMMDVM {
		port = s.a.cfg.Radio.Port
	}
	s.mmdvmPort.Store(port)
}

// scan enumerates ports, publishes them, then probes candidate ports in
// parallel (unconfirmed Icom ports, and unidentified ports that might be a
// radio) and publishes again with the results. force discards cached probe results.
func (s *portScanner) scan(force bool) {
	s.scanMu.Lock()
	defer s.scanMu.Unlock()
	if s.a.radioBusy.Load() {
		return
	}
	if force {
		s.verified = map[string]string{}
		s.probed = map[string]time.Time{}
		s.busySince = map[string]time.Time{}
		s.denied = map[string]bool{}
	}

	ports := s.enumerate()
	s.logPorts(ports)
	s.publish(ports)

	// Pick the ports to probe: unverified Icom ports, plus unidentified
	// ports that might be a radio (see radio.DetectedPort.ProbeKind).
	mmdvmPort, _ := s.mmdvmPort.Load().(string)
	var idx []int
	var names []string
	var timeouts []time.Duration
	for i := range ports {
		p := &ports[i]
		kind := p.ProbeKind()
		if kind == radio.ProbeNone || (kind == radio.ProbeUnknown && p.Name == mmdvmPort) {
			continue
		}
		if t, ok := s.probed[p.Name]; ok && time.Since(t) < reprobeAfter(kind) {
			continue
		}
		idx = append(idx, i)
		names = append(names, p.Name)
		timeouts = append(timeouts, probeTimeout(kind))
	}
	if len(idx) == 0 || s.a.radioBusy.Load() {
		return
	}
	results := runProbes(names, timeouts, maxParallelProbes, radio.ProbeDVGateway, s.a.radioBusy.Load)
	if s.a.radioBusy.Load() {
		return // the selection is locked now; don't disturb it
	}

	changed := false
	for j, r := range results {
		if r.skipped {
			continue
		}
		p := &ports[idx[j]]
		known := p.ProbeKind() == radio.ProbeKnown
		what := "probe " + p.Name
		if !known {
			what += " (unidentified port)"
		}
		took := r.elapsed.Round(time.Millisecond)
		if radio.IsPortBusy(r.err) {
			// Not an answer either way. A known radio is retried on the
			// next scan; an unidentified port waits like a failed probe.
			if _, seen := s.busySince[p.Name]; !seen {
				s.busySince[p.Name] = time.Now()
				log.Printf("detect: %s: port busy (another program has it open), will retry", what)
			}
			if !known {
				s.probed[p.Name] = time.Now()
			}
			changed = true
			continue
		}
		delete(s.busySince, p.Name)
		if radio.IsPermissionDenied(r.err) {
			if !s.denied[p.Name] {
				log.Printf("detect: %s: permission denied", what)
			}
			s.denied[p.Name] = true
			s.probed[p.Name] = time.Now()
			changed = true
			continue
		}
		delete(s.denied, p.Name)
		switch {
		case r.err != nil:
			log.Printf("detect: %s: %v (%s)", what, r.err, took)
		case r.ok:
			log.Printf("detect: %s: DV Gateway answered (%s)", what, took)
		default:
			log.Printf("detect: %s: no answer (%s)", what, took)
		}
		if r.ok {
			s.verified[p.Name] = radio.ProtocolDVGateway
			delete(s.probed, p.Name)
			p.MarkVerified()
		} else {
			s.probed[p.Name] = time.Now()
		}
		changed = true // hint changes from "checking" to verified or "not answering"
	}
	if changed {
		radio.SortPorts(ports)
		s.publish(ports)
	}
}

// enumerate lists the ports, applies cached verifications, forgets state
// for ports that were unplugged, and sorts best first. Caller holds scanMu.
func (s *portScanner) enumerate() []radio.DetectedPort {
	ports := radio.DetectPorts()
	present := map[string]bool{}
	for i := range ports {
		present[ports[i].Name] = true
		if proto, ok := s.verified[ports[i].Name]; ok {
			ports[i].MarkAnswered(proto)
		}
	}
	// Forget ports that were unplugged so a re-plugged radio is re-probed.
	for name := range s.verified {
		if !present[name] {
			delete(s.verified, name)
		}
	}
	for name := range s.probed {
		if !present[name] {
			delete(s.probed, name)
		}
	}
	for name := range s.busySince {
		if !present[name] {
			delete(s.busySince, name)
		}
	}
	for name := range s.denied {
		if !present[name] {
			delete(s.denied, name)
		}
	}
	radio.SortPorts(ports)
	return ports
}

// radioOpened marks port as answering in protocol once the radio opened on
// it, so it shows a checkmark like a probed port. Only an MMDVM open proves
// the radio answered (its handshake reads the modem version; a DV Gateway
// open just opens the port), and MMDVM radios are never probed, so this is
// how they get confirmed. Call off the UI thread.
func (s *portScanner) radioOpened(port, protocol string) {
	if protocol != radio.ProtocolMMDVM {
		return
	}
	s.scanMu.Lock()
	defer s.scanMu.Unlock()
	// radioBusy is false if the radio closed again before this ran.
	if _, ok := s.verified[port]; ok || !s.a.radioBusy.Load() {
		return
	}
	s.verified[port] = protocol
	delete(s.probed, port)
	s.publish(s.enumerate())
}

// radioResponding handles the open DV Gateway radio starting or stopping
// answering its keepalive polls. A radio that is plugged in but not in DV
// Gateway Terminal mode never answers, so this is where users who skipped
// that step find out. The live session outranks any earlier probe: an
// answer verifies the port, and silence drops a stale checkmark and counts
// as a failed probe, so the hint stays right after disconnecting. Call off
// the UI thread.
func (s *portScanner) radioResponding(port string, ok bool) {
	s.scanMu.Lock()
	// radioBusy is false if the radio closed again before this ran.
	if !s.a.radioBusy.Load() {
		s.scanMu.Unlock()
		return
	}
	if ok {
		s.verified[port] = radio.ProtocolDVGateway
		delete(s.probed, port)
	} else {
		delete(s.verified, port)
		s.probed[port] = time.Now()
	}
	s.publish(s.enumerate())
	s.scanMu.Unlock()

	fyne.Do(func() {
		if !s.locked {
			return
		}
		if ok {
			if s.silent == port {
				s.a.appendLog("Radio is answering now.")
			}
			s.silent = ""
		} else {
			s.silent = port
			s.a.appendLog(s.notAnswering(port) + " See \"Need help?\" under the radio port for setup steps.")
		}
		s.updateHint()
	})
}

// notAnswering explains a radio on port that doesn't answer DV Gateway
// polls, with the menu steps for a recognised model.
func (s *portScanner) notAnswering(port string) string {
	for _, p := range s.ports {
		if p.Name == port && p.Model != "" && p.Protocol == radio.ProtocolDVGateway {
			return p.Model + " isn't answering. " + dvGatewayHint(p.Model)
		}
	}
	return "The radio isn't answering on " + filepath.Base(port) +
		". Check that this is its DV data port and that it is in DV Gateway Terminal mode." // no "on USB": e.g. an IC-9700 on its DATA jack via a USB-serial cable
}

// radioClosed drops an MMDVM confirmation when the radio closes. Nothing
// can re-check it without opening the port, and a Bluetooth port stays
// listed while the radio is off, so a kept checkmark could go stale. A
// probed DV Gateway port keeps its checkmark until it is unplugged.
func (s *portScanner) radioClosed(port string) {
	s.scanMu.Lock()
	defer s.scanMu.Unlock()
	// radioBusy is true if the radio was reopened before this ran.
	if s.verified[port] != radio.ProtocolMMDVM || s.a.radioBusy.Load() {
		return
	}
	delete(s.verified, port)
	s.publish(s.enumerate())
}

// logPorts writes the detected port list to the log whenever it changes,
// so users can share VID/PID details for radios we don't know yet.
func (s *portScanner) logPorts(ports []radio.DetectedPort) {
	var b strings.Builder
	b.WriteString("ports:") // never equals the initial empty lastLog, so an empty list is logged too
	for _, p := range ports {
		b.WriteString(p.Name + "|" + p.VID + ":" + p.PID + "|" + p.SerialNumber + "|" + p.BTName + "\n")
	}
	if b.String() == s.lastLog {
		return
	}
	s.lastLog = b.String()
	log.Printf("detect: %d serial port(s):", len(ports))
	for _, p := range ports {
		log.Printf("detect:   %-32s usb=%v vid:pid=%s:%s serial=%q product=%q bt=%v bt_in=%v bt_addr=%s bt_name=%q model=%q role=%q score=%d",
			p.Name, p.IsUSB, p.VID, p.PID, p.SerialNumber, p.Product, p.Bluetooth, p.BTIncoming, p.BTAddr, p.BTName, p.Model, p.Role, p.Score)
	}
}

// publish pushes a port list to the widgets on the UI thread.
func (s *portScanner) publish(ports []radio.DetectedPort) {
	ports = append([]radio.DetectedPort(nil), ports...)
	failed, busyLong, denied := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for name := range s.probed {
		if s.denied[name] {
			denied[name] = true
		} else {
			failed[name] = true
		}
	}
	for name, since := range s.busySince {
		if time.Since(since) >= busyHintAfter {
			busyLong[name] = true
		}
	}
	fyne.Do(func() {
		s.ports = ports
		s.failed = failed
		s.busyLong = busyLong
		s.deniedUI = denied

		labels := make([]string, len(ports))
		for i, p := range ports {
			labels[i] = p.Label()
		}
		if len(labels) == 0 {
			labels = []string{noPortsLabel}
		}

		i := s.choose()
		if slices.Equal(labels, s.portSelect.Options) && (i < 0 || labels[i] == s.portSelect.Selected) {
			// Nothing visible changed; avoid disturbing an open dropdown.
			s.updateHint()
			return
		}

		s.updating = true
		s.portSelect.Options = labels
		if i >= 0 {
			p := ports[i]
			s.selectPort(p)
			s.portSelect.SetSelected(labels[i])
		} else {
			s.portSelect.ClearSelected()
		}
		s.portSelect.Refresh()
		s.updating = false

		s.updateHint()
	})
}

// choose returns the index in s.ports to select, or -1 if there are none.
// Order: the user's own pick, then a recognised radio (the saved port wins
// a tie), then the saved port, then the first port.
func (s *portScanner) choose() int {
	if len(s.ports) == 0 {
		return -1
	}
	saved := s.a.cfg.Radio.Port
	idx := func(name string) int {
		for i, p := range s.ports {
			if p.Name == name {
				return i
			}
		}
		return -1
	}
	if i := idx(s.userPicked); s.userPicked != "" && i >= 0 {
		return i
	}
	best := s.ports[0]
	if best.IsRadio() {
		if i := idx(saved); i >= 0 && s.ports[i].Score == best.Score {
			return i
		}
		return 0
	}
	if i := idx(saved); i >= 0 {
		return i
	}
	return 0
}

// onPortChanged handles a port picked from the dropdown.
func (s *portScanner) onPortChanged(label string) {
	if s.updating || label == noPortsLabel {
		return
	}
	for _, p := range s.ports {
		if p.Label() == label {
			s.userPicked = p.Name
			s.selectPort(p)
			break
		}
	}
	s.updateHint()
}

// selectPort makes p the radio port. A recognised radio also sets the
// protocol; for anything else the saved protocol is kept.
func (s *portScanner) selectPort(p radio.DetectedPort) {
	s.a.cfg.Radio.Port = p.Name
	if p.Protocol != "" {
		s.a.cfg.Radio.Protocol = p.Protocol
	}
}

// updateHint explains the selected port's state in plain language, and shows
// the protocol selector when the selected port isn't a recognised radio.
func (s *portScanner) updateHint() {
	var sel *radio.DetectedPort
	for i := range s.ports {
		if s.ports[i].Name == s.a.cfg.Radio.Port {
			sel = &s.ports[i]
		}
	}
	s.updateProtocol(sel)
	s.noteProtocol()

	// Problems the user has to fix stand out; everything else stays muted.
	s.hint.Importance = widget.LowImportance
	warn := func() { s.hint.Importance = widget.WarningImportance }

	if s.locked {
		text := "Disconnect from the reflector to change radios."
		if s.silent != "" && s.silent == s.a.cfg.Radio.Port {
			text = s.notAnswering(s.silent)
			warn()
		}
		s.hint.SetText(text)
		s.hint.Show()
		return
	}
	anyRadio := len(s.ports) > 0 && s.ports[0].IsRadio()

	var text string
	switch {
	case !anyRadio && sel != nil:
		text = "No radio detected. If this port is your radio, choose its protocol below; otherwise connect your radio with a USB cable and turn it on."
	case !anyRadio:
		text = "No radio detected. Connect your radio with a USB cable and turn it on."
	case sel == nil || !sel.IsRadio():
		text = "A radio is connected, but a different port is selected."
	case sel.Verified:
		text = sel.Model + " is connected and responding."
	case sel.Protocol == radio.ProtocolMMDVM:
		link := "USB"
		if sel.Bluetooth {
			link = "Bluetooth"
		}
		text = sel.Model + " found. Put it in Reflector TERM mode (Menu 650) with Menu 985 set to " + link + " before connecting."
	case sel.Role == radio.RoleCIV:
		text = "This is the radio's CI-V control port. Choose its DV data port instead."
	case s.deniedUI[sel.Name]:
		warn()
		text = "No permission to open " + filepath.Base(sel.Name) +
			". Run \"sudo usermod -aG dialout $USER\", then log out and back in."
	case s.busyLong[sel.Name]:
		warn()
		text = sel.Model + " found, but another program is using it. Close other radio software, then press refresh."
	case s.failed[sel.Name]:
		warn()
		text = sel.Model + " found but not answering. " + dvGatewayHint(sel.Model)
	default:
		text = "Checking " + sel.Model + "…"
	}
	s.hint.SetText(text)
	s.hint.Show()
}

// radioProtocols maps protocol selector labels to config values.
var radioProtocols = map[string]string{
	"ICOM (DV Gateway)": radio.ProtocolDVGateway,
	"Kenwood (MMDVM)":   radio.ProtocolMMDVM,
}
var radioProtocolLabels = []string{"ICOM (DV Gateway)", "Kenwood (MMDVM)"}

// updateProtocol shows the protocol selector, set to the saved protocol, for
// a selected port that isn't a recognised radio. A recognised radio sets its
// own protocol, so the selector is hidden for those.
func (s *portScanner) updateProtocol(sel *radio.DetectedPort) {
	if sel == nil || sel.IsRadio() {
		s.protoRow.Hide()
		return
	}
	for label, val := range radioProtocols {
		if val == s.a.cfg.Radio.Protocol && s.protoSelect.Selected != label {
			s.protoSelect.SetSelected(label)
		}
	}
	if s.locked {
		s.protoSelect.Disable()
	} else {
		s.protoSelect.Enable()
	}
	s.protoRow.Show()
}

// dvGatewayHint tells the user how to put an Icom radio into DV Gateway
// Terminal mode on USB, with menu paths where known. Menu paths come from
// Icom's documentation (ID-52: "About the DV Gateway function", July 2024).
func dvGatewayHint(model string) string {
	switch model {
	case "Icom IC-705":
		return "Set MENU › 2 › DV GW › Gateway Select to External Gateway (USB (B)), then select Terminal Mode."
	case "Icom ID-52":
		return "Set MENU › SET › Function › USB Connect to Serialport, then select MENU › DV Gateway › <<Terminal Mode>>."
	}
	return "Put it in DV Gateway Terminal mode on USB."
}

// buildPTTPanel returns the serial port selector. The selection (and the
// protocol of a recognised radio) is written back to a.cfg.Radio immediately
// so that the reflector Connect button can open the radio with current values.
func buildPTTPanel(a *App) fyne.CanvasObject {
	if a.cfg.Radio.Protocol != radio.ProtocolMMDVM {
		a.cfg.Radio.Protocol = radio.ProtocolDVGateway
	}

	hint := widget.NewLabel("")
	hint.Wrapping = fyne.TextWrapWord
	hint.Importance = widget.LowImportance
	hint.Hide()

	s := &portScanner{
		a:         a,
		hint:      hint,
		verified:  map[string]string{},
		probed:    map[string]time.Time{},
		busySince: map[string]time.Time{},
		denied:    map[string]bool{},
	}
	s.noteProtocol()
	a.onRadioOpened = s.radioOpened
	a.onRadioClosed = s.radioClosed
	a.onRadioResponding = s.radioResponding

	s.protoSelect = widget.NewSelect(radioProtocolLabels, func(label string) {
		if val, ok := radioProtocols[label]; ok {
			a.cfg.Radio.Protocol = val
			s.noteProtocol()
		}
	})
	s.protoRow = container.NewGridWithColumns(2, widget.NewLabel("Protocol"),
		container.NewThemeOverride(s.protoSelect, readableDisabledTheme{}))
	s.protoRow.Hide()

	// Start with a placeholder; enumerate ports in the background so
	// the window appears immediately (serial enumeration is slow on Windows).
	s.portSelect = widget.NewSelect([]string{"scanning…"}, s.onPortChanged)

	refreshBtn := widget.NewButtonWithIcon("", theme.ViewRefreshIcon(), func() {
		s.userPicked = ""
		go s.scan(true)
	})

	// Initial scan, then keep watching so a radio plugged in later shows up.
	go func() {
		s.scan(false)
		for range time.Tick(scanInterval) {
			s.scan(false)
		}
	}()

	// Lock the selection while the radio is in use: swapping radios mid-session
	// would cut off a transmission, leave the new radio without the current
	// stream's header, and stall audio during its handshake.
	a.radioInUse.AddListener(binding.NewDataListener(func() {
		locked, _ := a.radioInUse.Get()
		s.locked = locked
		s.silent = "" // a new session (or none) starts with no verdict
		if locked {
			s.portSelect.Disable()
			refreshBtn.Disable()
		} else {
			s.portSelect.Enable()
			refreshBtn.Enable()
		}
		s.updateHint()
	}))

	// The port and hint stay readable while locked so the user can still see
	// which radio is in use; the refresh button keeps the normal dimmed look.
	portRow := container.NewBorder(nil, nil, nil, refreshBtn,
		container.NewThemeOverride(s.portSelect, readableDisabledTheme{}))

	helpLink := widget.NewHyperlink("Need help? Check the docs!",
		parseURL("https://github.com/S7R4nG3/refconnect/wiki/Connecting-Radios"))

	aprsCheck := widget.NewCheckWithData("Enable APRS", a.aprsEnabled)

	return container.NewVBox(
		widget.NewLabel("Radio"),
		portRow,
		s.protoRow,
		container.NewThemeOverride(hint, readableDisabledTheme{}),
		container.NewBorder(nil, nil, aprsCheck, helpLink),
	)
}
