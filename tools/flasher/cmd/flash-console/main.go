package main

import (
	"bytes"
	"crypto/md5"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"modemlab/tools/flasher/internal/ubootenv"
)

type LogEntry struct {
	Time  string `json:"time"`
	Level string `json:"level"`
	Msg   string `json:"msg"`
}

type App struct {
	baseDir     string
	modemIP     string
	pcIP        string
	defaultUser string
	defaultPass string

	mu               sync.Mutex
	logs             []LogEntry
	tftpConn         *net.UDPConn
	tftpActive       bool
	tftpStats        string
	transfer         *fileTransfer
	step0State       string
	busy             bool
	step1OK          bool
	step1BootID      string
	step1MD5         string
	restore          *restoreBinding
	envPending       bool
	upgradePending   string
	pinnedBoot       *firmwareImage
	fwCache          firmwareCache
	lastProbeAt      time.Time
	lastTelnetOnline bool
	lastSSHOnline    bool
}

type credRequest struct {
	TelnetUser string `json:"telnet_user"`
	TelnetPass string `json:"telnet_pass"`
}

var md5HexRe = regexp.MustCompile(`\b[0-9a-fA-F]{32}\b`)

func nullKnownHostsPath() string {
	if runtime.GOOS == "windows" {
		return "NUL"
	}
	return "/dev/null"
}

func validateStockProcMTD(mtdOut string) error {
	var hasMTD1, hasMTD3 bool
	for _, raw := range strings.Split(mtdOut, "\n") {
		line := strings.ToLower(strings.TrimSpace(raw))
		if strings.HasPrefix(line, "mtd1:") && strings.Contains(line, "00300000") && strings.Contains(line, "u-boot") {
			hasMTD1 = true
		}
		if strings.HasPrefix(line, "mtd3:") && strings.Contains(line, "00400000") &&
			(strings.Contains(line, "parameter tags") || strings.Contains(line, "param")) {
			hasMTD3 = true
		}
	}
	if !hasMTD1 || !hasMTD3 {
		return fmt.Errorf("原厂 /proc/mtd 分区表校验未通过 (mtd1=%v, mtd3=%v)", hasMTD1, hasMTD3)
	}
	return nil
}

func validateZWRTProcMTD(mtdOut string) error {
	want := map[string]string{
		"2": "00400000 parameter tags",
		"6": "01000000 kernel",
		"7": "0d800000 ubi",
	}
	row := regexp.MustCompile(`^mtd(0|[1-9][0-9]*):\s+([a-f0-9]{8})\s+[a-f0-9]{8}\s+"([^"]+)"$`)
	seen := make(map[string]bool)
	for _, line := range strings.Split(strings.TrimSpace(mtdOut), "\n") {
		line = strings.TrimSpace(line)
		if strings.Join(strings.Fields(line), " ") == "dev: size erasesize name" {
			continue
		}
		m := row.FindStringSubmatch(line)
		if m == nil || seen[m[1]] {
			return fmt.Errorf("ZWRT /proc/mtd 格式错误或分区号重复")
		}
		seen[m[1]] = true
		if expected, ok := want[m[1]]; ok && m[2]+" "+m[3] != expected {
			return fmt.Errorf("ZWRT mtd%s 大小或标签不匹配 F7005TV3 布局，应为 %s", m[1], expected)
		}
	}
	if !seen["2"] || !seen["6"] || !seen["7"] {
		return fmt.Errorf("ZWRT /proc/mtd 缺少 F7005TV3 必需的 mtd2、mtd6 或 mtd7")
	}
	return nil
}

func validateFinalEnv(blob []byte) (uint32, string, error) {
	crc, md5Hex, err := ubootenv.ValidateEnvBlob(blob)
	if err != nil {
		return 0, "", err
	}
	kvs, _, _, err := ubootenv.ParseEnv(blob)
	if err != nil {
		return 0, "", err
	}
	var mtdparts, bootcmd string
	for _, kv := range kvs {
		switch kv[0] {
		case "mtdparts":
			mtdparts = kv[1]
		case "bootcmd":
			bootcmd = kv[1]
		}
	}
	if mtdparts != ubootenv.F7005TV3MtdParts {
		return 0, "", fmt.Errorf("env_final.bin mtdparts 与 F7005TV3 ZWRT 布局不匹配")
	}
	if !strings.Contains(bootcmd, "test.itb") || !strings.Contains(bootcmd, "bootm 0x88000000#config-1") {
		return 0, "", fmt.Errorf("env_final.bin bootcmd 缺少 test.itb 或 bootm 0x88000000#config-1")
	}
	return crc, md5Hex, nil
}

func (a *App) logf(level, format string, args ...any) {
	a.mu.Lock()
	defer a.mu.Unlock()
	msg := fmt.Sprintf(format, args...)
	now := time.Now().Format("15:04:05")
	a.logs = append(a.logs, LogEntry{
		Time:  now,
		Level: level,
		Msg:   msg,
	})
	if len(a.logs) > 400 {
		a.logs = a.logs[len(a.logs)-400:]
	}
	fmt.Printf("[%s] [%s] %s\n", now, level, msg)
}

func (a *App) searchDirs() []string {
	return []string{
		a.baseDir,
		filepath.Join(a.baseDir, "tools"),
		filepath.Join(a.baseDir, "firmware"),
		filepath.Join(a.baseDir, "backup"),
	}
}

func (a *App) findNamedFile(names ...string) string {
	for _, dir := range a.searchDirs() {
		for _, name := range names {
			p := filepath.Join(dir, name)
			if st, err := os.Stat(p); err == nil && !st.IsDir() {
				return p
			}
		}
	}
	return ""
}

func (a *App) findEnvTool() string {
	return a.findNamedFile("mtd_env_tool", "mtd-env-tool-linux-arm64")
}

func (a *App) findEnvFiles() (finalPath string, stockPath string) {
	finalPath = a.findNamedFile("env_final.bin")
	stockPath = a.findNamedFile("env_stock.bin")
	if stockPath == "" {
		p := filepath.Join(a.baseDir, "backup", "env_stock.bin")
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			stockPath = p
		}
	}
	return
}

func fileDigests(p string) (size int64, md5hex string, sha256hex string, ok bool) {
	if p == "" {
		return 0, "", "", false
	}
	f, err := os.Open(p)
	if err != nil {
		return 0, "", "", false
	}
	defer f.Close()
	h1 := md5.New()
	h2 := sha256.New()
	n, err := io.Copy(io.MultiWriter(h1, h2), f)
	if err != nil {
		return 0, "", "", false
	}
	return n, hex.EncodeToString(h1.Sum(nil)), hex.EncodeToString(h2.Sum(nil)), true
}

func hasLocalIP(target string) ([]string, bool) {
	var ips []string
	found := false
	ifaces, _ := net.Interfaces()
	for _, ifc := range ifaces {
		if ifc.Flags&net.FlagUp == 0 {
			continue
		}
		addrs, _ := ifc.Addrs()
		for _, ad := range addrs {
			if ipn, ok := ad.(*net.IPNet); ok {
				if v4 := ipn.IP.To4(); v4 != nil && !v4.IsLoopback() {
					s := v4.String()
					ips = append(ips, s)
					if s == target {
						found = true
					}
				}
			}
		}
	}
	return ips, found
}

func tcpReachable(addr string, timeout time.Duration) bool {
	c, err := net.DialTimeout("tcp", addr, timeout)
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}

func (a *App) resolveCreds(r *http.Request) (string, string) {
	user := a.defaultUser
	pass := a.defaultPass
	if r != nil && r.Body != nil {
		var req credRequest
		if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err == nil {
			if strings.TrimSpace(req.TelnetUser) != "" {
				user = strings.TrimSpace(req.TelnetUser)
			}
			if req.TelnetPass != "" {
				pass = req.TelnetPass
			}
		}
	}
	if user == "" {
		user = "root"
	}
	return user, pass
}

// --- Built-in TFTP Server (UDP 69, RFC 1350 + RFC 2347/2348/2349 blksize/tsize) ---

func sendTFTPError(conn *net.UDPConn, raddr *net.UDPAddr, code uint16, msg string) {
	pkt := make([]byte, 4+len(msg)+1)
	binary.BigEndian.PutUint16(pkt[0:2], 5) // ERROR
	binary.BigEndian.PutUint16(pkt[2:4], code)
	copy(pkt[4:], msg)
	_, _ = conn.WriteToUDP(pkt, raddr)
}

func (a *App) startTFTP() error {
	a.mu.Lock()
	if a.tftpActive {
		a.mu.Unlock()
		return nil
	}
	conn, err := a.listenTFTP(69)
	if err != nil {
		a.mu.Unlock()
		return err
	}
	a.tftpConn = conn
	a.tftpActive = true
	a.tftpStats = "正在监听 UDP 69，等待光猫请求..."
	a.mu.Unlock()

	a.logf("OK", "内置 TFTP 服务已启动 (%s)", conn.LocalAddr())
	go a.serveTFTP(conn)
	return nil
}

func (a *App) isTFTPActive() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.tftpActive
}

func sameUDPAddr(a, b *net.UDPAddr) bool {
	return a != nil && b != nil && a.Port == b.Port && a.IP.Equal(b.IP)
}

func (a *App) stopTFTP() error {
	a.mu.Lock()
	if a.busy {
		a.mu.Unlock()
		return errors.New("任务执行中，不能停止 TFTP")
	}
	if a.tftpConn != nil {
		_ = a.tftpConn.Close()
		a.tftpConn = nil
	}
	a.tftpActive = false
	a.pinnedBoot = nil
	a.tftpStats = "已停止"
	a.endTransferLocked()
	a.mu.Unlock()
	a.logf("INFO", "内置 TFTP 服务已停止")
	return nil
}

