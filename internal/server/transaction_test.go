package server

import (
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"modemlab/internal/apply"
)

func waitForReload(t *testing.T, rb *apply.Manager) {
	t.Helper()
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); {
		st := rb.Status()
		if st == nil {
			return
		}
		if st.Phase != "applying" {
			t.Fatalf("unexpected reload phase: %s", st.Phase)
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("reload did not finish automatically")
}

func TestMaintenanceBlockedDuringApply(t *testing.T) {
	srv, _ := newTestServer(false, false)
	rb := apply.NewManager(true, false)
	srv.rb = rb
	srv.SetSystemRunner(func(string, ...string) (string, error) { return "", errors.New("unexpected maintenance") })
	st, err := rb.BeginApplying("桥接", nil)
	if err != nil {
		t.Fatal(err)
	}
	h := srv.Handler()
	for _, path := range []string{"reboot", "reset", "self-update", "firmware/upgrade"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/system/"+path, strings.NewReader(`{"confirm":"RESET"}`)))
		if rec.Code != 409 {
			t.Fatalf("%s: %d", path, rec.Code)
		}
	}
	if err := rb.FinishApply(st.Token); err != nil {
		t.Fatal(err)
	}
	release, err := rb.ReserveMaintenance()
	if err != nil {
		t.Fatalf("successful apply left maintenance blocked: %v", err)
	}
	release()
}

func TestRetryRestoreOnlyAfterFailedRecovery(t *testing.T) {
	srv, rb := newTestServer(true, false)
	attempts := 0
	st, err := rb.BeginRuntime("PHY", func() error {
		attempts++
		if attempts == 1 {
			return errors.New("restore failed")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	h := srv.Handler()
	retry := func(body string) int {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/apply/retry", strings.NewReader(body)))
		return rec.Code
	}
	body := `{"token":"` + st.Token + `"}`
	if retry(body) < 400 || attempts != 0 {
		t.Fatal("recovery started before apply failed")
	}
	if err := rb.AbortApply(st.Token); err == nil || attempts != 1 {
		t.Fatal("expected first restore to fail")
	}
	for _, bad := range []string{"", "{}", "{", `{"token":"wrong"}`} {
		if retry(bad) < 400 || attempts != 1 {
			t.Fatalf("invalid retry accepted: %q", bad)
		}
	}
	if code := retry(body); code != 200 || attempts != 2 || rb.Status() != nil {
		t.Fatalf("retry failed: code=%d attempts=%d", code, attempts)
	}
	if retry(body) < 400 || attempts != 2 {
		t.Fatal("completed recovery can be replayed")
	}
}

func TestDeferredReloadFailure(t *testing.T) {
	srv, rb := newTestServer(true, false)
	restored := false
	st, err := rb.BeginApplying("导入完整配置", func() { restored = true })
	if err != nil {
		t.Fatal(err)
	}
	if st.Phase != "applying" {
		t.Fatalf("unexpected phase: %s", st.Phase)
	}
	srv.finishReload(st.Token, func() error { return errors.New("reload failed") })
	if !restored || rb.Status() != nil {
		t.Fatal("failed reload did not roll back")
	}
}

func TestScheduledMaintenanceBlocksApply(t *testing.T) {
	srv, _ := newTestServer(false, false)
	rb := apply.NewManager(true, false)
	srv.rb = rb
	srv.SetSystemRunner(func(string, ...string) (string, error) { return "", errors.New("simulated reboot failure") })
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/system/reboot", nil))
	if rec.Code != 200 {
		t.Fatal(rec.Code)
	}
	if _, err := rb.BeginApplying("SSH", nil); err == nil {
		t.Fatal("write allowed during reboot delay")
	}
}
