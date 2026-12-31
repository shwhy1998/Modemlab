package config

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"math/big"
	"net"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"modemlab/internal/model"
)

// CmdRunner executes an external command via argument array (never sh -c).
type CmdRunner func(name string, args ...string) (string, error)

type Store struct {
	mock bool

	run                CmdRunner
	iptvInitPath       string
	sysfsDir           string
	authKeysPath       string
	sysupgradeConfPath string
	configPath         string
	ledsDir            string
	cpufreqDir         string

	mu         sync.RWMutex
	mockPON    model.PONConfig
	mockBridge model.BridgePageConfig
	mockNTP    model.NTPConfig
	mockSSH    model.SSHConfig
	mockPHY    map[string]model.PortPHYConfig
	mockHW     model.HardwareConfig
}

func NewStore(mock bool) *Store {
	return &Store{
		mock:               mock,
		run:                defaultCmdRunner,
		iptvInitPath:       "/etc/init.d/iptv-mcast-iso",
		sysfsDir:           "/sys/module/npu_pon/parameters",
		authKeysPath:       "/etc/dropbear/authorized_keys",
		sysupgradeConfPath: "/etc/sysupgrade.conf",
		configPath:         "/etc/config/modemlab",
		ledsDir:            "/sys/class/leds",
		cpufreqDir:         "/sys/devices/system/cpu/cpufreq/policy0",
		mockPON: model.PONConfig{
			Mode:            "10gepon_asym",
			OperatorID:      "CTC",
			OAMOperator:     "ctc",
			LOID:            "0000000000",
			SerialNumber:    "AABBCCDDEEFF",
			PONMAC:          "00:11:22:33:44:55",
			EPONAuthMode:    "auto",
			CTCOUI:          "111111",
			VendorID:        "ZTEG",
			EquipmentID:     "ZXHN F7005TV3",
			HardwareVersion: "V1.1",
			DDMRxOffset:     "0",
			DDMTxOffset:     "0",
		},
		mockBridge: model.BridgePageConfig{
			Bridges: []model.BridgeRule{
				{
					Name:         "br-lan",
					Kind:         "broadband",
					Enabled:      true,
					PONMode:      "untagged",
					LANPorts:     []string{"lan1"},
					LANMode:      "untagged",
					IGMPSnooping: false,
				},
				{
					Name:         "br-iptv",
					Kind:         "iptv",
					Enabled:      true,
					PONMode:      "vlan",
					PONVLAN:      85,
					McastVLAN:    51,
					LANPorts:     []string{"lan1"},
					LANMode:      "vlan",
					LANVLAN:      85,
					IGMPSnooping: false,
				},
			},
			Offload: model.OffloadConfig{
				EPONUntagged: true,
				GPONUntagged: false,
			},
			Management: model.ManagementConfig{
				BridgeName: "br-lan",
				IPAddr:     "192.168.1.1",
				Netmask:    "255.255.255.0",
			},
		},
		mockNTP: model.NTPConfig{
			Enabled: true,
			Servers: []string{"192.168.1.2"},
		},
		mockSSH: model.SSHConfig{
			Enabled:          true,
			Port:             22,
			PasswordAuth:     true,
			RootPasswordAuth: true,
			Interface:        "lan",
			IdleTimeout:      0,
			GatewayPorts:     false,
			AuthorizedKeys:   []string{},
		},
		mockPHY: map[string]model.PortPHYConfig{},
		mockHW: model.HardwareConfig{
			Governor:     "schedutil",
			LEDNightMode: false,
		},
	}
}

func (s *Store) GetPON() model.PONConfig {
	if s.mock {
		s.mu.RLock()
		defer s.mu.RUnlock()
		return s.mockPON
	}
	return model.PONConfig{
		Mode:             uciGet("pon.main.mode", "10gepon_asym"),
		OperatorID:       uciGet("pon.main.operator_id", "CTC"),
		OAMOperator:      uciGet("pon.main.oam_operator", "ctc"),
		LOID:             uciGet("pon.main.loid", ""),
		LOIDPassword:     uciGet("pon.main.loid_password", ""),
		SerialNumber:     uciGet("pon.main.serial_number", ""),
		PLOAMPass:        firstNonEmptyUCI("pon.main.registration_id", "pon.main.regid", "pon.main.ploam_password"),
		PONMAC:           readRealPONMAC(),
		EPONAuthMode:     uciGet("pon.main.epon_auth_mode", ""),
		CTCOUI:           uciGet("pon.main.ctc_oui", ""),
		ONUModel:         uciGet("pon.main.onu_model", ""),
		VendorID:         uciGet("pon.main.vendor_id", ""),
		EquipmentID:      uciGet("pon.main.equipment_id", ""),
		HardwareVersion:  uciGet("pon.main.hardware_version", ""),
		SoftwareVersionA: uciGet("pon.main.software_version_a", ""),
		SoftwareVersionB: uciGet("pon.main.software_version_b", ""),
		DDMRxOffset:      uciGet("pon.main.ddm_rx_offset", ""),
		DDMTxOffset:      uciGet("pon.main.ddm_tx_offset", ""),
		OMCCVersion:      uciGet("pon.main.omcc_version", ""),
		EnhSecMode:       uciGet("pon.main.enh_sec_mode", ""),
		McastGEM:         uciGet("pon.main.mcast_gem", ""),
	}
}

func readRealPONMAC() string {
	if out, err := runUCI("show", "network"); err == nil {
		if _, mac := parsePONDeviceFromNetworkUCI(out); mac != "" {
			return mac
		}
	}
	if raw, err := os.ReadFile("/sys/class/net/pon/address"); err == nil {
		return strings.TrimSpace(string(raw))
	}
	return ""
}

