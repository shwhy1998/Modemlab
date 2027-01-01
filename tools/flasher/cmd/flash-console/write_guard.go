package main

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// The process flag survives HTTP requests. The directory on the modem survives
// a console restart until independent readback or explicit stock recovery.
const envPendingDir = "/tmp/.modemlab-env-pending"

func (tc *TelnetClient) requireIdleWriter() error {
	out, err := tc.exec("/tmp/mtd_env_tool --idle", 10*time.Second)
	if err == nil {
		for _, line := range strings.Split(out, "\n") {
			if strings.TrimSpace(line) == "IDLE_OK" {
				return nil
			}
		}
	}
	return errors.New("无法确认写入工具空闲，请保持通电，确认工具版本匹配并等待设备端写入结束")
}

// An earlier success is no longer sufficient if another console has
// started a write or restored stock on the same boot.
func (tc *TelnetClient) verifyRebootEnv(want string) error {
	if err := tc.requireIdleWriter(); err != nil {
		return err
	}
	sum, err := tc.snapshotCurrentEnvMD5()
	if err != nil || sum != want {
		return errors.New("重启前无法核实步骤 1 写入的环境，禁止重启")
	}
	if _, err := tc.exec("[ ! -e "+envPendingDir+" ]", 10*time.Second); err != nil {
		return errors.New("无法排除其他待核查写入，禁止重启")
	}
	return nil
}

func (a *App) writeAndVerify(tc *TelnetClient, boot, name, digest string, restore bool) error {
	if id, err := tc.readBootID(); err != nil || id != boot {
		return errors.New("写入前无法确认同一次启动，已停止")
	}
	if err := tc.requireIdleWriter(); err != nil {
		return err
	}
	// A repeated successful operation only needs to verify the existing bytes.
	current, err := tc.snapshotCurrentEnvMD5()
	if err != nil {
		return fmt.Errorf("无法核实当前闪存，请勿重启：%w", err)
	}

	a.mu.Lock()
	a.envPending = true
	a.step1OK = false
	a.mu.Unlock()
	const warning = "请勿重启、断电或重复写入，保持本控制台开启，核查后使用紧急回退"
	// Only an explicitly requested, verified restore can take over an existing
	// marker. The tool itself re-acquires the nonblocking lock before erasing.
	reserve := "mkdir " + envPendingDir
	if restore {
		reserve = "mkdir -p " + envPendingDir
	}
	if _, err := tc.exec(reserve, 10*time.Second); err != nil {
		return fmt.Errorf("已有待核查写入或无法取得写入权限。%s", warning)
	}
	if current != digest {
		a.logf("INFO", "开始写入 %s，切勿断电或重启", name)
		out, err := tc.exec("/tmp/mtd_env_tool /tmp/"+name+" "+digest, 30*time.Second)
		if err != nil {
			return fmt.Errorf("设备端写入结果未确认（%w）。%s", err, warning)
		}
		if !strings.Contains(out, "WRITER_LOCKED") || !strings.Contains(out, "WRITE_OK md5="+digest) {
			return fmt.Errorf("缺少持锁写入与回读成功标记。%s", warning)
		}
	} else {
		a.logf("INFO", "当前环境已与目标一致，跳过擦写并独立回读")
	}
	current, err = tc.snapshotCurrentEnvMD5()
	if err != nil || current != digest {
		return fmt.Errorf("独立回读校验失败。%s", warning)
	}
	out, err := tc.exec("/tmp/mtd_env_tool --confirm "+digest, 15*time.Second)
	if err != nil || !strings.Contains(out, "CONFIRM_OK") {
		return errors.New("回读已通过，但未确认写入标记已解除，请勿重启或重复写入")
	}
	a.mu.Lock()
	a.envPending = false
	a.mu.Unlock()
	return nil
}
