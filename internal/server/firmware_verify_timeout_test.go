package server

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"modemlab/internal/apply"
	"modemlab/internal/collector"
	"modemlab/internal/config"
)

func TestFirmwareVerifyTimeoutReleasesBusyLock(t *testing.T) {
	col := collector.New(false, "test")
	st := config.NewStore(false)
	rb := apply.NewManager(false, false)
	srv := New(col, st, rb, false, false)

	fwPath := filepath.Join(t.TempDir(), "fw.bin")
	releaseHang := make(chan struct{})
	defer close(releaseHang)

	var calls atomic.Int32
	srv.SetFirmwareOptions(fwPath, 1<<20, func(name string, args ...string) (string, error) {
		if calls.Add(1) == 1 {
			<-releaseHang
			return "", nil
		}
		return "sysupgrade -T ok", nil
	})
	srv.fwVerifyTimeout = 50 * time.Millisecond

	req1 := httptest.NewRequest(http.MethodPost, "/api/v1/system/firmware/verify", bytes.NewReader([]byte("fake-image")))
	rec1 := httptest.NewRecorder()
	srv.handleFirmwareVerify(rec1, req1)

	if rec1.Code != http.StatusGatewayTimeout {
		t.Fatalf("expected 504 on verify timeout, got %d body=%s", rec1.Code, rec1.Body.String())
	}

	srv.fwMu.Lock()
	busy := srv.fwBusy
	srv.fwMu.Unlock()
	if busy {
		t.Fatal("fwBusy remained true after verify timeout")
	}

	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/system/firmware/verify", bytes.NewReader([]byte("fake-image")))
	rec2 := httptest.NewRecorder()
	srv.handleFirmwareVerify(rec2, req2)

	if rec2.Code != http.StatusOK {
		t.Fatalf("expected 200 after lock release, got %d body=%s", rec2.Code, rec2.Body.String())
	}
	if calls.Load() != 2 {
		t.Fatalf("expected 2 runner calls, got %d", calls.Load())
	}
}
