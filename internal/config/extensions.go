package config

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"modemlab/internal/model"
)

var (
	allowedPHYSpeeds = map[string]map[int]bool{
		"lan1": {0: true, 100: true, 1000: true, 2500: true},
		"lan2": {0: true, 100: true, 1000: true},
		"lan3": {0: true, 100: true, 1000: true},
		"lan4": {0: true, 100: true, 1000: true},
	}
	allowedGovernors = map[string]bool{
		"schedutil":    true,
		"ondemand":     true,
		"performance":  true,
		"powersave":    true,
		"userspace":    true,
		"conservative": true,
	}
)

// GetPortPHYOverrides returns the in-memory mock overrides (or empty map on device).
func (s *Store) GetPortPHYOverrides() map[string]model.PortPHYConfig {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make(map[string]model.PortPHYConfig, len(s.mockPHY))
	for k, v := range s.mockPHY {
		out[k] = v
	}
	return out
}

// PlanPortPHY validates and produces planned ethtool commands for a LAN port.
func (s *Store) PlanPortPHY(cfg model.PortPHYConfig) ([]string, error) {
	speeds, ok := allowedPHYSpeeds[cfg.Name]
	if !ok {
		return nil, fmt.Errorf("不支持的物理网口：%q（仅支持 lan1–lan4）", cfg.Name)
	}
	if !speeds[cfg.SpeedMbps] {
		return nil, fmt.Errorf("%s 不支持 %d Mbps 速率", cfg.Name, cfg.SpeedMbps)
	}
	if !cfg.AutoNeg && cfg.SpeedMbps == 0 {
		return nil, fmt.Errorf("关闭自动协商时必须指定固定速率")
	}

	var steps []string
	if cfg.AutoNeg {
		steps = append(steps, fmt.Sprintf("ethtool -s %s autoneg on", cfg.Name))
	} else {
		steps = append(steps, fmt.Sprintf("ethtool -s %s autoneg off speed %d duplex full", cfg.Name, cfg.SpeedMbps))
	}
	eeeState := "off"
	if cfg.EEE {
		eeeState = "on"
	}
	steps = append(steps, fmt.Sprintf("ethtool --set-eee %s eee %s", cfg.Name, eeeState))
	pauseState := "off"
	if cfg.Pause {
		pauseState = "on"
	}
	steps = append(steps, fmt.Sprintf("ethtool -A %s rx %s tx %s", cfg.Name, pauseState, pauseState))
	return steps, nil
}

// ApplyPortPHY applies ethtool link/EEE/pause settings on a LAN port.
func (s *Store) ApplyPortPHY(cfg model.PortPHYConfig) error {
	if _, err := s.PlanPortPHY(cfg); err != nil {
		return err
	}
	if s.mock {
		s.mu.Lock()
		if s.mockPHY == nil {
			s.mockPHY = make(map[string]model.PortPHYConfig)
		}
		s.mockPHY[cfg.Name] = cfg
		s.mu.Unlock()
		return nil
	}
	if cfg.AutoNeg {
		if err := s.runStep("ethtool", "-s", cfg.Name, "autoneg", "on"); err != nil {
			return err
		}
	} else {
		if err := s.runStep("ethtool", "-s", cfg.Name, "autoneg", "off", "speed", fmt.Sprintf("%d", cfg.SpeedMbps), "duplex", "full"); err != nil {
			return err
		}
	}
	eeeState := "off"
	if cfg.EEE {
		eeeState = "on"
	}
	_, _ = s.execCmd("ethtool", "--set-eee", cfg.Name, "eee", eeeState)
	pauseState := "off"
	if cfg.Pause {
		pauseState = "on"
	}
	_, _ = s.execCmd("ethtool", "-A", cfg.Name, "rx", pauseState, "tx", pauseState)
	return nil
}

// GetAccessACL returns the management access control allowlist configuration.
func (s *Store) GetAccessACL() model.AccessACLConfig {
	s.mu.RLock()
	cfg := s.mockACL
	s.mu.RUnlock()
	if s.mock {
		cfg.AllowedCIDRs = append([]string(nil), cfg.AllowedCIDRs...)
		return cfg
	}
	// On real device, read from UCI modemlab.acl if present; default disabled.
	en := uciGet("modemlab.acl.enabled", "0") == "1"
	web := uciGet("modemlab.acl.protect_web", "1") != "0"
	ssh := uciGet("modemlab.acl.protect_ssh", "1") != "0"
	raw := strings.Fields(uciGet("modemlab.acl.allowed_cidrs", ""))
	if raw == nil {
		raw = []string{}
	}
	return model.AccessACLConfig{
		Enabled:      en,
		AllowedCIDRs: raw,
		ProtectWeb:   web,
		ProtectSSH:   ssh,
	}
}

