package collector

import (
	"os"
	"path/filepath"
	"testing"
)

func TestTrafficHistoryWindowAndNTPReset(t *testing.T) {
	var h trafficHistory
	base := int64(1700000000000)

	for i := 0; i < 500; i++ {
		h.add(TrafficSample{
			Time: base + int64(i)*2000,
			Down: float64(i),
			Up:   1.5,
		})
	}
	got := h.snapshot()
	if len(got) != trafficSampleLimit {
		t.Fatalf("expected %d samples capped by limit, got %d", trafficSampleLimit, len(got))
	}
	if got[len(got)-1].Time-got[0].Time > trafficWindowMs {
		t.Fatalf("history span exceeded 15m window: %d ms", got[len(got)-1].Time-got[0].Time)
	}

	// Backward NTP step resets history cleanly.
	h.add(TrafficSample{Time: base + 1000, Down: 2, Up: 0.5})
	got = h.snapshot()
	if len(got) != 1 || got[0].Time != base+1000 {
		t.Fatalf("expected reset on backward clock jump, got %+v", got)
	}
}

func TestReadLANCounters(t *testing.T) {
	dir := t.TempDir()
	mk := func(name, rx, tx string) {
		p := filepath.Join(dir, name, "statistics")
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(p, "rx_bytes"), []byte(rx+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(p, "tx_bytes"), []byte(tx+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mk("lan1", "100", "200")
	mk("lan2", "50", "75")
	mk("lan1.85", "999", "999") // VLAN sub-interface must be skipped
	mk("pon", "888", "888")     // non-LAN must be skipped

	rx, tx, ok := readLANCounters(dir)
	if !ok || rx != 150 || tx != 275 {
		t.Fatalf("unexpected counters: rx=%d tx=%d ok=%v", rx, tx, ok)
	}
}