func parsePONDeviceFromNetworkUCI(out string) (section, mac string) {
	type devInfo struct {
		name   string
		mac    string
		isType bool
	}
	devs := make(map[string]*devInfo)
	var order []string
	ensure := func(sec string) *devInfo {
		d, ok := devs[sec]
		if !ok {
			d = &devInfo{}
			devs[sec] = d
			order = append(order, sec)
		}
		return d
	}
	lines := strings.Split(out, "\n")
	for _, line := range lines {
		line = strings.TrimSpace(line)
		eq := strings.IndexByte(line, '=')
		if eq < 0 {
			continue
		}
		parts := strings.Split(line[:eq], ".")
		rhs := strings.Trim(line[eq+1:], "'\"")
		if len(parts) == 2 && parts[0] == "network" && rhs == "device" {
			ensure(parts[1]).isType = true
		}
	}
	for _, line := range lines {
		line = strings.TrimSpace(line)
		eq := strings.IndexByte(line, '=')
		if eq < 0 {
			continue
		}
		parts := strings.Split(line[:eq], ".")
		rhs := strings.Trim(line[eq+1:], "'\"")
		if len(parts) < 3 || parts[0] != "network" {
			continue
		}
		d, ok := devs[parts[1]]
		if !ok {
			continue
		}
		switch parts[2] {
		case "name":
			d.name = rhs
		case "macaddr":
			d.mac = rhs
		}
	}
	for _, sec := range order {
		d := devs[sec]
		if d.name == "pon" {
			return sec, d.mac
		}
	}
	return "", ""
}

func isPONOffloadSlot(sl model.PPUSlot) bool {
	mode := strings.ToLower(strings.TrimSpace(sl.Mode))
	pon := strings.TrimSpace(sl.PONDev)
	return mode != "local" && pon != "" && pon != "-"
}

func (s *Store) GetBridge(ppu model.PPUStatus) model.BridgePageConfig {
	var cfg model.BridgePageConfig
	if s.mock {
		s.mu.RLock()
		cfg = s.mockBridge
		cfg.Bridges = append([]model.BridgeRule(nil), s.mockBridge.Bridges...)
		s.mu.RUnlock()
	} else {
		cfg = s.readRealBridge()
	}

	slotByBr := make(map[string]model.PPUSlot, len(ppu.Slots))
	for _, sl := range ppu.Slots {
		if isPONOffloadSlot(sl) {
			slotByBr[sl.Bridge] = sl
		}
	}
	for i := range cfg.Bridges {
		if sl, ok := slotByBr[cfg.Bridges[i].Name]; ok {
			cfg.Bridges[i].PPUHit = true
			cfg.Bridges[i].PPUSlot = fmt.Sprintf("slot[%d] %s", sl.Index, sl.Mode)
		}
	}
	return cfg
}

func (s *Store) readRealBridge() model.BridgePageConfig {
	eponUntagged := readBoolParam("/sys/module/npu_pon/parameters/l2br_epon_untagged")
	gponUntagged := readBoolParam("/sys/module/npu_pon/parameters/l2br_gpon_untagged")
	mgmt := model.ManagementConfig{
		BridgeName: uciGet("network.lan.device", "br-lan"),
		IPAddr:     uciGet("network.lan.ipaddr", "192.168.1.1"),
		Netmask:    uciGet("network.lan.netmask", "255.255.255.0"),
		Gateway:    uciGet("network.lan.gateway", ""),
	}
	out, err := runUCI("show", "network")
	if err != nil {
		return model.BridgePageConfig{
			Offload: model.OffloadConfig{
				EPONUntagged: eponUntagged,
				GPONUntagged: gponUntagged,
			},
			Management: mgmt,
		}
	}
	return parseRealBridgeUCI(out, eponUntagged, gponUntagged, mgmt)
}

func parseRealBridgeUCI(out string, eponUntagged, gponUntagged bool, mgmt model.ManagementConfig) model.BridgePageConfig {
	cfg := model.BridgePageConfig{
		Offload: model.OffloadConfig{
			EPONUntagged: eponUntagged,
			GPONUntagged: gponUntagged,
		},
		Management: mgmt,
	}

	type rawDev struct {
		name         string
		devType      string
		ports        []string
		igmpSnooping bool
		mtu          int
		macAddr      string
	}
	devs := make(map[string]*rawDev)
	var order []string
	ensureDev := func(sec string) *rawDev {
		d, ok := devs[sec]
		if !ok {
			d = &rawDev{}
			devs[sec] = d
			order = append(order, sec)
		}
		return d
	}

	lines := strings.Split(out, "\n")
	// Pass 1: discover all UCI device sections (both anonymous @device[N] and named sections like iptv_br).
	for _, line := range lines {
		line = strings.TrimSpace(line)
		eq := strings.IndexByte(line, '=')
		if eq < 0 {
			continue
		}
		lhs := line[:eq]
		rhs := strings.Trim(line[eq+1:], "'\"")
		parts := strings.Split(lhs, ".")
		if len(parts) == 2 && parts[0] == "network" && rhs == "device" {
			ensureDev(parts[1])
		}
	}

	// Pass 2: populate attributes for discovered device sections (and legacy @device[N] snippets).
	for _, line := range lines {
		line = strings.TrimSpace(line)
		eq := strings.IndexByte(line, '=')
		if eq < 0 {
			continue
		}
		lhs := line[:eq]
		rhs := strings.Trim(line[eq+1:], "'\"")
		parts := strings.Split(lhs, ".")
		if len(parts) < 3 || parts[0] != "network" {
			continue
		}
		sec := parts[1]
		opt := parts[2]
		d, ok := devs[sec]
		if !ok {
			if strings.HasPrefix(sec, "@device[") {
				d = ensureDev(sec)
			} else {
				continue
			}
		}
		switch opt {
		case "name":
			d.name = rhs
		case "type":
			d.devType = rhs
		case "ports":
			for _, p := range strings.Fields(strings.ReplaceAll(rhs, "'", " ")) {
				p = strings.TrimSpace(p)
				if p != "" {
					d.ports = append(d.ports, p)
				}
			}
		case "igmp_snooping":
			d.igmpSnooping = rhs == "1"
		case "mtu":
			if v, err := strconv.Atoi(rhs); err == nil && v >= 576 && v <= 9000 {
				d.mtu = v
			}
		case "macaddr":
			d.macAddr = rhs
		}
	}

	for _, sec := range order {
		d := devs[sec]
		if d.name == "" || (d.devType != "bridge" && !strings.HasPrefix(d.name, "br-")) {
			continue
		}
		rule := model.BridgeRule{
			Name:         d.name,
			Enabled:      true,
			PONMode:      "untagged",
			LANMode:      "untagged",
			IGMPSnooping: d.igmpSnooping,
			MTU:          d.mtu,
			MACAddr:      d.macAddr,
		}
		var ponVLANs []int
		hasUntaggedPON := false
		for _, p := range d.ports {
			switch {
			case p == "pon":
				hasUntaggedPON = true
			case strings.HasPrefix(p, "pon."):
				if vid, err := strconv.Atoi(strings.TrimPrefix(p, "pon.")); err == nil {
					ponVLANs = append(ponVLANs, vid)
				}
			case strings.HasPrefix(p, "lan"):
				if idx := strings.IndexByte(p, '.'); idx > 0 {
					rule.LANPorts = append(rule.LANPorts, p[:idx])
					rule.LANMode = "vlan"
					if vid, err := strconv.Atoi(p[idx+1:]); err == nil {
						rule.LANVLAN = vid
					}
				} else {
					rule.LANPorts = append(rule.LANPorts, p)
				}
			}
		}
		// buildBridgeMembers writes the primary PON endpoint before multicast.
		// LAN tags are independent and cannot identify the primary VLAN.
		if !hasUntaggedPON && len(ponVLANs) > 0 {
			rule.PONMode = "vlan"
			rule.PONVLAN = ponVLANs[0]
			ponVLANs = ponVLANs[1:]
		}
		if len(ponVLANs) > 0 {
			rule.McastVLAN = ponVLANs[0]
		}
		cfg.Bridges = append(cfg.Bridges, rule)
	}
	return cfg
}

