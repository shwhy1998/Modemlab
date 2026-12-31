package main

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"io"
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
	for _, bad := range []string{
		strings.Replace(valid, "mtd2:", "othermtd2:", 1),
		strings.Replace(valid, "parameter tags", "usercfg", 1),
		strings.Replace(valid, "kernel", "kernel_old", 1),
		strings.Replace(valid, `"ubi"`, `"rootfs"`, 1) + "mtd8: 00100000 00020000 \"ubi\"\n",
		strings.Replace(valid, "0d800000", "0d8000000", 1),
		valid + "mtd7: 0d800000 00020000 \"other\"\n",
	} {
		if err := validateZWRTProcMTD(bad); err == nil {
			t.Errorf("accepted invalid MTD layout %q", bad)
		}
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
					_, _ = c.Write([]byte("Linux\r\n0:DONE_MARK_8787\r\n"))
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
	if _, _, err := saveStockEnvSafely(stockPath, finalBlob); err == nil {
		t.Fatalf("expected error when saving ZWRT env as initial stock backup")
	}

	// First write of stock env succeeds.
	gotStock, kept, err := saveStockEnvSafely(stockPath, stockBlob)
	if err != nil || kept || string(gotStock) != string(stockBlob) {
		t.Fatalf("initial save failed: kept=%v err=%v", kept, err)
	}

	// Second write with modified env preserves the existing valid stock backup.
	gotStock, kept, err = saveStockEnvSafely(stockPath, finalBlob)
	if err != nil || !kept || string(gotStock) != string(stockBlob) {
		t.Fatalf("expected existing stock backup preserved: kept=%v err=%v", kept, err)
	}
	got, err := os.ReadFile(stockPath)
	if err != nil || string(got) != string(stockBlob) {
		t.Fatalf("existing stock backup was modified")
	}

	// A different device sharing the same directory must be rejected without overwriting stock.
	otherBlob, err := ubootenv.BuildEnv([][2]string{
		{"baudrate", "115200"},
		{"ipaddr", "192.168.1.2"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := saveStockEnvSafely(stockPath, otherBlob); err == nil {
		t.Fatalf("expected error when a different device tries to reuse existing stock backup")
	}
	got, err = os.ReadFile(stockPath)
	if err != nil || string(got) != string(stockBlob) {
		t.Fatalf("existing stock backup was modified after cross-device rejection")
	}

	// A corrupt existing backup must fail closed rather than be overwritten.
	corruptPath := filepath.Join(t.TempDir(), "env_stock.bin")
	if err := os.WriteFile(corruptPath, []byte("corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := saveStockEnvSafely(corruptPath, stockBlob); err == nil {
		t.Fatalf("expected error when existing stock backup is corrupt")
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
	if os.Getenv("TEST_SSH_EXIT_255") == "1" {
		os.Exit(255)
	}
	ssh := exec.Command(os.Args[0], "-test.run=^TestIsExpectedSysupgradeResult$")
	ssh.Env = append(os.Environ(), "TEST_SSH_EXIT_255=1")
	disconnect, ok := ssh.Run().(*exec.ExitError)
	if !ok || disconnect.ExitCode() != 255 {
		t.Fatal("failed to simulate SSH disconnect")
	}
	for _, out := range []string{"", "Connection reset by peer", "Connection closed by remote host.", "Sending TERM", "not commencing upgrade"} {
		for _, result := range []error{nil, disconnect} {
			if err := isExpectedSysupgradeResult(out, result); err == nil || !strings.Contains(err.Error(), "未知") {
				t.Errorf("expected unknown outcome for %q (%v), got %v", out, result, err)
			}
		}
	}
	if err := isExpectedSysupgradeResult("upgrade: Commencing upgrade. Closing all shell sessions.", disconnect); err != nil {
		t.Errorf("expected confirmed start, got %v", err)
	}
	if err := isExpectedSysupgradeResult("Commencing upgrade. Closing all shell sessions.\nImage check failed.", nil); err == nil || !strings.Contains(err.Error(), "失败") {
		t.Errorf("explicit failure must override progress, got %v", err)
	}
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
	if err := isExpectedSysupgradeResult("Commencing upgrade. Closing all shell sessions.", failErr); err == nil {
		t.Fatal("non-255 remote failure must override progress")
	}
	if err := isExpectedSysupgradeResult("Connection to 192.168.1.1 closed by remote host.", failErr); err == nil {
		t.Fatal("disconnect without progress must not count as success")
	}
	if err := isExpectedSysupgradeResult("Device zte,f7005tv3 not supported by this image", failErr); err == nil {
		t.Fatalf("expected error for unsupported device")
	}
	if err := isExpectedSysupgradeResult("unexpected failure", failErr); err == nil {
		t.Fatalf("expected error for generic non-255 failure")
	}
	if err := isExpectedSysupgradeResult("Commencing upgrade. Closing all shell sessions.\nubus call system sysupgrade: Command failed: Request timed out", disconnect); err == nil {
		t.Fatal("ubus failure must override progress")
	}
}

// Execute the actual SSH payloads against isolated procfs/sysfs fixtures.
// Only the device commands are stubs. Their trace records attempted writes.
func TestUpgradePreflight(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil && runtime.GOOS == "windows" {
		sh = filepath.Join(os.Getenv("ProgramFiles"), "Git", "bin", "sh.exe")
		_, err = os.Stat(sh)
	}
	if err != nil {
		t.Skip("requires a POSIX shell (e.g. Git for Windows)")
	}
	const mtd = `dev:    size   erasesize  name
mtd2: 00400000 00020000 "parameter tags"
mtd6: 01000000 00020000 "kernel"
mtd7: 0d800000 00020000 "ubi"
`
	const bootID = "f69c26ac-418b-43d8-b175-e7d2288d4567"
	const fakeCommands = `
ubidetach() {
	echo "detach $*" >>trace
	[ "$scenario" != detach-fail ] || return 1
	[ "$scenario" = still-attached ] || mv sys/class/ubi/ubi1 detached
}
ubiformat() {
	echo "format $*" >>trace
	[ "$scenario" != format-fail ]
}
sysupgrade() {
	echo "$*" >>trace
	if [ "$1" = -T ]; then
		case "$scenario" in
			incompatible) return 1 ;;
			reboot) echo changed >proc/sys/kernel/random/boot_id ;;
			layout) echo changed >>proc/mtd ;;
			mounted) echo 'ubi1:data /mnt ubifs rw 0 0' >>proc/mounts ;;
			tamper) echo changed >tmp/sysupgrade.bin ;;
		esac
	else
		case "$scenario" in
			reset) echo 'Connection reset by peer'; return 255 ;;
			failure) echo 'Image check failed.'; return 1 ;;
			*) echo 'Commencing upgrade. Closing all shell sessions.' ;;
		esac
	fi
}
`
	const (
		test    = "-T ./tmp/sysupgrade.bin\n"
		detach  = "detach -m 7\n"
		format  = "format /dev/mtd7 -y\n"
		upgrade = "-n ./tmp/sysupgrade.bin\n"
	)
	for _, tc := range []struct{ name, trace, wantErr string }{
		{"board", "", "未格式化"}, {"overlay", "", "未格式化"},
		{"root", "", "未格式化"}, {"in-use", "", "未格式化"},
		{"unknown-ubi", "", "未格式化"}, {"wrong-hash", "", "未格式化"},
		{"incompatible", test, "未格式化"}, {"reboot", test, "未格式化"},
		{"layout", test, "未格式化"}, {"mounted", test, "未格式化"},
		{"tamper", test, "未格式化"}, {"detach-fail", test + detach, "未格式化"},
		{"still-attached", test + detach, "未格式化"},
		{"format-fail", test + detach + format, "格式化失败"},
		{"failure", test + detach + format + upgrade, "已格式化"},
		{"reset", test + detach + format + upgrade, "结果未知"},
		{"attached", test + detach + format + upgrade, ""},
		{"unattached", test + format + upgrade, ""},
		{"none-root", test + detach + format + upgrade, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			write := func(file, content string) {
				name := filepath.Join(dir, file)
				if err := os.MkdirAll(filepath.Dir(name), 0755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(name, []byte(content), 0600); err != nil {
					t.Fatal(err)
				}
			}
			write("proc/sys/kernel/random/boot_id", bootID+"\n")
			write("proc/mtd", mtd)
			write("proc/mounts", "rootfs / rootfs rw 0 0\ntmpfs /tmp tmpfs rw 0 0\n")
			write("tmp/sysinfo/board_name", "zte,f7005tv3\n")
			write("sys/class/ubi/version", "1\n")
			if tc.name != "unattached" {
				write("sys/class/ubi/ubi1/mtd_num", "7\n")
			}
			write("trace", "")
			switch tc.name {
			case "board":
				write("tmp/sysinfo/board_name", "zte,f7005mv3\n")
			case "overlay":
				write("proc/mounts", "tmpfs / tmpfs rw 0 0\noverlayfs:/overlay / overlay rw 0 0\n")
			case "root":
				write("proc/mounts", "/dev/root / squashfs ro 0 0\n")
			case "in-use":
				write("proc/mounts", "rootfs / rootfs rw 0 0\n/dev/mtdblock7 /mnt jffs2 rw 0 0\n")
			case "unknown-ubi":
				write("sys/class/ubi/ubi1/mtd_num", "?\n")
			case "none-root":
				write("proc/mounts", "none / tmpfs rw 0 0\ntmpfs /tmp tmpfs rw 0 0\n")
			}
			run := func(script string, stdin io.Reader) (string, error) {
				script = strings.NewReplacer("/tmp/", "./tmp/", "/proc/", "./proc/", "/sys/class/", "./sys/class/", "-c /dev/mtd7", "-c /dev/null").Replace(script)
				cmd := exec.Command(sh, "-c", fakeCommands+script)
				cmd.Dir, cmd.Stdin = dir, stdin
				cmd.Env = append(os.Environ(), "scenario="+tc.name)
				out, err := cmd.CombinedOutput()
				return string(out), err
			}
			image := "abc"
			if tc.name == "wrong-hash" {
				image = "bad"
			}
			err := new(App).runUpgrade(run, strings.NewReader(image), "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad")
			got, readErr := os.ReadFile(filepath.Join(dir, "trace"))
			if readErr != nil || string(got) != tc.trace || (err == nil) != (tc.wantErr == "") || (err != nil && !strings.Contains(err.Error(), tc.wantErr)) {
				t.Fatalf("got commands %q (%v), err %v, want %q, err containing %q", got, readErr, err, tc.trace, tc.wantErr)
			}
		})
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
func TestRebootGuardAfterFailedWrite(t *testing.T) {
	a := &App{tftpActive: true, modemIP: "127.0.0.1", step1OK: true}
	if err := a.runWriteEnv(false, "", ""); err == nil {
		t.Fatal("expected write precondition failure")
	}
	if a.step1OK || a.busy {
		t.Fatal("failed write must clear success and release busy")
	}
	if err := a.runStep2Reboot("", ""); err == nil || err.Error() != "步骤 1 尚未成功写入并回读校验，禁止重启" {
		t.Fatalf("reboot must be blocked after failed write: %v", err)
	}
}
func TestTelnetExecExitStatus(t *testing.T) {
	for _, tc := range []struct {
		response string
		wantErr  bool
	}{
		{"output\r\n0:DONE_MARK_8787\r\n", false},
		{"output\r\n2:DONE_MARK_8787\r\n", true},
		{"output\r\nDONE_MARK_8787\r\n", true},
		{"output\r\nx:DONE_MARK_8787\r\n", true},
	} {
		client, server := net.Pipe()
		commands := make(chan string, 1)
		go func() {
			defer server.Close()
			line, _ := bufio.NewReader(server).ReadString('\n')
			commands <- line
			_, _ = server.Write([]byte(tc.response))
		}()
		c := &TelnetClient{conn: client}
		out, err := c.exec("false", time.Second)
		_ = client.Close()
		line := <-commands
		if !strings.Contains(line, "$?") || strings.Contains(line, "DONE_MARK_8787") {
			t.Fatalf("bad command framing: %q", line)
		}
		if (err != nil) != tc.wantErr || !strings.Contains(out, "output") {
			t.Fatalf("response %q: out=%q err=%v", tc.response, out, err)
		}
	}
}
func TestEnvMatchesBackup(t *testing.T) {
	stock, err := ubootenv.BuildEnv([][2]string{{"baudrate", "115200"}, {"ipaddr", "192.168.1.1"}})
	if err != nil {
		t.Fatal(err)
	}
	final, err := ubootenv.BuildZWRTEnv(stock, "192.168.1.100")
	if err != nil {
		t.Fatal(err)
	}
	other, err := ubootenv.BuildEnv([][2]string{{"baudrate", "115200"}, {"ipaddr", "192.168.1.2"}})
	if err != nil {
		t.Fatal(err)
	}
	if !envMatchesBackup(stock, stock, "192.168.1.100") || !envMatchesBackup(stock, final, "192.168.1.100") {
		t.Fatal("matching stock and derived environment must be accepted")
	}
	if envMatchesBackup(stock, other, "192.168.1.100") || envMatchesBackup([]byte("bad"), []byte("bad"), "192.168.1.100") {
		t.Fatal("mismatched or invalid backup must be rejected")
	}
	_, stockMD5, _ := ubootenv.ValidateEnvBlob(stock)
	_, finalMD5, _ := ubootenv.ValidateEnvBlob(final)
	_, otherMD5, _ := ubootenv.ValidateEnvBlob(other)
	if !writeEnvMatchesBackup(stock, final, "192.168.1.100", stockMD5) || !writeEnvMatchesBackup(stock, final, "192.168.1.100", finalMD5) {
		t.Fatal("matching device and generated file rejected")
	}
	if writeEnvMatchesBackup(stock, final, "192.168.1.100", otherMD5) || writeEnvMatchesBackup(stock, other, "192.168.1.100", stockMD5) || writeEnvMatchesBackup([]byte("bad"), final, "192.168.1.100", stockMD5) || writeEnvMatchesBackup(stock, final, "192.168.1.100", "") {
		t.Fatal("mismatched device, file or invalid backup accepted")
	}

}
func TestReadBootID(t *testing.T) {
	const id = "01234567-89ab-cdef-0123-456789abcdef"
	cases := []struct{ output, status, want string }{
		{id + "\r\n", "0", id},
		{strings.ToUpper(id) + "\r\n", "0", id},
		{"bad\r\n", "0", ""},
		{"00000000-0000-0000-0000-000000000000\r\n", "0", ""},
		{id + "\r\n" + id + "\r\n", "0", ""},
		{id + "\r\n", "1", ""},
	}
	for _, tt := range cases {
		client, server := net.Pipe()
		commands := make(chan string, 1)
		go func() {
			defer server.Close()
			line, _ := bufio.NewReader(server).ReadString('\n')
			commands <- line
			_, _ = server.Write([]byte(tt.output + tt.status + ":DONE_MARK_8787\r\n"))
		}()
		c := &TelnetClient{conn: client}
		got, err := c.readBootID()
		_ = client.Close()
		line := <-commands
		if !strings.Contains(line, "cat /proc/sys/kernel/random/boot_id") {
			t.Fatalf("unexpected command: %q", line)
		}
		if (err != nil) != (tt.want == "") || got != tt.want {
			t.Fatalf("output=%q status=%s: got=%q err=%v want=%q", tt.output, tt.status, got, err, tt.want)
		}
	}
}

type rebootStubConn struct {
	net.Conn
	mode   string
	writes int
}

func (c *rebootStubConn) Write(b []byte) (int, error) {
	if string(b) == "reboot\r\n" {
		c.writes++
		if c.mode == "short" {
			return 1, nil
		}
		if c.mode == "error" {
			return 0, net.ErrClosed
		}
		return len(b), nil
	}
	return c.Conn.Write(b)
}
func TestGuardedReboot(t *testing.T) {
	const id = "01234567-89ab-cdef-0123-456789abcdef"
	cases := []struct {
		output, expected, mode string
		wantErr                bool
		wantWrites             int
		wantOK                 bool
	}{
		{id, id, "", false, 1, false},
		{"bad", id, "", true, 0, true},
		{"11111111-2222-3333-4444-555555555555", id, "", true, 0, true},
		{id, id, "short", true, 1, false},
		{id, id, "error", true, 1, false},
	}
	for _, tt := range cases {
		client, server := net.Pipe()
		c := &rebootStubConn{Conn: client, mode: tt.mode}
		go func() {
			defer server.Close()
			_, _ = bufio.NewReader(server).ReadString('\n')
			_, _ = server.Write([]byte(tt.output + "\r\n0:DONE_MARK_8787\r\n"))
		}()
		a := &App{step1OK: true}
		err := a.sendGuardedReboot(&TelnetClient{conn: c}, tt.expected)
		_ = client.Close()
		if (err != nil) != tt.wantErr || c.writes != tt.wantWrites || a.step1OK != tt.wantOK {
			t.Errorf("output=%q mode=%q: err=%v writes=%d step1OK=%v; want err=%v writes=%d step1OK=%v", tt.output, tt.mode, err, c.writes, a.step1OK, tt.wantErr, tt.wantWrites, tt.wantOK)
		}
	}
}

func TestRestoreBinding(t *testing.T) {
	stock := []byte("backup")
	b := newRestoreBinding("boot-a", stock)
	if !b.matches("boot-a", stock) {
		t.Fatal("matching binding rejected")
	}
	if b.matches("boot-b", stock) || b.matches("", stock) || b.matches("boot-a", []byte("other")) {
		t.Fatal("mismatch accepted")
	}
	var none *restoreBinding
	if none.matches("boot-a", stock) || newRestoreBinding("", stock).matches("", stock) {
		t.Fatal("missing binding accepted")
	}
	stock[0] ^= 1
	if b.matches("boot-a", stock) {
		t.Fatal("modified backup accepted")
	}
}

func TestRestoreEnvMatchesCurrent(t *testing.T) {
	stock, err := ubootenv.BuildEnv([][2]string{{"baudrate", "115200"}, {"ipaddr", "192.168.1.1"}})
	if err != nil {
		t.Fatal(err)
	}
	derived, err := ubootenv.BuildZWRTEnv(stock, "192.168.1.100")
	if err != nil {
		t.Fatal(err)
	}
	other, err := ubootenv.BuildEnv([][2]string{{"baudrate", "115200"}, {"ipaddr", "192.168.1.2"}})
	if err != nil {
		t.Fatal(err)
	}
	_, stockMD5, _ := ubootenv.ValidateEnvBlob(stock)
	_, derivedMD5, _ := ubootenv.ValidateEnvBlob(derived)
	_, otherMD5, _ := ubootenv.ValidateEnvBlob(other)

	if !restoreEnvMatchesCurrent(stock, "192.168.1.100", stockMD5) || !restoreEnvMatchesCurrent(stock, "192.168.1.100", derivedMD5) {
		t.Fatal("matching stock or derived current env must be accepted for restore")
	}
	if restoreEnvMatchesCurrent(stock, "192.168.1.100", otherMD5) || restoreEnvMatchesCurrent(stock, "192.168.1.100", "") {
		t.Fatal("mismatched or empty current env must be rejected for restore")
	}
	if restoreEnvMatchesCurrent(derived, "192.168.1.100", derivedMD5) {
		t.Fatal("non-stock ZWRT env must be rejected as restore source")
	}
}
