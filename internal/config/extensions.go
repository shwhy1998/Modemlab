package config

import (
	"fmt"
	"os"
	"path/filepath"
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
	if err := ensureUCIConfigFile(s.configPath); err != nil {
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
