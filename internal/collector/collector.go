package collector

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"modemlab/internal/model"
)

type netSample struct {
	rxBytes uint64
	txBytes uint64
	rxMbps  float64
	txMbps  float64
	at      time.Time
}

type Collector struct {
	history    opticalHistory
	traffic    trafficHistory
	mock       bool
	appVersion string

	ponMu    sync.Mutex
	mu       sync.Mutex
	prevNet  map[string]netSample
	mockTick int64
}

func (c *Collector) runPONCmd(name string, args ...string) (string, error) {
	c.ponMu.Lock()
	defer c.ponMu.Unlock()
	return runCmd(name, args...)
}

func New(mock bool, appVersion string) *Collector {
	return &Collector{
		mock:       mock,
		appVersion: appVersion,
		prevNet:    make(map[string]netSample),
	}
}

func (c *Collector) CollectOverview(rb *model.RollbackStatus, readOnly bool) model.OverviewResponse {
	if c.mock {
		return c.mockOverview(rb, readOnly)
	}
	return model.OverviewResponse{
		Timestamp: time.Now(),
		MockMode:  false,
		ReadOnly:  readOnly,
		System:    c.collectSystem(),
		PON:       c.collectPON(),
		PPU:       c.collectPPU(),
		Ports:     c.collectPorts(),
		Rollback:  rb,
	}
}

func (c *Collector) CollectPPU() model.PPUStatus {
	if c.mock {
		return c.mockPPU()
	}
	return c.collectPPU()
}

func (c *Collector) CollectDiag() model.DiagResponse {
	if c.mock {
		return model.DiagResponse{
			PONRaw: `{
  "schema_version": 2,
  "driver": {
    "mode": "10gepon",
    "onu_state": "EPON_LINK_UP",
    "onu_id": "12 (0x000c)",
    "init_stage": "ready",
    "tx_enabled": true,
    "rx_los": false,
    "service_ready": true,
    "epon": {
      "assigned_llid": "0x000c",
      "fec_rx_en": true,
      "rx_crc32_errs": 0,
      "eop_err_cnt": 0
    }
  },
  "optical": {
    "ddm_valid": true,
    "rx_power_dbm": -16.52,
    "tx_power_dbm": 1.7,
    "temp_c": 58.5,
    "vcc_v": 3.29,
    "tx_bias_ma": 14.2,
    "calib_status": "already_calibrated"
  },
  "pond": {
    "protocol": "epon_oam",
    "oam_profile": "ctc",
    "authentication_meaning": "authenticated",
    "rx_messages": 401,
    "tx_messages": 799,
    "parse_errors": 0
  },
  "l2br": {
    "active_count": 2,
    "fdb_hw_programmed": 25,
    "fdb_cache_used": 29
  }
}`,
			PPURaw: "ppu_armed=1 d13u_armed=1 vid_key_active=1 active_wan_port=6 active_count=2 pon_active_count=2 fdb_cache=29 fdb_hw=25 ovf=0\nslot[0]: br-iptv mode=pon pon=pon.85 mcast=pon.51 lan=lan1.85 fdb_sw=4 fdb_hw=0\nslot[1]: br-lan mode=pon-untagged l3=1 pon=pon lan=lan1 fdb_sw=25 fdb_hw=25",
			NetRaw: "pon: UP 10000Mb/s full\nlan1: UP 2500Mb/s full\nbr-lan: UP\nbr-iptv: UP",
			LogRaw: "Thu Dec 24 21:50:02 2026 daemon.info sysntpd: time synchronized with 192.168.1.2 (offset +0.001s)\nThu Dec 24 21:52:14 2026 kern.info npu_pon: 10gepon_asym EPON_LINK_UP LLID=0x000c CTC authenticated\nThu Dec 24 21:52:15 2026 kern.info zx279133-l2br: slot[0] br-iptv pon.85+pon.51 -> lan1.85 PPU armed\nThu Dec 24 21:52:15 2026 kern.info zx279133-l2br: slot[1] br-lan pon -> lan1 (pon-untagged) D13U armed\nThu Dec 24 21:52:16 2026 user.notice iptv-mcast-iso: nftables bridge mcast anti-loopback active on VLAN 51\nThu Dec 24 21:58:40 2026 daemon.info modemlab: HTTP console listening on :8080 (F7005TV3 pure-bridge mode)",
		}
	}
	ponOut, _ := c.runPONCmd("zte-ponctl", "status-json")
	ppuBytes, _ := os.ReadFile("/sys/kernel/debug/zx279133-l2br")
	netOut, _ := runCmd("ip", "-br", "link")
	logOut, _ := runCmd("logread", "-l", "120")
	return model.DiagResponse{
		PONRaw: strings.TrimSpace(ponOut),
		PPURaw: strings.TrimSpace(string(ppuBytes)),
		NetRaw: strings.TrimSpace(netOut),
		LogRaw: strings.TrimSpace(logOut),
	}
}

