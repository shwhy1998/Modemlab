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
	gov := s.uciGet("cpufreq.cpufreq.governor0", "")
	if gov == "" {
		gov = s.uciGet("cpufreq.global.governor", "schedutil")
	}
	return model.HardwareConfig{
		Governor:     gov,
		LEDNightMode: s.uciGet("modemlab.hardware.led_night_mode", "0") == "1",
	}
}

func (s *Store) validateGovernor(gov string) error {
	if gov == "" {
		return nil
	}
	if !allowedGovernors[gov] {
		return fmt.Errorf("不支持的 CPU 调频策略：%q", gov)
	}
	if s.mock {
		return nil
	}
	cpufreqDir := s.cpufreqDir
	if cpufreqDir == "" {
		cpufreqDir = "/sys/devices/system/cpu/cpufreq/policy0"
	}
	if availRaw, err := os.ReadFile(filepath.Join(cpufreqDir, "scaling_available_governors")); err == nil {
		avail := strings.Fields(string(availRaw))
		if len(avail) > 0 {
			supported := false
			for _, a := range avail {
				if a == gov {
					supported = true
					break
				}
			}
			if !supported {
				return fmt.Errorf("当前内核不支持 CPU 调频策略：%q（可用：%s）", gov, strings.Join(avail, ", "))
			}
		}
	}
	return nil
}

// PlanHardware validates cpufreq governor & LED night mode changes.
func (s *Store) PlanHardware(cfg model.HardwareConfig) ([]string, error) {
	gov := strings.TrimSpace(cfg.Governor)
	if err := s.validateGovernor(gov); err != nil {
		return nil, err
	}
	var steps []string
	if gov != "" {
		steps = append(steps, fmt.Sprintf("echo %s > /sys/devices/system/cpu/cpufreq/policy0/scaling_governor", gov))
		steps = append(steps, fmt.Sprintf("uci set cpufreq.cpufreq.governor0='%s' && uci commit cpufreq", gov))
	}
	if cfg.LEDNightMode {
		steps = append(steps, "开启面板熄灯模式（仅跳过名称含 LOS 的灯节点，关闭其余指示灯）")
	} else {
		steps = append(steps, "恢复面板指示灯默认触发策略（并恢复电源/PON 指示灯亮度）")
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
		cpufreqDir := s.cpufreqDir
		if cpufreqDir == "" {
			cpufreqDir = "/sys/devices/system/cpu/cpufreq/policy0"
		}
		govPath := filepath.Join(cpufreqDir, "scaling_governor")
		prevGovBytes, prevGovErr := os.ReadFile(govPath)
		prevGov := strings.TrimSpace(string(prevGovBytes))
		if err := os.WriteFile(govPath, []byte(gov), 0o644); err != nil {
			return fmt.Errorf("写入 CPU 调频策略失败: %w", err)
		}
		rollbackGov := func() {
			if prevGovErr == nil && prevGov != "" && prevGov != gov {
				_ = os.WriteFile(govPath, []byte(prevGov), 0o644)
			}
		}
		if err := s.runStep("uci", "set", "cpufreq.cpufreq=settings"); err != nil {
			rollbackGov()
			return err
		}
		if err := s.runStep("uci", "set", "cpufreq.cpufreq.governor0="+gov); err != nil {
			rollbackGov()
			return err
		}
		if err := s.runStep("uci", "commit", "cpufreq"); err != nil {
			rollbackGov()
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
		_ = applyLEDNightMode(s.ledsDir)
	} else {
		// 恢复 UCI 预设的 LED 触发策略（如 netdev / default-on）
		_, _ = s.execCmd("/etc/init.d/led", "restart")
		// /etc/config/system 未托管 power/pon 灯时，手动恢复其常亮状态
		restoreUnmanagedLEDs(s.ledsDir)
	}
	return nil
}

func applyLEDNightMode(ledsDir string) error {
	entries, err := os.ReadDir(ledsDir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		name := e.Name()
		if strings.Contains(strings.ToLower(name), "los") {
			continue
		}
		_ = os.WriteFile(filepath.Join(ledsDir, name, "trigger"), []byte("none"), 0o644)
		_ = os.WriteFile(filepath.Join(ledsDir, name, "brightness"), []byte("0"), 0o644)
	}
	return nil
}

// RestorePersistedHardware replays persisted LED night mode and per-port PHY
// settings on daemon startup. Errors are returned for logging without blocking
// service startup.
func (s *Store) RestorePersistedHardware() []error {
	if s.mock {
		return nil
	}
	var errs []error
	if s.uciGet("modemlab.hardware.led_night_mode", "0") == "1" {
		if err := applyLEDNightMode(s.ledsDir); err != nil {
			errs = append(errs, fmt.Errorf("恢复面板熄灯模式失败: %w", err))
		}
	}
	errs = append(errs, s.restorePersistedPHY()...)
	return errs
}

func restoreUnmanagedLEDs(ledsDir string) {
	entries, err := os.ReadDir(ledsDir)
	if err != nil {
		return
	}
	for _, e := range entries {
		name := e.Name()
		lower := strings.ToLower(name)
		if strings.Contains(lower, "los") {
			continue
		}
		if !strings.Contains(lower, "power") && !strings.Contains(lower, "pon") {
			continue
		}
		trigBytes, err := os.ReadFile(filepath.Join(ledsDir, name, "trigger"))
		if err == nil {
			active := ""
			for _, tok := range strings.Fields(string(trigBytes)) {
				if strings.HasPrefix(tok, "[") && strings.HasSuffix(tok, "]") {
					active = strings.Trim(tok, "[]")
					break
				}
			}
			if active != "" && active != "none" {
				continue
			}
		}
		brightBytes, err := os.ReadFile(filepath.Join(ledsDir, name, "brightness"))
		if err != nil || strings.TrimSpace(string(brightBytes)) == "0" {
			_ = os.WriteFile(filepath.Join(ledsDir, name, "brightness"), []byte("1"), 0o644)
		}
	}
}
