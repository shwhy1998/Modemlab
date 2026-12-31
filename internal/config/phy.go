package config

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"modemlab/internal/model"
	"modemlab/internal/phy"
)

// RuntimeChange is prepared under the rollback manager's exclusive reservation.
// Undo must be retryable, including when Apply only partly completed.
type RuntimeChange struct {
	Steps       []string
	Apply, Undo func() error
}

func onOff(v bool) string {
	if v {
		return "on"
	}
	return "off"
}

func (s *Store) PreparePHY(c model.PortPHYConfig) (RuntimeChange, error) {
	var change RuntimeChange
	speeds, ok := allowedPHYSpeeds[c.Name]
	if !ok || !speeds[c.SpeedMbps] || (!c.AutoNeg && c.SpeedMbps == 0) {
		return change, fmt.Errorf("无效网口或协商速率")
	}
	if s.mock {
		old, exists := s.GetPortPHYOverrides()[c.Name]
		change.Steps = []string{fmt.Sprintf("模拟 %s 自动协商 %s，速率 %d，EEE %s，流控 %s", c.Name, onOff(c.AutoNeg), c.SpeedMbps, onOff(c.EEE), onOff(c.Pause))}
		change.Apply = func() error { s.mu.Lock(); defer s.mu.Unlock(); s.mockPHY[c.Name] = c; return nil }
		change.Undo = func() error {
			s.mu.Lock()
			defer s.mu.Unlock()
			if exists {
				s.mockPHY[c.Name] = old
			} else {
				delete(s.mockPHY, c.Name)
			}
			return nil
		}
		return change, nil
	}
	old := phy.Read(s.execCmd, c.Name)
	if !old.AutoKnown || (!old.Auto && (!speeds[old.Speed] || old.Speed == 0 || (old.Duplex != "full" && old.Duplex != "half"))) {
		return change, errors.New("无法获取可恢复的网口协商状态，已停止操作")
	}
	if !old.EEEKnown && c.EEE {
		return change, errors.New("该网口无法读取 EEE 状态，禁止开启")
	}
	if !old.PauseKnown && c.Pause {
		if old.PauseUnsupported {
			return change, errors.New("该网口驱动不支持流控设置")
		}
		return change, errors.New("该网口无法读取流控状态，禁止开启")
	}
	type step struct {
		set, restore []string
		matches      func(phy.State) bool
	}
	target := old
	var ops []step
	add := func(set, restore []string, matches func(phy.State) bool) {
		change.Steps = append(change.Steps, "ethtool "+strings.Join(set, " "))
		ops = append(ops, step{set, restore, matches})
	}
	link := func(auto bool, speed int, duplex string) []string {
		args := []string{"-s", c.Name, "autoneg", onOff(auto)}
		if !auto {
			args = append(args, "speed", strconv.Itoa(speed), "duplex", duplex)
		}
		return args
	}
	if c.AutoNeg != old.Auto || (!c.AutoNeg && c.SpeedMbps != old.Speed) {
		target.Auto, target.Speed, target.Duplex = c.AutoNeg, c.SpeedMbps, "full"
		add(link(c.AutoNeg, c.SpeedMbps, "full"), link(old.Auto, old.Speed, old.Duplex), func(want phy.State) bool {
			got := phy.ReadLink(s.execCmd, c.Name)
			// Negotiated speed and duplex can be unknown until the link comes up.
			if want.Auto {
				return got.AutoKnown && got.Auto
			}
			return got == want.Link
		})
	}
	eee := func(v bool) []string { return []string{"--set-eee", c.Name, "eee", onOff(v)} }
	if old.EEEKnown && old.EEE != c.EEE {
		target.EEE = c.EEE
		add(eee(c.EEE), eee(old.EEE), func(want phy.State) bool {
			return phy.ReadEnergy(s.execCmd, c.Name) == want.Energy
		})
	}
	pause := func(rx, tx bool) []string {
		return []string{"-A", c.Name, "autoneg", onOff(old.PauseAuto), "rx", onOff(rx), "tx", onOff(tx)}
	}
	// The legacy switch represents RX || TX. Preserve asymmetric settings
	// unless the user explicitly toggles it.
	if old.PauseKnown && c.Pause != (old.RX || old.TX) {
		target.RX, target.TX = c.Pause, c.Pause
		add(pause(c.Pause, c.Pause), pause(old.RX, old.TX), func(want phy.State) bool {
			return phy.ReadFlow(s.execCmd, c.Name) == want.Flow
		})
	}
	if len(ops) == 0 {
		return change, errors.New("网口参数没有变化，请刷新后重试")
	}
	prevUCI := s.readPHYUCISnapshot(c.Name)
	change.Steps = append(change.Steps, fmt.Sprintf("uci set %s=phy && uci commit modemlab", phyUCISection(c.Name)))

	var attempted int
	var persistAttempted bool
	change.Apply = func() error {
		for i, op := range ops {
			// An ioctl may fail after modifying some fields.
			attempted = i + 1
			if err := s.runStep("ethtool", op.set...); err != nil {
				return err
			}
			if !op.matches(target) {
				return fmt.Errorf("%s %s 设置未通过回读校验", c.Name, op.set[0])
			}
		}
		persistAttempted = true
		return s.persistPHY(c.Name, target, old.EEEKnown, old.PauseKnown)
	}
	change.Undo = func() error {
		var errs []error
		// Restore the link first. Skip an unchanged setting after a rejected
		// command or a successful earlier retry to avoid extra renegotiation.
		for _, op := range ops[:attempted] {
			if op.matches(old) {
				continue
			}
			if err := s.runStep("ethtool", op.restore...); err != nil {
				errs = append(errs, err)
			} else if !op.matches(old) {
				errs = append(errs, fmt.Errorf("%s %s 回滚未通过回读校验", c.Name, op.restore[0]))
			}
		}
		if persistAttempted {
			if err := s.restorePHYUCISnapshot(c.Name, prevUCI); err != nil {
				errs = append(errs, err)
			} else {
				persistAttempted = false
			}
		}
		return errors.Join(errs...)
	}
	return change, nil
}