func (c *Collector) collectSystem() model.SystemBrief {
	b := model.SystemBrief{
		Hostname:   "ZWRT",
		Model:      "ZTE ZX279133",
		Firmware:   "ZWRT 25.12",
		Kernel:     "Linux",
		AppVersion: c.appVersion,
	}
	if h, err := os.Hostname(); err == nil && h != "" {
		b.Hostname = h
	}
	if raw, err := os.ReadFile("/tmp/sysinfo/model"); err == nil {
		if s := strings.TrimSpace(string(raw)); s != "" {
			b.Model = s
		}
	}
	if raw, err := os.ReadFile("/etc/openwrt_release"); err == nil {
		for _, line := range strings.Split(string(raw), "\n") {
			line = strings.TrimSpace(line)
			if strings.HasPrefix(line, "DISTRIB_DESCRIPTION=") {
				b.Firmware = strings.Trim(strings.TrimPrefix(line, "DISTRIB_DESCRIPTION="), "'\"")
			}
		}
	}
	if out, err := runCmd("uname", "-r"); err == nil && strings.TrimSpace(out) != "" {
		b.Kernel = strings.TrimSpace(out)
	}
	if raw, err := os.ReadFile("/proc/uptime"); err == nil {
		fields := strings.Fields(string(raw))
		if len(fields) > 0 {
			if f, err := strconv.ParseFloat(fields[0], 64); err == nil {
				b.UptimeSec = int64(f)
			}
		}
	}
	if raw, err := os.ReadFile("/proc/loadavg"); err == nil {
		fields := strings.Fields(string(raw))
		if len(fields) >= 3 {
			b.Load1, _ = strconv.ParseFloat(fields[0], 64)
			b.Load5, _ = strconv.ParseFloat(fields[1], 64)
			b.Load15, _ = strconv.ParseFloat(fields[2], 64)
		}
	}
	if raw, err := os.ReadFile("/proc/meminfo"); err == nil {
		for _, line := range strings.Split(string(raw), "\n") {
			fields := strings.Fields(line)
			if len(fields) < 2 {
				continue
			}
			v, _ := strconv.ParseInt(fields[1], 10, 64)
			switch fields[0] {
			case "MemTotal:":
				b.MemTotalKB = v
			case "MemAvailable:":
				b.MemAvailKB = v
			}
		}
	}
	if matches, err := filepath.Glob("/sys/class/thermal/thermal_zone*/temp"); err == nil {
		for _, m := range matches {
			if raw, err := os.ReadFile(m); err == nil {
				if v, err := strconv.ParseFloat(strings.TrimSpace(string(raw)), 64); err == nil && v > 0 {
					if v > 1000 {
						v = v / 1000.0
					}
					b.SoCTempC = math.Round(v*10) / 10
					break
				}
			}
		}
	}
	if out, err := runCmd("date", "+%Y-%m-%d %H:%M:%S"); err == nil && strings.TrimSpace(out) != "" {
		b.LocalTime = strings.TrimSpace(out)
	} else {
		b.LocalTime = time.Now().Format("2006-01-02 15:04:05")
	}
	zonename, _ := runCmd("uci", "get", "system.@system[0].zonename")
	etcTZ := readTrim("/etc/TZ")
	b.Timezone = formatTimezone(zonename, etcTZ)
	return b
}