func (a *App) resolveTFTPFile(name string, tr *fileTransfer) string {
	if tr != nil {
		switch tr.name {
		case "env_final.bin", "env_stock.bin":
			finalPath, stockPath := a.findEnvFiles()
			if tr.name == "env_stock.bin" {
				return stockPath
			}
			return finalPath
		case "mtd_env_tool":
			return a.findEnvTool()
		}
	}
	return ""
}

func (a *App) serveTFTP(conn *net.UDPConn) {
	buf := make([]byte, 2048)
	for {
		n, raddr, err := conn.ReadFromUDP(buf)
		if err != nil {
			return
		}
		if n < 4 {
			continue
		}
		if !raddr.IP.Equal(net.ParseIP(a.modemIP)) {
			sendTFTPError(conn, raddr, 2, "peer not permitted")
			continue
		}
		opcode := binary.BigEndian.Uint16(buf[0:2])
		parts := bytes.Split(buf[2:n], []byte{0})
		if len(parts) < 2 {
			continue
		}
		reqFile := string(parts[0])
		opts := map[string]string{}
		for i := 2; i+1 < len(parts); i += 2 {
			k := strings.ToLower(string(parts[i]))
			v := string(parts[i+1])
			if k != "" {
				opts[k] = v
			}
		}
		switch opcode {
		case 1: // RRQ
			go a.handleTFTPRRQ(raddr, reqFile, opts)
		case 2: // WRQ (restricted to Step 0 env_stock.bin upload)
			go a.handleTFTPWRQ(raddr, reqFile, opts)
		default:
			sendTFTPError(conn, raddr, 4, "illegal TFTP operation")
		}
	}
}

func (a *App) listenTFTP(port int) (*net.UDPConn, error) {
	ip := net.ParseIP(a.pcIP).To4()
	if ip == nil || ip.IsUnspecified() || ip.IsMulticast() || ip.Equal(net.IPv4bcast) {
		return nil, fmt.Errorf("请先为直连网卡设置有效的静态 IPv4 地址（当前配置 %q）", a.pcIP)
	}
	if !ip.IsLoopback() {
		if _, ok := hasLocalIP(ip.String()); !ok {
			return nil, fmt.Errorf("请先为直连网卡设置静态 IPv4 地址 %s，再启动 TFTP", ip)
		}
	}
	addr := &net.UDPAddr{IP: ip, Port: port}
	conn, err := net.ListenUDP("udp4", addr)
	if err != nil {
		return nil, fmt.Errorf("监听 %s 失败，请检查端口占用与监听权限: %w", addr, err)
	}
	return conn, nil
}

func (a *App) handleTFTPRRQ(raddr *net.UDPAddr, reqFile string, opts map[string]string) {
	tr := a.matchTransfer(raddr, reqFile, false)
	tx, err := a.listenTFTP(0)
	if err != nil {
		a.logf("ERR", "TFTP 创建传输端口失败: %v", err)
		return
	}
	defer tx.Close()

	if tr != nil {
		if !a.claimTransfer(tr, tx) {
			return
		}
		reqFile = tr.name
	}
	data, err := a.tftpPayload(reqFile, tr)
	if err != nil {
		sendTFTPError(tx, raddr, 1, "file not allowed or not found")
		a.logf("ERR", "TFTP 读取文件失败 (%v)", err)
		return
	}

	blkSize := 512
	var oack bytes.Buffer
	hasOpt := false
	if v, ok := opts["blksize"]; ok {
		if n, err := strconv.Atoi(v); err == nil && n >= 8 && n <= 1468 {
			blkSize = n
			hasOpt = true
			oack.WriteString("blksize")
			oack.WriteByte(0)
			oack.WriteString(strconv.Itoa(blkSize))
			oack.WriteByte(0)
		}
	}
	if _, ok := opts["tsize"]; ok {
		hasOpt = true
		oack.WriteString("tsize")
		oack.WriteByte(0)
		oack.WriteString(strconv.Itoa(len(data)))
		oack.WriteByte(0)
	}

	a.logf("INFO", "TFTP 开始发送 %s (%d 字节, blksize=%d) -> %s", reqFile, len(data), blkSize, raddr.String())
	ackBuf := make([]byte, 512)

	if hasOpt {
		pkt := append([]byte{0, 6}, oack.Bytes()...)
		acked := false
		for retry := 0; retry < 5 && !acked; retry++ {
			if _, err := tx.WriteToUDP(pkt, raddr); err != nil {
				return
			}
			retryDeadline := time.Now().Add(2 * time.Second)
			for {
				_ = tx.SetReadDeadline(retryDeadline)
				n, from, err := tx.ReadFromUDP(ackBuf)
				if err != nil {
					break
				}
				if !sameUDPAddr(from, raddr) {
					sendTFTPError(tx, from, 5, "unknown transfer ID")
					continue
				}
				if n < 4 {
					continue
				}
				op := binary.BigEndian.Uint16(ackBuf[0:2])
				if op == 5 {
					a.logf("ERR", "TFTP 客户端拒绝 OACK: %s", string(bytes.TrimRight(ackBuf[4:n], "\x00")))
					return
				}
				if op == 4 && binary.BigEndian.Uint16(ackBuf[2:4]) == 0 {
					acked = true
					break
				}
			}
		}
		if !acked {
			a.logf("ERR", "TFTP OACK 未收到确认 (ACK 0)，已中止本次传输")
			return
		}
	}

	var block uint16 = 1
	offset := 0
	for {
		end := offset + blkSize
		if end > len(data) {
			end = len(data)
		}
		chunk := data[offset:end]
		pkt := make([]byte, 4+len(chunk))
		binary.BigEndian.PutUint16(pkt[0:2], 3)
		binary.BigEndian.PutUint16(pkt[2:4], block)
		copy(pkt[4:], chunk)

		acked := false
		for retry := 0; retry < 8 && !acked; retry++ {
			if tr != nil && !a.transferActive(tr) {
				return
			}
			if retry == 1 {
				a.logf("WARN", "TFTP %s 块 #%d 暂未确认，正在重发", reqFile, block)
			}
			var sendErr error
			if tr != nil && len(chunk) < blkSize {
				// The shell may report success before this goroutine reads the
				// last ACK. Publish the final send atomically with revocation.
				a.mu.Lock()
				_, sendErr = tx.WriteToUDP(pkt, raddr)
				tr.finalSent = sendErr == nil
				a.mu.Unlock()
			} else {
				_, sendErr = tx.WriteToUDP(pkt, raddr)
			}
			if sendErr != nil {
				if tr != nil && !a.transferActive(tr) {
					return
				}
				a.logf("ERR", "TFTP 发送 %s 块 #%d 失败: %v", reqFile, block, sendErr)
				return
			}
			retryDeadline := time.Now().Add(2 * time.Second)
			for {
				_ = tx.SetReadDeadline(retryDeadline)
				n, from, err := tx.ReadFromUDP(ackBuf)
				if err != nil {
					break
				}
				if !sameUDPAddr(from, raddr) {
					sendTFTPError(tx, from, 5, "unknown transfer ID")
					continue
				}
				if n < 4 {
					continue
				}
				op := binary.BigEndian.Uint16(ackBuf[0:2])
				if op == 5 {
					a.logf("ERR", "TFTP 客户端上报错误中止 %s: %s", reqFile, string(bytes.TrimRight(ackBuf[4:n], "\x00")))
					return
				}
				if op == 4 && binary.BigEndian.Uint16(ackBuf[2:4]) == block {
					acked = true
					break
				}
			}
		}
		if !acked {
			a.logf("ERR", "TFTP 发送 %s 在块 #%d 超时中断", reqFile, block)
			return
		}
		offset = end
		if tr != nil {
			a.advanceTransfer(tr, block, end, len(data), nil)
		} else if block%1024 == 0 || len(chunk) < blkSize {
			pct := 100.0
			if len(data) > 0 {
				pct = float64(offset) * 100 / float64(len(data))
			}
			a.mu.Lock()
			a.tftpStats = fmt.Sprintf("正在发送 %s: %.1f%% (%d / %d B)", reqFile, pct, offset, len(data))
			a.mu.Unlock()
		}
		if len(chunk) < blkSize {
			break
		}
		block++
	}
	if tr == nil {
		a.mu.Lock()
		a.tftpStats = fmt.Sprintf("已完成发送 %s (%d 字节)", reqFile, len(data))
		a.mu.Unlock()
	}
	a.logf("OK", "TFTP 发送完成: %s (%d 字节)", reqFile, len(data))
}

