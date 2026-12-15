package dplus

import (
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/S7R4nG3/refconnect/internal/dstar"
	"github.com/S7R4nG3/refconnect/internal/linkstats"
	"github.com/S7R4nG3/refconnect/internal/protocol"
)

// dplusLogRXPackets controls verbose hex-dump logging of non-keepalive inbound
// packets. Disable for production to reduce log noise.
const dplusLogRXPackets = false

const (
	keepaliveInterval = 5 * time.Second
	connectTimeout    = 10 * time.Second
	// linkTimeout: no packets from the far end for this long means the link
	// is gone (gateways and reflectors send keepalives every few seconds).
	linkTimeout = 30 * time.Second
	udpReadBuf  = 4096
	// rxStreamExpiry: an inbound stream not heard from for this long is
	// forgotten, so a later header with its ID is forwarded again.
	rxStreamExpiry = 5 * time.Second
)

// Client implements protocol.Reflector for DPlus (REF reflectors) over UDP port 20001.
type Client struct {
	mu         sync.Mutex
	conn       *net.UDPConn
	remoteAddr *net.UDPAddr
	cfg        protocol.Config
	state      atomic.Int32

	hdrCh   chan dstar.DVHeader
	frmCh   chan dstar.DVFrame
	eventCh chan protocol.Event

	stopCh           chan struct{}
	wg               sync.WaitGroup    // tracks rxLoop + keepaliveLoop
	stats            linkstats.Monitor // health of the far end's traffic, for LinkStats
	streamID         [2]byte
	rxKeepaliveCount int
	// rxStreams holds the inbound streams whose header has been forwarded,
	// with when each was last heard, for header dedup. A REF reflector
	// sends a dongle link every module's traffic, so streams interleave.
	rxStreams map[[2]byte]time.Time
	lastRX    time.Time
	linkLost  bool
	readOnly  bool // login answered OKRO
}

// New returns a new DPlus client.
// ErrModuleBusy is returned by Connect when the reflector answers the login
// with BUSY: the module still holds a link for this callsign (an earlier
// session that never unlinked) or is otherwise in use. Reflectors drop a
// client that stops sending keepalives, so a later retry can succeed.
var ErrModuleBusy = errors.New("dplus: module busy")

func New() *Client {
	return &Client{
		hdrCh:   make(chan dstar.DVHeader, 16),
		frmCh:   make(chan dstar.DVFrame, 64),
		eventCh: make(chan protocol.Event, 16),
	}
}

func (c *Client) State() protocol.LinkState {
	return protocol.LinkState(c.state.Load())
}

func (c *Client) setState(s protocol.LinkState, msg string) {
	c.state.Store(int32(s))
	select {
	case c.eventCh <- protocol.Event{State: s, Message: msg}:
	default:
	}
}

