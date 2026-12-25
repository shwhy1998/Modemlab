package server

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"modemlab/internal/apply"
	"modemlab/internal/collector"
	"modemlab/internal/config"
)

func fakeELF(machine uint16, payload []byte) []byte {
	hdr := make([]byte, 64)
	hdr[0], hdr[1], hdr[2], hdr[3] = 0x7f, 'E', 'L', 'F'
	hdr[4] = 2 // 64-bit
	hdr[5] = 1 // little-endian
	binary.LittleEndian.PutUint16(hdr[18:20], machine)
	return append(hdr, payload...)
}

func makeSelfUpdateServer(t *testing.T, readOnly, authEnabled bool) (*Server, string, string) {
	t.Helper()
	tmp := t.TempDir()
	target := filepath.Join(tmp, "modemlab")
	stage := filepath.Join(tmp, "stage.new")
	if err := os.WriteFile(target, []byte("old-binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	col := collector.New(false, "0.2.0-test")
	store := config.NewStore(true)
	rb := apply.NewManager(true, readOnly)
	srv := New(col, store, rb, false, readOnly)
	srv.suRestartDelay = 10 * time.Millisecond
	srv.SetSelfUpdateOptions(target, stage, 1024, nil, nil)
	if authEnabled {
		srv.SetAuth(AuthConfig{Enabled: true, StaticPass: "secret123"})
	}
	return srv, target, stage
}

func multipartBinaryReq(t *testing.T, field string, data []byte) *http.Request {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile(field, "modemlab-linux-arm64")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write(data); err != nil {
		t.Fatal(err)
	}
	_ = mw.Close()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/system/self-update", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	return req
}

func TestSelfUpdateGuards(t *testing.T) {
	// GET -> 405
	srv, _, _ := makeSelfUpdateServer(t, false, false)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/system/self-update", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405, got %d", rec.Code)
	}

	// readonly -> 403
	roSrv, _, _ := makeSelfUpdateServer(t, true, false)
	rec = httptest.NewRecorder()
	roSrv.Handler().ServeHTTP(rec, multipartBinaryReq(t, "binary", fakeELF(0x00B7, []byte("ok"))))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 in readonly mode, got %d", rec.Code)
	}

	// unauthenticated -> 401
	authSrv, _, _ := makeSelfUpdateServer(t, false, true)
	rec = httptest.NewRecorder()
	authSrv.Handler().ServeHTTP(rec, multipartBinaryReq(t, "binary", fakeELF(0x00B7, []byte("ok"))))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without auth, got %d", rec.Code)
	}

	// busy -> 409
	srv.fwMu.Lock()
	srv.fwBusy = true
	srv.fwMu.Unlock()
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, multipartBinaryReq(t, "binary", fakeELF(0x00B7, []byte("ok"))))
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 when busy, got %d", rec.Code)
	}
}

func TestSelfUpdateValidationFailures(t *testing.T) {
	srv, target, stage := makeSelfUpdateServer(t, false, false)
	h := srv.Handler()

	// Empty -> 400
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, multipartBinaryReq(t, "binary", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for empty upload, got %d", rec.Code)
	}

	// Non-ELF -> 400
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, multipartBinaryReq(t, "binary", []byte("not-an-elf-binary")))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for non-ELF, got %d", rec.Code)
	}

	// Wrong arch (x86_64 0x003E) -> 400
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, multipartBinaryReq(t, "binary", fakeELF(0x003E, []byte("amd64"))))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for x86_64 ELF, got %d", rec.Code)
	}

	// Oversize (> 1024 B) -> 413
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, multipartBinaryReq(t, "binary", fakeELF(0x00B7, bytes.Repeat([]byte("a"), 1100))))
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 for oversize upload, got %d", rec.Code)
	}

	// Failed --version -> 400 and target untouched
	srv.SetSelfUpdateOptions("", "", 0, func(string, ...string) (string, error) {
		return "boom", fmt.Errorf("exit status 1")
	}, nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, multipartBinaryReq(t, "binary", fakeELF(0x00B7, []byte("bad-ver"))))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for failed --version, got %d", rec.Code)
	}

	// Unexpected --version output -> 400 and target untouched
	srv.SetSelfUpdateOptions("", "", 0, func(string, ...string) (string, error) {
		return "some other tool 1.0", nil
	}, nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, multipartBinaryReq(t, "binary", fakeELF(0x00B7, []byte("wrong-ver"))))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for unexpected --version output, got %d", rec.Code)
	}

	got, _ := os.ReadFile(target)
	if string(got) != "old-binary" {
		t.Fatalf("target binary must remain untouched on validation failure, got %q", string(got))
	}
	if _, err := os.Stat(stage); !os.IsNotExist(err) {
		t.Fatalf("expected stage file cleaned up, got err=%v", err)
	}
}

func TestSelfUpdateSuccessMultipartAndRaw(t *testing.T) {
	srv, target, stage := makeSelfUpdateServer(t, false, false)
	var restarted atomic.Int32
	srv.SetSelfUpdateOptions("", "", 0, func(name string, args ...string) (string, error) {
		if len(args) != 1 || args[0] != "--version" {
			return "", fmt.Errorf("unexpected args: %v", args)
		}
		return "Modemlab 0.2.0-dev\n", nil
	}, func() {
		restarted.Add(1)
	})
	h := srv.Handler()

	// 1. Multipart upload
	blob1 := fakeELF(0x00B7, []byte("payload-multipart"))
	sum1 := sha256.Sum256(blob1)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, multipartBinaryReq(t, "binary", blob1))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on multipart update, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp1 SelfUpdateResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp1); err != nil {
		t.Fatal(err)
	}
	if !resp1.OK || !resp1.Restarting || resp1.Version != "Modemlab 0.2.0-dev" || resp1.SHA256 != hex.EncodeToString(sum1[:]) {
		t.Fatalf("unexpected resp1: %+v", resp1)
	}
	got1, _ := os.ReadFile(target)
	if !bytes.Equal(got1, blob1) {
		t.Fatalf("target mismatch after multipart update")
	}
	if _, err := os.Stat(stage); !os.IsNotExist(err) {
		t.Fatalf("expected stage file removed after multipart update")
	}

	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) && restarted.Load() < 1 {
		time.Sleep(10 * time.Millisecond)
	}
	if restarted.Load() != 1 {
		t.Fatalf("expected restart callback once after multipart update, got %d", restarted.Load())
	}

	// Wait briefly for busy flag release after restart callback
	time.Sleep(25 * time.Millisecond)

	// 2. Raw body upload
	blob2 := fakeELF(0x00B7, []byte("payload-raw-body"))
	sum2 := sha256.Sum256(blob2)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/system/self-update", bytes.NewReader(blob2))
	req.Header.Set("Content-Type", "application/octet-stream")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on raw update, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp2 SelfUpdateResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp2); err != nil {
		t.Fatal(err)
	}
	if !resp2.OK || resp2.SHA256 != hex.EncodeToString(sum2[:]) {
		t.Fatalf("unexpected resp2: %+v", resp2)
	}
	got2, _ := os.ReadFile(target)
	if !bytes.Equal(got2, blob2) {
		t.Fatalf("target mismatch after raw update")
	}

	deadline = time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) && restarted.Load() < 2 {
		time.Sleep(10 * time.Millisecond)
	}
	if restarted.Load() != 2 {
		t.Fatalf("expected restart callback twice total, got %d", restarted.Load())
	}
}
