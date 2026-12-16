package mobile

import (
	"io"
	"sync"
)

// SerialPort is the radio's USB serial port, opened by the app (38400 8N1
// for DV Gateway Terminal) and implemented in Kotlin. Bytes the app reads
// from the port are handed to Engine.Feed.
type SerialPort interface {
	// Write sends data to the radio, returning once it is written.
	Write(data []byte) error
	// Close closes the port. It is called once, when the radio is closed.
	Close() error
}

// portStream adapts a SerialPort, plus the bytes fed from Kotlin, to the
// io.ReadWriteCloser that radio.SerialRadio runs over.
type portStream struct {
	port SerialPort
	pr   *io.PipeReader
	pw   *io.PipeWriter
	once sync.Once
}

func newPortStream(p SerialPort) *portStream {
	pr, pw := io.Pipe()
	return &portStream{port: p, pr: pr, pw: pw}
}

func (s *portStream) Read(b []byte) (int, error) { return s.pr.Read(b) }

func (s *portStream) Write(b []byte) (int, error) {
	if err := s.port.Write(b); err != nil {
		return 0, err
	}
	return len(b), nil
}

// Close closes both ends of the pipe and the port. Safe to call repeatedly.
func (s *portStream) Close() error {
	var err error
	s.once.Do(func() {
		s.pw.Close() //nolint:errcheck
		s.pr.Close() //nolint:errcheck
		err = s.port.Close()
	})
	return err
}

// feed passes bytes read from the port to the reader. It blocks until they
// are read, and fails once the stream is closed.
func (s *portStream) feed(b []byte) error {
	// gomobile's []byte argument is only valid during the call; the pipe
	// hands the reader this slice, so keep a copy.
	_, err := s.pw.Write(append([]byte(nil), b...))
	return err
}

// gone ends the stream with io.EOF, the radio's "port went away".
func (s *portStream) gone() { s.pw.CloseWithError(io.EOF) } //nolint:errcheck