var phyPortOrder = []string{"lan1", "lan2", "lan3", "lan4"}

func phyUCISection(name string) string {
	return "modemlab.phy_" + name
}

func boolUCI(v bool) string {
	if v {
		return "1"
	}
	return "0"
}

type phyUCISnapshot struct {
	exists  bool
	autoneg string
	speed   string
	eee     string
	pause   string
}

func (s *Store) readPHYUCISnapshot(name string) phyUCISnapshot {
	sec := phyUCISection(name)
	if s.uciGet(sec, "") == "" {
		return phyUCISnapshot{}
	}
	return phyUCISnapshot{
		exists:  true,
		autoneg: s.uciGet(sec+".autoneg", ""),
		speed:   s.uciGet(sec+".speed", ""),
		eee:     s.uciGet(sec+".eee", ""),
		pause:   s.uciGet(sec+".pause", ""),
	}
}

func (s *Store) persistPHY(name string, target phy.State, eeeKnown, pauseKnown bool) error {
	if err := ensureUCIConfigFile(s.configPath); err != nil {
		return err
	}
	sec := phyUCISection(name)
	if err := s.runStep("uci", "set", sec+"=phy"); err != nil {
		return err
	}
	if err := s.runStep("uci", "set", sec+".autoneg="+boolUCI(target.Auto)); err != nil {
		return err
	}
	if !target.Auto && target.Speed > 0 {
		if err := s.runStep("uci", "set", sec+".speed="+strconv.Itoa(target.Speed)); err != nil {
			return err
		}
	} else {
		_, _ = s.execCmd("uci", "delete", sec+".speed")
	}
	if eeeKnown {
		if err := s.runStep("uci", "set", sec+".eee="+boolUCI(target.EEE)); err != nil {
			return err
		}
	} else {
		_, _ = s.execCmd("uci", "delete", sec+".eee")
	}
	if pauseKnown {
		if err := s.runStep("uci", "set", sec+".pause="+boolUCI(target.RX || target.TX)); err != nil {
			return err
		}
	} else {
		_, _ = s.execCmd("uci", "delete", sec+".pause")
	}
	return s.runStep("uci", "commit", "modemlab")
}