func (a *App) handleTFTPWRQ(raddr *net.UDPAddr, reqFile string, opts map[string]string) {
	tr := a.matchTransfer(raddr, reqFile, true)
	tx, err := a.listenTFTP(0)
	if err != nil {
		a.logf("ERR", "TFTP 创建接收端口失败: %v", err)
		return
	}
	defer tx.Close()

	if tr == nil {
		sendTFTPError(tx, raddr, 2, "upload not permitted")
		return
	}
	if !a.claimTransfer(tr, tx) {
		return
	}

	a.logf("INFO", "已收到光猫上传请求，正在接收 env_stock.bin")
	blkSize := 512
	var oack bytes.Buffer
	hasOpt := false
	if v, ok := opts["blksize"]; ok {
		if n, err := strconv.Atoi(v); err == nil && n >= 8 && n <= 1468 {
			blkSize = n
			hasOpt = true
			oack.WriteString("blksize")
			oack.WriteByte(0)
			oack.WriteString(strconv.Itoa(blkSize))
			oack.WriteByte(0)
		}
	}

	sendAck := func(block uint16) {
		pkt := []byte{0, 4, 0, 0}
		binary.BigEndian.PutUint16(pkt[2:4], block)
		_, _ = tx.WriteToUDP(pkt, raddr)
	}

	initialReply := []byte{0, 4, 0, 0}
	if hasOpt {
		initialReply = append([]byte{0, 6}, oack.Bytes()...)
	}
	if _, err := tx.WriteToUDP(initialReply, raddr); err != nil {
		return
	}

	var received bytes.Buffer
	var expectBlock uint16 = 1
	buf := make([]byte, blkSize+64)
	blockDeadline := time.Now().Add(8 * time.Second)
	for {
		readDeadline := blockDeadline
		if expectBlock == 1 && time.Until(blockDeadline) > 2*time.Second {
			readDeadline = time.Now().Add(2 * time.Second)
		}
		_ = tx.SetReadDeadline(readDeadline)
		n, from, err := tx.ReadFromUDP(buf)
		if err != nil {
			if timeout, ok := err.(net.Error); ok && timeout.Timeout() && readDeadline.Before(blockDeadline) {
				if _, err := tx.WriteToUDP(initialReply, raddr); err == nil {
					continue
				}
			}
			if !a.transferActive(tr) {
				return
			}
			a.logf("ERR", "TFTP 接收 env_stock.bin 超时或失败: %v", err)
			return
		}
		if !sameUDPAddr(from, raddr) {
			sendTFTPError(tx, from, 5, "unknown transfer ID")
			continue
		}
		if n < 4 {
			continue
		}
		op := binary.BigEndian.Uint16(buf[0:2])
		blk := binary.BigEndian.Uint16(buf[2:4])
		if !a.transferActive(tr) {
			return
		}
		if op == 5 {
			a.logf("ERR", "TFTP 客户端上报上传错误: %s", string(bytes.TrimRight(buf[4:n], "\x00")))
			return
		}
		if op != 3 {
			continue
		}
		if blk != expectBlock {
			if blk == expectBlock-1 {
				sendAck(blk)
			}
			continue
		}
		chunk := buf[4:n]
		if len(chunk) > blkSize || received.Len()+len(chunk) > ubootenv.EnvSize {
			sendTFTPError(tx, raddr, 3, "env_stock.bin exceeds 128 KiB limit")
			a.logf("ERR", "TFTP 上传 env_stock.bin 超出 128 KiB 上限，已中止")
			return
		}
		received.Write(chunk)
		// Publish the complete payload before the final ACK can unblock the shell.
		var final []byte
		if len(chunk) < blkSize {
			final = received.Bytes()
		}
		a.advanceTransfer(tr, blk, received.Len(), ubootenv.EnvSize, final)
		sendAck(blk)
		if len(chunk) < blkSize {
			break
		}
		expectBlock++
		blockDeadline = time.Now().Add(8 * time.Second)
	}

	a.logf("INFO", "TFTP 接收 env_stock.bin 完成 (%d 字节)", received.Len())
	// Keep the transfer port briefly so a lost final ACK doesn't turn a
	// complete upload into a client timeout. Never append duplicate DATA.
	_ = tx.SetReadDeadline(time.Now().Add(8 * time.Second))
	for a.transferActive(tr) {
		n, from, err := tx.ReadFromUDP(buf)
		if err != nil {
			return
		}
		if sameUDPAddr(from, raddr) && n >= 4 && binary.BigEndian.Uint16(buf[:2]) == 3 && binary.BigEndian.Uint16(buf[2:4]) == expectBlock {
			sendAck(expectBlock)
		}
	}
}

// --- Telnet Client for Stock Modem ---

const (
	iacStateNormal = iota
	iacStateIAC
	iacStateOpt
	iacStateSB
	iacStateSBIAC
)

var ansiEscapeRe = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)

type TelnetClient struct {
	conn     net.Conn
	iacState int
	iacCmd   byte
}

func stripANSI(s string) string {
	return ansiEscapeRe.ReplaceAllString(s, "")
}

func lastNonEmptyLine(s string) string {
	clean := strings.ReplaceAll(stripANSI(s), "\r", "\n")
	lines := strings.Split(clean, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if trimmed := strings.TrimSpace(lines[i]); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func hasShellPrompt(out string) bool {
	line := lastNonEmptyLine(out)
	if line == "" {
		return false
	}
	low := strings.ToLower(line)
	if strings.HasSuffix(low, "login:") || strings.HasSuffix(low, "password:") || strings.HasSuffix(low, "username:") {
		return false
	}
	last := line[len(line)-1]
	return last == '#' || last == '$'
}

func isLoginPrompt(out string) bool {
	line := strings.ToLower(lastNonEmptyLine(out))
	if line == "" || strings.HasPrefix(line, "last login:") {
		return false
	}
	return strings.HasSuffix(line, "login:") || strings.HasSuffix(line, "username:")
}

func isPasswordPrompt(out string) bool {
	line := strings.ToLower(lastNonEmptyLine(out))
	return strings.HasSuffix(line, "password:")
}

func isAuthRejected(out string) bool {
	low := strings.ToLower(stripANSI(out))
	for _, marker := range []string{
		"login incorrect",
		"login failed",
		"authentication failed",
		"invalid password",
		"bad password",
		"incorrect password",
	} {
		if strings.Contains(low, marker) {
			return true
		}
	}
	return isLoginPrompt(out)
}

func sanitizeTelnetSnippet(out, pass string) string {
	s := stripANSI(out)
	if pass != "" {
		s = strings.ReplaceAll(s, pass, "***")
	}
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " | ")
	var b strings.Builder
	for _, r := range s {
		if r >= 32 && r != 127 {
			b.WriteRune(r)
		}
	}
	res := strings.TrimSpace(b.String())
	for strings.Contains(res, "  ") {
		res = strings.ReplaceAll(res, "  ", " ")
	}
	if len(res) > 160 {
		res = "..." + res[len(res)-160:]
	}
	if res == "" {
		return "<无回显>"
	}
	return res
}

func dialTelnet(addr, user, pass string) (*TelnetClient, error) {
	if user == "" {
		user = "root"
	}
	c, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err != nil {
		return nil, err
	}
	tc := &TelnetClient{conn: c}
	out, err := tc.readUntilMatch(5*time.Second, func(s string) bool {
		return isLoginPrompt(s) || isPasswordPrompt(s) || hasShellPrompt(s)
	})
	if err != nil {
		_ = c.Close()
		if err == io.EOF {
			return nil, fmt.Errorf("Telnet 连接被光猫断开（请先关闭其他 Telnet 窗口后再试；回显: %s）", sanitizeTelnetSnippet(out, pass))
		}
		return nil, fmt.Errorf("等待登录提示超时（回显: %s）: %w", sanitizeTelnetSnippet(out, pass), err)
	}
	if isLoginPrompt(out) {
		if _, err := c.Write([]byte(user + "\r\n")); err != nil {
			_ = c.Close()
			return nil, fmt.Errorf("发送 Telnet 用户名失败: %w", err)
		}
		out, err = tc.readUntilMatch(5*time.Second, func(s string) bool {
			return isPasswordPrompt(s) || hasShellPrompt(s) || isAuthRejected(s)
		})
		if err != nil {
			_ = c.Close()
			if err == io.EOF {
				return nil, fmt.Errorf("发送用户名后 Telnet 连接被光猫断开（请先关闭其他 Telnet 窗口后再试；回显: %s）", sanitizeTelnetSnippet(out, pass))
			}
			return nil, fmt.Errorf("等待密码提示超时（回显: %s）: %w", sanitizeTelnetSnippet(out, pass), err)
		}
	}
	if isPasswordPrompt(out) {
		if pass == "" {
			_ = c.Close()
			return nil, fmt.Errorf("光猫要求输入 Telnet 密码，请在页面填写或通过 -telnet-pass 指定")
		}
		if _, err := c.Write([]byte(pass + "\r\n")); err != nil {
			_ = c.Close()
			return nil, fmt.Errorf("发送 Telnet 密码失败: %w", err)
		}
		out, err = tc.readUntilMatch(3*time.Second, func(s string) bool {
			return hasShellPrompt(s) || isAuthRejected(s)
		})
		if isAuthRejected(out) {
			_ = c.Close()
			return nil, fmt.Errorf("Telnet 登录失败，账号或密码被光猫拒绝（回显: %s）", sanitizeTelnetSnippet(out, pass))
		}
		if err == nil && hasShellPrompt(out) {
			return tc, nil
		}
		if err != nil && !strings.Contains(err.Error(), "timeout") {
			_ = c.Close()
			return nil, fmt.Errorf("Telnet 登录后连接断开（请先关闭其他 Telnet 窗口后再试；回显: %s）", sanitizeTelnetSnippet(out, pass))
		}
		// Fallback probe for non-standard prompts or silent login shells.
		_, _ = c.Write([]byte("echo LOGIN_\"\"OK_8787\r\n"))
		probeOut, probeErr := tc.readUntilMatch(3*time.Second, func(s string) bool {
			return strings.Contains(s, "LOGIN_OK_8787") || hasShellPrompt(s) || isAuthRejected(s)
		})
		combined := out + "\n" + probeOut
		if isAuthRejected(combined) {
			_ = c.Close()
			return nil, fmt.Errorf("Telnet 登录失败，账号或密码被光猫拒绝（回显: %s）", sanitizeTelnetSnippet(combined, pass))
		}
		if probeErr == nil && (strings.Contains(probeOut, "LOGIN_OK_8787") || hasShellPrompt(probeOut)) {
			return tc, nil
		}
		_ = c.Close()
		if probeErr == io.EOF {
			return nil, fmt.Errorf("Telnet 登录后连接被光猫断开（请先关闭其他 Telnet 窗口后再试；回显: %s）", sanitizeTelnetSnippet(combined, pass))
		}
		return nil, fmt.Errorf("Telnet 登录后等待 Shell 提示符超时（回显: %s）", sanitizeTelnetSnippet(combined, pass))
	}
	if isAuthRejected(out) {
		_ = c.Close()
		return nil, fmt.Errorf("Telnet 登录失败，账号或密码被光猫拒绝（回显: %s）", sanitizeTelnetSnippet(out, pass))
	}
	return tc, nil
}

func (t *TelnetClient) filterIAC(data []byte, out *bytes.Buffer) {
	for _, b := range data {
		switch t.iacState {
		case iacStateNormal:
			if b == 0xff {
				t.iacState = iacStateIAC
			} else {
				out.WriteByte(b)
			}
		case iacStateIAC:
			switch b {
			case 0xff:
				out.WriteByte(0xff)
				t.iacState = iacStateNormal
			case 0xfb, 0xfc, 0xfd, 0xfe: // WILL, WONT, DO, DONT
				t.iacCmd = b
				t.iacState = iacStateOpt
			case 0xfa: // SB
				t.iacState = iacStateSB
			default:
				t.iacState = iacStateNormal
			}
		case iacStateOpt:
			if t.iacCmd == 0xfd { // DO -> WONT
				_, _ = t.conn.Write([]byte{0xff, 0xfc, b})
			} else if t.iacCmd == 0xfb { // WILL -> DONT
				_, _ = t.conn.Write([]byte{0xff, 0xfe, b})
			}
			t.iacState = iacStateNormal
		case iacStateSB:
			if b == 0xff {
				t.iacState = iacStateSBIAC
			}
		case iacStateSBIAC:
			if b == 0xf0 { // SE
				t.iacState = iacStateNormal
			} else if b != 0xff {
				t.iacState = iacStateSB
			}
		}
	}
}

func (t *TelnetClient) readUntilMatch(timeout time.Duration, match func(string) bool) (string, error) {
	dl := time.Now().Add(timeout)
	return t.readUntilDeadline(func() time.Time { return dl }, 0, func(b []byte) bool { return match(string(b)) })
}

func (t *TelnetClient) readUntilDeadline(deadline func() time.Time, limit int, match func([]byte) bool) (string, error) {
	var out bytes.Buffer
	buf := make([]byte, 4096)
	for {
		dl := deadline()
		if !time.Now().Before(dl) {
			return out.String(), fmt.Errorf("timeout waiting for telnet response")
		}
		_ = t.conn.SetReadDeadline(dl)
		n, err := t.conn.Read(buf)
		if n > 0 {
			t.filterIAC(buf[:n], &out)
			if limit > 0 && out.Len() > limit {
				return "", fmt.Errorf("光猫回显超过限制")
			}
			if match(out.Bytes()) {
				return out.String(), nil
			}
		}
		if err != nil {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				continue
			}
			return out.String(), err
		}
	}
}