var (
	validPONModes = map[string]bool{
		"10gepon_asym": true,
		"xgpon":        true,
		"epon":         true,
		"gpon":         true,
	}
	validBridgeRe    = regexp.MustCompile(`^br-[a-zA-Z0-9_-]{1,12}$`)
	validLANPortRe   = regexp.MustCompile(`^lan[1-4]$`)
	validNTPServerRe = regexp.MustCompile(`^[a-zA-Z0-9._:-]+$`)
)

func hasUnsafeChars(s string) bool {
	for _, r := range s {
		if r == '\'' || r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

func isValidVLAN(vid int) bool {
	return vid >= 1 && vid <= 4094
}

func isValidIPv4(s string) bool {
	ip := net.ParseIP(strings.TrimSpace(s))
	return ip != nil && ip.To4() != nil
}

func isValidIPv4Netmask(s string) bool {
	ip := net.ParseIP(strings.TrimSpace(s))
	if ip == nil {
		return false
	}
	ip4 := ip.To4()
	if ip4 == nil {
		return false
	}
	mask := net.IPv4Mask(ip4[0], ip4[1], ip4[2], ip4[3])
	ones, bits := mask.Size()
	return bits == 32 && ones >= 1 && ones <= 32
}

var (
	validHex6Re   = regexp.MustCompile(`^[0-9A-Fa-f]{6}$`)
	validVendorRe = regexp.MustCompile(`^[A-Za-z0-9]{4}$`)
	validEquipRe  = regexp.MustCompile(`^[A-Za-z0-9._ -]{1,20}$`)
	validVerRe    = regexp.MustCompile(`^[A-Za-z0-9._-]{1,14}$`)
	validOnuModRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,4}$`)
	validDdmOffRe = regexp.MustCompile(`^[+-]?(?:\d+(?:\.\d{1,2})?|\.\d{1,2})$`)
	validEponAuth = map[string]bool{"": true, "auto": true, "loid": true, "mac": true}
	validOmccVer  = map[string]bool{"": true, "0x86": true, "0xa0": true, "0xb0": true, "0xb4": true, "0xc0": true}
	validEnhSec   = map[string]bool{"": true, "auto": true, "itu-hmac-sha256": true, "itu": true, "zte": true}
	validMcastGEM = map[string]bool{"": true, "auto": true, "on": true, "off": true}
)

func validateDDMOffset(name, val string) error {
	if val == "" {
		return nil
	}
	if !validDdmOffRe.MatchString(val) {
		return fmt.Errorf("%s 格式非法，请输入 -20 到 +20 之间的数值（最多两位小数）", name)
	}
	f, err := strconv.ParseFloat(val, 64)
	if err != nil || f < -20 || f > 20 {
		return fmt.Errorf("%s 超出范围（允许 -20 ~ +20 dB）", name)
	}
	return nil
}

func (s *Store) PlanPON(cfg model.PONConfig) ([]string, error) {
	if !validPONModes[cfg.Mode] {
		return nil, fmt.Errorf("不支持的 PON 制式：%q（F7005TV3 仅支持 10gepon_asym / xgpon / epon / gpon）", cfg.Mode)
	}
	for name, val := range map[string]string{
		"operator_id":        cfg.OperatorID,
		"oam_operator":       cfg.OAMOperator,
		"loid":               cfg.LOID,
		"loid_password":      cfg.LOIDPassword,
		"serial_number":      cfg.SerialNumber,
		"ploam_password":     cfg.PLOAMPass,
		"pon_mac":            cfg.PONMAC,
		"epon_auth_mode":     cfg.EPONAuthMode,
		"ctc_oui":            cfg.CTCOUI,
		"onu_model":          cfg.ONUModel,
		"vendor_id":          cfg.VendorID,
		"equipment_id":       cfg.EquipmentID,
		"hardware_version":   cfg.HardwareVersion,
		"software_version_a": cfg.SoftwareVersionA,
		"software_version_b": cfg.SoftwareVersionB,
		"ddm_rx_offset":      cfg.DDMRxOffset,
		"ddm_tx_offset":      cfg.DDMTxOffset,
		"omcc_version":       cfg.OMCCVersion,
		"enh_sec_mode":       cfg.EnhSecMode,
		"mcast_gem":          cfg.McastGEM,
	} {
		if hasUnsafeChars(val) {
			return nil, fmt.Errorf("字段 %s 包含非法单引号或控制字符", name)
		}
	}
	if cfg.PONMAC != "" {
		hw, err := net.ParseMAC(cfg.PONMAC)
		if err != nil || len(hw) != 6 {
			return nil, fmt.Errorf("PON MAC 地址格式非法：%q", cfg.PONMAC)
		}
	}
	if !validEponAuth[cfg.EPONAuthMode] {
		return nil, fmt.Errorf("不支持的 EPON 认证模式：%q", cfg.EPONAuthMode)
	}
	if cfg.CTCOUI != "" && !validHex6Re.MatchString(cfg.CTCOUI) {
		return nil, fmt.Errorf("CTC OUI 须为 6 位十六进制字符（如 111111）：%q", cfg.CTCOUI)
	}
	if cfg.ONUModel != "" && !validOnuModRe.MatchString(cfg.ONUModel) {
		return nil, fmt.Errorf("EPON 短型号长度须为 1~4 位安全字符：%q", cfg.ONUModel)
	}
	if cfg.VendorID != "" && !validVendorRe.MatchString(cfg.VendorID) {
		return nil, fmt.Errorf("Vendor ID 须为 4 位字母或数字：%q", cfg.VendorID)
	}
	if cfg.EquipmentID != "" && !validEquipRe.MatchString(cfg.EquipmentID) {
		return nil, fmt.Errorf("设备型号须为 1~20 位 ASCII 字符：%q", cfg.EquipmentID)
	}
	for name, val := range map[string]string{
		"hardware_version":   cfg.HardwareVersion,
		"software_version_a": cfg.SoftwareVersionA,
		"software_version_b": cfg.SoftwareVersionB,
	} {
		if val != "" && !validVerRe.MatchString(val) {
			return nil, fmt.Errorf("字段 %s 须为 1~14 位字母数字或 . _ -：%q", name, val)
		}
	}
	if err := validateDDMOffset("接收光功率偏移", cfg.DDMRxOffset); err != nil {
		return nil, err
	}
	if err := validateDDMOffset("发射光功率偏移", cfg.DDMTxOffset); err != nil {
		return nil, err
	}
	if !validOmccVer[cfg.OMCCVersion] {
		return nil, fmt.Errorf("不支持的 OMCC 版本：%q", cfg.OMCCVersion)
	}
	if !validEnhSec[cfg.EnhSecMode] {
		return nil, fmt.Errorf("不支持的增强安全模式：%q", cfg.EnhSecMode)
	}
	if !validMcastGEM[cfg.McastGEM] {
		return nil, fmt.Errorf("不支持的组播 GEM 策略：%q", cfg.McastGEM)
	}

	isGPON := cfg.Mode == "gpon" || cfg.Mode == "xgpon"
	steps := []string{
		fmt.Sprintf("uci set pon.main.mode='%s'", cfg.Mode),
		fmt.Sprintf("uci set pon.main.operator_id='%s'", cfg.OperatorID),
		fmt.Sprintf("uci set pon.main.oam_operator='%s'", cfg.OAMOperator),
	}
	appendOpt := func(key, val string) {
		if val != "" {
			steps = append(steps, fmt.Sprintf("uci set pon.main.%s='%s'", key, val))
		}
	}
	appendOpt("loid", cfg.LOID)
	if cfg.LOIDPassword != "" {
		steps = append(steps, "uci set pon.main.loid_password='***'")
	}
	appendOpt("serial_number", cfg.SerialNumber)
	if cfg.PLOAMPass != "" && isGPON {
		steps = append(steps, "uci set pon.main.registration_id='***'")
	}
	if !isGPON {
		appendOpt("epon_auth_mode", cfg.EPONAuthMode)
		appendOpt("ctc_oui", cfg.CTCOUI)
		appendOpt("onu_model", cfg.ONUModel)
	} else {
		appendOpt("omcc_version", cfg.OMCCVersion)
		appendOpt("enh_sec_mode", cfg.EnhSecMode)
		appendOpt("mcast_gem", cfg.McastGEM)
	}
	appendOpt("vendor_id", cfg.VendorID)
	appendOpt("equipment_id", cfg.EquipmentID)
	appendOpt("hardware_version", cfg.HardwareVersion)
	appendOpt("software_version_a", cfg.SoftwareVersionA)
	appendOpt("software_version_b", cfg.SoftwareVersionB)
	appendOpt("ddm_rx_offset", cfg.DDMRxOffset)
	appendOpt("ddm_tx_offset", cfg.DDMTxOffset)
	if cfg.PONMAC != "" {
		ponSec := "pon_dev"
		if !s.mock {
			if out, err := runUCI("show", "network"); err == nil {
				if sec, _ := parsePONDeviceFromNetworkUCI(out); sec != "" {
					ponSec = sec
				}
			}
		}
		steps = append(steps,
			fmt.Sprintf("uci set network.%s.macaddr='%s'", ponSec, cfg.PONMAC),
			"uci commit network",
		)
	}
	steps = append(steps, "uci commit pon", "/etc/init.d/zte-pond restart")
	return steps, nil
}

func (s *Store) PlanBridge(cfg model.BridgePageConfig) ([]string, error) {
	if len(cfg.Bridges) == 0 {
		return nil, fmt.Errorf("至少需要保留一条网桥规则")
	}
	if !isValidIPv4(cfg.Management.IPAddr) {
		return nil, fmt.Errorf("管理 IP 格式非法：%q", cfg.Management.IPAddr)
	}
	if !isValidIPv4Netmask(cfg.Management.Netmask) {
		return nil, fmt.Errorf("管理子网掩码格式非法：%q", cfg.Management.Netmask)
	}
	if cfg.Management.Gateway != "" && !isValidIPv4(cfg.Management.Gateway) {
		return nil, fmt.Errorf("管理网关 IP 格式非法：%q", cfg.Management.Gateway)
	}
	var steps []string
	sections := make(map[string]string, len(cfg.Bridges))
	usedPONEndpoints := make(map[string]string, len(cfg.Bridges))
	usedLANEndpoints := make(map[string]string, len(cfg.Bridges)*2)
	for _, b := range cfg.Bridges {
		if !validBridgeRe.MatchString(b.Name) {
			return nil, fmt.Errorf("网桥名称非法（br- 后须有 1 至 12 位字母、数字、下划线或连字符）：%q", b.Name)
		}
		section := sanitizeUCISectionName(b.Name)
		if prev, exists := sections[section]; exists {
			if prev == b.Name {
				return nil, fmt.Errorf("网桥名称重复：%q", b.Name)
			}
			return nil, fmt.Errorf("网桥 %s 与 %s 的配置段名称冲突，连字符会转为下划线", prev, b.Name)
		}
		sections[section] = b.Name
		if b.MTU != 0 && (b.MTU < 576 || b.MTU > 9000) {
			return nil, fmt.Errorf("网桥 %s 的 MTU 必须在 576..9000 范围内", b.Name)
		}
		if mac := strings.TrimSpace(b.MACAddr); mac != "" {
			if hasUnsafeChars(mac) {
				return nil, fmt.Errorf("网桥 %s 的 MAC 地址包含非法字符：%q", b.Name, b.MACAddr)
			}
			hw, err := net.ParseMAC(mac)
			if err != nil || len(hw) != 6 {
				return nil, fmt.Errorf("网桥 %s 的 MAC 地址格式非法：%q", b.Name, b.MACAddr)
			}
		}

		if len(b.LANPorts) == 0 {
			return nil, fmt.Errorf("网桥 %s 至少选择一个 LAN 口", b.Name)
		}
		seenLocalPort := make(map[string]bool, len(b.LANPorts))
		for _, lp := range b.LANPorts {
			if !validLANPortRe.MatchString(lp) {
				return nil, fmt.Errorf("网桥 %s 仅支持 lan1 至 lan4：%q", b.Name, lp)
			}
			if seenLocalPort[lp] {
				return nil, fmt.Errorf("网桥 %s 存在重复网口：%s", b.Name, lp)
			}
			seenLocalPort[lp] = true
		}

		var members []string
		var ponEp string
		switch b.PONMode {
		case "vlan":
			if !isValidVLAN(b.PONVLAN) {
				return nil, fmt.Errorf("网桥 %s 的光纤 VLAN 必须在 1..4094 范围内", b.Name)
			}
			ponEp = fmt.Sprintf("pon.%d", b.PONVLAN)
			members = append(members, ponEp)
		case "untagged", "":
			if b.PONVLAN != 0 && !isValidVLAN(b.PONVLAN) {
				return nil, fmt.Errorf("网桥 %s 的光纤 VLAN 超出有效范围：%d", b.Name, b.PONVLAN)
			}
			ponEp = "pon"
			members = append(members, ponEp)
		default:
			return nil, fmt.Errorf("网桥 %s 的 PON 模式非法：%q", b.Name, b.PONMode)
		}
		if prev, exists := usedPONEndpoints[ponEp]; exists {
			return nil, fmt.Errorf("光口入站冲突：%s 同时被 %s 与 %s 使用", ponEp, prev, b.Name)
		}
		usedPONEndpoints[ponEp] = b.Name

		if b.McastVLAN != 0 {
			if b.PONMode != "vlan" {
				return nil, fmt.Errorf("网桥 %s 仅在光口 VLAN 模式下支持组播 VLAN", b.Name)
			}
			if !isValidVLAN(b.McastVLAN) {
				return nil, fmt.Errorf("网桥 %s 的组播 VLAN 必须在 1..4094 范围内", b.Name)
			}
			mcastEp := fmt.Sprintf("pon.%d", b.McastVLAN)
			if prev, exists := usedPONEndpoints[mcastEp]; exists {
				return nil, fmt.Errorf("光口入站冲突：%s 已被 %s 使用，不能作为 %s 的组播端口", mcastEp, prev, b.Name)
			}
			usedPONEndpoints[mcastEp] = b.Name
			members = append(members, mcastEp)
		}

		switch b.LANMode {
		case "vlan":
			if !isValidVLAN(b.LANVLAN) {
				return nil, fmt.Errorf("网桥 %s 的网口 VLAN 必须在 1..4094 范围内", b.Name)
			}
			for _, lp := range b.LANPorts {
				ep := fmt.Sprintf("%s.%d", lp, b.LANVLAN)
				if prev, exists := usedLANEndpoints[ep]; exists {
					return nil, fmt.Errorf("网口冲突：%s 同时被 %s 与 %s 使用（同物理口须换口或使用不同 VLAN）", ep, prev, b.Name)
				}
				usedLANEndpoints[ep] = b.Name
				members = append(members, ep)
			}
		case "untagged", "":
			if b.LANVLAN != 0 && !isValidVLAN(b.LANVLAN) {
				return nil, fmt.Errorf("网桥 %s 的网口 VLAN 超出有效范围：%d", b.Name, b.LANVLAN)
			}
			for _, lp := range b.LANPorts {
				if prev, exists := usedLANEndpoints[lp]; exists {
					return nil, fmt.Errorf("网口冲突：%s 同时被 %s 与 %s 使用（同物理口须换口或使用不同 VLAN）", lp, prev, b.Name)
				}
				usedLANEndpoints[lp] = b.Name
				members = append(members, lp)
			}
		default:
			return nil, fmt.Errorf("网桥 %s 的 LAN 模式非法：%q", b.Name, b.LANMode)
		}

		steps = append(steps, fmt.Sprintf("配置网桥 %s: ports=[%s] igmp_snooping=%v", b.Name, strings.Join(members, ", "), b.IGMPSnooping))
		if b.McastVLAN > 0 && b.PONVLAN > 0 {
			steps = append(steps, fmt.Sprintf("组播隔离 %s: pon.%d(learning=0,unicast_flood=0) + nft drop pon.%d<->pon.%d", b.Name, b.McastVLAN, b.McastVLAN, b.PONVLAN))
		}
	}

	if cfg.Management.BridgeName != "br-lan" || sections[sanitizeUCISectionName("br-lan")] != "br-lan" {
		return nil, fmt.Errorf("须保留管理网桥 br-lan")
	}

	eponFlag := "N"
	if cfg.Offload.EPONUntagged {
		eponFlag = "Y"
	}
	gponFlag := "N"
	if cfg.Offload.GPONUntagged {
		gponFlag = "Y"
	}
	steps = append(steps,
		fmt.Sprintf("echo %s > /sys/module/npu_pon/parameters/l2br_epon_untagged", eponFlag),
		fmt.Sprintf("echo %s > /sys/module/npu_pon/parameters/l2br_gpon_untagged", gponFlag),
	)
	steps = append(steps,
		fmt.Sprintf("管理网络: %s %s/%s", cfg.Management.BridgeName, cfg.Management.IPAddr, cfg.Management.Netmask),
		"备份当前配置，写入或重载失败时恢复",
	)
	return steps, nil
}

func (s *Store) GetNTP() model.NTPConfig {
	if s.mock {
		s.mu.RLock()
		defer s.mu.RUnlock()
		return model.NTPConfig{
			Enabled: s.mockNTP.Enabled,
			Servers: append([]string(nil), s.mockNTP.Servers...),
		}
	}
	enabled := uciGet("system.ntp.enabled", "1") != "0"
	rawServers := uciGet("system.ntp.server", "")
	var servers []string
	for _, srv := range strings.Fields(rawServers) {
		srv = strings.Trim(srv, "'\"")
		if srv != "" {
			servers = append(servers, srv)
		}
	}
	return model.NTPConfig{
		Enabled: enabled,
		Servers: servers,
	}
}

func (s *Store) PlanNTP(cfg model.NTPConfig) ([]string, error) {
	var cleaned []string
	for _, srv := range cfg.Servers {
		srv = strings.TrimSpace(srv)
		if srv == "" {
			continue
		}
		if hasUnsafeChars(srv) || !validNTPServerRe.MatchString(srv) {
			return nil, fmt.Errorf("NTP 服务器地址包含非法字符：%q", srv)
		}
		cleaned = append(cleaned, srv)
	}
	if cfg.Enabled && len(cleaned) == 0 {
		return nil, fmt.Errorf("启用 NTP 时至少需要填写一个有效的服务器地址")
	}
	if !cfg.Enabled {
		return []string{
			"uci set system.ntp.enabled='0'",
			"uci commit system",
			"/etc/init.d/sysntpd restart",
		}, nil
	}
	steps := []string{
		"uci set system.ntp.enabled='1'",
		"uci delete system.ntp.server 2>/dev/null || true",
	}
	for _, srv := range cleaned {
		steps = append(steps, fmt.Sprintf("uci add_list system.ntp.server='%s'", srv))
	}
	steps = append(steps, "uci commit system", "/etc/init.d/sysntpd restart")
	return steps, nil
}

func (s *Store) SaveMockPON(cfg model.PONConfig) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if cfg.LOIDPassword == "" {
		cfg.LOIDPassword = s.mockPON.LOIDPassword
	}
	if cfg.PLOAMPass == "" {
		cfg.PLOAMPass = s.mockPON.PLOAMPass
	}
	s.mockPON = cfg
}

func (s *Store) SaveMockBridge(cfg model.BridgePageConfig) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.mockBridge = cfg
}

func (s *Store) SaveMockNTP(cfg model.NTPConfig) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.mockNTP = model.NTPConfig{
		Enabled: cfg.Enabled,
		Servers: append([]string(nil), cfg.Servers...),
	}
}

// SetAuthKeysPath overrides the authorized_keys file path (for unit testing).
func (s *Store) SetAuthKeysPath(path string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if path != "" {
		s.authKeysPath = path
	}
}

func (s *Store) getAuthKeysPath() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.authKeysPath == "" {
		return "/etc/dropbear/authorized_keys"
	}
	return s.authKeysPath
}

// SetSysupgradeConfPath overrides /etc/sysupgrade.conf (for unit testing).
func (s *Store) SetSysupgradeConfPath(path string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if path != "" {
		s.sysupgradeConfPath = path
	}
}

func (s *Store) getSysupgradeConfPath() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.sysupgradeConfPath == "" {
		return "/etc/sysupgrade.conf"
	}
	return s.sysupgradeConfPath
}

func (s *Store) SaveMockSSH(cfg model.SSHConfig) {
	s.mu.Lock()
	defer s.mu.Unlock()
	keys := make([]string, len(cfg.AuthorizedKeys))
	copy(keys, cfg.AuthorizedKeys)
	s.mockSSH = model.SSHConfig{
		Enabled:          cfg.Enabled,
		Port:             cfg.Port,
		PasswordAuth:     cfg.PasswordAuth,
		RootPasswordAuth: cfg.RootPasswordAuth,
		Interface:        cfg.Interface,
		IdleTimeout:      cfg.IdleTimeout,
		GatewayPorts:     cfg.GatewayPorts,
		AuthorizedKeys:   keys,
	}
}

// ParseDropbearUCI parses `uci show dropbear` output, preferring dropbear.main and falling back to @dropbear[0].
func ParseDropbearUCI(raw string) (string, model.SSHConfig) {
	cfg := model.SSHConfig{
		Enabled:          true,
		Port:             22,
		PasswordAuth:     true,
		RootPasswordAuth: true,
		Interface:        "lan",
		AuthorizedKeys:   []string{},
	}
	sections := make(map[string]map[string]string)
	var order []string
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		eq := strings.IndexByte(line, '=')
		if eq < 0 {
			continue
		}
		key := strings.TrimSpace(line[:eq])
		val := strings.Trim(strings.TrimSpace(line[eq+1:]), "'\"")
		parts := strings.Split(key, ".")
		if len(parts) < 2 || parts[0] != "dropbear" {
			continue
		}
		sec := parts[1]
		if len(parts) == 2 && val == "dropbear" {
			if _, ok := sections[sec]; !ok {
				sections[sec] = make(map[string]string)
				order = append(order, sec)
			}
			continue
		}
		if len(parts) == 3 {
			if _, ok := sections[sec]; !ok {
				sections[sec] = make(map[string]string)
				order = append(order, sec)
			}
			sections[sec][parts[2]] = val
		}
	}

	targetSec := "main"
	if _, ok := sections["main"]; ok {
		targetSec = "main"
	} else if len(order) > 0 {
		targetSec = order[0]
	} else {
		return "@dropbear[0]", cfg
	}

	vals := sections[targetSec]
	parseBoolOff := func(v string) bool {
		l := strings.ToLower(strings.TrimSpace(v))
		return l != "0" && l != "off" && l != "false" && l != "no"
	}
	if v, ok := vals["enable"]; ok {
		cfg.Enabled = parseBoolOff(v)
	}
	if v, ok := vals["Port"]; ok {
		if p, err := strconv.Atoi(v); err == nil && p >= 1 && p <= 65535 {
			cfg.Port = p
		}
	} else if v, ok := vals["port"]; ok {
		if p, err := strconv.Atoi(v); err == nil && p >= 1 && p <= 65535 {
			cfg.Port = p
		}
	}
	if v, ok := vals["PasswordAuth"]; ok {
		cfg.PasswordAuth = parseBoolOff(v)
	}
	if v, ok := vals["RootPasswordAuth"]; ok {
		cfg.RootPasswordAuth = parseBoolOff(v)
	}
	if v, ok := vals["Interface"]; ok && strings.TrimSpace(v) != "" {
		cfg.Interface = strings.TrimSpace(v)
	} else {
		cfg.Interface = "all"
	}
	if v, ok := vals["IdleTimeout"]; ok {
		if t, err := strconv.Atoi(v); err == nil && t >= 0 && t <= 86400 {
			cfg.IdleTimeout = t
		}
	}
	if v, ok := vals["GatewayPorts"]; ok {
		cfg.GatewayPorts = parseBoolOff(v)
	}
	return targetSec, cfg
}

func readAuthorizedKeys(path string) []string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return []string{}
	}
	keys := []string{}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		keys = append(keys, line)
	}
	return keys
}

func (s *Store) detectDropbearSection() string {
	if s.mock {
		return "main"
	}
	out, err := s.execCmd("uci", "show", "dropbear")
	if err != nil {
		return "@dropbear[0]"
	}
	sec, _ := ParseDropbearUCI(out)
	return sec
}

func (s *Store) GetSSH() model.SSHConfig {
	if s.mock {
		s.mu.RLock()
		defer s.mu.RUnlock()
		keys := make([]string, len(s.mockSSH.AuthorizedKeys))
		copy(keys, s.mockSSH.AuthorizedKeys)
		out := s.mockSSH
		out.AuthorizedKeys = keys
		return out
	}
	raw, _ := s.execCmd("uci", "show", "dropbear")
	_, cfg := ParseDropbearUCI(raw)
	cfg.AuthorizedKeys = readAuthorizedKeys(s.getAuthKeysPath())
	return cfg
}

// SSH strings and mpints have a four-byte big-endian length (RFC 4251).
// All fields in the supported public key formats must be non-empty.
func sshField(b *bytes.Buffer) []byte {
	if b.Len() < 4 {
		return nil
	}
	n := binary.BigEndian.Uint32(b.Next(4))
	if n == 0 || uint64(n) > uint64(b.Len()) {
		return nil
	}
	return b.Next(int(n))
}

func positiveMPInt(v []byte) bool {
	return len(v) > 0 && v[0] < 128 && (v[0] != 0 || len(v) > 1 && v[1] >= 128)
}

func validSSHKey(kind, encoded string) bool {
	raw, err := base64.StdEncoding.Strict().DecodeString(encoded)
	if err != nil {
		return false
	}
	b := bytes.NewBuffer(raw)
	if string(sshField(b)) != kind {
		return false
	}
	switch kind {
	case "ssh-ed25519", "sk-ssh-ed25519@openssh.com":
		pub := sshField(b)
		if len(pub) != ed25519.PublicKeySize || bytes.Equal(pub, make([]byte, ed25519.PublicKeySize)) {
			return false
		}
		if kind == "sk-ssh-ed25519@openssh.com" && len(sshField(b)) == 0 {
			return false
		}
	case "ssh-rsa":
		e, n := sshField(b), sshField(b)
		if !positiveMPInt(e) || !positiveMPInt(n) || len(e) > 4 {
			return false
		}
		exponent := new(big.Int).SetBytes(e).Uint64()
		if exponent < 3 || exponent%2 == 0 || new(big.Int).SetBytes(n).BitLen() < 1024 || n[len(n)-1]%2 == 0 {
			return false
		}
	case "ecdsa-sha2-nistp256", "ecdsa-sha2-nistp384", "ecdsa-sha2-nistp521":
		name := string(sshField(b))
		if kind != "ecdsa-sha2-"+name {
			return false
		}
		curves := map[string]ecdh.Curve{"nistp256": ecdh.P256(), "nistp384": ecdh.P384(), "nistp521": ecdh.P521()}
		if _, err := curves[name].NewPublicKey(sshField(b)); err != nil {
			return false
		}
	default:
		return false
	}
	return b.Len() == 0
}

func cleanAndValidateSSHKeys(keys []string) ([]string, error) {
	cleaned := make([]string, 0, len(keys))
	for idx, raw := range keys {
		for _, r := range raw {
			if r == '\r' || r == '\n' || r == 0 || r < 0x20 || r == 0x7f {
				return nil, fmt.Errorf("第 %d 条 SSH 公钥包含非法换行或控制字符", idx+1)
			}
		}
		k := strings.TrimSpace(raw)
		if k == "" {
			continue
		}
		kind, rest, _ := strings.Cut(k, " ")
		encoded, _, _ := strings.Cut(strings.TrimLeft(rest, " "), " ")
		if !validSSHKey(kind, encoded) {
			return nil, fmt.Errorf("第 %d 条 SSH 公钥类型不支持或内容损坏，请粘贴完整的 OpenSSH 公钥", idx+1)
		}
		cleaned = append(cleaned, k)
	}
	return cleaned, nil
}

func (s *Store) PlanSSH(cfg model.SSHConfig) ([]string, error) {
	if cfg.Port < 1 || cfg.Port > 65535 {
		return nil, fmt.Errorf("SSH 监听端口必须在 1..65535 范围内")
	}
	if cfg.IdleTimeout < 0 || cfg.IdleTimeout > 86400 {
		return nil, fmt.Errorf("SSH 空闲超时必须在 0..86400 秒范围内")
	}
	iface := strings.TrimSpace(cfg.Interface)
	if iface != "" && iface != "lan" && iface != "all" {
		return nil, fmt.Errorf("SSH 监听接口仅支持 lan 或 all：%q", iface)
	}
	cleanedKeys, err := cleanAndValidateSSHKeys(cfg.AuthorizedKeys)
	if err != nil {
		return nil, err
	}
	if len(cleanedKeys) == 0 && (!cfg.PasswordAuth || !cfg.RootPasswordAuth) {
		return nil, fmt.Errorf("防锁死保护：未配置任何 SSH 公钥时，禁止关闭密码登录")
	}
	sec := s.detectDropbearSection()
	enableVal := "0"
	if cfg.Enabled {
		enableVal = "1"
	}
	pwAuthVal := "off"
	if cfg.PasswordAuth {
		pwAuthVal = "on"
	}
	rootPwAuthVal := "off"
	if cfg.RootPasswordAuth {
		rootPwAuthVal = "on"
	}
	gwVal := "off"
	if cfg.GatewayPorts {
		gwVal = "on"
	}
	steps := []string{
		fmt.Sprintf("uci set dropbear.%s.enable='%s'", sec, enableVal),
		fmt.Sprintf("uci set dropbear.%s.Port='%d'", sec, cfg.Port),
		fmt.Sprintf("uci set dropbear.%s.PasswordAuth='%s'", sec, pwAuthVal),
		fmt.Sprintf("uci set dropbear.%s.RootPasswordAuth='%s'", sec, rootPwAuthVal),
		fmt.Sprintf("uci set dropbear.%s.IdleTimeout='%d'", sec, cfg.IdleTimeout),
		fmt.Sprintf("uci set dropbear.%s.GatewayPorts='%s'", sec, gwVal),
	}
	if iface == "lan" {
		steps = append(steps, fmt.Sprintf("uci set dropbear.%s.Interface='%s'", sec, iface))
	} else {
		steps = append(steps, fmt.Sprintf("uci delete dropbear.%s.Interface", sec))
	}
	steps = append(steps,
		"uci commit dropbear",
		fmt.Sprintf("原子写入 %s（共 %d 条公钥，权限 0600）", s.getAuthKeysPath(), len(cleanedKeys)),
		"/etc/init.d/dropbear restart",
	)
	return steps, nil
}

func (s *Store) ExportBundle(ppu model.PPUStatus) model.ConfigBundle {
	sshCfg := s.GetSSH()
	hwCfg := s.GetHardwareConfig()
	return model.ConfigBundle{
		SchemaVersion: 1,
		ExportedAt:    time.Now(),
		PON:           s.GetPON(),
		Bridge:        s.GetBridge(ppu),
		NTP:           s.GetNTP(),
		SSH:           &sshCfg,
		Hardware:      &hwCfg,
		PortPHY:       s.ExportPortPHY(),
	}
}

func (s *Store) uciGet(key, fallback string) string {
	out, err := s.execCmd("uci", "get", key)
	if err != nil {
		return fallback
	}
	v := strings.TrimSpace(out)
	if v == "" {
		return fallback
	}
	return v
}

func uciGet(key, fallback string) string {
	out, err := runUCI("get", key)
	if err != nil {
		return fallback
	}
	v := strings.TrimSpace(out)
	if v == "" {
		return fallback
	}
	return v
}

func firstNonEmptyUCI(keys ...string) string {
	for _, k := range keys {
		if v := uciGet(k, ""); v != "" {
			return v
		}
	}
	return ""
}

func runUCI(args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "uci", args...)
	var out bytes.Buffer
	cmd.Stdout = &out
	err := cmd.Run()
	return out.String(), err
}

func readBoolParam(path string) bool {
	b, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	v := strings.TrimSpace(string(b))
	return v == "Y" || v == "1" || strings.EqualFold(v, "true")
}
