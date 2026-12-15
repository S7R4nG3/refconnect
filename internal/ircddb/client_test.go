package ircddb

import (
	"strings"
	"testing"
)

func TestIsChannelChatter(t *testing.T) {
	for _, tc := range []struct {
		line string
		want bool
	}{
		{":s-grp2s2!s-grp2s2@1.2.3.4 PRIVMSG #dstar :ABC-1-2 D:x", true},
		{":w4abc-2!w4abc@1.2.3.4 JOIN :#dstar", true},
		{":w4abc-2!w4abc@1.2.3.4 QUIT :Ping timeout: 240 seconds", true},
		{"PING :keepalive", true},
		{":grp2s2.ircddb 001 n4vr-4 :Welcome", false},
		{":grp2s2.ircddb 433 * n4vr-4 :Nickname is already in use", false},
		{"ERROR :Closing link", false},
		{"", false},
	} {
		if got := isChannelChatter(strings.Fields(tc.line)); got != tc.want {
			t.Errorf("isChannelChatter(%q) = %v, want %v", tc.line, got, tc.want)
		}
	}
}

func TestMentions(t *testing.T) {
	for _, tc := range []struct {
		line, nick string
		want       bool
	}{
		{":s-grp2s2!s-grp2s2@1.2.3.4 PRIVMSG #dstar :N4VR___D REF001_C", "n4vr-4", true},
		{":n4vr-4!n4vr@1.2.3.4 QUIT :Ping timeout", "n4vr-4", true},
		{":w4abc-2!w4abc@1.2.3.4 JOIN :#dstar", "n4vr-4", false},
		{":w4abc-2!w4abc@1.2.3.4 JOIN :#dstar", "", false},
	} {
		if got := mentions(tc.line, tc.nick); got != tc.want {
			t.Errorf("mentions(%q, %q) = %v, want %v", tc.line, tc.nick, got, tc.want)
		}
	}
}