func formatTimezone(zonename, etcTZ string) string {
	zn := strings.Trim(strings.TrimSpace(zonename), "'\"")
	tz := strings.TrimSpace(etcTZ)
	switch {
	case zn != "" && tz != "":
		return fmt.Sprintf("%s (%s)", zn, tz)
	case zn != "":
		return zn
	case tz != "":
		return tz
	default:
		return time.Now().Format("MST")
	}
}

func (c *Collector) collectPON() model.PONStatus {
	out, err := c.runPONCmd("zte-ponctl", "status-json")
	if err != nil || strings.TrimSpace(out) == "" {
		return model.PONStatus{
			LinkState:    "UNKNOWN",
			AuthState:    "unknown",
			OpticalGrade: "loss",
		}
	}
	return parsePONJSON(out)
}

func parsePONJSON(out string) model.PONStatus {
	st := model.PONStatus{
		LinkState:    "UNKNOWN",
		AuthState:    "unknown",
		OpticalGrade: "loss",
	}
	var raw map[string]any
	if err := json.Unmarshal([]byte(out), &raw); err != nil {
		return st
	}
	flat := flattenMap(raw)

	st.Mode = firstString(flat, "driver.mode", "mode", "pon_mode", "config.mode")
	st.Operator = firstString(flat, "pond.oam_profile", "operator", "operator_id", "oam_operator")
	st.LinkState = firstString(flat, "driver.onu_state", "link_state", "epon.state", "gpon.state", "state", "status")
	st.AuthState = firstString(flat, "pond.authentication_meaning", "auth_state", "auth", "oam.auth", "ctc.auth")
	st.LLID = firstString(flat, "driver.onu_id", "driver.epon.assigned_llid", "llid", "epon.llid", "onu_id", "gpon.onu_id")
	st.RxPowerDBm = firstFloat(flat, "optical.rx_power_dbm", "rx_power_dbm", "rx_power", "optic.rx_dbm", "ddm.rx_power_dbm")
	st.TxPowerDBm = firstFloat(flat, "optical.tx_power_dbm", "tx_power_dbm", "tx_power", "optic.tx_dbm", "ddm.tx_power_dbm")
	st.TempC = firstFloat(flat, "optical.temp_c", "temp_c", "temperature", "optic.temp_c", "ddm.temp_c")
	st.VoltageV = firstFloat(flat, "optical.vcc_v", "vcc_v", "voltage_v", "voltage", "optical.voltage_v", "ddm.voltage_v")
	st.BiasMA = firstFloat(flat, "optical.tx_bias_ma", "bias_ma", "tx_bias_ma", "optical.bias_ma", "ddm.bias_ma")
	st.CRC32Err = uint64(firstFloat(flat, "driver.epon.rx_crc32_errs", "crc32", "crc32_err", "stats.crc32"))
	st.EOPErr = uint64(firstFloat(flat, "driver.epon.eop_err_cnt", "eop_err", "stats.eop_err"))

	st.Online = isPONOnline(st.LinkState, st.AuthState)
	st.OpticalGrade = classifyOptical(st.Online, st.RxPowerDBm)
	return st
}

func isPONOnline(linkState, authState string) bool {
	link := strings.ToUpper(strings.TrimSpace(linkState))
	auth := strings.ToUpper(strings.TrimSpace(authState))

	for _, neg := range []string{"DOWN", "LOS", "LOSS", "FAIL", "OFFLINE", "DISCONNECT"} {
		if strings.Contains(link, neg) {
			return false
		}
	}
	for _, neg := range []string{"UNAUTH", "NO_AUTH", "NOT_AUTH", "FAIL", "DENIED", "REJECT", "DOWN", "OFFLINE"} {
		if strings.Contains(auth, neg) {
			return false
		}
	}

	linkUp := strings.Contains(link, "UP") || strings.Contains(link, "O5")
	authOK := auth == "AUTHENTICATED" || strings.Contains(auth, "AUTH_OK") || strings.Contains(auth, "AUTH_SUCCESS") ||
		(strings.Contains(auth, "AUTH") && !strings.Contains(auth, "PENDING") && !strings.Contains(auth, "WAIT"))
	return linkUp || authOK
}

