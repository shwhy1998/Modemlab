package main

import (
	"fmt"
	"regexp"
	"strings"
	"time"
)

var bootIDLine = regexp.MustCompile(`(?m)^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}\r?$`)

func (t *TelnetClient) readBootID() (string, error) {
	out, err := t.exec("cat /proc/sys/kernel/random/boot_id", 10*time.Second)
	if err != nil {
		return "", err

	}
	ids := bootIDLine.FindAllString(out, -1)
	if len(ids) != 1 {
		return "", fmt.Errorf("invalid boot_id")

	}
	id := strings.ToLower(strings.TrimSpace(ids[0]))
	if id == "00000000-0000-0000-0000-000000000000" {
		return "", fmt.Errorf("zero boot_id")

	}
	return id, nil
}
func (a *App) sendGuardedReboot(tc *TelnetClient, writtenBootID, writtenMD5 string, itb *firmwareImage) error {
	currentBootID, err := tc.readBootID()
	if err != nil || currentBootID != writtenBootID {
		return fmt.Errorf("启动标识无法核对或不匹配，禁止重启")
	}
	if err := tc.verifyRebootEnv(writtenMD5); err != nil {
		return err
	}
	a.mu.Lock()
	a.pinnedBoot = itb
	a.step1OK = false
	a.mu.Unlock()
	n, err := tc.conn.Write([]byte("reboot\r\n"))
	if err != nil || n != len("reboot\r\n") {
		return fmt.Errorf("重启命令发送结果未知 (%d bytes, %v)", n, err)
	}
	return nil
}