func cleanAccessACLCIDRs(cidrs []string) ([]string, error) {
	cleaned := make([]string, 0, len(cidrs))
	for _, raw := range cidrs {
		t := strings.TrimSpace(raw)
		if t == "" {
			continue
		}
		if strings.Contains(t, "/") {
			ip, ipNet, err := net.ParseCIDR(t)
			if err != nil || ip.To4() == nil {
				return nil, fmt.Errorf("无效的 IPv4 CIDR 网段：%q", t)
			}
			t = ipNet.String()
		} else if ip := net.ParseIP(t); ip == nil || ip.To4() == nil {
			return nil, fmt.Errorf("无效的 IPv4 地址：%q", t)
		} else {
			t = ip.To4().String() + "/32"
		}
		cleaned = append(cleaned, t)
	}
	return cleaned, nil
}

func parseTCPPort(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	p, err := strconv.Atoi(raw)
	if err != nil || p < 1 || p > 65535 {
		return "", false
	}
	return strconv.Itoa(p), true
}

func ensureUCIConfigFile(path string) {
	if _, err := os.Stat(path); err == nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return
	}
	if f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600); err == nil {
		_ = f.Close()
	}
}

// PlanAccessACL validates management ACL rules and returns planned UCI/nft steps.
func (s *Store) PlanAccessACL(cfg model.AccessACLConfig) ([]string, error) {
	cleaned, err := cleanAccessACLCIDRs(cfg.AllowedCIDRs)
	if err != nil {
		return nil, err
	}
	if cfg.Enabled && len(cleaned) == 0 {
		return nil, fmt.Errorf("启用管理访问白名单时至少需要填写一条允许的 IP 或网段")
	}
	if cfg.Enabled && !cfg.ProtectWeb && !cfg.ProtectSSH {
		return nil, fmt.Errorf("请至少选择一个受保护的服务（Web 控制台或 SSH）")
	}
	if !cfg.Enabled {
		return []string{
			"uci set modemlab.acl.enabled='0'",
			"uci commit modemlab",
			"nft delete table inet modemlab_acl 2>/dev/null || true",
		}, nil
	}
	steps := []string{
		"uci set modemlab.acl=acl",
		"uci set modemlab.acl.enabled='1'",
		fmt.Sprintf("uci set modemlab.acl.allowed_cidrs='%s'", strings.Join(cleaned, " ")),
		"uci commit modemlab",
		fmt.Sprintf("nft apply inet modemlab_acl allow { %s }", strings.Join(cleaned, ", ")),
	}
	return steps, nil
}

// ApplyAccessACL saves management ACL settings and applies nftables rules on device.
func (s *Store) ApplyAccessACL(cfg model.AccessACLConfig) error {
	return s.ApplyAccessACLWithPort(cfg, "")
}

// ApplyAccessACLWithPort saves management ACL settings and applies nftables rules,
// protecting the active Web listening port in addition to standard HTTP/HTTPS ports.
func (s *Store) ApplyAccessACLWithPort(cfg model.AccessACLConfig, webPort string) error {
	if _, err := s.PlanAccessACL(cfg); err != nil {
		return err
	}
	cleaned, err := cleanAccessACLCIDRs(cfg.AllowedCIDRs)
	if err != nil {
		return err
	}
	cfg.AllowedCIDRs = cleaned
	if s.mock {
		s.mu.Lock()
		s.mockACL = cfg
		s.mu.Unlock()
		return nil
	}
	ensureUCIConfigFile("/etc/config/modemlab")
	if err := s.runStep("uci", "set", "modemlab.acl=acl"); err != nil {
		return err
	}
	en := "0"
	if cfg.Enabled {
		en = "1"
	}
	pw := "0"
	if cfg.ProtectWeb {
		pw = "1"
	}
	ps := "0"
	if cfg.ProtectSSH {
		ps = "1"
	}
	if err := s.runStep("uci", "set", "modemlab.acl.enabled="+en); err != nil {
		return err
	}
	if err := s.runStep("uci", "set", "modemlab.acl.protect_web="+pw); err != nil {
		return err
	}
	if err := s.runStep("uci", "set", "modemlab.acl.protect_ssh="+ps); err != nil {
		return err
	}
	if err := s.runStep("uci", "set", "modemlab.acl.allowed_cidrs="+strings.Join(cleaned, " ")); err != nil {
		return err
	}
	if err := s.runStep("uci", "commit", "modemlab"); err != nil {
		return err
	}
	_, _ = s.execCmd("nft", "delete", "table", "inet", "modemlab_acl")
	if !cfg.Enabled {
		return nil
	}
	var ports []string
	portSeen := map[string]bool{}
	addPort := func(raw string) {
		p, ok := parseTCPPort(raw)
		if !ok || portSeen[p] {
			return
		}
		portSeen[p] = true
		ports = append(ports, p)
	}
	if cfg.ProtectWeb {
		addPort("80")
		addPort("443")
		if webPort != "" {
			addPort(webPort)
		}
	}
	if cfg.ProtectSSH {
		sshCfg := s.GetSSH()
		p := sshCfg.Port
		if p <= 0 {
			p = 22
		}
		addPort(strconv.Itoa(p))
	}
	ruleset := fmt.Sprintf(
		"table inet modemlab_acl {\n\tchain input {\n\t\ttype filter hook input priority 0; policy accept;\n\t\tiifname \"lo\" accept\n\t\tct state established,related accept\n\t\ttcp dport { %s } ip saddr != { %s } drop\n\t}\n}\n",
		strings.Join(ports, ", "),
		strings.Join(cleaned, ", "),
	)
	tmp := "/tmp/modemlab_acl.nft"
	if err := os.WriteFile(tmp, []byte(ruleset), 0o600); err != nil {
		return err
	}
	defer os.Remove(tmp)
	return s.runStep("nft", "-f", tmp)
}

