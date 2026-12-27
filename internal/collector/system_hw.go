package collector

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"modemlab/internal/model"
)

var f7005LanPorts = []struct {
	name    string
	maxMbps int
	driver  string
}{
	{name: "lan1", maxMbps: 2500, driver: "RTL8221B (2.5G PHY)"},
	{name: "lan2", maxMbps: 1000, driver: "ZX279133 Internal GE"},
	{name: "lan3", maxMbps: 1000, driver: "ZX279133 Internal GE"},
	{name: "lan4", maxMbps: 1000, driver: "ZX279133 Internal GE"},
}

// CollectPortPHY reads per-port link, ethtool PHY state, and sysfs error/drop counters.
func (c *Collector) CollectPortPHY(overrides map[string]model.PortPHYConfig) []model.PortPHYInfo {
	if c.mock {
		out := []model.PortPHYInfo{
			{
				Name:      "lan1",
				MaxMbps:   2500,
				LinkUp:    true,
				SpeedMbps: 2500,
				Duplex:    "Full",
				AutoNeg:   true,
				EEE:       false,
				Pause:     true,
				RxErrors:  0,
				TxErrors:  0,
				RxDropped: 0,
				TxDropped: 0,
				Driver:    "RTL8221B (2.5G PHY)",
			},
			{
				Name:      "lan2",
				MaxMbps:   1000,
				LinkUp:    true,
				SpeedMbps: 1000,
				Duplex:    "Full",
				AutoNeg:   true,
				EEE:       true,
				Pause:     false,
				RxErrors:  0,
				TxErrors:  0,
				RxDropped: 0,
				TxDropped: 0,
				Driver:    "ZX279133 Internal GE",
			},
			{
				Name:      "lan3",
				MaxMbps:   1000,
				LinkUp:    false,
				SpeedMbps: 0,
				Duplex:    "Unknown",
				AutoNeg:   true,
				EEE:       true,
				Pause:     false,
				Driver:    "ZX279133 Internal GE",
			},
			{
				Name:      "lan4",
				MaxMbps:   1000,
				LinkUp:    false,
				SpeedMbps: 0,
				Duplex:    "Unknown",
				AutoNeg:   true,
				EEE:       true,
				Pause:     false,
				Driver:    "ZX279133 Internal GE",
			},
		}
		for i := range out {
			if ov, ok := overrides[out[i].Name]; ok {
				out[i].AutoNeg = ov.AutoNeg
				out[i].EEE = ov.EEE
				out[i].Pause = ov.Pause
				if out[i].LinkUp && !ov.AutoNeg && ov.SpeedMbps > 0 {
					out[i].SpeedMbps = ov.SpeedMbps
				}
			}
		}
		return out
	}

	out := make([]model.PortPHYInfo, 0, len(f7005LanPorts))
	for _, spec := range f7005LanPorts {
		info := model.PortPHYInfo{
			Name:    spec.name,
			MaxMbps: spec.maxMbps,
			Driver:  spec.driver,
			AutoNeg: true,
			Duplex:  "Unknown",
		}
		base := filepath.Join("/sys/class/net", spec.name)
		if readTrim(filepath.Join(base, "carrier")) == "1" {
			info.LinkUp = true
		}
		if sp, err := strconv.Atoi(readTrim(filepath.Join(base, "speed"))); err == nil && sp > 0 {
			info.SpeedMbps = sp
		}
		if dup := readTrim(filepath.Join(base, "duplex")); dup != "" {
			info.Duplex = strings.ToUpper(dup[:1]) + strings.ToLower(dup[1:])
		}
		info.RxErrors = readUint64File(filepath.Join(base, "statistics/rx_errors"))
		info.TxErrors = readUint64File(filepath.Join(base, "statistics/tx_errors"))
		info.RxDropped = readUint64File(filepath.Join(base, "statistics/rx_dropped"))
		info.TxDropped = readUint64File(filepath.Join(base, "statistics/tx_dropped"))

		if raw, err := runCmd("ethtool", spec.name); err == nil {
			for _, line := range strings.Split(raw, "\n") {
				t := strings.TrimSpace(line)
				if strings.HasPrefix(t, "Auto-negotiation:") {
					info.AutoNeg = strings.Contains(strings.ToLower(t), "on")
				}
			}
		}
		if raw, err := runCmd("ethtool", "--show-eee", spec.name); err == nil {
			l := strings.ToLower(raw)
			if strings.Contains(l, "enabled") {
				info.EEE = true
			}
		}
		if raw, err := runCmd("ethtool", "-a", spec.name); err == nil {
			for _, line := range strings.Split(raw, "\n") {
				t := strings.ToLower(strings.TrimSpace(line))
				if strings.HasPrefix(t, "rx:") || strings.HasPrefix(t, "tx:") {
					if strings.Contains(t, "on") {
						info.Pause = true
					}
				}
			}
		}
		out = append(out, info)
	}
	return out
}

