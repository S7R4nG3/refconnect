package debuglog

import "testing"

func TestSet(t *testing.T) {
	t.Cleanup(func() { Set(false) })
	if Enabled() {
		t.Fatal("on by default")
	}
	Set(true)
	if !Enabled() {
		t.Fatal("Set(true) left it off")
	}
	Set(false)
	if Enabled() {
		t.Fatal("Set(false) left it on")
	}
}