func (t *TelnetClient) readUntil(substrs []string, timeout time.Duration) (string, error) {
	return t.readUntilMatch(timeout, func(s string) bool {
		for _, sub := range substrs {
			if strings.Contains(s, sub) {
				return true
			}
		}
		return false
	})
}

func (t *TelnetClient) exec(cmd string, timeout time.Duration) (string, error) {
	_, err := t.conn.Write([]byte(cmd + "; rc=$?; echo; echo \"${rc}:\"DONE_\"\"MARK_8787\r\n"))
	if err != nil {
		return "", err
	}
	out, err := t.readUntil([]string{"DONE_MARK_8787"}, timeout)
	if err != nil {
		return out, err
	}
	idx := strings.Index(out, "DONE_MARK_8787")
	if idx < 0 {
		return out, fmt.Errorf("Telnet completion marker missing")
	}
	start := strings.LastIndex(out[:idx], "\n")
	if start < 0 {
		return out[:idx], fmt.Errorf("Telnet exit status missing")
	}
	status := strings.TrimSpace(out[start+1 : idx])
	out = out[:start]
	if status != "0:" {
		return out, fmt.Errorf("Telnet command failed or exit status invalid: %q", status)
	}
	return out, nil
}

func sshBaseArgs(modemIP string) []string {
	return []string{
		"-o", "BatchMode=yes",
		"-o", "StrictHostKeyChecking=no",
		"-o", "UserKnownHostsFile=" + nullKnownHostsPath(),
		"-o", "ConnectTimeout=8",
		"root@" + modemIP,
	}
}

func saveStockEnvSafely(stockOut string, raw []byte) (stock []byte, keptExisting bool, err error) {
	_, statErr := os.Lstat(stockOut)
	existed := statErr == nil
	stock, err = ubootenv.EnsureStockBackup(stockOut, raw)
	if err != nil {
		if existed {
			return nil, true, fmt.Errorf("现有备份与当前环境不匹配或备份文件无效，已保留备份并停止；请核对设备和工作目录: %w", err)
		}
		return nil, false, fmt.Errorf("保存原厂备份 %s 失败（拒绝使用异常或已转换的 env 作为原厂备份）: %w", stockOut, err)
	}
	return stock, existed, nil
}

func envMatchesBackup(stock, current []byte, _ string) bool {
	return ubootenv.ValidateDeviceEnv(stock, current) == nil
}
func (a *App) sshRun(cmd string) (string, error) {
	args := append(sshBaseArgs(a.modemIP), cmd)
	c := exec.Command("ssh", args...)
	out, err := c.CombinedOutput()
	return string(out), err
}

// --- Workflow Actions ---

func (a *App) runStep0PrepareEnv(user, pass string) (result error) {
	a.mu.Lock()
	if a.envPending || a.upgradePending != "" {
		a.mu.Unlock()
		return errors.New("有写入结果待核查，禁止重新备份")
	}
	if a.busy {
		a.mu.Unlock()
		return fmt.Errorf("已有任务正在执行中")
	}
	a.busy = true
	a.step0State = "running"
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.busy = false
		a.step0State = "success"
		if result != nil {
			a.step0State = "failed"
		}
		a.mu.Unlock()
		if result != nil {
			a.logf("ERR", "步骤 0 失败（未动闪存）: %v", result)
		}
	}()

	if !a.isTFTPActive() {
		if err := a.startTFTP(); err != nil {
			return err
		}
	}

	_, okIP := hasLocalIP(a.pcIP)
	if !okIP {
		return fmt.Errorf("未检测到本机静态 IP %s，请先将有线网卡设为 %s/24 并直连光猫千兆口", a.pcIP, a.pcIP)
	}

	a.logf("INFO", "步骤 0：正在通过 Telnet 连接光猫 %s:23 ...", a.modemIP)
	tc, err := dialTelnet(a.modemIP+":23", user, pass)
	if err != nil {
		a.logf("ERR", "步骤 0 连接失败: %v", err)
		return err
	}
	defer tc.conn.Close()

	return a.prepareEnv(tc)
}

func (a *App) prepareEnv(tc *TelnetClient) error {
	mtdOut, err := tc.exec("cat /proc/mtd", 10*time.Second)
	if err != nil {
		return fmt.Errorf("读取光猫 /proc/mtd 失败: %w", err)
	}
	if err := validateStockProcMTD(mtdOut); err != nil {
		a.logf("ERR", "原厂分区表校验失败:\n%s", strings.TrimSpace(mtdOut))
		return err
	}
	a.logf("OK", "原厂 /proc/mtd 分区表核对通过 (mtd1=3M u-boot, mtd3=4M param)")

	if _, err := tc.exec("rm -f /tmp/env_stock.bin", 10*time.Second); err != nil {
		return fmt.Errorf("未能确认备份准备命令完成，已中止: %w", err)
	}
	out, err := tc.exec("mtd_debug read /dev/mtd1 0x280000 0x20000 /tmp/env_stock.bin", 20*time.Second)
	if err != nil {
		return fmt.Errorf("读取原厂环境变量失败: %v (%s)", err, strings.TrimSpace(out))
	}
	md5Out, err := tc.exec("md5sum /tmp/env_stock.bin", 15*time.Second)
	if err != nil {
		return fmt.Errorf("计算光猫端 env_stock.bin MD5 失败: %w", err)
	}
	modemMD5 := strings.ToLower(md5HexRe.FindString(md5Out))
	if modemMD5 == "" {
		return fmt.Errorf("无法解析光猫端 MD5 输出: %q", strings.TrimSpace(md5Out))
	}
	a.logf("INFO", "光猫端 env_stock.bin MD5=%s，开启受限 TFTP 上传接收...", modemMD5)

	raw, err := a.receiveStock(tc)
	if err != nil {
		return err
	}
	if len(raw) != ubootenv.EnvSize {
		return fmt.Errorf("接收到的 env_stock.bin 长度异常: %d (期望 %d)", len(raw), ubootenv.EnvSize)
	}
	stockCRC, stockMD5, err := ubootenv.ValidateEnvBlob(raw)
	if err != nil {
		return fmt.Errorf("env_stock.bin CRC32 校验失败: %w", err)
	}
	if stockMD5 != modemMD5 {
		return fmt.Errorf("env_stock.bin MD5 不匹配: 本地=%s 光猫=%s", stockMD5, modemMD5)
	}

	backupDir := filepath.Join(a.baseDir, "backup")
	if err := os.MkdirAll(backupDir, 0o755); err != nil {
		return fmt.Errorf("创建 backup 目录失败: %w", err)
	}
	stockOut := filepath.Join(backupDir, "env_stock.bin")
	stockBlob, keptExisting, err := saveStockEnvSafely(stockOut, raw)
	if err != nil {
		return err
	}

	finalBlob, err := ubootenv.BuildZWRTEnv(stockBlob, a.pcIP)
	if err != nil {
		return fmt.Errorf("合成 env_final.bin 失败: %w", err)
	}
	finalCRC, finalMD5, err := validateFinalEnv(finalBlob)
	if err != nil {
		return fmt.Errorf("新生成的 env_final.bin 校验失败: %w", err)
	}

	finalOut := filepath.Join(a.baseDir, "env_final.bin")
	if err := ubootenv.WriteFinalEnv(finalOut, stockBlob, finalBlob, a.pcIP); err != nil {
		return fmt.Errorf("保存 %s 失败: %w", finalOut, err)
	}

	if keptExisting {
		a.logf("WARN", "检测到本地已有合法原厂备份 backup/env_stock.bin，已保留原文件未覆盖")
	} else {
		a.logf("OK", "已备份 env_stock.bin (CRC32=0x%08x, MD5=%s)", stockCRC, stockMD5)
	}
	a.logf("OK", "已合成 env_final.bin (CRC32=0x%08x, MD5=%s, serverip=%s)，可执行步骤 1", finalCRC, finalMD5, a.pcIP)
	return nil
}

