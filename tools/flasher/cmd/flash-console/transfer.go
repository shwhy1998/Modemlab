package main

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"net"
	"regexp"
	"strings"
	"time"

	"modemlab/tools/flasher/internal/ubootenv"
)

const (
	transferIdle  = 30 * time.Second
	transferLimit = 5 * time.Minute
)

// One Telnet command owns one transfer. App.mu guards all mutable fields.
type fileTransfer struct {
	name                  string
	remoteName            string
	upload                bool
	start, last, reported time.Time
	requested             bool
	socket                *net.UDPConn
	finalSent             bool
	block                 uint16
	size                  int
	stock                 []byte
}

func (a *App) matchTransfer(peer *net.UDPAddr, name string, upload bool) *fileTransfer {
	a.mu.Lock()
	defer a.mu.Unlock()
	tr := a.transfer
	if tr == nil || tr.upload != upload || name == "" || name != tr.remoteName || !peer.IP.Equal(net.ParseIP(a.modemIP)) {
		return nil
	}
	return tr
}

// A command owns one UDP transfer port. The original handler retries its
// packets, so a repeated request must not start a second data stream.
func (a *App) claimTransfer(tr *fileTransfer, tx *net.UDPConn) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.transfer != tr || tr.requested {
		return false
	}
	tr.requested, tr.socket = true, tx
	return true
}

// Caller holds App.mu. Closing also interrupts handlers waiting for an ACK.
func (a *App) endTransferLocked() {
	if a.transfer != nil && a.transfer.socket != nil {
		a.transfer.socket.Close()
	}
	a.transfer = nil
}

func (a *App) transferActive(tr *fileTransfer) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.transfer == tr
}

// A retry or a delayed packet from the previous command cannot renew the timer.
func (a *App) advanceTransfer(tr *fileTransfer, block uint16, n, total int, stock []byte) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.transfer != tr {
		return
	}
	if stock != nil && tr.stock == nil {
		tr.stock = stock
	}
	if n <= tr.size {
		return
	}
	now := time.Now()
	tr.size, tr.block, tr.last = n, block, now
	if now.Sub(tr.reported) < time.Second && n != total {
		return
	}
	tr.reported = now
	direction := "发送"
	if tr.upload {
		direction = "接收"
	}
	a.tftpStats = fmt.Sprintf("%s %s · %.1f%% · %d/%d B · %.1f KiB/s · 块 #%d", direction, tr.name, 100*float64(n)/float64(total), n, total, float64(n)/1024/now.Sub(tr.start).Seconds(), block)
}

func (tr *fileTransfer) deadline() time.Time {
	dl := tr.last.Add(transferIdle)
	if maxEnd := tr.start.Add(transferLimit); dl.After(maxEnd) {
		return maxEnd
	}
	return dl
}

func (tr *fileTransfer) detail() string {
	if !tr.requested {
		return "未收到光猫的 TFTP 请求，请检查直连网卡 IP 和本程序的 UDP 69 入站权限"
	}
	if tr.block == 0 {
		return "已收到请求，但首块未确认，请检查本程序的 UDP 传输端口是否被拦截"
	}
	return fmt.Sprintf("最后进度为块 #%d（%d 字节），请检查网线与本程序的 UDP 通信", tr.block, tr.size)
}

var transferRC = regexp.MustCompile("(?m)^TFTP_RC_([0-9]{1,3})\\r*$")

// Map known errors without forwarding arbitrary terminal output to the browser.
func (tr *fileTransfer) failureDetail(code, output string) string {
	msg := strings.ToLower(output)
	switch {
	case code == "127" || strings.Contains(msg, "tftp: not found"):
		return "光猫端找不到 tftp 命令，请确认原厂系统是否提供 TFTP 客户端"
	case strings.Contains(msg, "usage: tftp"), strings.Contains(msg, "invalid option"), strings.Contains(msg, "illegal option"):
		return "光猫端 tftp 不支持当前命令参数，请检查原厂客户端支持的传输方式"
	case strings.Contains(msg, "no space left"):
		return "光猫临时目录空间不足"
	default:
		return tr.detail()
	}
}

