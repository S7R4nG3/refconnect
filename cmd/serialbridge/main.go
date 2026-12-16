// Command serialbridge shares a radio's DV data serial port over TCP so the
// Android app running in the emulator (which can't use the Mac's USB devices)
// can talk to a real radio. The debug APK lists it as "Serial bridge"; the
// emulator reaches the host's loopback at 10.0.2.2.
//
//	go run ./cmd/serialbridge            # auto-detects the IC-705's DV data port
//	go run ./cmd/serialbridge -port /dev/cu.usbmodem14203 -listen 127.0.0.1:5705
//
// It serves one client at a time and opens the serial port only while a
// client is connected (38400 8N1, DTR/RTS asserted, like the desktop app), so
// the desktop app can use the radio between sessions. The bytes pass through
// untouched: the app runs the DV Gateway Terminal protocol itself.
package main

import (
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"strings"
	"sync"

	"go.bug.st/serial"

	"github.com/S7R4nG3/refconnect/internal/radio"
)

func main() {
	port := flag.String("port", "", "serial port (default: the detected DV Gateway data port)")
	listen := flag.String("listen", "127.0.0.1:5705", "TCP address to listen on (0.0.0.0:5705 for a phone on the LAN)")
	baud := flag.Int("baud", 38400, "baud rate")
	dump := flag.Bool("v", false, "hex-dump traffic in both directions")
	flag.Parse()
	log.SetFlags(log.Ltime | log.Lmicroseconds)

	if *port == "" {
		p, err := detect()
		if err != nil {
			log.Fatal(err)
		}
		*port = p
	}

	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("bridging %s at %d baud on %s; waiting for the app…", *port, *baud, ln.Addr())

	var busy sync.Mutex
	for {
		c, err := ln.Accept()
		if err != nil {
			log.Fatal(err)
		}
		if !busy.TryLock() {
			log.Printf("%s: rejected, another client is connected", c.RemoteAddr())
			c.Close() //nolint:errcheck
			continue
		}
		go func() {
			defer busy.Unlock()
			serve(c, *port, *baud, *dump)
		}()
	}
}

// detect picks the DV Gateway data port of a recognised radio.
func detect() (string, error) {
	var names []string
	for _, p := range radio.DetectPorts() {
		names = append(names, p.Name)
		if p.Protocol == radio.ProtocolDVGateway && p.Role == radio.RoleDVData {
			log.Printf("found %s · %s on %s", p.Model, p.Role, p.Name)
			return p.Name, nil
		}
	}
	if len(names) == 0 {
		return "", errors.New("no serial ports found; is the radio plugged in?")
	}
	return "", fmt.Errorf("no DV data port recognised among %s; pass -port", strings.Join(names, ", "))
}

func serve(c net.Conn, name string, baud int, dump bool) {
	defer c.Close() //nolint:errcheck
	who := c.RemoteAddr().String()
	if tc, ok := c.(*net.TCPConn); ok {
		tc.SetNoDelay(true) //nolint:errcheck
	}

	sp, err := serial.Open(name, &serial.Mode{BaudRate: baud, DataBits: 8, StopBits: serial.OneStopBit, Parity: serial.NoParity})
	if err != nil {
		// Closing the connection tells the app the radio is unavailable.
		log.Printf("%s: can't open %s: %v", who, name, err)
		return
	}
	defer sp.Close() //nolint:errcheck
	log.Printf("%s: connected, %s open", who, name)

	done := make(chan string, 2)
	go func() { done <- pipe(sp, c, "app → radio", dump) }()
	go func() { done <- pipe(c, sp, "radio → app", dump) }()
	log.Printf("%s: %s", who, <-done)
	// Closing both ends stops the other copy; its error is our own doing.
	c.Close()  //nolint:errcheck
	sp.Close() //nolint:errcheck
	<-done
	log.Printf("%s: disconnected, %s closed", who, name)
}

// pipe copies src to dst until either fails and reports why it stopped.
func pipe(dst io.Writer, src io.Reader, dir string, dump bool) string {
	buf := make([]byte, 4096)
	var total int64
	for {
		n, err := src.Read(buf)
		if n > 0 {
			if dump {
				fmt.Fprintf(os.Stderr, "%s %d bytes\n%s", dir, n, hex.Dump(buf[:n]))
			}
			if _, werr := dst.Write(buf[:n]); werr != nil {
				return fmt.Sprintf("%s stopped after %d bytes: write: %v", dir, total, werr)
			}
			total += int64(n)
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return fmt.Sprintf("%s ended after %d bytes", dir, total)
			}
			return fmt.Sprintf("%s stopped after %d bytes: %v", dir, total, err)
		}
		if n == 0 {
			// go.bug.st/serial returns (0, nil) when the port is closed.
			return fmt.Sprintf("%s ended after %d bytes (port closed)", dir, total)
		}
	}
}