// RunPPUSelftest runs `zwrt-ppu-selftest --all --json` on device or returns realistic mock checks.
func (c *Collector) RunPPUSelftest() model.PPUSelftestResult {
	now := time.Now().UTC()
	if c.mock {
		return model.PPUSelftestResult{
			Passed:    true,
			Timestamp: now,
			Summary:   "6/6 项硬件转发自检通过（ZFP V4.0 · D13U 已就绪）",
			Items: []model.PPUSelftestItem{
				{Name: "PPU 微码完整性与时钟门控", Passed: true, Detail: "ZFP V4.0 微码校验一致，PPU_CORE_AGCLK 正常"},
				{Name: "D13U 二层直通通道", Passed: true, Detail: "br-lan (untagged) 与 br-iptv (VLAN 85) 均已命中硬件槽位"},
				{Name: "VID 键与 VLAN 翻译表", Passed: true, Detail: "vid_key_active=1，组播 VLAN 51→85 硬件映射有效"},
				{Name: "硬件 FDB 溢出检查", Passed: true, Detail: "ovf=0，FDB 硬件表项同步无溢出"},
				{Name: "PON 上行队列与流控", Passed: true, Detail: "10G-EPON LLID 0x000c 队列正常，无背压丢包"},
				{Name: "组播防回流隔离规则", Passed: true, Detail: "iptv-mcast-iso 与硬件 MDB 一致"},
			},
			Raw: `{"passed":true,"engine":"ZFP-V4.0","d13u_armed":1,"ppu_armed":1,"vid_key_active":1,"ovf":0,"checks":6,"failed":0}`,
		}
	}

	raw, err := runCmd("zwrt-ppu-selftest", "--all", "--json")
	if err != nil && strings.TrimSpace(raw) == "" {
		raw, err = runCmd("zwrt-ppu-selftest", "--all")
	}
	res := model.PPUSelftestResult{
		Timestamp: now,
		Raw:       strings.TrimSpace(raw),
	}
	if err != nil && res.Raw == "" {
		res.Passed = false
		res.Summary = "无法执行 zwrt-ppu-selftest：" + err.Error()
		res.Items = []model.PPUSelftestItem{
			{Name: "zwrt-ppu-selftest", Passed: false, Detail: err.Error()},
		}
		return res
	}

	// Parse structured JSON output from zwrt-ppu-selftest (--all --json uses "results" with domain/status/detail;
	// also accept legacy "tests" with name/passed/detail).
	var parsed map[string]any
	if json.Unmarshal([]byte(res.Raw), &parsed) == nil {
		arr, ok := parsed["results"].([]any)
		if !ok || len(arr) == 0 {
			arr, ok = parsed["tests"].([]any)
		}
		if ok && len(arr) > 0 {
			passedCount, skippedCount, failedCount := 0, 0, 0
			for _, elem := range arr {
				m, ok := elem.(map[string]any)
				if !ok {
					continue
				}
				name, _ := m["domain"].(string)
				if name == "" {
					name, _ = m["name"].(string)
				}
				detail, _ := m["detail"].(string)
				if detail == "" {
					detail, _ = m["message"].(string)
				}
				st, _ := m["status"].(string)
				okVal, hasBool := m["passed"].(bool)
				isSkip := strings.EqualFold(st, "skip")
				if !hasBool {
					okVal = strings.EqualFold(st, "pass") || isSkip
				} else if !okVal && (strings.EqualFold(st, "pass") || isSkip) {
					okVal = true
				}
				if isSkip {
					skippedCount++
					if detail != "" {
						detail = "[跳过] " + detail
					} else {
						detail = "[跳过]"
					}
				} else if okVal {
					passedCount++
				} else {
					failedCount++
				}
				res.Items = append(res.Items, model.PPUSelftestItem{
					Name:   name,
					Passed: okVal,
					Detail: detail,
				})
			}
			res.Passed = err == nil && failedCount == 0
			if skippedCount > 0 {
				res.Summary = fmt.Sprintf("%d/%d 项硬件转发自检通过（%d 项跳过，%d 项失败）", passedCount, len(res.Items), skippedCount, failedCount)
			} else {
				res.Summary = fmt.Sprintf("%d/%d 项硬件转发自检通过", passedCount, len(res.Items))
			}
			return res
		}
	}

	// Fallback line-based parser.
	passedCount := 0
	for _, line := range strings.Split(res.Raw, "\n") {
		t := strings.TrimSpace(line)
		if t == "" {
			continue
		}
		l := strings.ToLower(t)
		okLine := strings.Contains(l, "pass") || strings.Contains(l, "ok")
		failLine := strings.Contains(l, "fail") || strings.Contains(l, "err")
		if okLine || failLine {
			p := okLine && !failLine
			if p {
				passedCount++
			}
			res.Items = append(res.Items, model.PPUSelftestItem{
				Name:   t,
				Passed: p,
				Detail: "",
			})
		}
	}
	if len(res.Items) == 0 {
		res.Passed = err == nil
		res.Items = []model.PPUSelftestItem{
			{Name: "PPU 自检输出", Passed: err == nil, Detail: res.Raw},
		}
		if res.Passed {
			res.Summary = "PPU 硬件自检已通过"
		} else {
			res.Summary = "PPU 硬件自检返回异常"
		}
		return res
	}
	res.Passed = err == nil && passedCount == len(res.Items)
	res.Summary = fmt.Sprintf("%d/%d 项硬件转发自检通过", passedCount, len(res.Items))
	return res
}

