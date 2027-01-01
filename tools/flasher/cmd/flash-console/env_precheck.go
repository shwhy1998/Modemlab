package main

import (
	"encoding/base64"
	"fmt"
	"strings"
	"time"

	"modemlab/tools/flasher/internal/ubootenv"
)

const envPrecheckPath = "/tmp/env_precheck.bin"

// Check the intended new conversion independently of the current device dump.
func (tc *TelnetClient) precheckWriteEnv(stock, final []byte, pcIP string) error {
	if err := ubootenv.ValidateFinalEnv(stock, final, pcIP); err != nil {
		return fmt.Errorf("本地生成文件与原厂备份及当前电脑 IP 不匹配: %w", err)
	}
	return tc.precheckDeviceEnv(stock, final)
}

func (tc *TelnetClient) precheckRestoreEnv(stock []byte, pcIP string) error {
	if err := ubootenv.ValidateStockEnv(stock); err != nil {
		return fmt.Errorf("无效原厂备份: %w", err)
	}
	// The derived candidate accelerates the common restore case. A stock
	// snapshot can still be restored even when a new conversion is impossible.
	derived, _ := ubootenv.BuildZWRTEnv(stock, pcIP)
	return tc.precheckDeviceEnv(stock, derived)
}

func (tc *TelnetClient) snapshotCurrentEnvMD5() (string, error) {
	out, err := tc.exec("rm -f "+envPrecheckPath+" && mtd_debug read /dev/mtd1 0x280000 0x20000 "+envPrecheckPath+" && md5sum "+envPrecheckPath, 30*time.Second)
	if err != nil {
		return "", fmt.Errorf("读取当前环境失败: %w", err)
	}
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && strings.TrimPrefix(fields[1], "*") == envPrecheckPath && len(fields[0]) == 32 && md5HexRe.MatchString(fields[0]) {
			return strings.ToLower(fields[0]), nil
		}
	}
	return "", fmt.Errorf("未收到当前环境 MD5")
}

func (tc *TelnetClient) precheckDeviceEnv(stock, derived []byte) error {
	currentMD5, err := tc.snapshotCurrentEnvMD5()
	if err != nil {
		return err
	}
	// A matching digest lets us validate known exact bytes without sending
	// the whole snapshot over Telnet. Other digests may represent a previous
	// conversion with a different computer IP, so fetch the actual bytes.
	for _, candidate := range [][]byte{stock, derived} {
		_, digest, err := ubootenv.ValidateEnvBlob(candidate)
		if err == nil && digest == currentMD5 {
			return ubootenv.ValidateDeviceEnv(stock, candidate)
		}
	}
	current, err := tc.readEnvSnapshot(envPrecheckPath)
	if err != nil {
		return err
	}
	_, digest, err := ubootenv.ValidateEnvBlob(current)
	if err != nil || digest != currentMD5 {
		return fmt.Errorf("当前光猫环境 CRC32 或 MD5 校验失败")
	}
	return ubootenv.ValidateDeviceEnv(stock, current)
}

// Never log the encoded environment. Callers verify the snapshot digest
// against the modem MD5 before using the retrieved bytes.
func (tc *TelnetClient) readEnvSnapshot(path string) ([]byte, error) {
	dl := time.Now().Add(60 * time.Second)
	cmd := "echo ENV_\"\"BEGIN; if command -v base64 >/dev/null; then base64 " + path + "; else busybox base64 " + path + "; fi; echo ENV_\"\"END_$?"
	out, err := tc.transferOutput(cmd, func() time.Time { return dl }, 256<<10)
	if err != nil {
		return nil, fmt.Errorf("未完整收到备份")
	}
	_, body, ok := strings.Cut(out, "ENV_BEGIN")
	body, _, ended := strings.Cut(body, "ENV_END_0")
	if !ok || !ended {
		return nil, fmt.Errorf("请确认原厂系统支持 base64")
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(body))
	if err != nil || len(raw) != ubootenv.EnvSize {
		return nil, fmt.Errorf("备份编码异常或长度不等于 128 KiB")
	}
	return raw, nil
}