func classifyOptical(online bool, rx float64) string {
	if !online || rx <= -32 || rx == 0 {
		return "loss"
	}
	if rx >= -24.5 && rx <= -8.0 {
		return "ok"
	}
	return "warn"
}

var kvRe = regexp.MustCompile(`([a-zA-Z0-9_]+)=([^\s]+)`)
var slotRe = regexp.MustCompile(`slot\[(\d+)\]:?\s*(.*)`)

func (c *Collector) collectPPU() model.PPUStatus {
	raw, err := os.ReadFile("/sys/kernel/debug/zx279133-l2br")
	if err != nil {
		return model.PPUStatus{}
	}
	return parsePPUDebug(string(raw))
}

func parsePPUDebug(raw string) model.PPUStatus {
	st := model.PPUStatus{Available: true}
	lines := strings.Split(raw, "\n")
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if sm := slotRe.FindStringSubmatch(line); len(sm) == 3 {
			idx, _ := strconv.Atoi(sm[1])
			body := sm[2]
			slot := model.PPUSlot{Index: idx, Raw: line}
			fields := strings.Fields(body)
			if len(fields) > 0 && !strings.Contains(fields[0], "=") {
				slot.Bridge = fields[0]
			}
			for _, m := range kvRe.FindAllStringSubmatch(body, -1) {
				k, v := m[1], m[2]
				switch k {
				case "br", "bridge":
					slot.Bridge = v
				case "mode":
					slot.Mode = v
				case "l3":
					slot.L3 = v == "1" || v == "Y" || v == "true"
				case "pon":
					slot.PONDev = v
				case "mcast":
					if v == "-" {
						slot.McastDev = ""
					} else {
						slot.McastDev = v
					}
				case "lan", "ports":
					slot.LANDev = v
				case "fdb_sw":
					slot.FDBSW, _ = strconv.Atoi(v)
				case "fdb_hw":
					slot.FDBHW, _ = strconv.Atoi(v)
				}
			}
			if slot.PONDev == "" || slot.LANDev == "" {
				for _, tok := range fields {
					if strings.Contains(tok, "=") {
						continue
					}
					if strings.HasPrefix(tok, "pon") && slot.PONDev == "" {
						slot.PONDev = tok
					} else if strings.HasPrefix(tok, "lan") && slot.LANDev == "" {
						slot.LANDev = tok
					}
				}
			}
			st.Slots = append(st.Slots, slot)
			continue
		}
		for _, m := range kvRe.FindAllStringSubmatch(line, -1) {
			k, v := m[1], m[2]
			iv, _ := strconv.Atoi(v)
			switch k {
			case "ppu_armed":
				st.PPUArmed = iv == 1
			case "d13u_armed":
				st.D13UArmed = iv == 1
			case "vid_key_active":
				st.VidKeyActive = iv == 1
			case "active_count":
				st.ActiveCount = iv
			case "pon_active_count":
				st.PONActiveCount = iv
			case "fdb_cache":
				st.FDBCache = iv
			case "fdb_hw":
				st.FDBHW = iv
			case "ovf":
				st.Overflow = iv
			}
		}
	}
	return st
}