func (a *App) runWriteEnv(isRestore bool, user, pass string) error {
	a.mu.Lock()
	if a.upgradePending != "" || a.envPending && !isRestore {
		a.mu.Unlock()
		return errors.New("有写入结果待核查，禁止重复写入")
	}
	if a.busy {
		a.mu.Unlock()
		return fmt.Errorf("已有任务正在执行中")
	}
	a.step1OK = false
	a.busy = true
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.busy = false
		a.mu.Unlock()
	}()

	targetName := "env_final.bin"
	if isRestore {
		targetName = "env_stock.bin"
	}

	if !a.isTFTPActive() {
		if err := a.startTFTP(); err != nil {
			return err
		}
	}

	_, okIP := hasLocalIP(a.pcIP)
	if !okIP {
		return fmt.Errorf("未检测到本机静态 IP %s，请先将有线网卡设为 %s/24 并直连光猫千兆口", a.pcIP, a.pcIP)
	}

	finalPath, stockPath := a.findEnvFiles()
	localPath := finalPath
	if isRestore {
		localPath = stockPath
	}
	if localPath == "" {
		return fmt.Errorf("本地未找到 %s，请先执行步骤 0", targetName)
	}
	envBytes, err := os.ReadFile(localPath)
	if err != nil {
		return fmt.Errorf("读取 %s 失败: %w", targetName, err)
	}
	var envCRC uint32
	var expectedMD5 string
	if isRestore {
		envCRC, expectedMD5, err = ubootenv.ValidateEnvBlob(envBytes)
	} else {
		envCRC, expectedMD5, err = validateFinalEnv(envBytes)
	}
	if err != nil {
		return fmt.Errorf("本地 %s 校验失败: %w", targetName, err)
	}
	a.logf("OK", "本地 %s 校验通过 (131072 B, CRC32=0x%08x, MD5=%s)", targetName, envCRC, expectedMD5)

	toolPath := a.findEnvTool()
	_, toolMD5, _, toolOK := fileDigests(toolPath)
	if !toolOK || toolMD5 == "" {
		return fmt.Errorf("本地缺少静态写闪存工具 mtd_env_tool / mtd-env-tool-linux-arm64，请勿继续")
	}

	a.logf("INFO", "正在通过 Telnet 连接光猫 %s:23 ...", a.modemIP)
	tc, err := dialTelnet(a.modemIP+":23", user, pass)
	if err != nil {
		a.logf("ERR", "步骤 1 连接失败: %v", err)
		return err
	}
	defer tc.conn.Close()

	mtdOut, err := tc.exec("cat /proc/mtd", 10*time.Second)
	if err != nil {
		return fmt.Errorf("读取光猫 /proc/mtd 失败: %w", err)
	}
	if err := validateStockProcMTD(mtdOut); err != nil {
		a.logf("ERR", "原厂分区表校验失败（未动闪存）:\n%s", strings.TrimSpace(mtdOut))
		return err
	}
	var bootID string
	if !isRestore {
		bootID, err = tc.readBootID()
		if err != nil {
			return fmt.Errorf("读取 boot_id 失败，未写入: %w", err)
		}
		if stockPath == "" {
			return fmt.Errorf("本地未找到原厂备份 env_stock.bin，请先执行步骤 0，未写入")
		}
		stock, e := os.ReadFile(stockPath)
		if e != nil {
			return fmt.Errorf("读取原厂备份失败，未写入: %w", e)
		}
		if e := tc.precheckWriteEnv(stock, envBytes, a.pcIP); e != nil {
			return fmt.Errorf("当前设备环境或生成文件与备份核对失败，未写入: %w", e)
		}
		a.mu.Lock()
		a.restore = newRestoreBinding(bootID, stock)
		a.mu.Unlock()
	}
	if isRestore {
		id, e := tc.readBootID()
		if e != nil {
			return fmt.Errorf("读取 boot_id 失败，未恢复: %w", e)
		}
		a.mu.Lock()
		bound := a.restore.matches(id, envBytes)
		pending := a.envPending
		a.mu.Unlock()
		if pending && !bound {
			return errors.New("待核查写入与当前启动实例或原厂备份不匹配，禁止恢复")
		}
		bootID = id
		if !bound {
			if e := tc.precheckRestoreEnv(envBytes, a.pcIP); e != nil {
				return fmt.Errorf("恢复被拒绝：本进程未绑定该启动实例，且无法核对当前光猫环境与原厂备份: %w", e)
			}
		}
	}
	a.logf("INFO", "光猫拉取安全写工具 mtd_env_tool ...")
	if _, err := tc.exec("rm -f /tmp/mtd_env_tool /tmp/"+targetName, 10*time.Second); err != nil {
		return fmt.Errorf("未能确认传输准备命令完成（未动闪存）: %w", err)
	}
	if err := a.pullFile(tc, "mtd_env_tool"); err != nil {
		return err
	}
	out, err := tc.exec("chmod +x /tmp/mtd_env_tool && md5sum /tmp/mtd_env_tool", 15*time.Second)
	if err != nil || !strings.Contains(strings.ToLower(out), toolMD5) {
		a.logf("ERR", "mtd_env_tool MD5 不匹配（未动闪存，本地=%s）: %s", toolMD5, strings.TrimSpace(out))
		return fmt.Errorf("mtd_env_tool 校验失败（未动闪存）")
	}
	a.logf("OK", "mtd_env_tool 校验通过 (MD5=%s)", toolMD5[:12])
	if err := tc.requireIdleWriter(); err != nil {
		return err
	}

	a.logf("INFO", "光猫拉取 %s ...", targetName)
	if err := a.pullFile(tc, targetName); err != nil {
		return err
	}
	out, err = tc.exec("md5sum /tmp/"+targetName, 15*time.Second)
	if err != nil || !strings.Contains(strings.ToLower(out), expectedMD5) {
		a.logf("ERR", "光猫端 %s MD5 校验失败（未动闪存）: %s", targetName, strings.TrimSpace(out))
		return fmt.Errorf("光猫端 %s MD5 不匹配（未动闪存）", targetName)
	}
	if isRestore {
		a.mu.Lock()
		a.restore = newRestoreBinding(bootID, envBytes)
		a.mu.Unlock()
	}
	if err := a.writeAndVerify(tc, bootID, targetName, expectedMD5, isRestore); err != nil {
		a.logf("ERR", "%v", err)
		return err
	}

	if !isRestore {
		a.mu.Lock()
		a.step1OK = true
		a.step1BootID = bootID
		a.step1MD5 = expectedMD5
		a.mu.Unlock()
		a.logf("OK", "写入并回读校验 100%% 通过！(MD5=%s)。现在可以点击【步骤 2：重启并 TFTP 引导内存版】", expectedMD5)
	} else {
		a.mu.Lock()
		a.step1OK = false
		a.mu.Unlock()
		a.logf("OK", "已确认当前环境与原厂 env_stock.bin 一致 (MD5=%s)", expectedMD5)
	}
	return nil
}

func (a *App) runStep2Reboot(user, pass, expectedSHA string) error {
	a.mu.Lock()
	if a.envPending || a.upgradePending != "" {
		a.mu.Unlock()
		return errors.New("有写入结果待核查，禁止重启")
	}
	if a.busy {
		a.mu.Unlock()
		return fmt.Errorf("已有任务正在执行中")
	}
	if !a.step1OK || a.step1BootID == "" {
		a.mu.Unlock()
		return fmt.Errorf("步骤 1 尚未成功写入并回读校验，禁止重启")
	}
	a.busy = true
	writtenBootID, writtenMD5 := a.step1BootID, a.step1MD5
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.busy = false
		a.mu.Unlock()
	}()
	itb, err := a.confirmFirmware(true, expectedSHA)
	if err != nil {
		return err
	}
	if !a.isTFTPActive() {
		if err := a.startTFTP(); err != nil {
			return err
		}
	}
	a.logf("INFO", "发送 reboot 指令给光猫（重启后将自动从本机拉取 test.itb）...")
	tc, err := dialTelnet(a.modemIP+":23", user, pass)
	if err != nil {
		a.logf("ERR", "步骤 2 连接失败: %v", err)
		return fmt.Errorf("连接 Telnet 失败: %w", err)
	}
	defer tc.conn.Close()
	if err := a.sendGuardedReboot(tc, writtenBootID, writtenMD5, itb); err != nil {
		return err
	}
	time.Sleep(500 * time.Millisecond)
	_ = tc.conn.Close()
	a.logf("OK", "reboot 已发送！请观察上方 TFTP 传输状态，约 30–60 秒后 SSH (%s:22) 变绿即可执行步骤 3", a.modemIP)
	return nil
}

// procd may replace itself with upgraded before replying to ubus. Match only
// the stage-2 request emitted by this firmware's sysupgrade -n, including its
// options. json-c can escape slashes and insert spaces in the request.
func isUbusHandoffDisconnect(line string) bool {
	payload, ok := strings.CutPrefix(line, "Command failed: ubus call system sysupgrade ")
	if !ok {
		return false
	}
	payload, ok = strings.CutSuffix(payload, " (Connection failed)")
	var compact bytes.Buffer
	if !ok || json.Compact(&compact, []byte(payload)) != nil {
		return false
	}
	const expected = `{"prefix":"/tmp/root","path":"/tmp/sysupgrade.bin","command":"/lib/upgrade/do_stage2","options":{"save_partitions":1,"add_provisioning":0}}`
	return strings.ReplaceAll(compact.String(), "\\/", "/") == expected
}