// Split markers cannot match the echoed command. Reuse the shell only
// after seeing completion, even when the remote TFTP command failed.
func (a *App) runTransfer(tc *TelnetClient, name string, upload bool) (stock []byte, shellReady bool, err error) {
	if (upload && name != "env_stock.bin") || (!upload && name != "env_stock.bin" && name != "env_final.bin" && name != "mtd_env_tool") {
		return nil, false, fmt.Errorf("不支持的 TFTP 文件或传输方向")
	}
	now := time.Now()
	tr := &fileTransfer{name: name, remoteName: rand.Text(), upload: upload, start: now, last: now}
	a.mu.Lock()
	if a.transfer != nil {
		a.mu.Unlock()
		return nil, false, fmt.Errorf("已有 TFTP 命令正在传输")
	}
	a.transfer = tr
	a.tftpStats = "等待光猫请求 " + name
	a.mu.Unlock()
	cmd := fmt.Sprintf("tftp -g -r %s -l /tmp/%s %s", tr.remoteName, name, a.pcIP)
	if upload {
		cmd = fmt.Sprintf("tftp -p -l /tmp/%s -r %s %s", name, tr.remoteName, a.pcIP)
	}
	out, readErr := tc.transferOutput(cmd+"; rc=$?; echo; echo TFTP_\"\"RC_$rc", func() time.Time {
		a.mu.Lock()
		defer a.mu.Unlock()
		return tr.deadline()
	}, 16384)
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.transfer != tr {
		return nil, false, fmt.Errorf("TFTP 服务已停止")
	}
	a.endTransferLocked()
	a.tftpStats = "传输失败 · " + name
	if readErr != nil {
		reason := "未收到光猫命令完成标记"
		if time.Since(tr.start) >= transferLimit {
			reason = "传输超过 5 分钟"
		} else if time.Since(tr.last) >= transferIdle {
			reason = "连续 30 秒无新进度"
		}
		return nil, false, fmt.Errorf("%s，%s（%v）", reason, tr.detail(), readErr)
	}
	rc := transferRC.FindStringSubmatch(out)
	if rc == nil {
		return nil, false, fmt.Errorf("未能确认光猫 TFTP 退出码，已中止")
	}
	if rc[1] != "0" {
		return nil, true, fmt.Errorf("光猫 TFTP 退出码 %s，%s", rc[1], tr.failureDetail(rc[1], out))
	}
	if !upload && !tr.finalSent {
		return nil, true, fmt.Errorf("光猫报告成功，但%s", tr.detail())
	}
	if upload && tr.stock == nil {
		return nil, true, fmt.Errorf("未收到完整的原厂备份，%s", tr.detail())
	}
	a.tftpStats = name + " 传输完成"
	return tr.stock, true, nil
}

func (tc *TelnetClient) transferOutput(cmd string, deadline func() time.Time, limit int) (string, error) {
	if _, err := tc.conn.Write([]byte(cmd + "; echo DONE_\"\"MARK_8787\r\n")); err != nil {
		return "", err
	}
	return tc.readUntilDeadline(deadline, limit, func(b []byte) bool { return bytes.Contains(b, []byte("DONE_MARK_8787")) })
}

func (a *App) receiveStock(tc *TelnetClient) ([]byte, error) {
	raw, ready, err := a.runTransfer(tc, "env_stock.bin", true)
	if err == nil || !ready {
		return raw, err
	}
	a.logf("WARN", "原厂备份回传失败（%v），尝试通过当前 Telnet 会话只读获取", err)
	a.mu.Lock()
	a.tftpStats = "正在通过 Telnet 读取原厂备份"
	a.mu.Unlock()
	raw, backupErr := tc.readStockBackup()
	a.mu.Lock()
	a.tftpStats = "Telnet 回传完成"
	if backupErr != nil {
		a.tftpStats = "原厂备份回传失败"
	}
	a.mu.Unlock()
	if backupErr != nil {
		return nil, fmt.Errorf("%v。Telnet 备用读取失败（%v），请排查后重试步骤 0", err, backupErr)
	}
	return raw, nil
}

// Never log the encoded environment. The caller checks length, CRC32 and
// modem MD5 regardless of how the bytes arrived.
func (tc *TelnetClient) readStockBackup() ([]byte, error) {
	dl := time.Now().Add(60 * time.Second)
	cmd := "echo ENV_\"\"BEGIN; if command -v base64 >/dev/null; then base64 /tmp/env_stock.bin; else busybox base64 /tmp/env_stock.bin; fi; echo ENV_\"\"END_$?"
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

func (a *App) pullFile(tc *TelnetClient, name string) error {
	_, _, err := a.runTransfer(tc, name, false)
	if err != nil {
		err = fmt.Errorf("拉取 %s 失败（未动闪存）：%w", name, err)
		a.logf("ERR", "%v", err)
	}
	return err
}
