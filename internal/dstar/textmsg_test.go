package dstar

import "testing"

func feedText(d *TextDecoder, frames [][3]byte) (string, bool) {
	var msg string
	var ok bool
	for _, f := range frames {
		if m, done := d.Feed(f); done {
			msg, ok = m, true
		}
	}
	return msg, ok
}

func TestTextDecoderRoundTrip(t *testing.T) {
	sf := EncodeTextMessage("Dave in Raleigh NC")
	var d TextDecoder
	msg, ok := feedText(&d, sf[:])
	if !ok || msg != "Dave in Raleigh NC" {
		t.Fatalf("decoded %q, %v", msg, ok)
	}
}

// Joining mid-superframe (e.g. a late entry or lost frames) still decodes
// once the next superframe repeats the message.
func TestTextDecoderStartsMidSuperframe(t *testing.T) {
	sf := EncodeTextMessage("ID-52 PLUS")
	var d TextDecoder
	if _, ok := feedText(&d, sf[5:]); ok {
		t.Fatal("decoded a message from half a superframe")
	}
	msg, ok := feedText(&d, sf[:])
	if !ok || msg != "ID-52 PLUS" {
		t.Fatalf("decoded %q, %v", msg, ok)
	}
}

// GPS and filler blocks are ignored, and unprintable bytes dropped.
func TestTextDecoderIgnoresOtherBlocks(t *testing.T) {
	var d TextDecoder
	frames := [][3]byte{SyncSlowData}
	for seq := uint8(1); seq <= MaxSeq; seq++ {
		frames = append(frames, ScrambleSlowData([3]byte{BlockTypeGPS | 5, '$', '$'}, seq))
	}
	if _, ok := feedText(&d, frames); ok {
		t.Fatal("GPS blocks decoded as a message")
	}
	blocks := TextMessageBlocks("Hi\x01there")
	frames = [][3]byte{SyncSlowData}
	for _, b := range blocks {
		frames = append(frames, ScrambleSlowData([3]byte{b[0], b[1], b[2]}, 1), ScrambleSlowData([3]byte{b[3], b[4], b[5]}, 1))
	}
	if msg, ok := feedText(&d, frames); !ok || msg != "Hi there" {
		t.Fatalf("decoded %q, %v; want %q", msg, ok, "Hi there")
	}
}

// Descrambled slow data an IC-705 sent (logged by the router's TX dump),
// carrying its User Message twice: frames 1-16 after a sync frame.
func TestTextDecoderRealIC705(t *testing.T) {
	plain := []byte{
		0x40, 0x44, 0x61, 0x76, 0x65, 0x20, 0x41, 0x2D, 0x20, 0x43, 0x4C, 0x54,
		0x42, 0x20, 0x4E, 0x43, 0x20, 0x20, 0x43, 0x20, 0x20, 0x20, 0x20, 0x20,
		0x40, 0x44, 0x61, 0x76, 0x65, 0x20, 0x41, 0x2D, 0x20, 0x43, 0x4C, 0x54,
		0x42, 0x20, 0x4E, 0x43, 0x20, 0x20, 0x43, 0x20, 0x20, 0x20, 0x20, 0x20,
	}
	frames := [][3]byte{SyncSlowData}
	for i := 0; i < len(plain); i += 3 {
		frames = append(frames, ScrambleSlowData([3]byte{plain[i], plain[i+1], plain[i+2]}, 1))
	}
	var d TextDecoder
	if msg, ok := feedText(&d, frames); !ok || msg != "Dave - CLT NC" {
		t.Fatalf("decoded %q, %v; want %q", msg, ok, "Dave - CLT NC")
	}
}