func (c *Client) Connect(cfg protocol.Config) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.State() == protocol.StateConnected || c.State() == protocol.StateConnecting {
		return fmt.Errorf("dplus: already connected or connecting")
	}

	addr, err := net.ResolveUDPAddr("udp", fmt.Sprintf("%s:%d", cfg.Host, cfg.Port))
	if err != nil {
		return fmt.Errorf("dplus: resolve: %w", err)
	}
	// Use an unconnected socket so responses from any source address are received.
	// REF reflectors expect packets to originate from port 20001; try binding
	// locally first, fall back to ephemeral if 20001 is already in use.
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{Port: DefaultPort})
	if err != nil {
		log.Printf("dplus: could not bind local port %d (%v), using ephemeral port", DefaultPort, err)
		conn, err = net.ListenUDP("udp4", &net.UDPAddr{})
		if err != nil {
			return fmt.Errorf("dplus: listen: %w", err)
		}
	}

	c.conn = conn
	c.remoteAddr = addr
	c.cfg = cfg
	c.stopCh = make(chan struct{})
	c.streamID = nextStreamID()
	c.rxStreams = nil
	c.setState(protocol.StateConnecting, fmt.Sprintf("Connecting to %s:%d module %c", cfg.Host, cfg.Port, cfg.Module))

	fail := func(msg string, err error) error {
		conn.Close()
		c.conn = nil
		c.setState(protocol.StateError, msg)
		return err
	}

	buf := make([]byte, udpReadBuf)

	// readControl reads UDP packets, skipping 3-byte keepalives and DSVT
	// voice/header traffic, until it receives a packet of at least minLen
	// bytes or the deadline expires. A repeater gateway that still has us
	// linked from an earlier session (or treats CT_LINK1 as enough) streams
	// its traffic straight away, ahead of the login ACK.
	readControl := func(minLen int, desc string) (int, error) {
		deadline := time.Now().Add(connectTimeout)
		skipped := 0
		for {
			conn.SetReadDeadline(deadline) //nolint:errcheck
			n, from, err := conn.ReadFromUDP(buf)
			conn.SetReadDeadline(time.Time{}) //nolint:errcheck
			if err != nil {
				if skipped > 0 {
					return 0, fmt.Errorf("dplus: %s (skipped %d DSVT packets): %w", desc, skipped, err)
				}
				return 0, fmt.Errorf("dplus: %s: %w", desc, err)
			}
			if n == 3 && buf[0] == 0x03 && buf[1] == 0x60 {
				log.Printf("dplus: skipping keepalive while waiting for %s", desc)
				continue
			}
			if isDSVT(buf[:n]) {
				if skipped == 0 {
					log.Printf("dplus: skipping DSVT traffic (%d bytes) while waiting for %s", n, desc)
				}
				skipped++
				continue
			}
			log.Printf("dplus: %s: %d bytes from %s:\n%s", desc, n, from, hex.Dump(buf[:n]))
			if n < minLen {
				log.Printf("dplus: %s too short (%d bytes), skipping", desc, n)
				continue
			}
			return n, nil
		}
	}

	// Step 1: send CT_LINK1 and wait for server echo.
	ensureAuthenticated(cfg.MyCall)
	link1 := buildLink1Packet(true)
	log.Printf("dplus: sending CT_LINK1 to %s:%d:\n%s", cfg.Host, cfg.Port, hex.Dump(link1))
	if _, err := conn.WriteToUDP(link1, addr); err != nil {
		return fail("CT_LINK1 send: "+err.Error(), err)
	}
	if _, err := readControl(5, "CT_LINK1 echo"); err != nil {
		return fail("CT_LINK1 echo timeout: "+err.Error(), err)
	}

	// Step 2: send CT_LINK2 login packet and wait for OKRW/OKRO or BUSY ACK.
	// Send the bare callsign: G2 gateways answer "KR4GCQ D" with OKRO
	// (read-only) but "KR4GCQ" with OKRW.
	loginPkt := buildLoginPacket(baseCallsign(cfg.MyCall))
	log.Printf("dplus: sending CT_LINK2 login to %s:%d:\n%s", cfg.Host, cfg.Port, hex.Dump(loginPkt))
	if _, err := conn.WriteToUDP(loginPkt, addr); err != nil {
		return fail("CT_LINK2 send: "+err.Error(), err)
	}
	n, err := readControl(8, "login ack")
	if err != nil {
		return fail("login ack timeout: "+err.Error(), err)
	}

	// ACK is 8 bytes: 08 C0 04 00 + 4-byte status.
	// "OKRW" = accepted read/write; "OKRO" = accepted read-only (sent by some
	// repeater gateways); "BUSY" = module in use.
	if buf[4] == 'B' && buf[5] == 'U' && buf[6] == 'S' && buf[7] == 'Y' {
		return fail("module busy — reflector already linked; wait a moment and retry", ErrModuleBusy)
	}
	status := ""
	if n >= 8 {
		status = string(buf[4:8])
	}
	if status != "OKRW" && status != "OKRO" {
		show := n
		if show > 8 {
			show = 8
		}
		return fail(fmt.Sprintf("login rejected (expected OKRW or OKRO, got %q)", buf[:show]),
			fmt.Errorf("dplus: login rejected"))
	}

	msg := fmt.Sprintf("Linked to %s module %c", cfg.Host, cfg.Module)
	// c.mu is held for all of Connect.
	c.readOnly = status == "OKRO"
	c.lastRX = time.Now()
	c.linkLost = false
	if status == "OKRO" {
		log.Printf("dplus: %s granted read-only access (OKRO); transmissions may not be relayed", cfg.Host)
		msg += " (read-only: gateway may not relay your transmissions)"
	}
	log.Printf("dplus: connected from local %s to %s", conn.LocalAddr(), addr)
	c.setState(protocol.StateConnected, msg)
	c.wg.Add(2)
	c.stats.Reset(time.Now())
	go c.rxLoop()
	go c.keepaliveLoop()
	return nil
}