func (s *Store) restorePHYUCISnapshot(name string, snap phyUCISnapshot) error {
	sec := phyUCISection(name)
	if !snap.exists {
		_, _ = s.execCmd("uci", "delete", sec)
		return s.runStep("uci", "commit", "modemlab")
	}
	if err := ensureUCIConfigFile(s.configPath); err != nil {
		return err
	}
	if err := s.runStep("uci", "set", sec+"=phy"); err != nil {
		return err
	}
	fields := [][2]string{
		{"autoneg", snap.autoneg},
		{"speed", snap.speed},
		{"eee", snap.eee},
		{"pause", snap.pause},
	}
	for _, kv := range fields {
		if kv[1] != "" {
			if err := s.runStep("uci", "set", sec+"."+kv[0]+"="+kv[1]); err != nil {
				return err
			}
		} else {
			_, _ = s.execCmd("uci", "delete", sec+"."+kv[0])
		}
	}
	return s.runStep("uci", "commit", "modemlab")
}

func (s *Store) restorePersistedPHY() []error {
	var errs []error
	for _, name := range phyPortOrder {
		snap := s.readPHYUCISnapshot(name)
		if !snap.exists {
			continue
		}
		cur := phy.Read(s.execCmd, name)
		switch snap.autoneg {
		case "1":
			if !cur.AutoKnown || !cur.Auto {
				if err := s.runStep("ethtool", "-s", name, "autoneg", "on"); err != nil {
					errs = append(errs, fmt.Errorf("恢复 %s 自动协商失败: %w", name, err))
				}
			}
		case "0":
			spd, err := strconv.Atoi(snap.speed)
			if err == nil && allowedPHYSpeeds[name][spd] && spd > 0 {
				if !cur.AutoKnown || cur.Auto || cur.Speed != spd || cur.Duplex != "full" {
					if err := s.runStep("ethtool", "-s", name, "autoneg", "off", "speed", strconv.Itoa(spd), "duplex", "full"); err != nil {
						errs = append(errs, fmt.Errorf("恢复 %s 固定速率 %dM 失败: %w", name, spd, err))
					}
				}
			}
		}
		if snap.eee == "0" || snap.eee == "1" {
			wantEEE := snap.eee == "1"
			if cur.EEEKnown && cur.EEE != wantEEE {
				if err := s.runStep("ethtool", "--set-eee", name, "eee", onOff(wantEEE)); err != nil {
					errs = append(errs, fmt.Errorf("恢复 %s EEE 失败: %w", name, err))
				}
			}
		}
		if snap.pause == "0" || snap.pause == "1" {
			wantPause := snap.pause == "1"
			if cur.PauseKnown && (cur.RX || cur.TX) != wantPause {
				if err := s.runStep("ethtool", "-A", name, "autoneg", onOff(cur.PauseAuto), "rx", onOff(wantPause), "tx", onOff(wantPause)); err != nil {
					errs = append(errs, fmt.Errorf("恢复 %s 流控失败: %w", name, err))
				}
			}
		}
	}
	return errs
}

// ExportPortPHY exports persisted per-port PHY configurations in deterministic order.
func (s *Store) ExportPortPHY() []model.PortPHYConfig {
	if s.mock {
		s.mu.RLock()
		defer s.mu.RUnlock()
		var out []model.PortPHYConfig
		for _, name := range phyPortOrder {
			if cfg, ok := s.mockPHY[name]; ok {
				out = append(out, cfg)
			}
		}
		return out
	}
	var out []model.PortPHYConfig
	for _, name := range phyPortOrder {
		snap := s.readPHYUCISnapshot(name)
		if !snap.exists {
			continue
		}
		spd, _ := strconv.Atoi(snap.speed)
		out = append(out, model.PortPHYConfig{
			Name:      name,
			AutoNeg:   snap.autoneg != "0",
			SpeedMbps: spd,
			EEE:       snap.eee == "1",
			Pause:     snap.pause == "1",
		})
	}
	return out
}

