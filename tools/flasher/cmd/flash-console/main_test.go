package main

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"modemlab/tools/flasher/internal/ubootenv"
)

func TestValidateStockProcMTD(t *testing.T) {
	valid := `dev:    size   erasesize  name
mtd0: 10000000 00020000 "whole flash"
mtd1: 00300000 00020000 "u-boot"
mtd2: 00200000 00020000 "others"
mtd3: 00400000 00020000 "parameter tags"
`
	if err := validateStockProcMTD(valid); err != nil {
		t.Fatalf("expected valid stock /proc/mtd, got %v", err)
	}

	// Accept alternate "param" label on mtd3
	validParam := strings.ReplaceAll(valid, "parameter tags", "Param")
	if err := validateStockProcMTD(validParam); err != nil {
		t.Fatalf("expected param label accepted, got %v", err)
	}

	// Reject wrong size on mtd1
	badMtd1 := strings.ReplaceAll(valid, "mtd1: 00300000", "mtd1: 00200000")
	if err := validateStockProcMTD(badMtd1); err == nil {
		t.Fatalf("expected error for wrong mtd1 size")
	}

	// Reject missing mtd3
	badMtd3 := `mtd1: 00300000 00020000 "u-boot"`
	if err := validateStockProcMTD(badMtd3); err == nil {
		t.Fatalf("expected error for missing mtd3")
	}
}

func TestValidateZWRTProcMTD(t *testing.T) {
	valid := `dev:    size   erasesize  name
mtd2: 00400000 00020000 "parameter tags"
mtd6: 01000000 00020000 "kernel"
mtd7: 0d800000 00020000 "ubi"
`
	if err := validateZWRTProcMTD(valid); err != nil {
		t.Fatalf("expected valid ZWRT /proc/mtd, got %v", err)
	}

	badMtd6 := strings.ReplaceAll(valid, "mtd6: 01000000", "mtd6: 00800000")
	if err := validateZWRTProcMTD(badMtd6); err == nil {
		t.Fatalf("expected error for wrong mtd6 size")
	}

	badMtd7 := strings.ReplaceAll(valid, "mtd7: 0d800000", "mtd7: 0a000000")
	if err := validateZWRTProcMTD(badMtd7); err == nil {
		t.Fatalf("expected error for wrong mtd7 size")
	}
}

