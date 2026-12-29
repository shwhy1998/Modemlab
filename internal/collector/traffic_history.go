package collector

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// TrafficSample stores aggregate LAN throughput in Mbps at a Unix millisecond timestamp.
type TrafficSample struct {
	Time int64   `json:"time"`
	Down float64 `json:"down"`
	Up   float64 `json:"up"`
}

const (
	trafficInterval    = 2 * time.Second
	trafficWindowMs    = 15 * 60 * 1000
	trafficSampleLimit = 15*30 + 1
)

type trafficHistory struct {
	mu     sync.Mutex
	points []TrafficSample
}

func (h *trafficHistory) add(p TrafficSample) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if n := len(h.points); n > 0 && p.Time <= h.points[n-1].Time {
		// A backward NTP step must not leave future timestamps in the plot.
		h.points = nil
	}
	if len(h.points) > 0 {
		drop := 0
		for drop < len(h.points) && p.Time-h.points[drop].Time > trafficWindowMs {
			drop++
		}
		if len(h.points)-drop >= trafficSampleLimit {
			drop = len(h.points) - trafficSampleLimit + 1
		}
		if drop > 0 {
			n := copy(h.points, h.points[drop:])
			h.points = h.points[:n]
		}
	}
	h.points = append(h.points, p)
}

func (h *trafficHistory) snapshot() []TrafficSample {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]TrafficSample, len(h.points))
	copy(out, h.points)
	return out
}

func (h *trafficHistory) seedMock(nowMs int64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	pts := make([]TrafficSample, 0, 61)
	for i := 60; i >= 0; i-- {
		pts = append(pts, demoTrafficSample(nowMs-int64(i)*trafficInterval.Milliseconds()))
	}
	h.points = pts
}

func demoTrafficSample(atMs int64) TrafficSample {
	t := float64(atMs) / 2000.0
	down := math.Max(0, math.Round((18.4+math.Sin(t*0.6)*6.2)*100)/100)
	up := math.Max(0, math.Round((3.2+math.Cos(t*0.5)*1.1)*100)/100)
	return TrafficSample{Time: atMs, Down: down, Up: up}
}

func (c *Collector) TrafficHistory() []TrafficSample {
	return c.traffic.snapshot()
}

type lanCounters struct {
	rxBytes uint64
	txBytes uint64
	at      time.Time
}

func readLANCounters(netDir string) (rxTotal, txTotal uint64, ok bool) {
	entries, err := os.ReadDir(netDir)
	if err != nil {
		return 0, 0, false
	}
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, "lan") || strings.Contains(name, ".") {
			continue
		}
		base := filepath.Join(netDir, name, "statistics")
		rx, errRx := strconv.ParseUint(readTrim(filepath.Join(base, "rx_bytes")), 10, 64)
		tx, errTx := strconv.ParseUint(readTrim(filepath.Join(base, "tx_bytes")), 10, 64)
		if errRx == nil && errTx == nil {
			rxTotal += rx
			txTotal += tx
			ok = true
		}
	}
	return rxTotal, txTotal, ok
}

// RunTraffic continuously samples aggregate LAN throughput every 2 seconds
// independently of open browser tabs, keeping a 15-minute ring buffer.
func (c *Collector) RunTraffic(ctx context.Context) {
	ticker := time.NewTicker(trafficInterval)
	defer ticker.Stop()
	if c.mock {
		c.traffic.seedMock(time.Now().UnixMilli())
	}
	var prev lanCounters
	var hasPrev bool
	sampleReal := func(now time.Time) {
		rx, tx, ok := readLANCounters("/sys/class/net")
		if !ok {
			return
		}
		if hasPrev {
			dt := now.Sub(prev.at).Seconds()
			if dt > 0.2 {
				var down, up float64
				if tx >= prev.txBytes {
					down = float64(tx-prev.txBytes) * 8 / dt / 1e6
				}
				if rx >= prev.rxBytes {
					up = float64(rx-prev.rxBytes) * 8 / dt / 1e6
				}
				c.traffic.add(TrafficSample{
					Time: now.UnixMilli(),
					Down: math.Round(down*100) / 100,
					Up:   math.Round(up*100) / 100,
				})
				prev = lanCounters{rxBytes: rx, txBytes: tx, at: now}
			}
			return
		}
		prev = lanCounters{rxBytes: rx, txBytes: tx, at: now}
		hasPrev = true
	}
	if !c.mock {
		sampleReal(time.Now())
	}
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			if c.mock {
				c.traffic.add(demoTrafficSample(now.UnixMilli()))
			} else {
				sampleReal(now)
			}
		}
	}
}