// SaveMockHardware restores mock hardware config during rollback.
func (s *Store) SaveMockHardware(cfg model.HardwareConfig) {
	s.mu.Lock()
	s.mockHW = cfg
	s.mu.Unlock()
}

// SaveMockPHY restores mock PHY overrides during rollback.
func (s *Store) SaveMockPHY(cfgs []model.PortPHYConfig) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.mockPHY = make(map[string]model.PortPHYConfig, len(cfgs))
	for _, c := range cfgs {
		s.mockPHY[c.Name] = c
	}
}

// PlanPortPHYImport validates imported port PHY configs and returns preview steps.
func (s *Store) PlanPortPHYImport(cfgs []model.PortPHYConfig) ([]string, error) {
	seen := make(map[string]bool, len(cfgs))
	var steps []string
	for _, c := range cfgs {
		speeds, ok := allowedPHYSpeeds[c.Name]
		if !ok || !speeds[c.SpeedMbps] || (!c.AutoNeg && c.SpeedMbps == 0) {
			return nil, fmt.Errorf("无效网口或协商速率: %s (%d)", c.Name, c.SpeedMbps)
		}
		if seen[c.Name] {
			return nil, fmt.Errorf("重复的网口 PHY 配置: %s", c.Name)
		}
		seen[c.Name] = true
		steps = append(steps, fmt.Sprintf("恢复 %s 物理层（自动协商 %s，速率 %d，EEE %s，流控 %s）",
			c.Name, onOff(c.AutoNeg), c.SpeedMbps, onOff(c.EEE), onOff(c.Pause)))
	}
	return steps, nil
}

// ApplyPortPHYImport applies imported port PHY configs while gracefully skipping
// unsupported per-port features (e.g. lan1 pause or lan2-lan4 EEE) and unchanged ports.
func (s *Store) ApplyPortPHYImport(cfgs []model.PortPHYConfig) error {
	if _, err := s.PlanPortPHYImport(cfgs); err != nil {
		return err
	}
	if s.mock {
		s.SaveMockPHY(cfgs)
		return nil
	}
	for _, c := range cfgs {
		cur := phy.Read(s.execCmd, c.Name)
		target := cur
		if c.AutoNeg {
			target.Auto = true
			if !cur.AutoKnown || !cur.Auto {
				if err := s.runStep("ethtool", "-s", c.Name, "autoneg", "on"); err != nil {
					return err
				}
			}
		} else {
			target.Auto, target.Speed, target.Duplex = false, c.SpeedMbps, "full"
			if !cur.AutoKnown || cur.Auto || cur.Speed != c.SpeedMbps || cur.Duplex != "full" {
				if err := s.runStep("ethtool", "-s", c.Name, "autoneg", "off", "speed", strconv.Itoa(c.SpeedMbps), "duplex", "full"); err != nil {
					return err
				}
			}
		}
		if cur.EEEKnown {
			target.EEE = c.EEE
			if cur.EEE != c.EEE {
				if err := s.runStep("ethtool", "--set-eee", c.Name, "eee", onOff(c.EEE)); err != nil {
					return err
				}
			}
		}
		if cur.PauseKnown {
			target.RX, target.TX = c.Pause, c.Pause
			if (cur.RX || cur.TX) != c.Pause {
				if err := s.runStep("ethtool", "-A", c.Name, "autoneg", onOff(cur.PauseAuto), "rx", onOff(c.Pause), "tx", onOff(c.Pause)); err != nil {
					return err
				}
			}
		}
		if err := s.persistPHY(c.Name, target, cur.EEEKnown, cur.PauseKnown); err != nil {
			return err
		}
	}
	return nil
}