func TestValidateFinalEnv(t *testing.T) {
	stockBlob, err := ubootenv.BuildEnv([][2]string{
		{"baudrate", "115200"},
		{"ipaddr", "192.168.1.1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := validateFinalEnv(stockBlob); err == nil {
		t.Fatalf("expected stock env without ZWRT mtdparts/bootcmd to be rejected")
	}

	finalBlob, err := ubootenv.BuildZWRTEnv(stockBlob, "192.168.1.100")
	if err != nil {
		t.Fatal(err)
	}
	crc, md5Hex, err := validateFinalEnv(finalBlob)
	if err != nil {
		t.Fatalf("expected BuildZWRTEnv output valid, got %v", err)
	}
	if crc == 0 || len(md5Hex) != 32 {
		t.Fatalf("unexpected crc/md5: 0x%08x / %q", crc, md5Hex)
	}

	corrupted := append([]byte(nil), finalBlob...)
	corrupted[20] ^= 0xff
	if _, _, err := validateFinalEnv(corrupted); err == nil {
		t.Fatalf("expected corrupted CRC env rejected")
	}
}

func TestNullKnownHostsPath(t *testing.T) {
	got := nullKnownHostsPath()
	want := "/dev/null"
	if runtime.GOOS == "windows" {
		want = "NUL"
	}
	if got != want {
		t.Fatalf("nullKnownHostsPath() = %q, want %q", got, want)
	}
}

func TestMutatingEndpointsRejectGET(t *testing.T) {
	app := &App{
		baseDir:     t.TempDir(),
		modemIP:     "192.168.1.1",
		pcIP:        ubootenv.DefaultServerIP,
		defaultUser: "root",
	}
	h := app.handler()

	paths := []string{
		"/api/tftp/start",
		"/api/tftp/stop",
		"/api/step0/prepare-env",
		"/api/step1/write-env",
		"/api/step1/restore-env",
		"/api/step2/reboot",
		"/api/step3/sysupgrade",
	}
	for _, p := range paths {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("GET %s: expected 405, got %d (%s)", p, rec.Code, rec.Body.String())
		}
	}
}

func TestIndexAndStatusHandlers(t *testing.T) {
	app := &App{
		baseDir:     t.TempDir(),
		modemIP:     "192.168.1.1",
		pcIP:        ubootenv.DefaultServerIP,
		defaultUser: "root",
	}
	h := app.handler()

	recIdx := httptest.NewRecorder()
	h.ServeHTTP(recIdx, httptest.NewRequest(http.MethodGet, "/", nil))
	if recIdx.Code != http.StatusOK {
		t.Fatalf("GET /: expected 200, got %d", recIdx.Code)
	}
	body := recIdx.Body.String()
	for _, want := range []string{"输入原厂 Telnet 密码", "http://192.168.1.1", "st-tool", "mtd_env_tool", "DHCP", "空密码", "热更新"} {
		if !strings.Contains(body, want) {
			t.Fatalf("GET / missing expected text %q", want)
		}
	}
	if re := regexp.MustCompile(`(?i)type="password"[^>]*value="[^"]+"`); re.MatchString(body) {
		t.Fatalf("GET / must not prefill a hardcoded password value")
	}
	if re := regexp.MustCompile(`\b[0-9a-f]{32}\b`); re.MatchString(body) {
		t.Fatalf("GET / must not embed a 32-char lowercase hex hash literal")
	}
	if re := regexp.MustCompile(`(?i)loid[^0-9]{0,12}[0-9]{8,}`); re.MatchString(body) {
		t.Fatalf("GET / must not embed a hardcoded numeric LOID")
	}
	if re := regexp.MustCompile(`(?i)\b[0-9a-f]{2}(?::[0-9a-f]{2}){5}\b`); re.MatchString(body) {
		t.Fatalf("GET / must not embed a hardcoded colon-separated MAC address")
	}

	recSt := httptest.NewRecorder()
	h.ServeHTTP(recSt, httptest.NewRequest(http.MethodGet, "/api/status", nil))
	if recSt.Code != http.StatusOK {
		t.Fatalf("GET /api/status: expected 200, got %d", recSt.Code)
	}
	if !strings.Contains(recSt.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("expected application/json Content-Type, got %q", recSt.Header().Get("Content-Type"))
	}
}

func startMockTelnet(t *testing.T, handler func(net.Conn)) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				handler(conn)
			}(c)
		}
	}()
	return ln.Addr().String()
}

func readTelnetLine(r *bufio.Reader) (string, error) {
	var out []byte
	for {
		b, err := r.ReadByte()
		if err != nil {
			return string(out), err
		}
		if b == 0xff {
			cmd, err := r.ReadByte()
			if err != nil {
				return string(out), err
			}
			if cmd == 0xfb || cmd == 0xfc || cmd == 0xfd || cmd == 0xfe {
				_, _ = r.ReadByte()
			}
			continue
		}
		out = append(out, b)
		if b == '\n' {
			return string(out), nil
		}
	}
}

func TestDialTelnetVariants(t *testing.T) {
	cases := []struct {
		name         string
		postPassResp string
		handleProbe  bool
	}{
		{
			name:         "last_login_banner_before_prompt",
			postPassResp: "\r\nLast login: Tue Dec 29 18:00:00 on pts/0\r\n/ # ",
		},
		{
			name:         "no_trailing_space_prompt",
			postPassResp: "\r\nroot@F7005TV3:~#",
		},
		{
			name:         "ansi_colored_prompt",
			postPassResp: "\r\n\x1b[32m/ #\x1b[0m",
		},
		{
			name:         "custom_prompt_via_probe",
			postPassResp: "\r\nF7005TV3> ",
			handleProbe:  true,
		},
	}

	for _, tcCase := range cases {
		t.Run(tcCase.name, func(t *testing.T) {
			var gotUser, gotPass string
			addr := startMockTelnet(t, func(c net.Conn) {
				r := bufio.NewReader(c)
				// Split IAC sequence and include SB..SE subnegotiation
				_, _ = c.Write([]byte{0xff, 0xfd})
				time.Sleep(10 * time.Millisecond)
				_, _ = c.Write([]byte{0x18, 0xff, 0xfa, 0x18, 0x01, 0xff, 0xf0})
				_, _ = c.Write([]byte("F7005TV3 login: "))
				gotUser, _ = readTelnetLine(r)
				_, _ = c.Write([]byte("Password: "))
				gotPass, _ = readTelnetLine(r)
				_, _ = c.Write([]byte(tcCase.postPassResp))
				if tcCase.handleProbe {
					line, err := readTelnetLine(r)
					if err == nil && strings.Contains(line, "LOGIN_") {
						_, _ = c.Write([]byte("LOGIN_OK_8787\r\nF7005TV3> "))
					}
				}
				// Handle exec verification
				line, err := readTelnetLine(r)
				if err == nil && strings.Contains(line, "uname") {
					_, _ = c.Write([]byte("Linux\r\nDONE_MARK_8787\r\n"))
				}
			})

			client, err := dialTelnet(addr, "root", "S3cr3tPass!")
			if err != nil {
				t.Fatalf("dialTelnet failed: %v", err)
			}
			defer client.conn.Close()

			if gotUser != "root\r\n" || gotPass != "S3cr3tPass!\r\n" {
				t.Fatalf("expected CRLF credentials, got user=%q pass=%q", gotUser, gotPass)
			}
			out, err := client.exec("uname", 2*time.Second)
			if err != nil || !strings.Contains(out, "Linux") {
				t.Fatalf("exec failed: err=%v out=%q", err, out)
			}
		})
	}
}