func isExpectedSysupgradeResult(out string, err error) error {
	start := regexp.MustCompile(`(?im)^(?:[^\n]*upgrade: )?commencing upgrade\. closing all shell sessions\.[ \t\r]*$`).FindStringIndex(out)
	checked := out
	handoff := false
	if start != nil {
		// Exempt only a single call immediately following the start message.
		// Keep scanning all other output and preserve the original for errors.
		line, rest, _ := strings.Cut(strings.TrimSpace(out[start[1]:]), "\n")
		if isUbusHandoffDisconnect(strings.TrimSpace(line)) {
			handoff = true
			checked = out[:start[1]] + "\n" + rest
		}
	}
	low := strings.ToLower(checked)
	for _, marker := range []string{
		"failed", "failure", "error", "invalid image", "not supported", "no such file",
		"not found", "cannot ", "can't ", "checksum mismatch", "corrupt", "aborted",
		"permission denied", "request timed out", "refused", "ubus call system sysupgrade:",
	} {
		if strings.Contains(low, marker) {
			return fmt.Errorf("sysupgrade 执行失败：%s", strings.TrimSpace(out))
		}
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() != 255 && exitErr.ExitCode() >= 0 {
		// UBUS_STATUS_CONNECTION_FAILED is 10. The non-TTY ubus CLI
		// returns -10, which is reported as 246 by the remote shell.
		if handoff && (exitErr.ExitCode() == 246 || exitErr.ExitCode() == 10) {
			return nil
		}
		return fmt.Errorf("sysupgrade 执行失败：%w (%s)", err, strings.TrimSpace(out))
	}
	// SSH may close after the start message. A disconnect alone proves nothing.
	if (err == nil || exitErr != nil && exitErr.ExitCode() == 255) && start != nil {
		return nil
	}
	return fmt.Errorf("sysupgrade 结果未知，无法确认升级启动（%v，%s）", err, strings.TrimSpace(out))
}

func (a *App) markUpgradePending(boot string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.upgradePending = boot
	a.step1OK = false
}

func (a *App) runStep3Sysupgrade(expectedSHA string) error {
	a.mu.Lock()
	if a.envPending || a.upgradePending != "" {
		a.mu.Unlock()
		return errors.New("有写入结果待核查，禁止重复刷写")
	}
	if a.busy {
		a.mu.Unlock()
		return fmt.Errorf("已有任务正在执行中")
	}
	a.busy = true
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.busy = false
		a.mu.Unlock()
	}()

	sysBin, err := a.confirmFirmware(false, expectedSHA)
	if err != nil {
		return err
	}
	return a.runUpgrade(func(script string, stdin io.Reader) (string, error) {
		if stdin == nil {
			return a.sshRun(script)
		}
		cmd := exec.Command("ssh", append(sshBaseArgs(a.modemIP), script)...)
		cmd.Stdin = stdin
		out, err := cmd.CombinedOutput()
		return string(out), err
	}, bytes.NewReader(sysBin.Data), sysBin.SHA256)
}

// --- HTTP Handlers & Embedded UI ---

func (a *App) handleStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusMethodNotAllowed)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "method not allowed"})
		return
	}
	ips, hasStatic := hasLocalIP(a.pcIP)
	finalPath, stockPath := a.findEnvFiles()
	toolPath := a.findEnvTool()
	itb, sysBin := a.firmwareStatus()

	var envFinalOK, envStockOK bool
	var envFinalCRC, envStockCRC string
	if finalPath != "" {
		if b, err := os.ReadFile(finalPath); err == nil {
			if crc, _, verr := validateFinalEnv(b); verr == nil {
				envFinalOK = true
				envFinalCRC = fmt.Sprintf("0x%08x", crc)
			}
		}
	}
	if stockPath != "" {
		if b, err := os.ReadFile(stockPath); err == nil {
			if crc, _, verr := ubootenv.ValidateEnvBlob(b); verr == nil {
				envStockOK = true
				envStockCRC = fmt.Sprintf("0x%08x", crc)
			}
		}
	}

	a.mu.Lock()
	busy := a.busy
	needProbe := !busy && (a.lastProbeAt.IsZero() || time.Since(a.lastProbeAt) >= 5*time.Second)
	telnetOnline := a.lastTelnetOnline
	sshOnline := a.lastSSHOnline
	a.mu.Unlock()

	if needProbe {
		telnetOnline = tcpReachable(a.modemIP+":23", 400*time.Millisecond)
		sshOnline = tcpReachable(a.modemIP+":22", 400*time.Millisecond)
		a.mu.Lock()
		a.lastTelnetOnline = telnetOnline
		a.lastSSHOnline = sshOnline
		a.lastProbeAt = time.Now()
		a.mu.Unlock()
	}

	a.mu.Lock()
	resp := map[string]any{
		"pc_ip":             a.pcIP,
		"modem_ip":          a.modemIP,
		"local_ips":         ips,
		"has_static_ip":     hasStatic,
		"telnet_online":     telnetOnline,
		"ssh_online":        sshOnline,
		"tftp_active":       a.tftpActive,
		"tftp_stats":        a.tftpStats,
		"busy":              a.busy,
		"env_pending":       a.envPending,
		"upgrade_pending":   a.upgradePending != "",
		"step1_ok":          a.step1OK,
		"step0_state":       a.step0State,
		"env_stock_present": stockPath != "",
		"env_final_present": finalPath != "",
		"env_final_ok":      envFinalOK,
		"env_final_crc":     envFinalCRC,
		"env_stock_ok":      envStockOK,
		"env_stock_crc":     envStockCRC,
		"env_tool_ok":       toolPath != "",
		"test_itb":          itb.Name,
		"test_itb_ok":       itb.SHA256 != "",
		"sysupgrade_bin":    sysBin.Name,
		"sysupgrade_ok":     sysBin.SHA256 != "",
		"boot_image":        itb,
		"upgrade_image":     sysBin,
		"logs":              append([]LogEntry(nil), a.logs...),
	}
	a.mu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

func jsonReply(w http.ResponseWriter, err error) {
	w.Header().Set("Content-Type", "application/json")
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
}

func isAllowedOrigin(origin string) bool {
	if strings.TrimSpace(origin) == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "127.0.0.1" || host == "localhost" || host == "::1"
}

func requirePOST(fn http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusMethodNotAllowed)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "仅支持 POST 请求"})
			return
		}
		if !isAllowedOrigin(r.Header.Get("Origin")) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "拒绝跨站请求"})
			return
		}
		fn(w, r)
	}
}

func (a *App) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, indexHTML)
	})
	mux.HandleFunc("/api/status", a.handleStatus)
	mux.HandleFunc("/api/tftp/start", requirePOST(func(w http.ResponseWriter, r *http.Request) { jsonReply(w, a.startTFTP()) }))
	mux.HandleFunc("/api/tftp/stop", requirePOST(func(w http.ResponseWriter, r *http.Request) { jsonReply(w, a.stopTFTP()) }))
	mux.HandleFunc("/api/step0/prepare-env", requirePOST(func(w http.ResponseWriter, r *http.Request) {
		u, p := a.resolveCreds(r)
		jsonReply(w, a.runStep0PrepareEnv(u, p))
	}))
	mux.HandleFunc("/api/step1/write-env", requirePOST(func(w http.ResponseWriter, r *http.Request) {
		u, p := a.resolveCreds(r)
		jsonReply(w, a.runWriteEnv(false, u, p))
	}))
	mux.HandleFunc("/api/step1/restore-env", requirePOST(func(w http.ResponseWriter, r *http.Request) {
		u, p := a.resolveCreds(r)
		jsonReply(w, a.runWriteEnv(true, u, p))
	}))
	mux.HandleFunc("/api/step2/reboot", requirePOST(func(w http.ResponseWriter, r *http.Request) {
		u, p := a.resolveCreds(r)
		jsonReply(w, a.runStep2Reboot(u, p, r.URL.Query().Get("sha256")))
	}))
	mux.HandleFunc("/api/step3/sysupgrade", requirePOST(func(w http.ResponseWriter, r *http.Request) {
		err := a.runStep3Sysupgrade(r.URL.Query().Get("sha256"))
		if err != nil {
			a.logf("ERR", "%v", err)
		}
		jsonReply(w, err)
	}))
	return mux
}

