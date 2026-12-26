package collector

import (
	"context"
	"testing"
	"time"
)

func u64Ptr(v uint64) *uint64 { return &v }

func TestOpticalHistoryBoundsAndResets(t *testing.T) {
	c := New(true, "test")
	c.history.add(OpticalSample{At: 1000, Corr: u64Ptr(10), Uncorr: u64Ptr(2), CRC: u64Ptr(3), EOP: u64Ptr(4)})
	c.history.add(OpticalSample{At: 1060, Corr: u64Ptr(12), Uncorr: u64Ptr(2), CRC: u64Ptr(3), EOP: u64Ptr(4)})
	pts := c.History()
	if len(pts) != 2 || pts[1].Reset {
		t.Fatalf("unexpected normal samples: %+v", pts)
	}
	// History() must return a copy.
	pts[0].At = 9999
	if c.History()[0].At != 1000 {
		t.Fatal("History returned mutable slice")
	}

	// Gap > 90s marks Reset.
	c.history.add(OpticalSample{At: 1200, Corr: u64Ptr(13), Uncorr: u64Ptr(2), CRC: u64Ptr(3), EOP: u64Ptr(4)})
	if pts = c.History(); !pts[len(pts)-1].Reset {
		t.Fatalf("expected gap reset: %+v", pts)
	}

	// Counter decrease marks Reset for each tracked counter.
	for _, tc := range []struct {
		name   string
		sample OpticalSample
	}{
		{"corr", OpticalSample{At: 1260, Corr: u64Ptr(1), Uncorr: u64Ptr(2), CRC: u64Ptr(3), EOP: u64Ptr(4)}},
		{"uncorr", OpticalSample{At: 1320, Corr: u64Ptr(2), Uncorr: u64Ptr(1), CRC: u64Ptr(3), EOP: u64Ptr(4)}},
		{"crc", OpticalSample{At: 1380, Corr: u64Ptr(3), Uncorr: u64Ptr(2), CRC: u64Ptr(1), EOP: u64Ptr(4)}},
		{"eop", OpticalSample{At: 1440, Corr: u64Ptr(4), Uncorr: u64Ptr(3), CRC: u64Ptr(2), EOP: u64Ptr(1)}},
	} {
		c.history.add(tc.sample)
		pts = c.History()
		if !pts[len(pts)-1].Reset {
			t.Fatalf("expected counter decrease reset for %s: %+v", tc.name, pts[len(pts)-1])
		}
	}

	// Backward NTP step drops future points.
	c.history.add(OpticalSample{At: 1400})
	pts = c.History()
	if len(pts) != 1 || pts[0].At != 1400 {
		t.Fatalf("backward clock step did not reset history: %+v", pts)
	}

	// Window older than 24h is pruned.
	c.history.add(OpticalSample{At: 1400 + 86401})
	pts = c.History()
	if len(pts) != 1 || pts[0].At != 1400+86401 {
		t.Fatalf("24h pruning failed: %+v", pts)
	}

	// Cap at sampleLimit (1441).
	var capped opticalHistory
	for i := range int64(sampleLimit + 10) {
		capped.add(OpticalSample{At: 100000 + i*30})
	}
	if len(capped.points) != sampleLimit {
		t.Fatalf("expected %d samples, got %d", sampleLimit, len(capped.points))
	}
	if capped.points[0].At != 100000+10*30 || capped.points[sampleLimit-1].At != 100000+(sampleLimit+9)*30 {
		t.Fatalf("unexpected capped range: %d..%d", capped.points[0].At, capped.points[sampleLimit-1].At)
	}
}

func TestParseSample(t *testing.T) {
	valid := parseSample(`{"optical":{"ddm_valid":true,"rx_power_dbm":-16.5,"tx_power_dbm":1.7,"temp_c":58.5},"driver":{"mode":"10gepon","epon":{"fec_corr_cwds":5,"fec_uncorr_blks":1,"rx_crc32_errs":2,"eop_err_cnt":0}}}`, 100)
	if valid.RX == nil || *valid.RX != -16.5 || valid.TX == nil || *valid.TX != 1.7 || valid.Temp == nil || *valid.Temp != 58.5 {
		t.Fatalf("valid optical missing: %+v", valid)
	}
	if valid.Corr == nil || *valid.Corr != 5 || valid.Uncorr == nil || *valid.Uncorr != 1 || valid.CRC == nil || *valid.CRC != 2 || valid.EOP == nil || *valid.EOP != 0 {
		t.Fatalf("valid epon counters missing: %+v", valid)
	}

	// ddm_valid=false omits optical measurements.
	invalidDDM := parseSample(`{"optical":{"ddm_valid":false,"rx_power_dbm":-16.5,"tx_power_dbm":1.7,"temp_c":58.5},"driver":{"mode":"epon","epon":{"fec_corr_cwds":0}}}`, 101)
	if invalidDDM.RX != nil || invalidDDM.TX != nil || invalidDDM.Temp != nil || invalidDDM.Corr == nil || *invalidDDM.Corr != 0 {
		t.Fatalf("invalid ddm mishandled: %+v", invalidDDM)
	}

	// Malformed EPON field must not discard valid optical readings.
	partial := parseSample(`{"optical":{"ddm_valid":true,"rx_power_dbm":-17.2,"tx_power_dbm":1.5,"temp_c":57.0},"driver":{"mode":"10gepon","epon":{"fec_corr_cwds":"bad","fec_uncorr_blks":-3,"rx_crc32_errs":4}}}`, 102)
	if partial.RX == nil || *partial.RX != -17.2 || partial.Corr != nil || partial.Uncorr != nil || partial.CRC == nil || *partial.CRC != 4 {
		t.Fatalf("partial parse mishandled: %+v", partial)
	}

	// GPON mode skips EPON counters.
	gpon := parseSample(`{"optical":{"ddm_valid":true,"rx_power_dbm":-18.0},"driver":{"mode":"gpon","epon":{"fec_corr_cwds":0}}}`, 103)
	if gpon.RX == nil || gpon.Corr != nil || gpon.Uncorr != nil || gpon.CRC != nil || gpon.EOP != nil {
		t.Fatalf("gpon should skip epon counters: %+v", gpon)
	}

	// Malformed JSON returns bare timestamp sample.
	bad := parseSample("{broken", 104)
	if bad.At != 104 || bad.RX != nil || bad.TX != nil || bad.Temp != nil || bad.Corr != nil {
		t.Fatalf("malformed json should return empty sample: %+v", bad)
	}
}

func TestRunHistoryMockSeedsAndStops(t *testing.T) {
	c := New(true, "test")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		c.RunHistory(ctx)
	}()

	deadline := time.Now().Add(2 * time.Second)
	for len(c.History()) < 121 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	pts := c.History()
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("RunHistory did not exit on cancel")
	}
	if len(pts) != 121 {
		t.Fatalf("expected 121 seeded mock samples, got %d", len(pts))
	}
	if pts[0].RX == nil || pts[len(pts)-1].At-pts[0].At != 120*60 {
		t.Fatalf("unexpected seeded mock range: first=%+v last=%+v", pts[0], pts[len(pts)-1])
	}
}
