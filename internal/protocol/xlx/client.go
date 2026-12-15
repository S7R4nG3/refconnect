package xlx

import (
	"encoding/binary"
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

const (
	keepaliveInterval = 5 * time.Second
	connectTimeout    = 10 * time.Second
	udpReadBuf        = 4096
)

// Client implements protocol.Reflector for XLX reflectors using xlxd-compatible
// DSVT voice framing.
type Client struct {
	mu    sync.Mutex
	conn  *net.UDPConn
	cfg   protocol.Config
	state atomic.Int32

	hdrCh   chan dstar.DVHeader
	frmCh   chan dstar.DVFrame
	eventCh chan protocol.Event

	stopCh         chan struct{}
	wg             sync.WaitGroup    // tracks rxLoop + keepaliveLoop
	stats          linkstats.Monitor // health of the far end's traffic, for LinkStats
	streamID       uint16
	rxStreamID     uint16 // current inbound stream ID for dedup
	rxStreamActive bool
}

// New returns a new XLX client.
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
		return fmt.Errorf("xlx: already connected or connecting")
	}

	addr, err := net.ResolveUDPAddr("udp", fmt.Sprintf("%s:%d", cfg.Host, cfg.Port))
	if err != nil {
		return fmt.Errorf("xlx: resolve: %w", err)
	}
	conn, err := net.DialUDP("udp", nil, addr)
	if err != nil {
		return fmt.Errorf("xlx: dial: %w", err)
	}

	c.conn = conn
	c.cfg = cfg
	c.stopCh = make(chan struct{})
	c.streamID = nextStreamID()
	c.setState(protocol.StateConnecting, fmt.Sprintf("Connecting to XLX %s:%d module %c", cfg.Host, cfg.Port, cfg.Module))

	fail := func(msg string, err error) error {
		conn.Close()
		c.conn = nil
		c.setState(protocol.StateError, msg)
		return err
	}

	// Send 39-byte 'L' connect packet.
	pkt := buildConnectPacket(cfg.MyCall, cfg.Module)
	log.Printf("xlx: sending connect to %s:%d module %c", cfg.Host, cfg.Port, cfg.Module)
	if _, err := conn.Write(pkt); err != nil {
		return fail("connect send: "+err.Error(), err)
	}

	// Wait for 39-byte 'A' ACK or 10-byte 'N' NACK.
	conn.SetReadDeadline(time.Now().Add(connectTimeout)) //nolint:errcheck
	buf := make([]byte, udpReadBuf)
	n, err := conn.Read(buf)
	conn.SetReadDeadline(time.Time{}) //nolint:errcheck
	if err != nil {
		return fail("connect timeout: "+err.Error(), fmt.Errorf("xlx: connect ack: %w", err))
	}

	if n >= 10 && buf[0] == 'N' && buf[9] == 0 {
		return fail("connect rejected (NACK) by reflector", fmt.Errorf("xlx: connect NACK"))
	}
	if n < 39 || buf[0] != 'A' || buf[38] != 0 {
		return fail(fmt.Sprintf("unexpected connect response (n=%d, buf[0]=%02X)", n, buf[0]), fmt.Errorf("xlx: connect rejected"))
	}

	c.setState(protocol.StateConnected, fmt.Sprintf("Linked to XLX %s module %c", cfg.Host, cfg.Module))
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
	c.conn.Write(buildDisconnectPacket(c.cfg.MyCall)) //nolint:errcheck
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
	c.streamID = nextStreamID()
	conn := c.conn
	sid := c.streamID
	c.mu.Unlock()
	if conn == nil {
		return fmt.Errorf("xlx: not connected")
	}
	log.Printf("xlx: SendHeader streamID=%04X RPT1=%q RPT2=%q MYCALL=%q",
		sid, hdr.RPT1, hdr.RPT2, hdr.MyCall)
	pkt, err := encodeHeader(sid, hdr)
	if err != nil {
		return err
	}
	// Send header twice for UDP reliability.
	for i := 0; i < 2; i++ {
		if _, err = conn.Write(pkt); err != nil {
			return err
		}
	}
	return nil
}

func (c *Client) SendFrame(f dstar.DVFrame) error {
	c.mu.Lock()
	conn := c.conn
	sid := c.streamID
	c.mu.Unlock()
	if conn == nil {
		return fmt.Errorf("xlx: not connected")
	}
	pkt := encodeVoice(sid, f)
	_, err := conn.Write(pkt)
	return err
}

func (c *Client) RxHeaders() <-chan dstar.DVHeader { return c.hdrCh }
func (c *Client) RxFrames() <-chan dstar.DVFrame   { return c.frmCh }
func (c *Client) Events() <-chan protocol.Event    { return c.eventCh }

// LinkStats reports the health of the link from the packets received.
func (c *Client) LinkStats() linkstats.Snapshot { return c.stats.Snapshot(time.Now()) }

var _ linkstats.Reporter = (*Client)(nil)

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
		n, err := conn.Read(buf)
		if err != nil {
			select {
			case <-c.stopCh:
			default:
				c.setState(protocol.StateError, "rx error: "+err.Error())
			}
			return
		}

		hdr, frm, err := parsePacket(buf[:n])
		var crcErr *dstar.CRCError
		if err != nil && !errors.As(err, &crcErr) {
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
			// XLX servers re-transmit headers throughout a transmission.
			// Only forward the FIRST header per stream to avoid resetting
			// the radio's voice decoder.
			var sid uint16
			if n >= 14 {
				sid = binary.LittleEndian.Uint16(buf[12:14])
			}
			c.mu.Lock()
			dup := c.rxStreamActive && sid == c.rxStreamID
			if !dup {
				c.rxStreamID = sid
				c.rxStreamActive = true
				log.Printf("xlx: new RX stream %04X — forwarding header", sid)
				if crcErr != nil {
					// Logged once per stream; the reflector repeats the header.
					log.Printf("xlx: stream %04X header CRC is wrong (got %04X, want %04X) — accepting it anyway",
						sid, crcErr.Got, crcErr.Want)
				}
			}
			c.mu.Unlock()
			if dup {
				continue
			}
			hdr.StreamID = sid
			select {
			case c.hdrCh <- *hdr:
			default:
				log.Printf("xlx: dropped inbound header: channel full")
			}
		}
		if frm != nil {
			if n >= 14 {
				frm.StreamID = binary.LittleEndian.Uint16(buf[12:14])
			}
			if frm.End {
				c.mu.Lock()
				c.rxStreamActive = false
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
			callsign := c.cfg.MyCall
			c.mu.Unlock()
			if conn == nil {
				return
			}
			conn.Write(buildKeepalive(callsign)) //nolint:errcheck
		}
	}
}
