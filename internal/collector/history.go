package collector

import (
	"context"
	"encoding/json"
	"math"
	"strings"
	"sync"
	"time"
)

// OpticalSample stores only the measurements needed by the charts. Nil means
// unavailable, never an inferred zero. No identifiers or raw packets are kept.
type OpticalSample struct {
	At     int64    `json:"at"`
	RX     *float64 `json:"rx,omitempty"`
	TX     *float64 `json:"tx,omitempty"`
	Temp   *float64 `json:"temp,omitempty"`
	Corr   *uint64  `json:"corr,omitempty"`
	Uncorr *uint64  `json:"uncorr,omitempty"`
	CRC    *uint64  `json:"crc,omitempty"`
	EOP    *uint64  `json:"eop,omitempty"`
	Reset  bool     `json:"reset,omitempty"`
}

const sampleLimit = 24*60 + 1

type opticalHistory struct {
	mu     sync.Mutex
	points []OpticalSample
}

func (h *opticalHistory) add(p OpticalSample) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if n := len(h.points); n > 0 {
		prev := h.points[n-1]
		// A backward NTP step must not leave future timestamps in the plot.
		if p.At <= prev.At {
			h.points = nil
		} else {
			decreased := func(a, b *uint64) bool { return a != nil && b != nil && *a < *b }
			p.Reset = p.At-prev.At > 90 || decreased(p.Corr, prev.Corr) || decreased(p.Uncorr, prev.Uncorr) || decreased(p.CRC, prev.CRC) || decreased(p.EOP, prev.EOP)
		}
	}
	if len(h.points) > 0 {
		drop := 0
		for drop < len(h.points) && p.At-h.points[drop].At > 86400 {
			drop++
		}
		if len(h.points)-drop >= sampleLimit {
			drop = len(h.points) - sampleLimit + 1
		}
		if drop > 0 {
			n := copy(h.points, h.points[drop:])
			clear(h.points[n:])
			h.points = h.points[:n]
		}
	}
	h.points = append(h.points, p)
}

func (h *opticalHistory) seedMock(now int64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	pts := make([]OpticalSample, 0, 121)
	for i := 120; i >= 0; i-- {
		pts = append(pts, demoSample(now-int64(i*60)))
	}
	h.points = pts
}

func (c *Collector) History() []OpticalSample {
	c.history.mu.Lock()
	defer c.history.mu.Unlock()
	return append([]OpticalSample{}, c.history.points...)
}

func parseSample(raw string, at int64) OpticalSample {
	var s struct {
		Optical map[string]any `json:"optical"`
		Driver  map[string]any `json:"driver"`
	}
	p := OpticalSample{At: at}
	if json.Unmarshal([]byte(raw), &s) != nil {
		return p
	}
	validFloat := func(m map[string]any, key string) *float64 {
		if v, ok := m[key].(float64); ok && !math.IsNaN(v) && !math.IsInf(v, 0) {
			return &v
		}
		return nil
	}
	if valid, ok := s.Optical["ddm_valid"].(bool); ok && valid {
		p.RX = validFloat(s.Optical, "rx_power_dbm")
		p.TX = validFloat(s.Optical, "tx_power_dbm")
		p.Temp = validFloat(s.Optical, "temp_c")
	}
	mode, _ := s.Driver["mode"].(string)
	mode = strings.ToLower(mode)
	if !strings.Contains(mode, "gpon") && mode != "xg-pon" {
		if epon, ok := s.Driver["epon"].(map[string]any); ok {
			fields := onuFields(epon, "fec_corr_cwds fec_uncorr_blks rx_crc32_errs eop_err_cnt", "")
			u64 := func(key string) *uint64 {
				if v, ok := fields[key].(uint64); ok {
					return &v
				}
				return nil
			}
			p.Corr = u64("fec_corr_cwds")
			p.Uncorr = u64("fec_uncorr_blks")
			p.CRC = u64("rx_crc32_errs")
			p.EOP = u64("eop_err_cnt")
		}
	}
	return p
}

func demoSample(at int64) OpticalSample {
	x := float64(at) / 600
	rx, tx, temp := -16.52+0.12*math.Sin(x), 1.7+0.03*math.Cos(x), 58.5+1.2*math.Cos(x/2)
	zero := uint64(0)
	return OpticalSample{At: at, RX: &rx, TX: &tx, Temp: &temp, Corr: &zero, Uncorr: &zero, CRC: &zero, EOP: &zero}
}

// RunHistory runs once per console process, independently of open browsers.
func (c *Collector) RunHistory(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	if c.mock {
		c.history.seedMock(time.Now().Unix())
	} else {
		raw, err := c.runPONCmd("zte-ponctl", "status-json")
		if err != nil {
			raw = ""
		}
		c.history.add(parseSample(raw, time.Now().Unix()))
	}
	for {
		select {
		case <-ctx.Done():
			return
		case nowT := <-ticker.C:
			now := nowT.Unix()
			if c.mock {
				c.history.add(demoSample(now))
			} else {
				raw, err := c.runPONCmd("zte-ponctl", "status-json")
				if err != nil {
					raw = ""
				}
				c.history.add(parseSample(raw, now))
			}
		}
	}
}