func (c *Collector) collectPorts() []model.PortStatus {
	entries, err := os.ReadDir("/sys/class/net")
	if err != nil {
		return nil
	}
	now := time.Now()
	var ports []model.PortStatus

	c.mu.Lock()
	defer c.mu.Unlock()

	for _, e := range entries {
		name := e.Name()
		role := ""
		switch {
		case name == "pon":
			role = "pon"
		case strings.HasPrefix(name, "lan") && !strings.Contains(name, "."):
			role = "lan"
		case strings.HasPrefix(name, "br-"):
			role = "bridge"
		default:
			continue
		}

		base := filepath.Join("/sys/class/net", name)
		oper := readTrim(filepath.Join(base, "operstate"))
		carrier := readTrim(filepath.Join(base, "carrier"))
		speed, _ := strconv.Atoi(readTrim(filepath.Join(base, "speed")))
		if speed < 0 {
			speed = 0
		}
		duplex := readTrim(filepath.Join(base, "duplex"))
		mac := readTrim(filepath.Join(base, "address"))
		rxBytes, _ := strconv.ParseUint(readTrim(filepath.Join(base, "statistics", "rx_bytes")), 10, 64)
		txBytes, _ := strconv.ParseUint(readTrim(filepath.Join(base, "statistics", "tx_bytes")), 10, 64)

		var rxMbps, txMbps float64
		if prev, ok := c.prevNet[name]; ok {
			dt := now.Sub(prev.at).Seconds()
			if dt > 0.2 {
				if rxBytes >= prev.rxBytes {
					rxMbps = float64(rxBytes-prev.rxBytes) * 8 / dt / 1e6
				}
				if txBytes >= prev.txBytes {
					txMbps = float64(txBytes-prev.txBytes) * 8 / dt / 1e6
				}
				c.prevNet[name] = netSample{rxBytes: rxBytes, txBytes: txBytes, rxMbps: rxMbps, txMbps: txMbps, at: now}
			} else {
				rxMbps = prev.rxMbps
				txMbps = prev.txMbps
			}
		} else {
			c.prevNet[name] = netSample{rxBytes: rxBytes, txBytes: txBytes, at: now}
		}

		ports = append(ports, model.PortStatus{
			Name:      name,
			Role:      role,
			Up:        oper == "up" || carrier == "1",
			SpeedMbps: speed,
			Duplex:    duplex,
			MAC:       mac,
			RxBytes:   rxBytes,
			TxBytes:   txBytes,
			RxMbps:    math.Round(rxMbps*100) / 100,
			TxMbps:    math.Round(txMbps*100) / 100,
		})
	}

	sort.Slice(ports, func(i, j int) bool {
		order := map[string]int{"pon": 0, "lan": 1, "bridge": 2}
		if order[ports[i].Role] != order[ports[j].Role] {
			return order[ports[i].Role] < order[ports[j].Role]
		}
		return ports[i].Name < ports[j].Name
	})
	return ports
}