func (c *Client) Disconnect() error {
	c.mu.Lock()
	if c.conn == nil {
		c.mu.Unlock()
		return nil
	}
	disc := buildDisconnectPacket()
	c.conn.WriteToUDP(disc, c.remoteAddr) //nolint:errcheck
	c.conn.WriteToUDP(disc, c.remoteAddr) //nolint:errcheck
	close(c.stopCh)
	err := c.conn.Close()
	c.conn = nil
	c.setState(protocol.StateDisconnected, "Disconnected")
	// The loops take c.mu, so unlock before waiting for them to exit.
	c.mu.Unlock()
	c.wg.Wait()
	close(c.hdrCh)
	close(c.frmCh)
	close(c.eventCh)
	return err
}

func (c *Client) SendHeader(hdr dstar.DVHeader) error {
	c.mu.Lock()
	// Generate a new stream ID for each transmission so the reflector
	// treats it as a distinct voice stream.
	c.streamID = nextStreamID()
	conn, addr, sid, ro := c.conn, c.remoteAddr, c.streamID, c.readOnly
	c.mu.Unlock()
	if conn == nil {
		return fmt.Errorf("dplus: not connected")
	}
	if ro {
		log.Printf("dplus: transmitting on a read-only (OKRO) link; the gateway may drop it")
	}
	log.Printf("dplus: SendHeader streamID=%02X RPT1=%q RPT2=%q MYCALL=%q URCALL=%q",
		sid, hdr.RPT1, hdr.RPT2, hdr.MyCall, hdr.YourCall)
	pkt, err := encodeHeader(sid, hdr)
	if err != nil {
		return err
	}
	log.Printf("dplus: TX header packet (%d bytes):\n%s", len(pkt), hex.Dump(pkt))
	// Send the header twice for UDP reliability, matching what reflectors do
	// on the RX path. Some reflector implementations require at least two
	// header copies before they start forwarding voice frames.
	for i := 0; i < 2; i++ {
		if _, err = conn.WriteToUDP(pkt, addr); err != nil {
			return err
		}
	}
	return nil
}

func (c *Client) SendFrame(f dstar.DVFrame) error {
	c.mu.Lock()
	conn, addr, sid := c.conn, c.remoteAddr, c.streamID
	c.mu.Unlock()
	if conn == nil {
		return fmt.Errorf("dplus: not connected")
	}
	pkt := encodeVoice(sid, f)
	n, err := conn.WriteToUDP(pkt, addr)
	if err != nil {
		log.Printf("dplus: TX voice write error: %v", err)
		return err
	}
	if n != len(pkt) {
		log.Printf("dplus: TX voice short write: %d/%d bytes", n, len(pkt))
	}
	return nil
}

func (c *Client) RxHeaders() <-chan dstar.DVHeader { return c.hdrCh }
func (c *Client) RxFrames() <-chan dstar.DVFrame   { return c.frmCh }
func (c *Client) Events() <-chan protocol.Event    { return c.eventCh }

// LinkStats reports the health of the link from the packets received.
func (c *Client) LinkStats() linkstats.Snapshot { return c.stats.Snapshot(time.Now()) }

var _ linkstats.Reporter = (*Client)(nil)