// CollectHardwareStatus collects cpufreq, panel LEDs, MTD partitions, and UBI flash health.
func (c *Collector) CollectHardwareStatus(hwCfg model.HardwareConfig) model.HardwareStatus {
	if c.mock {
		gov := hwCfg.Governor
		if gov == "" {
			gov = "schedutil"
		}
		curMHz := 1200
		if gov == "powersave" {
			curMHz = 600
		} else if gov == "performance" {
			curMHz = 1200
		}
		bright := 1
		if hwCfg.LEDNightMode {
			bright = 0
		}
		return model.HardwareStatus{
			CPUFreq: model.CPUFreqStatus{
				Governor:  gov,
				Available: []string{"schedutil", "ondemand", "performance", "powersave"},
				CurMHz:    curMHz,
				MinMHz:    600,
				MaxMHz:    1200,
			},
			LEDNightMode: hwCfg.LEDNightMode,
			LEDs: []model.LEDItem{
				{Name: "green:power", Label: "电源灯", Brightness: bright, Trigger: "default-on"},
				{Name: "green:pon", Label: "光口注册灯 (PON)", Brightness: bright, Trigger: "netdev"},
				{Name: "red:los", Label: "光信号告警灯 (LOS)", Brightness: 0, Trigger: "none"},
				{Name: "green:lan1", Label: "LAN1 (2.5G)", Brightness: bright, Trigger: "netdev"},
				{Name: "green:lan2", Label: "LAN2 (1G)", Brightness: bright, Trigger: "netdev"},
			},
			MTD: []model.MTDPartition{
				{Dev: "mtd0", Name: "u-boot", SizeBytes: 2 * 1024 * 1024, ReadOnly: true, Protected: true},
				{Dev: "mtd1", Name: "u-boot-env", SizeBytes: 1 * 1024 * 1024, ReadOnly: false, Protected: true},
				{Dev: "mtd2", Name: "parameter tags", SizeBytes: 4 * 1024 * 1024, ReadOnly: true, Protected: true},
				{Dev: "mtd3", Name: "wlan", SizeBytes: 2 * 1024 * 1024, ReadOnly: true, Protected: true},
				{Dev: "mtd4", Name: "usercfg", SizeBytes: 4 * 1024 * 1024, ReadOnly: true, Protected: true},
				{Dev: "mtd5", Name: "kernel", SizeBytes: 16 * 1024 * 1024, ReadOnly: false, Protected: false},
				{Dev: "mtd6", Name: "ubi", SizeBytes: 216 * 1024 * 1024, ReadOnly: false, Protected: false},
			},
			UBI: model.UBIHealth{
				Available:   true,
				VolumeName:  "ubi0:rootfs_data",
				UsedBytes:   28 * 1024 * 1024,
				TotalBytes:  196 * 1024 * 1024,
				BadPEBCount: 0,
				MaxEraseCnt: 14,
			},
		}
	}

	st := model.HardwareStatus{
		LEDNightMode: hwCfg.LEDNightMode,
		CPUFreq:      readCPUFreqStatus(),
		LEDs:         readLEDs(),
		MTD:          readMTDPartitions(),
		UBI:          readUBIHealth(),
	}
	return st
}

