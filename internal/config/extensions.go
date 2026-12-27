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

func cleanAccessACLCIDRs(cidrs []string) ([]string, error) {
	cleaned := make([]string, 0, len(cidrs))
	for _, raw := range cidrs {
		t := strings.TrimSpace(raw)
		if t == "" {
			continue
		}
		if strings.Contains(t, "/") {
			ip, ipNet, err := net.ParseCIDR(t)
			if err != nil || ip.To4() == nil || len(ipNet.Mask) != net.IPv4len {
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

func ensureUCIConfigFile(path string) error {
	if info, err := os.Lstat(path); err == nil {
		if !info.Mode().IsRegular() {
			return fmt.Errorf("配置路径非普通文件: %s", path)
		}
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	return f.Close()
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
	action := "原子移除 inet modemlab_acl"
	if cfg.Enabled {
		action = fmt.Sprintf("原子更新 inet modemlab_acl，允许来源 %s（Web %s，SSH %s）", strings.Join(cleaned, ", "), onOff(cfg.ProtectWeb), onOff(cfg.ProtectSSH))
	}
	return []string{action, "60 秒内确认后保存到 UCI，超时恢复原有规则"}, nil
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
		steps = append(steps, "开启面板熄灯模式（仅跳过名称含 LOS 的灯节点，关闭其余指示灯）")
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
	if err := ensureUCIConfigFile(s.aclPath); err != nil {
		return err
	}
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
