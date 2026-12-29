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
	var attempted int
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
		return nil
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
		return errors.Join(errs...)
	}
	return change, nil
}
