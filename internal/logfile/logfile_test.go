package logfile

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPruneLogs(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	write := func(name, body string, age time.Duration) {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, now.Add(-age), now.Add(-age)); err != nil {
			t.Fatal(err)
		}
	}
	write("recent.log", "x", 9*24*time.Hour)
	write("old.log", "x", 11*24*time.Hour)
	write("empty.log", "", time.Hour)
	write("old-notes.txt", "x", 30*24*time.Hour) // not a log: kept

	Prune(dir, now)

	for name, want := range map[string]bool{
		"recent.log": true, "old.log": false, "empty.log": false, "old-notes.txt": true,
	} {
		_, err := os.Stat(filepath.Join(dir, name))
		if got := err == nil; got != want {
			t.Errorf("%s kept = %v, want %v", name, got, want)
		}
	}
}

func TestOpen(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "logs") // created by Open
	now := time.Date(2026, 12, 15, 18, 12, 5, 0, time.Local)
	f, err := Open(dir, now)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if got, want := filepath.Base(f.Name()), "2026-12-15_18-12-05.log"; got != want {
		t.Errorf("log file %q, want %q", got, want)
	}
}