func (c *Collector) mockOverview(rb *model.RollbackStatus, readOnly bool) model.OverviewResponse {
	c.mu.Lock()
	c.mockTick++
	tick := c.mockTick
	c.mu.Unlock()

	wave := math.Sin(float64(tick) * 0.6)
	rxRate := math.Round((18.4+wave*6.2)*100) / 100
	txRate := math.Round((3.2+math.Cos(float64(tick)*0.5)*1.1)*100) / 100

	return model.OverviewResponse{
		Timestamp: time.Now(),
		MockMode:  true,
		ReadOnly:  readOnly,
		System: model.SystemBrief{
			Hostname:   "Modemlab-Demo",
			Model:      "ZTE ZXHN F7005TV3 (ZX279133)",
			Firmware:   "ZWRT 25.12-SNAPSHOT",
			Kernel:     "7.3.10",
			UptimeSec:  86400 + tick*2,
			Load1:      0.04,
			Load5:      0.06,
			Load15:     0.05,
			MemTotalKB: 504832,
			MemAvailKB: 382400,
			SoCTempC:   54.2,
			AppVersion: c.appVersion,
			LocalTime:  time.Now().Format("2006-01-02 15:04:05"),
			Timezone:   "Asia/Shanghai (CST-8)",
		},
		PON: model.PONStatus{
			Online:       true,
			Mode:         "10gepon_asym",
			Operator:     "CTC",
			LinkState:    "EPON_LINK_UP",
			AuthState:    "authenticated",
			LLID:         "0x000c",
			RxPowerDBm:   -16.52,
			TxPowerDBm:   1.70,
			TempC:        58.5,
			VoltageV:     3.29,
			BiasMA:       14.2,
			CRC32Err:     0,
			EOPErr:       0,
			OpticalGrade: "ok",
		},
		PPU: c.mockPPU(),
		Ports: []model.PortStatus{
			{Name: "pon", Role: "pon", Up: true, SpeedMbps: 10000, Duplex: "full", MAC: "00:11:22:33:44:55", RxMbps: rxRate, TxMbps: txRate},
			{Name: "lan1", Role: "lan", Up: true, SpeedMbps: 2500, Duplex: "full", MAC: "00:11:22:33:44:56", RxMbps: txRate, TxMbps: rxRate},
			{Name: "lan2", Role: "lan", Up: false, SpeedMbps: 0, Duplex: "", MAC: "00:11:22:33:44:57", RxMbps: 0, TxMbps: 0},
			{Name: "lan3", Role: "lan", Up: false, SpeedMbps: 0, Duplex: "", MAC: "00:11:22:33:44:58", RxMbps: 0, TxMbps: 0},
			{Name: "lan4", Role: "lan", Up: false, SpeedMbps: 0, Duplex: "", MAC: "00:11:22:33:44:59", RxMbps: 0, TxMbps: 0},
			{Name: "br-lan", Role: "bridge", Up: true, MAC: "00:11:22:33:44:56", RxMbps: rxRate * 0.7, TxMbps: txRate},
			{Name: "br-iptv", Role: "bridge", Up: true, MAC: "00:11:22:33:44:57", RxMbps: math.Round(rxRate*0.3*100) / 100, TxMbps: 0.08},
		},
		Rollback: rb,
	}
}

func (c *Collector) mockPPU() model.PPUStatus {
	return model.PPUStatus{
		Available:      true,
		PPUArmed:       true,
		D13UArmed:      true,
		VidKeyActive:   true,
		ActiveCount:    2,
		PONActiveCount: 2,
		FDBCache:       29,
		FDBHW:          25,
		Overflow:       0,
		Slots: []model.PPUSlot{
			{Index: 0, Bridge: "br-iptv", Mode: "pon", PONDev: "pon.85", McastDev: "pon.51", LANDev: "lan1.85", FDBSW: 4, FDBHW: 0},
			{Index: 1, Bridge: "br-lan", Mode: "pon-untagged", L3: true, PONDev: "pon", LANDev: "lan1", FDBSW: 25, FDBHW: 25},
		},
	}
}

func runCmd(name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	var out bytes.Buffer
	cmd.Stdout = &out
	err := cmd.Run()
	return out.String(), err
}

func readTrim(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func flattenMap(m map[string]any) map[string]any {
	out := make(map[string]any)
	var walk func(prefix string, cur map[string]any)
	walk = func(prefix string, cur map[string]any) {
		for k, v := range cur {
			key := k
			if prefix != "" {
				key = prefix + "." + k
			}
			if sub, ok := v.(map[string]any); ok {
				walk(key, sub)
			} else {
				out[strings.ToLower(key)] = v
				if _, exists := out[strings.ToLower(k)]; !exists {
					out[strings.ToLower(k)] = v
				}
			}
		}
	}
	walk("", m)
	return out
}

func firstString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[strings.ToLower(k)]; ok && v != nil {
			s := strings.TrimSpace(fmt.Sprintf("%v", v))
			if s != "" && s != "<nil>" {
				return s
			}
		}
	}
	return ""
}

func firstFloat(m map[string]any, keys ...string) float64 {
	for _, k := range keys {
		if v, ok := m[strings.ToLower(k)]; ok && v != nil {
			switch t := v.(type) {
			case float64:
				return t
			case string:
				if f, err := strconv.ParseFloat(strings.TrimSpace(t), 64); err == nil {
					return f
				}
			}
		}
	}
	return 0
}
