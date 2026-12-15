package radio

import (
	"io"
	"sync"
	"sync/atomic"
	"time"
)

// streamConn gives a plain byte stream the read timeouts the MMDVM
// handshake relies on: a goroutine reads the stream, and Read waits for its
// data for at most the read timeout, returning (0, nil) when it expires,
// like go.bug.st/serial.
type streamConn struct {
	rw      io.ReadWriteCloser
	data    chan []byte   // chunks read from rw; closed when rw fails
	err     error         // rw's read error, set before data is closed
	done    chan struct{} // closed by Close
	pending []byte        // the rest of the last chunk; Read's goroutine only
	timeout atomic.Int64  // time.Duration; negative blocks
	once    sync.Once
}

func newStreamConn(rw io.ReadWriteCloser) *streamConn {
	c := &streamConn{rw: rw, data: make(chan []byte, 16), done: make(chan struct{})}
	c.timeout.Store(-1)
	go c.pump()
	return c
}

func (c *streamConn) pump() {
	defer close(c.data)
	for {
		buf := make([]byte, 512)
		n, err := c.rw.Read(buf)
		if n > 0 {
			select {
			case c.data <- buf[:n]:
			case <-c.done:
				return
			}
		}
		if err != nil {
			c.err = err
			return
		}
	}
}

// Read returns buffered stream data, waiting up to the read timeout for it.
// Only one goroutine may read at a time.
func (c *streamConn) Read(p []byte) (int, error) {
	if len(c.pending) == 0 {
		var expired <-chan time.Time
		if t := time.Duration(c.timeout.Load()); t >= 0 {
			timer := time.NewTimer(t)
			defer timer.Stop()
			expired = timer.C
		}
		select {
		case b, ok := <-c.data:
			if !ok {
				if c.err == nil {
					return 0, io.EOF
				}
				return 0, c.err
			}
			c.pending = b
		case <-c.done:
			return 0, io.ErrClosedPipe
		case <-expired:
			return 0, nil
		}
	}
	n := copy(p, c.pending)
	c.pending = c.pending[n:]
	return n, nil
}

func (c *streamConn) Write(p []byte) (int, error) {
	select {
	case <-c.done:
		return 0, io.ErrClosedPipe
	default:
	}
	return c.rw.Write(p)
}

// SetReadTimeout sets the timeout for later Reads; negative blocks.
func (c *streamConn) SetReadTimeout(t time.Duration) error {
	c.timeout.Store(int64(t))
	return nil
}

// Close closes the stream. Safe to call repeatedly.
func (c *streamConn) Close() error {
	var err error
	c.once.Do(func() {
		close(c.done)
		err = c.rw.Close()
	})
	return err
}