func readCPUFreqStatus() model.CPUFreqStatus {
	base := "/sys/devices/system/cpu/cpufreq/policy0"
	curKHz, _ := strconv.Atoi(readTrim(filepath.Join(base, "scaling_cur_freq")))
	minKHz, _ := strconv.Atoi(readTrim(filepath.Join(base, "cpuinfo_min_freq")))
	maxKHz, _ := strconv.Atoi(readTrim(filepath.Join(base, "cpuinfo_max_freq")))
	availRaw := readTrim(filepath.Join(base, "scaling_available_governors"))
	var avail []string
	if availRaw != "" {
		avail = strings.Fields(availRaw)
	}
	return model.CPUFreqStatus{
		Governor:  readTrim(filepath.Join(base, "scaling_governor")),
		Available: avail,
		CurMHz:    curKHz / 1000,
		MinMHz:    minKHz / 1000,
		MaxMHz:    maxKHz / 1000,
	}
}

func readLEDs() []model.LEDItem {
	entries, err := os.ReadDir("/sys/class/leds")
	if err != nil {
		return nil
	}
	out := make([]model.LEDItem, 0, len(entries))
	for _, e := range entries {
		name := e.Name()
		base := filepath.Join("/sys/class/leds", name)
		bright, _ := strconv.Atoi(readTrim(filepath.Join(base, "brightness")))
		trigRaw := readTrim(filepath.Join(base, "trigger"))
		trig := "none"
		for _, tok := range strings.Fields(trigRaw) {
			if strings.HasPrefix(tok, "[") && strings.HasSuffix(tok, "]") {
				trig = strings.Trim(tok, "[]")
				break
			}
		}
		out = append(out, model.LEDItem{
			Name:       name,
			Label:      name,
			Brightness: bright,
			Trigger:    trig,
		})
	}
	return out
}

func readMTDPartitions() []model.MTDPartition {
	raw, err := os.ReadFile("/proc/mtd")
	if err != nil {
		return nil
	}
	var out []model.MTDPartition
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 4 || !strings.HasPrefix(fields[0], "mtd") {
			continue
		}
		dev := strings.TrimSuffix(fields[0], ":")
		sizeVal, _ := strconv.ParseUint(fields[1], 16, 64)
		name := strings.Trim(strings.Join(fields[3:], " "), `"`)
		lower := strings.ToLower(name)
		protected := strings.Contains(lower, "boot") ||
			strings.Contains(lower, "param") ||
			strings.Contains(lower, "wlan") ||
			strings.Contains(lower, "usercfg") ||
			strings.Contains(lower, "calib") ||
			strings.Contains(lower, "bbt")
		flagsRaw := readTrim(filepath.Join("/sys/class/mtd", dev, "flags"))
		flags, _ := strconv.ParseUint(strings.TrimPrefix(flagsRaw, "0x"), 16, 64)
		// MTD_WRITEABLE = 0x400
		ro := flagsRaw != "" && (flags&0x400) == 0
		out = append(out, model.MTDPartition{
			Dev:       dev,
			Name:      name,
			SizeBytes: sizeVal,
			ReadOnly:  ro,
			Protected: protected,
		})
	}
	return out
}

func readUBIHealth() model.UBIHealth {
	base := "/sys/class/ubi/ubi0"
	if _, err := os.Stat(base); err != nil {
		return model.UBIHealth{Available: false}
	}
	bad, _ := strconv.Atoi(readTrim(filepath.Join(base, "bad_peb_count")))
	maxEC, _ := strconv.Atoi(readTrim(filepath.Join(base, "max_ec")))
	totalEB, _ := strconv.ParseUint(readTrim(filepath.Join(base, "total_eraseblocks")), 10, 64)
	availEB, _ := strconv.ParseUint(readTrim(filepath.Join(base, "avail_eraseblocks")), 10, 64)
	ebSize, _ := strconv.ParseUint(readTrim(filepath.Join(base, "eraseblock_size")), 10, 64)
	totalBytes := totalEB * ebSize
	var usedBytes uint64
	if totalEB >= availEB {
		usedBytes = (totalEB - availEB) * ebSize
	}
	return model.UBIHealth{
		Available:   true,
		VolumeName:  "ubi0",
		UsedBytes:   usedBytes,
		TotalBytes:  totalBytes,
		BadPEBCount: bad,
		MaxEraseCnt: maxEC,
	}
}

func readUint64File(path string) uint64 {
	v, _ := strconv.ParseUint(readTrim(path), 10, 64)
	return v
}