// GetHardwareConfig returns saved cpufreq governor and LED night mode settings.
func (s *Store) GetHardwareConfig() model.HardwareConfig {
	s.mu.RLock()
	cfg := s.mockHW
	s.mu.RUnlock()
	if s.mock {
		return cfg
	}
	return model.HardwareConfig{
		Governor:     uciGet("cpufreq.global.governor", "schedutil"),
		LEDNightMode: uciGet("modemlab.hardware.led_night_mode", "0") == "1",
	}
}

// PlanHardware validates cpufreq governor & LED night mode changes.
func (s *Store) PlanHardware(cfg model.HardwareConfig) ([]string, error) {
	gov := strings.TrimSpace(cfg.Governor)
	if gov != "" && !allowedGovernors[gov] {
		return nil, fmt.Errorf("不支持的 CPU 调频策略：%q", gov)
	}
	var steps []string
	if gov != "" {
		steps = append(steps, fmt.Sprintf("echo %s > /sys/devices/system/cpu/cpufreq/policy0/scaling_governor", gov))
		steps = append(steps, fmt.Sprintf("uci set cpufreq.global.governor='%s' && uci commit cpufreq", gov))
	}
	if cfg.LEDNightMode {
		steps = append(steps, "开启面板熄灯模式（保留 LOS 告警灯，关闭其余指示灯）")
	} else {
		steps = append(steps, "恢复面板指示灯默认触发策略")
	}
	return steps, nil
}

// ApplyHardware applies cpufreq governor and LED night mode.
func (s *Store) ApplyHardware(cfg model.HardwareConfig) error {
	if _, err := s.PlanHardware(cfg); err != nil {
		return err
	}
	gov := strings.TrimSpace(cfg.Governor)
	cfg.Governor = gov
	if s.mock {
		s.mu.Lock()
		s.mockHW = cfg
		s.mu.Unlock()
		return nil
	}
	if gov != "" {
		_ = os.WriteFile("/sys/devices/system/cpu/cpufreq/policy0/scaling_governor", []byte(gov), 0o644)
		if err := s.runStep("uci", "set", "cpufreq.global.governor="+gov); err != nil {
			return err
		}
		if err := s.runStep("uci", "commit", "cpufreq"); err != nil {
			return err
		}
	}
	nm := "0"
	if cfg.LEDNightMode {
		nm = "1"
	}
	ensureUCIConfigFile("/etc/config/modemlab")
	if err := s.runStep("uci", "set", "modemlab.hardware=hardware"); err != nil {
		return err
	}
	if err := s.runStep("uci", "set", "modemlab.hardware.led_night_mode="+nm); err != nil {
		return err
	}
	if err := s.runStep("uci", "commit", "modemlab"); err != nil {
		return err
	}
	if cfg.LEDNightMode {
		if entries, err := os.ReadDir("/sys/class/leds"); err == nil {
			for _, e := range entries {
				name := e.Name()
				if strings.Contains(strings.ToLower(name), "los") {
					continue
				}
				_ = os.WriteFile(filepath.Join("/sys/class/leds", name, "trigger"), []byte("none"), 0o644)
				_ = os.WriteFile(filepath.Join("/sys/class/leds", name, "brightness"), []byte("0"), 0o644)
			}
		}
	} else {
		// 恢复 UCI 预设的 LED 触发策略（如 netdev / default-on）
		_, _ = s.execCmd("/etc/init.d/led", "restart")
	}
	return nil
}
