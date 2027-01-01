package main

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"modemlab/tools/flasher/internal/ubootenv"
)

// The shell echoes the command before printing the expanded completion markers.
func shellPair(t *testing.T, serve func(*bufio.Reader, net.Conn)) *TelnetClient {
	t.Helper()
	c, s := net.Pipe()
	t.Cleanup(func() { c.Close(); s.Close() })
	go func() { defer s.Close(); serve(bufio.NewReader(s), s) }()
	return &TelnetClient{conn: c}
}

func shellReply(c net.Conn, line string, rc int) {
	fmt.Fprintf(c, "%s\r\nTFTP_RC_%d\r\nDONE_MARK_8787\r\n", line, rc)
}

func remoteTFTPName(command string) string {
	fields := strings.Fields(command)
	for i := 1; i < len(fields); i++ {
		if fields[i-1] == "-r" {
			return fields[i]
		}
	}
	return ""
}

func TestTransferNamesAreSingleUse(t *testing.T) {
	a := &App{pcIP: "127.0.0.1", modemIP: "127.0.0.1"}
	var previous string
	for range 2 {
		names := make(chan string, 1)
		tc := shellPair(t, func(r *bufio.Reader, c net.Conn) {
			line, _ := r.ReadString('\n')
			names <- remoteTFTPName(line)
			shellReply(c, line, 1)
		})
		a.pullFile(tc, "env_final.bin")
		name := <-names
		if name == "" || name == previous {
			t.Fatal("consecutive commands must use distinct remote names")
		}
		previous = name
	}
}

func TestTFTPRequiresConfiguredLocalIPv4(t *testing.T) {
	a := &App{pcIP: "127.0.0.1"}
	conn, err := a.listenTFTP(0)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if !conn.LocalAddr().(*net.UDPAddr).IP.Equal(net.ParseIP(a.pcIP)) {
		t.Fatal("transfer port must bind only the configured IP")
	}
	for _, ip := range []string{"", "0.0.0.0", "::1", "192.0.2.231"} {
		a := &App{pcIP: ip}
		if conn, err := a.listenTFTP(0); err == nil {
			conn.Close()
			t.Errorf("accepted invalid or unavailable address %q", ip)
		}
	}
}