const indexHTML = `<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<title>F7005TV3 免拆机刷入 Modemlab / ZWRT 本地控制台</title>
<style>
  :root { --bg:#0f172a; --card:#1e293b; --border:#334155; --text:#e2e8f0; --muted:#94a3b8; --ok:#22c55e; --warn:#f59e0b; --err:#ef4444; --btn:#3b82f6; }
  * { box-sizing:border-box; }
  body { margin:0 auto; padding:24px; background:var(--bg); color:var(--text); font-family:"Segoe UI",system-ui,sans-serif; max-width:980px; }
  h1 { margin:0 0 6px; font-size:22px; }
  .sub { color:var(--muted); font-size:13px; margin-bottom:20px; }
  .grid { display:grid; grid-template-columns:repeat(auto-fit,minmax(210px,1fr)); gap:12px; margin-bottom:16px; }
  .card { background:var(--card); border:1px solid var(--border); border-radius:10px; padding:14px 16px; margin-bottom:14px; }
  .stat-label { font-size:12px; color:var(--muted); margin-bottom:4px; }
  .stat-val { font-size:14px; font-weight:600; }
  .ok { color:var(--ok); } .warn { color:var(--warn); } .err { color:var(--err); } .muted { color:var(--muted); }
  .step-title { font-size:15px; font-weight:600; margin:0 0 8px; }
  .step-desc { font-size:13px; margin:0 0 12px; line-height:1.5; overflow-wrap:anywhere; }
  .step-desc:not(.ok):not(.err) { color:var(--muted); }
  .row { display:flex; flex-wrap:wrap; gap:10px; align-items:center; }
  label { font-size:12px; color:var(--muted); display:flex; align-items:center; gap:6px; }
  input[type="text"], input[type="password"] { background:#020617; color:var(--text); border:1px solid var(--border); border-radius:6px; padding:7px 10px; font-size:13px; }
  button { background:var(--btn); color:#fff; border:none; border-radius:7px; padding:9px 16px; font-size:13px; font-weight:600; cursor:pointer; margin-right:8px; }
  button:hover { opacity:0.9; }
  button:disabled { opacity:0.4; cursor:not-allowed; }
  button.danger { background:#dc2626; }
  button.sec { background:#475569; }
  .logbox { background:#020617; border:1px solid var(--border); border-radius:8px; padding:12px; height:240px; overflow-y:auto; font-family:Consolas,monospace; font-size:12px; line-height:1.55; }
  .L-OK { color:#4ade80; } .L-ERR { color:#f87171; } .L-WARN { color:#fbbf24; } .L-INFO { color:#cbd5e1; }
  code { background:#0f172a; padding:2px 6px; border-radius:4px; font-family:Consolas,monospace; font-size:12px; }
  .banner { background:#451a03; border:1px solid #b45309; color:#fde68a; padding:10px 14px; border-radius:8px; font-size:13px; margin-bottom:16px; }
</style>
</head>
<body>
  <h1>ZTE ZXHN F7005TV3 免拆机刷机离线控制台</h1>
  <div class="sub">100% 本地离线运行 · 内置 TFTP (UDP 69) · 全流程动态 CRC32 / MD5 / SHA256 校验</div>

  <div class="banner">
    <strong>操作前必看：</strong>① 拔掉光纤；② 网线直连光猫 <strong>千兆 LAN 口（LAN2/3/4，勿插 2.5G 口）</strong>；③ 电脑有线网卡设为静态 IP <code>192.168.1.100 / 255.255.255.0</code>（或通过 <code>-pc-ip</code> 指定）。
  </div>

  <div class="card">
    <div class="step-title">原厂 Telnet 登录凭据（仅内存中用于当前请求）</div>
    <div class="row">
      <label>用户名 <input id="telnet-user" type="text" value="root"></label>
      <label>密码 <input id="telnet-pass" type="password" placeholder="输入原厂 Telnet 密码"></label>
    </div>
  </div>

  <div id="st-pending" class="banner" role="alert" hidden></div>
  <div id="st-busy" class="banner" style="display:none;"><strong>任务执行中，请等待完成，切勿断电或重复点击…</strong></div>

  <div class="grid">
    <div class="card"><div class="stat-label">电脑静态 IP</div><div id="st-ip" class="stat-val">检测中...</div></div>
    <div class="card"><div class="stat-label">光猫状态</div><div id="st-modem" class="stat-val">检测中...</div></div>
    <div class="card"><div class="stat-label">环境变量 (env_final / env_stock)</div><div id="st-env" class="stat-val">检测中...</div></div>
    <div class="card"><div class="stat-label">安全写工具 (mtd_env_tool)</div><div id="st-tool" class="stat-val">检测中...</div></div>
    <div class="card"><div class="stat-label">固件 (test.itb / sysupgrade)</div><div id="st-fw" class="stat-val">检测中...</div></div>
  </div>

  <div class="card">
    <div class="step-title">内置 TFTP 服务端（UDP 69）</div>
    <div id="st-tftp" class="step-desc">检测中...</div>
    <button data-action="1" onclick="callApi('/api/tftp/start')">启动 TFTP</button>
    <button data-action="1" class="sec" onclick="callApi('/api/tftp/stop')">停止 TFTP</button>
  </div>

  <div class="card">
    <div class="step-title">步骤 0：备份原厂 env 并合成 env_final.bin</div>
    <div class="step-desc">填好 Telnet 登录信息后点击下方按钮，无需手动设置环境变量。工具会启动 TFTP 并读取原厂备份，回传失败时尝试通过当前 Telnet 会话读取。通过长度、CRC32 和 MD5 校验后，保存 <code>backup/env_stock.bin</code> 并生成 <code>env_final.bin</code>。本步骤不写闪存。</div>
    <button data-action="1" disabled onclick="confirmCall('确认读取并备份原厂 env 并合成 env_final.bin？', '/api/step0/prepare-env', true)">执行步骤 0：备份并合成 env</button>
  </div>

  <div class="card">
    <div class="step-title">步骤 1：写入并双重校验 env_final.bin（mtd1 @ 0x280000）</div>
    <div class="step-desc">确认步骤 0 成功后执行。校验 <code>env_final.bin</code>（CRC32、<code>mtdparts</code>、<code>bootcmd</code>）与 <code>mtd_env_tool</code> 后精准擦写 128 KiB，并使用原厂 <code>mtd_debug read</code> 二次独立复核。写入及复核可能耗时较长，请等待结果并勿断电或重复点击。异常时请勿重启，查看具体错误并按需回退。</div>
    <button data-action="1" disabled onclick="confirmCall('确认向光猫 mtd1 0x280000 写入 env_final.bin？', '/api/step1/write-env', true)">执行步骤 1：写入并校验 env</button>
    <button id="btn-restore" data-action="1" disabled class="danger" onclick="confirmCall('确认写回原厂 env_stock.bin？', '/api/step1/restore-env', true)">紧急回退：恢复 env_stock.bin</button>
    <div id="step1-result" class="step-desc" role="status" style="margin:8px 0 0;overflow-wrap:anywhere" hidden></div>
  </div>

  <div class="card">
    <div class="step-title">步骤 2：重启光猫并通过 TFTP 引导 test.itb</div>
    <div class="step-desc">确认步骤 1 通过、TFTP 运行中且 <code>test.itb</code> 就绪后点击。约 30–60 秒后上方状态变为 <strong>ZWRT SSH 在线</strong> 即可继续步骤 3。</div>
    <button id="btn-step2" data-action="1" disabled onclick="confirmCall('确认重启光猫并从 TFTP 引导 test.itb？', '/api/step2/reboot', true)">执行步骤 2：重启并引导内存版</button>
  </div>

  <div class="card">
    <div class="step-title">步骤 3：核对分区、上传预检并刷入正式固件（sysupgrade -n）</div>
    <div class="step-desc">核对 <code>/proc/mtd</code>（<code>mtd2=4M, mtd6=16M, mtd7=216M ubi</code>）→ 上传并校验 SHA256 → <code>sysupgrade -T</code> 预检 → <code>ubidetach -m 7</code> 与 <code>ubiformat /dev/mtd7 -y</code> → <code>sysupgrade -n</code>。</div>
    <div class="step-desc">若只有系统健康监测服务 <code>ubihealthd</code> 占用目标 UBI，工具会在预检通过后临时停止它并复查。仍有占用时会在格式化前中止。</div>
    <button id="btn-step3" data-action="1" disabled onclick="confirmCall('确认校验上传、格式化 mtd7 并刷入正式固件？', '/api/step3/sysupgrade', false)">执行步骤 3：刷入正式固件</button>
  </div>

  <div class="card">
    <div class="step-title">步骤 4：进入 Modemlab 完成配置</div>
    <div class="step-desc">
      纯桥接固件已禁用 DHCP，请保持电脑静态 IP（如 <code>192.168.1.100/24</code>）访问 <code>http://192.168.1.1</code>（默认 <code>root</code> 空密码直接登录）。在「光口认证」填写宽带 LOID/SN 与制式，在「通道转发」配置宽带与 IPTV 二层桥接通道，插回光纤并将主路由接至 <strong>2.5G 口 (lan1)</strong>；后续控制台升级可直接在网页「系统维护 → 固件与热更新」完成。
    </div>
  </div>

  <div class="card">
    <div class="step-title">实时日志</div>
    <div id="logbox" class="logbox"></div>
  </div>

<script>
function esc(s) {
  return String(s ?? '').replace(/&/g,'&amp;').replace(/</g,'&lt;').replace(/>/g,'&gt;').replace(/"/g,'&quot;').replace(/'/g,'&#39;');
}
async function callApi(url, withCreds) {
  document.querySelectorAll('button[data-action]').forEach(btn => { btn.disabled = true; });
  const result = url.startsWith('/api/step1/') ? document.getElementById('step1-result') : null;
  if (result) {
    result.hidden = false;
    result.className = 'step-desc muted';
    result.textContent = '正在执行，请等待写入及校验完成…';
  }
  try {
    const opts = { method: 'POST' };
    if (withCreds) {
      opts.headers = { 'Content-Type': 'application/json' };
      opts.body = JSON.stringify({
        telnet_user: document.getElementById('telnet-user').value.trim(),
        telnet_pass: document.getElementById('telnet-pass').value
      });
    }
    const r = await fetch(url, opts);
    const j = await r.json();
    if (result) {
      result.className = 'step-desc ' + (j.ok ? 'ok' : 'err');
      result.textContent = j.ok ? '操作成功，校验通过' : '操作失败：' + j.error;
    }
    if (!j.ok) alert('操作失败: ' + j.error);
  } catch (e) {
    if (result) {
      result.className = 'step-desc err';
      result.textContent = '请求异常：' + e;
    }
    alert('请求异常: ' + e);
  }
  refresh();
}
let bootImage, upgradeImage;
function imageSummary(label, image) {
  if (!image || !image.sha256) return '<span class="warn">' + label + ' · ' + esc(image?.error || '未就绪') + '</span>';
  const check = image.verified ? '<span class="ok">清单匹配</span>' : '<span class="warn">无固件清单</span>';
  return label + ' · ' + esc(image.name) + ' (' + image.size + ' B)<br>' + check + ' · SHA256 ' + esc(image.sha256.slice(0, 12)) + '…';
}
function confirmCall(msg, url, withCreds) {
  if (url.startsWith('/api/step2/') || url.startsWith('/api/step3/')) {
    const image = url.startsWith('/api/step2/') ? bootImage : upgradeImage;
    if (!image?.sha256) return;
    msg += '\n' + image.name + ' (' + image.size + ' B)\nSHA256 ' + image.sha256;
    msg += image.verified ? '\n已与固件清单核对' : '\n未找到固件清单，请先自行核对发行版摘要。';
    url += '?sha256=' + encodeURIComponent(image.sha256);
  }
  if (confirm(msg)) callApi(url, withCreds);
}
let lastLogSig = '';
let logsLoaded = false;
async function refresh() {
  try {
    const r = await fetch('/api/status');
    const s = await r.json();
    document.getElementById('st-busy').style.display = s.busy ? '' : 'none';
    const pending = document.getElementById('st-pending');
    pending.hidden = !!s.busy || !(s.env_pending || s.upgrade_pending);
    pending.textContent = s.upgrade_pending
      ? '升级已开始或结果待核查，已锁定刷写。请勿断电或重启，保持连接并核实设备状态。'
      : '环境写入待核查。请勿断电、重启或关闭本程序。紧急回退将核对设备、备份、写入锁和当前闪存。';
    document.querySelectorAll('button[data-action]').forEach(btn => {
      btn.disabled = !!s.busy || !!s.upgrade_pending || (!!s.env_pending && btn.id !== 'btn-restore');
    });
    bootImage = s.boot_image;
    upgradeImage = s.upgrade_image;
    const step2 = document.getElementById('btn-step2');
    const step3 = document.getElementById('btn-step3');
    step2.disabled = step2.disabled || !s.step1_ok || !bootImage?.sha256;
    step3.disabled = step3.disabled || !upgradeImage?.sha256;
    document.getElementById('st-ip').innerHTML = s.has_static_ip
      ? '<span class="ok">已就绪 (' + esc(s.pc_ip) + ')</span>'
      : '<span class="warn">未配置 ' + esc(s.pc_ip) + ' (当前: ' + esc((s.local_ips || []).join(', ')) + ')</span>';
    let m = [];
    if (s.telnet_online) m.push('<span class="ok">原厂 Telnet 在线</span>');
    if (s.ssh_online) m.push('<span class="ok">ZWRT SSH 在线</span>');
    document.getElementById('st-modem').innerHTML = m.length ? m.join(' / ') : '<span class="muted">未连接</span>';
    const stockStatus = 'stock ' + (s.env_stock_ok ? '(' + esc(s.env_stock_crc) + ')' : s.env_stock_present ? '无效' : '缺失');
    const finalStatus = 'final ' + (s.env_final_ok ? '(' + esc(s.env_final_crc) + ')' : s.env_final_present ? '无效' : '缺失');
    const envFiles = '<br><small class="muted">' + stockStatus + ' / ' + finalStatus + '</small>';
    let envStatus;
    if (s.step0_state === 'running') {
      envStatus = '<span class="warn">步骤 0 执行中，请等待</span>';
    } else if (s.step0_state === 'failed') {
      envStatus = '<span class="err">步骤 0 失败，请查看日志</span>' + envFiles;
    } else if (s.env_final_ok && s.env_stock_ok) {
      envStatus = s.step0_state === 'success' ? '<span class="ok">CRC32 校验通过</span>' + envFiles
        : '<span class="warn">现有 env 校验通过，本次尚未执行步骤 0</span>' + envFiles;
    } else if (s.env_stock_present || s.env_final_present) {
      envStatus = '<span class="err">env 文件缺失或无效，请执行步骤 0</span>' + envFiles;
    } else {
      envStatus = '<span class="muted">点击步骤 0 自动备份，无需手填</span>';
    }
    document.getElementById('st-env').innerHTML = envStatus;
    document.getElementById('st-tool').innerHTML = s.env_tool_ok
      ? '<span class="ok">已就绪</span>'
      : '<span class="err">缺少 mtd-env-tool-linux-arm64</span>';
    document.getElementById('st-fw').innerHTML = imageSummary('引导', bootImage) + '<br>' + imageSummary('正式', upgradeImage);
    document.getElementById('st-tftp').innerHTML = s.tftp_active
      ? '<span class="ok">运行中</span> — ' + esc(s.tftp_stats)
      : '<span class="warn">未启动</span>';
    const logs = s.logs || [];
    const lastEntry = logs.length ? logs[logs.length - 1] : null;
    const sig = logs.length + '|' + (lastEntry ? (lastEntry.time + lastEntry.level + lastEntry.msg) : '');
    if (sig !== lastLogSig) {
      const lb = document.getElementById('logbox');
      const nearBottom = !logsLoaded || (lb.scrollHeight - lb.scrollTop - lb.clientHeight <= 24);
      lb.innerHTML = logs.map(l => '<div class="L-' + esc(l.level) + '">[' + esc(l.time) + '] [' + esc(l.level) + '] ' + esc(l.msg) + '</div>').join('');
      if (nearBottom) lb.scrollTop = lb.scrollHeight;
      lastLogSig = sig;
      logsLoaded = true;
    }
  } catch (e) {}
}
refresh();
setInterval(refresh, 1500);
</script>
</body>
</html>`

