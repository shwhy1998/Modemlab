package server

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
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

func TestNewLeavesFWRunnerNil(t *testing.T) {
	col := collector.New(false, "test")
	st := config.NewStore(false)
	rb := apply.NewManager(false, false)
	srv := New(col, st, rb, false, false)

	if srv.fwRunner != nil {
		t.Fatal("expected New() to leave fwRunner nil so handleFirmwareVerify uses defaultFWVerifyRunner")
	}
}

func TestFirmwareVerifyDefaultRunnerKillsSubprocessOnTimeout(t *testing.T) {
	tmp := t.TempDir()
	pidFile := filepath.Join(tmp, "child.pid")
	doneFile := filepath.Join(tmp, "child.done")

	t.Setenv("GO_WANT_FW_VERIFY_HELPER", "1")
	t.Setenv("FW_VERIFY_PID_FILE", pidFile)
	t.Setenv("FW_VERIFY_DONE_FILE", doneFile)

	// Verify normal execution path first (also warms OS binary cache).
	ctxOK, cancelOK := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelOK()
	t.Setenv("FW_VERIFY_MODE", "ok")
	out, err := runFWVerify(ctxOK, nil, os.Args[0], "-test.run=^TestFWVerifyHelperProcess$")
	if err != nil {
		t.Fatalf("expected helper verify to succeed, got err=%v out=%q", err, out)
	}
	if !strings.Contains(out, "fw-verify-helper-ok") {
		t.Fatalf("unexpected helper output: %q", out)
	}

	// Start a hanging helper subprocess and cancel once it signals readiness via pidFile,
	// avoiding flaky fixed startup timeouts on Windows/loaded CI runners.
	ctx1, cancel1 := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel1()
	t.Setenv("FW_VERIFY_MODE", "hang")

	errCh := make(chan error, 1)
	go func() {
		_, runErr := runFWVerify(ctx1, nil, os.Args[0], "-test.run=^TestFWVerifyHelperProcess$")
		errCh <- runErr
	}()

	readyDeadline := time.Now().Add(5 * time.Second)
	var pidRaw []byte
	for time.Now().Before(readyDeadline) {
		if b, readErr := os.ReadFile(pidFile); readErr == nil && len(strings.TrimSpace(string(b))) > 0 {
			pidRaw = b
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(pidRaw) == 0 {
		cancel1()
		t.Fatalf("helper subprocess did not create pid file within 5s")
	}
	if _, convErr := strconv.Atoi(strings.TrimSpace(string(pidRaw))); convErr != nil {
		cancel1()
		t.Fatalf("invalid helper pid %q: %v", string(pidRaw), convErr)
	}

	start := time.Now()
	cancel1()
	err = <-errCh
	elapsed := time.Since(start)

	if !errors.Is(ctx1.Err(), context.Canceled) {
		t.Fatalf("expected context.Canceled, got ctx.Err()=%v err=%v", ctx1.Err(), err)
	}
	if err == nil {
		t.Fatal("expected non-nil error when subprocess is terminated on context cancellation")
	}
	if elapsed > 5*time.Second {
		t.Fatalf("verify cancel did not abort promptly: %v", elapsed)
	}
	if _, statErr := os.Stat(doneFile); !os.IsNotExist(statErr) {
		t.Fatalf("helper subprocess ran to completion instead of being killed")
	}
}

func TestFWVerifyHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_FW_VERIFY_HELPER") != "1" {
		return
	}
	switch os.Getenv("FW_VERIFY_MODE") {
	case "hang":
		if pidFile := os.Getenv("FW_VERIFY_PID_FILE"); pidFile != "" {
			_ = os.WriteFile(pidFile, []byte(strconv.Itoa(os.Getpid())), 0o600)
		}
		time.Sleep(30 * time.Second)
		if doneFile := os.Getenv("FW_VERIFY_DONE_FILE"); doneFile != "" {
			_ = os.WriteFile(doneFile, []byte("done"), 0o600)
		}
	case "ok":
		fmt.Println("fw-verify-helper-ok")
	}
	os.Exit(0)
}
