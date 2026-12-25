package main

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"runtime"
	"strings"
	"testing"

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
	for _, want := range []string{"输入原厂 Telnet 密码", "http://192.168.1.1"} {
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
