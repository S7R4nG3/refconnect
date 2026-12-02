package ui

import (
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

func TestRunProbesParallel(t *testing.T) {
	names := []string{"A", "B", "C", "D"}
	timeouts := []time.Duration{time.Second, time.Second, time.Second, time.Second}
	var running, peak atomic.Int32
	probe := func(name string, _ time.Duration) (bool, error) {
		n := running.Add(1)
		for {
			p := peak.Load()
			if n <= p || peak.CompareAndSwap(p, n) {
				break
			}
		}
		time.Sleep(150 * time.Millisecond)
		running.Add(-1)
		switch name {
		case "B":
			return true, nil
		case "C":
			return false, errors.New("boom")
		}
		return false, nil
	}

	start := time.Now()
	res := runProbes(names, timeouts, 2, probe, func() bool { return false })
	took := time.Since(start)

	if peak.Load() != 2 {
		t.Errorf("peak concurrency = %d, want 2", peak.Load())
	}
	// Two waves of 150 ms, not four in a row.
	if took > 450*time.Millisecond {
		t.Errorf("4 probes with 2 in parallel took %s, want ~300ms", took)
	}
	if res[0].ok || !res[1].ok || res[2].err == nil || res[3].ok {
		t.Errorf("results out of order: %+v", res)
	}
	for i, r := range res {
		if r.elapsed < 150*time.Millisecond {
			t.Errorf("result %d elapsed = %s, want >= 150ms", i, r.elapsed)
		}
	}
}

func TestRunProbesSkip(t *testing.T) {
	var calls atomic.Int32
	probe := func(string, time.Duration) (bool, error) { calls.Add(1); return true, nil }
	res := runProbes([]string{"A", "B"}, []time.Duration{0, 0}, 4, probe, func() bool { return true })
	if calls.Load() != 0 || !res[0].skipped || !res[1].skipped {
		t.Errorf("probes ran while the radio was opening: calls=%d res=%+v", calls.Load(), res)
	}
}
