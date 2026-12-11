package dstar

import "strings"

// TextDecoder assembles the 20-character text message ("User Message") a
// station sends in its slow data: four blocks of type 0x40-0x43, 5
// characters each (see TextMessageBlocks). Like DPRSDecoder it pairs frames
// into 6-byte blocks from the sync frame rather than trusting a seq, so it
// works for MMDVM radios too. Blocks are kept until all four have arrived,
// so a message repeated over several superframes still completes when a
// frame is lost. It is not safe for concurrent use.
type TextDecoder struct {
	half     [3]byte
	haveHalf bool
	text     [20]byte
	have     uint8 // bit n set: block n received
}

// Feed processes one frame's scrambled slow data. When it completes a
// message it returns the message, trimmed of padding with unprintable
// characters dropped, and true; it then starts collecting afresh, so a
// later, different message is decoded too.
func (d *TextDecoder) Feed(scrambled [3]byte) (string, bool) {
	if scrambled == SyncSlowData {
		d.haveHalf = false
		return "", false
	}
	u := ScrambleSlowData(scrambled, 1) // fixed key on every non-sync frame
	if !d.haveHalf {
		d.half, d.haveHalf = u, true
		return "", false
	}
	d.haveHalf = false
	seg := [6]byte{d.half[0], d.half[1], d.half[2], u[0], u[1], u[2]}
	if seg[0]&0xF0 != BlockTypeMessage {
		return "", false
	}
	n := seg[0] & 0x0F
	if n > 3 {
		return "", false
	}
	copy(d.text[n*5:], seg[1:])
	d.have |= 1 << n
	if d.have != 0x0F {
		return "", false
	}
	d.have = 0
	return cleanText(d.text[:]), true
}

// cleanText keeps printable ASCII (others become spaces) and trims spaces.
func cleanText(b []byte) string {
	out := make([]byte, len(b))
	for i, c := range b {
		if c >= 0x20 && c < 0x7f {
			out[i] = c
		} else {
			out[i] = ' '
		}
	}
	return strings.TrimSpace(string(out))
}