func TestTFTPFilePermissions(t *testing.T) {
	a := &App{baseDir: t.TempDir(), modemIP: "127.0.0.1"}
	for _, file := range []string{"env_final.bin", "env_stock.bin", "mtd_env_tool"} {
		if err := os.WriteFile(filepath.Join(a.baseDir, file), []byte("fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	image := firmwareTestFIT(8)
	firmwareTestWrite(t, a.baseDir, testNativeBoot, image)
	for _, file := range []string{"test.itb", testNativeBoot} {
		if got, err := a.tftpPayload(file, nil); err != nil || !bytes.Equal(got, image) {
			t.Errorf("boot file %s unavailable: %v", file, err)
		}
	}
	for _, file := range []string{"env_final.bin", "env_stock.bin", "mtd_env_tool", "mtd-env-tool-linux-arm64", "other.itb", "../test.itb"} {
		if _, err := a.tftpPayload(file, nil); err == nil {
			t.Errorf("unexpected public file %s", file)
		}
	}
	peer := &net.UDPAddr{IP: net.ParseIP(a.modemIP)}
	for _, name := range []string{"env_final.bin", "env_stock.bin", "mtd_env_tool"} {
		tr := &fileTransfer{name: name, remoteName: "current-command"}
		a.transfer = tr
		if a.matchTransfer(peer, tr.remoteName, false) != tr || a.resolveTFTPFile(tr.remoteName, tr) != filepath.Join(a.baseDir, name) {
			t.Fatalf("expected command could not read %s", name)
		}
		if a.matchTransfer(peer, "old-command", false) != nil || a.matchTransfer(peer, tr.remoteName, true) != nil ||
			a.matchTransfer(&net.UDPAddr{IP: net.ParseIP("127.0.0.2")}, tr.remoteName, false) != nil {
			t.Fatal("accepted mismatched command, direction or peer")
		}
	}
}

func TestPullRequiresFinalDataAndRevokesTransfer(t *testing.T) {
	a := &App{pcIP: "127.0.0.1", modemIP: "127.0.0.1", baseDir: t.TempDir()}
	if err := os.WriteFile(filepath.Join(a.baseDir, "env_final.bin"), bytes.Repeat([]byte("a"), 512), 0600); err != nil {
		t.Fatal(err)
	}
	client, err := a.listenTFTP(0)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	started := make(chan *fileTransfer, 1)
	tid := client.LocalAddr().(*net.UDPAddr)
	tc := shellPair(t, func(r *bufio.Reader, c net.Conn) {
		line, _ := r.ReadString('\n')
		name := remoteTFTPName(line)
		go a.handleTFTPRRQ(tid, name, nil)
		buf := make([]byte, 1024)
		client.SetReadDeadline(time.Now().Add(3 * time.Second))
		n, _, err := client.ReadFromUDP(buf)
		if err != nil || n != 516 || buf[1] != 3 {
			started <- nil
			return
		}
		started <- a.matchTransfer(tid, name, false)
		shellReply(c, line, 0) // First block received, terminal empty block still outstanding.
	})
	err = a.pullFile(tc, "env_final.bin")
	tr := <-started
	if err == nil || tr == nil || a.transfer != nil {
		t.Fatalf("incomplete download accepted or not revoked: %v", err)
	}
	if _, err := tr.socket.WriteToUDP([]byte("fixture"), tid); err == nil {
		t.Fatal("revoked transfer port still writable")
	}
}

func TestFailedUploadUsesExistingShell(t *testing.T) {
	a := &App{pcIP: "127.0.0.1", modemIP: "127.0.0.1"}
	data, err := ubootenv.BuildEnv([][2]string{{"sample", "offline-test"}})
	if err != nil {
		t.Fatal(err)
	}
	tc := shellPair(t, func(r *bufio.Reader, c net.Conn) {
		line, _ := r.ReadString('\n')
		if !strings.HasPrefix(line, "tftp -p ") {
			return
		}
		shellReply(c, line, 1)
		line, _ = r.ReadString('\n')
		if !strings.Contains(line, "base64") {
			return
		}
		fmt.Fprintf(c, "%s\r\nENV_BEGIN\r\n%s\r\nENV_END_0\r\nDONE_MARK_8787\r\n", line, base64.StdEncoding.EncodeToString(data))
	})
	got, err := a.receiveStock(tc)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("backup bytes=%d, err=%v", len(got), err)
	}
}

func TestPullRejectsFailedCommand(t *testing.T) {
	a := &App{pcIP: "127.0.0.1", modemIP: "127.0.0.1"}
	tc := shellPair(t, func(r *bufio.Reader, c net.Conn) {
		line, _ := r.ReadString('\n')
		fmt.Fprint(c, "tftp: timeout\r\n")
		shellReply(c, line, 1)
	})
	err := a.pullFile(tc, "mtd_env_tool")
	if err == nil || !strings.Contains(err.Error(), "退出码 1") {
		t.Fatalf("got %v", err)
	}
}

func TestToolTransfer(t *testing.T) {
	// Optional real-time mode crosses the old 30s command deadline.
	slow := os.Getenv("MODEMLAB_SLOW_TEST") == "1"
	a := &App{baseDir: t.TempDir(), pcIP: "127.0.0.1", modemIP: "127.0.0.1"}
	payload := make([]byte, 1900704)
	for i := range payload {
		payload[i] = byte(i % 251)
	}
	if err := os.WriteFile(filepath.Join(a.baseDir, "mtd_env_tool"), payload, 0600); err != nil {
		t.Fatal(err)
	}
	listener, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go a.serveTFTP(listener)
	client, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	tc := shellPair(t, func(r *bufio.Reader, c net.Conn) {
		line, _ := r.ReadString('\n')
		if _, err := client.WriteToUDP([]byte("\x00\x01"+remoteTFTPName(line)+"\x00octet\x00"), listener.LocalAddr().(*net.UDPAddr)); err != nil {
			return
		}
		buf := make([]byte, 1024)
		for block := 1; block <= 3713; block++ {
			client.SetReadDeadline(time.Now().Add(6 * time.Second))
			for {
				n, addr, err := client.ReadFromUDP(buf)
				if err != nil || n < 4 {
					return
				}
				if int(binary.BigEndian.Uint16(buf[2:4])) != block {
					continue
				}
				offset := (block - 1) * 512
				if buf[1] != 3 || !bytes.Equal(buf[4:n], payload[offset:min(offset+512, len(payload))]) {
					return
				}
				if slow && block%450 == 0 {
					time.Sleep(4 * time.Second)
				}
				if _, err := client.WriteToUDP([]byte{0, 4, byte(block >> 8), byte(block)}, addr); err != nil {
					return
				}
				break
			}
		}
		shellReply(c, line, 0)
	})
	if err := a.pullFile(tc, "mtd_env_tool"); err != nil {
		t.Fatal(err)
	}
}

func TestPrepareEnvFallbackValidation(t *testing.T) {
	stock, err := ubootenv.BuildEnv([][2]string{{"baudrate", "115200"}, {"label", "offline-only"}})
	if err != nil {
		t.Fatal(err)
	}
	_, sum, err := ubootenv.ValidateEnvBlob(stock)
	if err != nil {
		t.Fatal(err)
	}
	for _, failure := range []string{"none", "CRC32", "MD5"} {
		t.Run(failure, func(t *testing.T) {
			a := &App{pcIP: "127.0.0.1", modemIP: "127.0.0.1", baseDir: t.TempDir()}
			data := bytes.Clone(stock)
			digest := sum
			if failure == "CRC32" {
				data[50] ^= 1
			}
			if failure == "MD5" {
				digest = strings.Repeat("0", 32)
			}
			encoded := base64.StdEncoding.EncodeToString(data)
			tc := shellPair(t, func(r *bufio.Reader, c net.Conn) {
				for {
					line, err := r.ReadString('\n')
					if err != nil {
						return
					}
					switch {
					case strings.HasPrefix(line, "cat /proc/mtd"):
						fmt.Fprint(c, "mtd1: 00300000 00020000 \"u-boot\"\r\nmtd3: 00400000 00020000 \"param\"\r\n")
					case strings.HasPrefix(line, "rm -f /tmp/env_stock.bin"), strings.HasPrefix(line, "mtd_debug read "):
					case strings.HasPrefix(line, "md5sum "):
						fmt.Fprint(c, digest, "  /tmp/env_stock.bin\r\n")
					case strings.HasPrefix(line, "tftp -p "):
						shellReply(c, line, 1)
						continue
					case strings.Contains(line, "base64"):
						fmt.Fprint(c, line, "\r\nENV_BEGIN\r\n", encoded[:76], "\r\n", encoded[76:], "\r\nENV_END_0\r\n")
					default:
						return
					}
					if strings.Contains(line, `rc=$?; echo; echo "${rc}:"DONE_""MARK_8787`) {
						fmt.Fprint(c, "\r\n0:")
					}
					fmt.Fprint(c, "DONE_MARK_8787\r\n")
				}
			})
			err := a.prepareEnv(tc)
			if strings.Contains(fmt.Sprint(a.logs, err), encoded[:40]) {
				t.Fatal("backup logged")
			}
			old, oldErr := os.ReadFile(filepath.Join(a.baseDir, "backup", "env_stock.bin"))
			final, finalErr := os.ReadFile(filepath.Join(a.baseDir, "env_final.bin"))
			if failure != "none" {
				if err == nil || !strings.Contains(err.Error(), failure) || !os.IsNotExist(oldErr) || !os.IsNotExist(finalErr) {
					t.Fatalf("invalid backup did not stop safely: %v", err)
				}
				return
			}
			if err != nil || oldErr != nil || finalErr != nil || !bytes.Equal(stock, old) {
				t.Fatalf("backup failure: %v %v %v", err, oldErr, finalErr)
			}
			if _, _, err = validateFinalEnv(final); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestTransferReportsMissingCommand(t *testing.T) {
	a := &App{pcIP: "127.0.0.1", modemIP: "127.0.0.1"}
	tc := shellPair(t, func(r *bufio.Reader, c net.Conn) {
		line, _ := r.ReadString('\n')
		fmt.Fprint(c, "sh: tftp: not found\r\n")
		shellReply(c, line, 127)
	})
	err := a.pullFile(tc, "mtd_env_tool")
	if err == nil || !strings.Contains(err.Error(), "找不到") || strings.Contains(err.Error(), "UDP 69") {
		t.Fatalf("missing client misdiagnosed: %v", err)
	}
}

func TestStockUploadRecoversLostFinalACK(t *testing.T) {
	a := &App{modemIP: "127.0.0.1", pcIP: "127.0.0.1"}
	raw := bytes.Repeat([]byte("abcd"), 32768)
	client, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	tc := shellPair(t, func(r *bufio.Reader, c net.Conn) {
		line, _ := r.ReadString('\n')
		go a.handleTFTPWRQ(client.LocalAddr().(*net.UDPAddr), remoteTFTPName(line), nil)
		buf := make([]byte, 512)
		for i := 0; i <= 258; i++ {
			client.SetReadDeadline(time.Now().Add(3 * time.Second))
			n, addr, err := client.ReadFromUDP(buf)
			if err != nil || n != 4 || buf[1] != 4 || int(binary.BigEndian.Uint16(buf[2:])) != min(i, 257) {
				return
			}
			if i == 258 {
				shellReply(c, line, 0)
				return
			}
			block := min(i+1, 257)
			pkt := []byte{0, 3, byte(block >> 8), byte(block)}
			if block < 257 {
				pkt = append(pkt, raw[(block-1)*512:block*512]...)
			}
			// 128 KiB is exactly 256 blocks. Simulate a lost ACK by repeating the terminal DATA.
			if _, err = client.WriteToUDP(pkt, addr); err != nil {
				return
			}
		}
	})
	got, err := a.receiveStock(tc)
	if err != nil || !bytes.Equal(got, raw) {
		t.Fatalf("received=%d, err=%v", len(got), err)
	}
	if a.transfer != nil {
		t.Fatal("upload authorization left open")
	}
}

func TestBackupFailsClosed(t *testing.T) {
	for _, result := range []string{"ENV_BEGIN\r\nprivate-test\r\nENV_END_0", "ENV_BEGIN\r\ncHJpdmF0ZQ==\r\nENV_END_0", "private-test\r\nENV_END_127"} {
		a := &App{pcIP: "127.0.0.1", modemIP: "127.0.0.1"}
		tc := shellPair(t, func(r *bufio.Reader, c net.Conn) {
			line, _ := r.ReadString('\n')
			shellReply(c, line, 0) // Remote success without a completed upload.
			r.ReadString('\n')
			fmt.Fprint(c, result, "\r\nDONE_MARK_8787\r\n")
		})
		raw, err := a.receiveStock(tc)
		if err == nil || raw != nil || strings.Contains(fmt.Sprint(err, a.logs), "private-test") || strings.Contains(fmt.Sprint(err, a.logs), "cHJpdmF0ZQ==") {
			t.Fatal("bad backup accepted or exposed")
		}
	}
}

func TestDeadlineOnlyAdvancesForNewBytes(t *testing.T) {
	now := time.Now()
	tr := &fileTransfer{start: now.Add(-40 * time.Second), last: now.Add(-20 * time.Second), name: "mtd_env_tool"}
	app := &App{transfer: tr, modemIP: "127.0.0.1"}
	for _, bad := range []*fileTransfer{app.matchTransfer(&net.UDPAddr{IP: net.ParseIP("127.0.0.2")}, "mtd_env_tool", false), app.matchTransfer(&net.UDPAddr{IP: net.ParseIP("127.0.0.1")}, "test.itb", false), app.matchTransfer(&net.UDPAddr{IP: net.ParseIP("127.0.0.1")}, "mtd_env_tool", true)} {
		if bad != nil {
			t.Fatal("unrelated transfer matched")
		}
	}
	prev := tr.deadline()
	app.advanceTransfer(tr, 1, 512, 2048, nil)
	next := tr.deadline()
	if !next.After(prev) {
		t.Fatal("new block did not renew deadline")
	}
	app.advanceTransfer(tr, 1, 512, 2048, nil)
	app.advanceTransfer(&fileTransfer{}, 2, 1024, 2048, nil)
	if !tr.deadline().Equal(next) {
		t.Fatal("duplicate or stale block renewed deadline")
	}
	tr.start = now.Add(-5 * time.Minute)
	if !tr.deadline().Equal(now) {
		t.Fatal("progress extended hard limit")
	}
}

func TestNoShellReuseAfterLostMarker(t *testing.T) {
	a := &App{pcIP: "127.0.0.1", modemIP: "127.0.0.1"}
	tc := shellPair(t, func(r *bufio.Reader, c net.Conn) {
		line, _ := r.ReadString('\n')
		fmt.Fprint(c, line, "\r\nTFTP_RC_1\r\n")
	})
	if _, err := a.receiveStock(tc); err == nil || !strings.Contains(err.Error(), "完成标记") || a.transfer != nil {
		t.Fatalf("unexpected result: %v", err)
	}
}

func TestRejectMissingDownloadDespiteShellSuccess(t *testing.T) {
	a := &App{pcIP: "127.0.0.1", modemIP: "127.0.0.1"}
	tc := shellPair(t, func(r *bufio.Reader, c net.Conn) {
		line, _ := r.ReadString('\n')
		shellReply(c, line, 0)
	})
	if err := a.pullFile(tc, "env_final.bin"); err == nil {
		t.Fatal("successful shell exit without a download was accepted")
	}
}