// rxLoop reads inbound DPlus UDP packets.
func (c *Client) rxLoop() {
	defer c.wg.Done()
	c.mu.Lock()
	conn := c.conn
	c.mu.Unlock()
	if conn == nil {
		return
	}
	buf := make([]byte, udpReadBuf)
	for {
		n, _, err := conn.ReadFromUDP(buf)
		if err != nil {
			select {
			case <-c.stopCh:
			default:
				c.setState(protocol.StateError, "rx error: "+err.Error())
			}
			return
		}
		if n < 2 {
			continue
		}
		c.mu.Lock()
		c.lastRX = time.Now()
		recovered := c.linkLost
		c.linkLost = false
		c.mu.Unlock()
		if recovered {
			c.setState(protocol.StateConnected, "Link traffic resumed")
		}
		// CT_UNLINK from the far end: 05 00 18 00 00.
		if n == 5 && buf[0] == 0x05 && buf[2] == 0x18 && buf[4] == 0x00 {
			log.Printf("dplus: far end sent unlink")
			c.mu.Lock()
			c.linkLost = true
			ro := c.readOnly
			c.mu.Unlock()
			msg := "Link closed by the far end"
			if ro {
				msg += " (read-only link)"
			}
			c.setState(protocol.StateError, msg)
			continue
		}
		// Count and occasionally log keepalives; log everything else.
		if n == 3 && buf[0] == 0x03 && buf[1] == 0x60 {
			c.stats.Control(time.Now())
			c.mu.Lock()
			c.rxKeepaliveCount++
			cnt := c.rxKeepaliveCount
			c.mu.Unlock()
			if cnt == 1 || cnt%20 == 0 {
				log.Printf("dplus: RX keepalive #%d", cnt)
			}
			continue
		}
		if dplusLogRXPackets {
			show := min(n, 64)
			log.Printf("dplus: RX packet (%d bytes, byte[0]=0x%02X byte[1]=0x%02X):\n%s",
				n, buf[0], buf[1], hex.Dump(buf[:show]))
		}

		// Parse DSVT data packets (byte[1] = 0x80).
		hdr, frm, err := parsePacket(buf[:n])
		var crcErr *dstar.CRCError
		if err != nil && !errors.As(err, &crcErr) {
			log.Printf("dplus: parse error: %v", err)
			c.stats.Control(time.Now())
			continue
		}
		switch {
		case frm != nil: // recorded below, once its stream ID is set
		case hdr != nil:
			c.stats.Header(time.Now())
		default:
			c.stats.Control(time.Now())
		}

		if hdr != nil {
			// Extract stream ID (bytes 14-15) for deduplication.
			// The reflector re-sends headers periodically (~every 420ms)
			// throughout a transmission. Only forward the FIRST header per
			// stream to avoid resetting the radio's voice decoder.
			var sid [2]byte
			if n >= 16 {
				copy(sid[:], buf[14:16])
			}
			now := time.Now()
			c.mu.Lock()
			if c.rxStreams == nil {
				c.rxStreams = make(map[[2]byte]time.Time)
			}
			for id, seen := range c.rxStreams {
				if now.Sub(seen) > rxStreamExpiry {
					delete(c.rxStreams, id)
				}
			}
			_, dup := c.rxStreams[sid]
			c.rxStreams[sid] = now
			if !dup {
				log.Printf("dplus: new RX stream %02X — forwarding header", sid)
				if crcErr != nil {
					// Logged once per stream; the reflector repeats the header.
					log.Printf("dplus: stream %02X header CRC is wrong (got %04X, want %04X) — accepting it anyway",
						sid, crcErr.Got, crcErr.Want)
				}
			}
			c.mu.Unlock()
			if dup {
				continue // suppress duplicate header
			}
			hdr.StreamID = binary.BigEndian.Uint16(sid[:])
			select {
			case c.hdrCh <- *hdr:
			default:
				log.Printf("dplus: dropped inbound header: channel full")
			}
		}
		if frm != nil {
			if n >= 16 {
				var sid [2]byte
				copy(sid[:], buf[14:16])
				frm.StreamID = binary.BigEndian.Uint16(sid[:])
				c.mu.Lock()
				if frm.End {
					delete(c.rxStreams, sid)
				} else if _, ok := c.rxStreams[sid]; ok {
					c.rxStreams[sid] = time.Now()
				}
				c.mu.Unlock()
			}
			c.stats.Frame(time.Now(), *frm)
			select {
			case c.frmCh <- *frm:
			default:
			}
		}
	}
}

func (c *Client) keepaliveLoop() {
	defer c.wg.Done()
	ticker := time.NewTicker(keepaliveInterval)
	defer ticker.Stop()
	for {
		select {
		case <-c.stopCh:
			return
		case <-ticker.C:
			c.mu.Lock()
			conn := c.conn
			c.mu.Unlock()
			if conn == nil {
				return
			}
			conn.WriteToUDP(buildKeepalive(), c.remoteAddr) //nolint:errcheck
			c.checkLinkTimeout(time.Now())
		}
	}
}

// checkLinkTimeout reports the link as lost once nothing has arrived for linkTimeout.
func (c *Client) checkLinkTimeout(now time.Time) {
	c.mu.Lock()
	if c.linkLost || now.Sub(c.lastRX) < linkTimeout {
		c.mu.Unlock()
		return
	}
	c.linkLost = true
	ro := c.readOnly
	host := c.cfg.Host
	c.mu.Unlock()
	msg := fmt.Sprintf("Link lost: no traffic from %s for %s", host, linkTimeout)
	if ro {
		msg += " (read-only link; the gateway likely dropped you for transmitting)"
	}
	log.Printf("dplus: %s", msg)
	c.setState(protocol.StateError, msg)
}