func TestDialTelnetFailuresAndRedaction(t *testing.T) {
	t.Run("wrong_password_redacted", func(t *testing.T) {
		addr := startMockTelnet(t, func(c net.Conn) {
			r := bufio.NewReader(c)
			_, _ = c.Write([]byte("login: "))
			_, _ = readTelnetLine(r)
			_, _ = c.Write([]byte("Password: "))
			_, _ = readTelnetLine(r)
			_, _ = c.Write([]byte("MyTopSecret999\r\nLogin incorrect\r\nlogin: "))
		})
		_, err := dialTelnet(addr, "root", "MyTopSecret999")
		if err == nil {
			t.Fatalf("expected auth failure")
		}
		if !strings.Contains(err.Error(), "账号或密码被光猫拒绝") {
			t.Fatalf("unexpected error message: %v", err)
		}
		if strings.Contains(err.Error(), "MyTopSecret999") {
			t.Fatalf("error message leaked password: %v", err)
		}
	})

	t.Run("eof_disconnect_reported_clearly", func(t *testing.T) {
		addr := startMockTelnet(t, func(c net.Conn) {
			r := bufio.NewReader(c)
			_, _ = c.Write([]byte("login: "))
			_, _ = readTelnetLine(r)
			_, _ = c.Write([]byte("Password: "))
			_, _ = readTelnetLine(r)
			_, _ = c.Write([]byte("Too many users\r\n"))
		})
		_, err := dialTelnet(addr, "root", "ZteTest")
		if err == nil {
			t.Fatalf("expected disconnect failure")
		}
		if !strings.Contains(err.Error(), "连接断开") || !strings.Contains(err.Error(), "Too many users") {
			t.Fatalf("expected disconnect reason with snippet, got: %v", err)
		}
	})
}

func TestStatusSkipsProbeWhenBusy(t *testing.T) {
	app := &App{
		baseDir:          t.TempDir(),
		modemIP:          "127.0.0.1",
		pcIP:             ubootenv.DefaultServerIP,
		defaultUser:      "root",
		busy:             true,
		lastTelnetOnline: true,
	}
	h := app.handler()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/status", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/status: expected 200, got %d", rec.Code)
	}
	if !app.lastProbeAt.IsZero() {
		t.Fatalf("expected status handler to skip TCP probe while busy")
	}
}

func TestFileDigestsReturnsMD5ThenSHA256(t *testing.T) {
	p := filepath.Join(t.TempDir(), "sample.bin")
	if err := os.WriteFile(p, []byte("modemlab-test"), 0o644); err != nil {
		t.Fatal(err)
	}
	size, md5Hex, sha256Hex, ok := fileDigests(p)
	if !ok || size != 13 {
		t.Fatalf("unexpected ok/size: ok=%v size=%d", ok, size)
	}
	if len(md5Hex) != 32 || len(sha256Hex) != 64 || md5Hex == sha256Hex {
		t.Fatalf("unexpected digest lengths: md5=%q sha256=%q", md5Hex, sha256Hex)
	}
}

