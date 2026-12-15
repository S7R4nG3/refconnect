package aprs

import (
	"math"
	"strings"
	"testing"
)

func TestFormatLatLon(t *testing.T) {
	if got, want := formatLat(33.6667), "3340.00N"; got != want {
		t.Errorf("formatLat(33.6667) = %q, want %q", got, want)
	}
	if got, want := formatLat(-33.6667), "3340.00S"; got != want {
		t.Errorf("formatLat(-33.6667) = %q, want %q", got, want)
	}
	if got, want := formatLon(-84.4167), "08425.00W"; got != want {
		t.Errorf("formatLon(-84.4167) = %q, want %q", got, want)
	}
	if got, want := formatLon(5.25), "00515.00E"; got != want {
		t.Errorf("formatLon(5.25) = %q, want %q", got, want)
	}
}

func TestBuildPositionPacket(t *testing.T) {
	got := BuildPositionPacket("KR4GCQ", Position{Lat: 33.6667, Lon: -84.4167}, '/', '>', "RefConnect")
	want := "KR4GCQ-1>APDPRS,DSTAR*:!3340.00N/08425.00W>RefConnect"
	if got != want {
		t.Errorf("BuildPositionPacket() = %q, want %q", got, want)
	}
}

func TestDPRSRoundTrip(t *testing.T) {
	payload := "KR4GCQ-1>APDPRS,DSTAR*:!3340.00N/08425.00W>RefConnect"
	wrapped := WrapDPRS(payload)
	if !strings.HasPrefix(wrapped, "$$CRC") || !strings.HasSuffix(wrapped, "\r") {
		t.Fatalf("WrapDPRS: wrong framing: %q", wrapped)
	}
	got, ok := ValidateDPRS(wrapped)
	if !ok {
		t.Fatalf("ValidateDPRS rejected valid sentence: %q", wrapped)
	}
	if got != payload {
		t.Errorf("ValidateDPRS payload = %q, want %q", got, payload)
	}
}

// TestValidateDPRSRealRadioSentence pins the D-PRS CRC to a real IC-705
// sentence captured on-air (2026-07-12). The radio's CRC (0xD247) is computed
// over the payload including the trailing "\r"; validating without the CR
// (0x251E) is the bug this guards against.
func TestValidateDPRSRealRadioSentence(t *testing.T) {
	sentence := "$$CRCD247,KR4GCQ>API705,DSTAR*:!3513.91N/08051.27W[/\r"
	got, ok := ValidateDPRS(sentence)
	if !ok {
		t.Fatalf("ValidateDPRS rejected real IC-705 sentence: %q", sentence)
	}
	want := "KR4GCQ>API705,DSTAR*:!3513.91N/08051.27W[/"
	if got != want {
		t.Errorf("payload = %q, want %q", got, want)
	}
}

func TestValidateDPRSBadCRC(t *testing.T) {
	// Flip a byte in the body — CRC should no longer match.
	bad := "$$CRC0000,KR4GCQ-1>APDPRS,DSTAR*:!3340.00N/08425.00W>RefConnect\r"
	if _, ok := ValidateDPRS(bad); ok {
		t.Error("ValidateDPRS accepted a sentence with wrong CRC")
	}
}

func TestParseRMC(t *testing.T) {
	s := "$GPRMC,001423.000,A,3340.0000,N,08425.0000,W,000.0,000.0,010126,,A*72"
	pos, ok := ParsePosition(s)
	if !ok {
		t.Fatalf("ParsePosition rejected valid RMC: %q", s)
	}
	if math.Abs(pos.Lat-33.6667) > 0.001 {
		t.Errorf("RMC lat = %v, want ~33.6667", pos.Lat)
	}
	if math.Abs(pos.Lon-(-84.4167)) > 0.001 {
		t.Errorf("RMC lon = %v, want ~-84.4167", pos.Lon)
	}
}

func TestParseTNC2(t *testing.T) {
	s := "KR4GCQ-1>APDPRS,DSTAR*:!3340.00N/08425.00W>RefConnect"
	pos, ok := ParsePosition(s)
	if !ok {
		t.Fatalf("ParsePosition rejected valid TNC2: %q", s)
	}
	if math.Abs(pos.Lat-33.6667) > 0.001 {
		t.Errorf("TNC2 lat = %v, want ~33.6667", pos.Lat)
	}
	if math.Abs(pos.Lon-(-84.4167)) > 0.001 {
		t.Errorf("TNC2 lon = %v, want ~-84.4167", pos.Lon)
	}
}

// TestParseTNC2TimestampedTHD75 pins the real TH-D75 D-PRS payload captured
// on-air (2026-07-13). The Kenwood uses the timestamped '/' position format —
// a 7-char timestamp ("131335z") precedes the coordinates — which the parser
// must skip. The '/A=000774' altitude extension must not be mistaken for a
// position indicator.
func TestParseTNC2TimestampedTHD75(t *testing.T) {
	s := "KR4GCQ-7>APK005,DSTAR*:/131335z3513.92N/08051.27W[169/000/A=000774"
	pos, ok := ParsePosition(s)
	if !ok {
		t.Fatalf("ParsePosition rejected real TH-D75 timestamped payload: %q", s)
	}
	if math.Abs(pos.Lat-35.2320) > 0.001 {
		t.Errorf("lat = %v, want ~35.2320", pos.Lat)
	}
	if math.Abs(pos.Lon-(-80.8545)) > 0.001 {
		t.Errorf("lon = %v, want ~-80.8545", pos.Lon)
	}
}

// TestParseTNC2Messaging covers the '@' (timestamp + messaging) indicator.
func TestParseTNC2Messaging(t *testing.T) {
	s := "N0CALL>APRS,WIDE1-1:@092345z3340.00N/08425.00W>test"
	pos, ok := ParsePosition(s)
	if !ok {
		t.Fatalf("ParsePosition rejected '@' timestamped payload: %q", s)
	}
	if math.Abs(pos.Lat-33.6667) > 0.001 || math.Abs(pos.Lon-(-84.4167)) > 0.001 {
		t.Errorf("got %v,%v want ~33.6667,-84.4167", pos.Lat, pos.Lon)
	}
}

func TestAPRSPasscode(t *testing.T) {
	// Known APRS-IS passcode values (widely published test vectors).
	tests := []struct {
		call string
		want int16
	}{
		{"N0CALL", 13023},
		{"n0call", 13023},   // case-insensitive
		{"N0CALL-5", 13023}, // SSID stripped
	}
	for _, tt := range tests {
		got := aprsPasscode(tt.call)
		if got != tt.want {
			t.Errorf("aprsPasscode(%q) = %d, want %d", tt.call, got, tt.want)
		}
	}
}

func TestCache(t *testing.T) {
	var c Cache
	if _, _, ok := c.Get(); ok {
		t.Fatal("fresh cache should report ok=false")
	}
	p := Position{Lat: 10, Lon: 20}
	c.Set(p)
	got, _, ok := c.Get()
	if !ok || got != p {
		t.Errorf("after Set, Get = (%v,%v), want (%v,true)", got, ok, p)
	}
}