func openBrowser(url string) {
	switch runtime.GOOS {
	case "windows":
		_ = exec.Command("cmd", "/c", "start", url).Start()
	case "darwin":
		_ = exec.Command("open", url).Start()
	default:
		_ = exec.Command("xdg-open", url).Start()
	}
}

func dirHasFlasherAssets(dir string) bool {
	if strings.TrimSpace(dir) == "" {
		return false
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	known := map[string]bool{
		"env_final.bin":            true,
		"env_stock.bin":            true,
		"mtd_env_tool":             true,
		"mtd-env-tool-linux-arm64": true,
		"test.itb":                 true,
		"sysupgrade.bin":           true,
		"firmware":                 true,
		"backup":                   true,
		"tools":                    true,
	}
	for _, e := range entries {
		low := strings.ToLower(e.Name())
		if known[low] {
			return true
		}
		if e.IsDir() {
			continue
		}
		if strings.Contains(low, "f7005tv3") && (strings.HasSuffix(low, ".itb") || (strings.Contains(low, "sysupgrade") && strings.HasSuffix(low, ".bin"))) {
			return true
		}
	}
	return false
}

func isWindowsSystemDir(dir, sysRoot string) bool {
	if strings.TrimSpace(dir) == "" || strings.TrimSpace(sysRoot) == "" {
		return false
	}
	cleanDir := strings.ToLower(filepath.Clean(dir))
	cleanRoot := strings.ToLower(filepath.Clean(sysRoot))
	for _, sub := range []string{"system32", "syswow64"} {
		if cleanDir == filepath.Join(cleanRoot, sub) {
			return true
		}
	}
	return false
}

func isTempBuildDir(dir string) bool {
	if strings.TrimSpace(dir) == "" {
		return false
	}
	cleanDir := filepath.Clean(dir)
	cleanTmp := filepath.Clean(os.TempDir())
	if runtime.GOOS == "windows" {
		cleanDir = strings.ToLower(cleanDir)
		cleanTmp = strings.ToLower(cleanTmp)
	}
	if cleanDir == cleanTmp {
		return true
	}
	sep := string(filepath.Separator)
	if !strings.HasSuffix(cleanTmp, sep) {
		cleanTmp += sep
	}
	return strings.HasPrefix(cleanDir, cleanTmp)
}

func resolveDefaultWorkDir(exeDir, wd, sysRoot string) string {
	if exeDir != "" && dirHasFlasherAssets(exeDir) {
		return exeDir
	}
	if exeDir != "" && !isTempBuildDir(exeDir) && (wd == "" || isWindowsSystemDir(wd, sysRoot) || !dirHasFlasherAssets(wd)) {
		return exeDir
	}
	if wd != "" {
		return wd
	}
	return "."
}

func defaultWorkDir() string {
	exeDir := ""
	if exe, err := os.Executable(); err == nil {
		exeDir = filepath.Dir(exe)
	}
	wd, _ := os.Getwd()
	sysRoot := os.Getenv("SystemRoot")
	if sysRoot == "" {
		sysRoot = os.Getenv("WINDIR")
	}
	return resolveDefaultWorkDir(exeDir, wd, sysRoot)
}

func main() {
	dir := flag.String("dir", "", "working directory (defaults to executable dir or cwd)")
	listen := flag.String("listen", "127.0.0.1:8787", "local HTTP listen address")
	modemIP := flag.String("modem-ip", "192.168.1.1", "modem IPv4 address")
	pcIP := flag.String("pc-ip", ubootenv.DefaultServerIP, "host static IPv4 address for TFTP")
	telnetUser := flag.String("telnet-user", "root", "default stock Telnet username")
	telnetPass := flag.String("telnet-pass", "", "default stock Telnet password (optional; can be entered in UI)")
	noBrowser := flag.Bool("no-browser", false, "do not open browser automatically")
	flag.Parse()

	baseDir := strings.TrimSpace(*dir)
	if baseDir == "" {
		baseDir = defaultWorkDir()
	}

	app := &App{
		baseDir:     baseDir,
		modemIP:     strings.TrimSpace(*modemIP),
		pcIP:        strings.TrimSpace(*pcIP),
		defaultUser: strings.TrimSpace(*telnetUser),
		defaultPass: *telnetPass,
	}
	app.logf("INFO", "工作目录: %s", baseDir)

	url := "http://" + *listen
	fmt.Println("F7005TV3 离线刷机控制台已启动:", url)
	if !*noBrowser {
		go func() {
			time.Sleep(400 * time.Millisecond)
			openBrowser(url)
		}()
	}

	srv := &http.Server{
		Addr:              *listen,
		Handler:           app.handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	if err := srv.ListenAndServe(); err != nil {
		fmt.Fprintf(os.Stderr, "启动失败: %v\n", err)
		os.Exit(1)
	}
}