func TestSaveStockEnvSafely(t *testing.T) {
	stockBlob, err := ubootenv.BuildEnv([][2]string{
		{"baudrate", "115200"},
		{"ipaddr", "192.168.1.1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	finalBlob, err := ubootenv.BuildZWRTEnv(stockBlob, "192.168.1.100")
	if err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	stockPath := filepath.Join(dir, "env_stock.bin")

	// Reject writing an already-modified ZWRT env when no stock backup exists.
	if _, err := saveStockEnvSafely(stockPath, finalBlob); err == nil {
		t.Fatalf("expected error when saving ZWRT env as initial stock backup")
	}

	// First write of stock env succeeds.
	kept, err := saveStockEnvSafely(stockPath, stockBlob)
	if err != nil || kept {
		t.Fatalf("initial save failed: kept=%v err=%v", kept, err)
	}

	// Second write with modified env preserves the existing valid stock backup.
	kept, err = saveStockEnvSafely(stockPath, finalBlob)
	if err != nil || !kept {
		t.Fatalf("expected existing stock backup preserved: kept=%v err=%v", kept, err)
	}
	got, err := os.ReadFile(stockPath)
	if err != nil || string(got) != string(stockBlob) {
		t.Fatalf("existing stock backup was modified")
	}
}

func TestSSHBaseArgs(t *testing.T) {
	args := strings.Join(sshBaseArgs("192.168.1.1"), " ")
	for _, want := range []string{"BatchMode=yes", "ConnectTimeout=8", "StrictHostKeyChecking=no", "root@192.168.1.1"} {
		if !strings.Contains(args, want) {
			t.Fatalf("sshBaseArgs missing %q: %s", want, args)
		}
	}
}

func TestResolveDefaultWorkDir(t *testing.T) {
	sysRoot := `C:\Windows`
	if runtime.GOOS != "windows" {
		sysRoot = "/fakewin"
	}
	sys32 := filepath.Join(sysRoot, "System32")

	t.Run("flat exeDir preferred over System32", func(t *testing.T) {
		exeDir := t.TempDir()
		if err := os.WriteFile(filepath.Join(exeDir, "mtd-env-tool-linux-arm64"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(exeDir, "test.itb"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		if got := resolveDefaultWorkDir(exeDir, sys32, sysRoot); got != exeDir {
			t.Fatalf("got %q, want %q", got, exeDir)
		}
	})

	t.Run("empty exeDir uses cwd", func(t *testing.T) {
		if got := resolveDefaultWorkDir("", sys32, sysRoot); got != sys32 {
			t.Fatalf("got %q, want %q", got, sys32)
		}
	})

	t.Run("temp exeDir falls back to cwd", func(t *testing.T) {
		tempExe := filepath.Join(os.TempDir(), "go-build-test-flasher")
		cwd := t.TempDir()
		if got := resolveDefaultWorkDir(tempExe, cwd, sysRoot); got != cwd {
			t.Fatalf("got %q, want %q", got, cwd)
		}
	})

	t.Run("cwd with firmware wins when exeDir has no assets", func(t *testing.T) {
		exeDir := t.TempDir()
		cwd := t.TempDir()
		if err := os.Mkdir(filepath.Join(cwd, "firmware"), 0o755); err != nil {
			t.Fatal(err)
		}
		if got := resolveDefaultWorkDir(exeDir, cwd, sysRoot); got != cwd {
			t.Fatalf("got %q, want %q", got, cwd)
		}
	})
}

func TestIsExpectedSysupgradeResult(t *testing.T) {
	if err := isExpectedSysupgradeResult("Commencing upgrade. Closing all shell sessions.", nil); err != nil {
		t.Fatalf("expected nil for clean output, got %v", err)
	}
	if err := isExpectedSysupgradeResult("Image check failed.", nil); err == nil {
		t.Fatalf("expected error for image check failure even with nil err")
	}

	// Non-255 error from a failing command.
	failCmd := exec.Command("go", "version", "-invalid-flag-xyz")
	failErr := failCmd.Run()
	if failErr == nil {
		t.Fatal("expected helper command failure")
	}
	if err := isExpectedSysupgradeResult("Commencing upgrade. Closing all shell sessions.", failErr); err != nil {
		t.Fatalf("expected disconnect progress marker accepted, got %v", err)
	}
	if err := isExpectedSysupgradeResult("Connection to 192.168.1.1 closed by remote host.", failErr); err != nil {
		t.Fatalf("expected closed by remote host accepted, got %v", err)
	}
	if err := isExpectedSysupgradeResult("Device zte,f7005tv3 not supported by this image", failErr); err == nil {
		t.Fatalf("expected error for unsupported device")
	}
	if err := isExpectedSysupgradeResult("unexpected failure", failErr); err == nil {
		t.Fatalf("expected error for generic non-255 failure")
	}
}

func TestTFTPRRQHandlesDuplicateACKAndWrongPeer(t *testing.T) {
	dir := t.TempDir()
	payload := bytes.Repeat([]byte("MODEMLAB12"), 150) // 1500 bytes -> blocks 1(512), 2(512), 3(476)
	if err := os.WriteFile(filepath.Join(dir, "test.itb"), payload, 0o644); err != nil {
		t.Fatal(err)
	}
	app := &App{
		baseDir: dir,
		pcIP:    "127.0.0.1",
	}

	client, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	rogue, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer rogue.Close()

	done := make(chan struct{})
	go func() {
		defer close(done)
		app.handleTFTPRRQ(client.LocalAddr().(*net.UDPAddr), "test.itb", nil)
	}()

	var got []byte
	buf := make([]byte, 1024)
	sentRogue := false
	sentDupAck1 := false
	var serverAddr *net.UDPAddr

	for {
		_ = client.SetReadDeadline(time.Now().Add(3 * time.Second))
		n, from, err := client.ReadFromUDP(buf)
		if err != nil {
			t.Fatalf("client read failed: %v", err)
		}
		serverAddr = from
		op := binary.BigEndian.Uint16(buf[0:2])
		blk := binary.BigEndian.Uint16(buf[2:4])
		if op != 3 {
			t.Fatalf("expected DATA opcode 3, got %d", op)
		}
		chunk := buf[4:n]
		got = append(got, chunk...)

		ack := []byte{0, 4, byte(blk >> 8), byte(blk)}
		if blk == 1 && !sentRogue {
			sentRogue = true
			// Inject a packet from a different source port (wrong TID).
			_, _ = rogue.WriteToUDP(ack, serverAddr)
			_ = rogue.SetReadDeadline(time.Now().Add(2 * time.Second))
			rn, _, rerr := rogue.ReadFromUDP(buf)
			if rerr != nil || rn < 4 || binary.BigEndian.Uint16(buf[0:2]) != 5 || binary.BigEndian.Uint16(buf[2:4]) != 5 {
				t.Fatalf("expected TFTP ERROR code 5 for wrong peer, rn=%d err=%v", rn, rerr)
			}
		}
		if _, err := client.WriteToUDP(ack, serverAddr); err != nil {
			t.Fatal(err)
		}
		if blk == 1 && !sentDupAck1 {
			sentDupAck1 = true
			// Duplicate ACK for block 1 should be ignored without breaking block 2.
			_, _ = client.WriteToUDP(ack, serverAddr)
		}
		if len(chunk) < 512 {
			break
		}
	}

	<-done
	if !bytes.Equal(got, payload) {
		t.Fatalf("TFTP payload mismatch: got %d bytes, want %d bytes", len(got), len(payload))
	}
}

func TestRequirePOSTOriginCheck(t *testing.T) {
	app := &App{
		baseDir:     t.TempDir(),
		modemIP:     "192.168.1.1",
		pcIP:        ubootenv.DefaultServerIP,
		defaultUser: "root",
	}
	h := app.handler()

	reqEvil := httptest.NewRequest(http.MethodPost, "/api/tftp/stop", nil)
	reqEvil.Header.Set("Origin", "https://evil.example")
	recEvil := httptest.NewRecorder()
	h.ServeHTTP(recEvil, reqEvil)
	if recEvil.Code != http.StatusForbidden {
		t.Fatalf("evil Origin: expected 403, got %d (%s)", recEvil.Code, recEvil.Body.String())
	}

	for _, origin := range []string{"", "http://127.0.0.1:8787", "http://localhost:8787"} {
		req := httptest.NewRequest(http.MethodPost, "/api/tftp/stop", nil)
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("Origin %q: expected 200, got %d (%s)", origin, rec.Code, rec.Body.String())
		}
	}
}
