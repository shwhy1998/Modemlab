package server

import (
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"modemlab/internal/apply"
)

func confirmWhenReady(t *testing.T, rb *apply.Manager, token string) {
	t.Helper()
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); {
		st := rb.Status()
		if st == nil {
			t.Fatal("transaction disappeared before confirmation")
		}
		if st.Phase == "ready" {
			if err := rb.Confirm(token); err != nil {
				t.Fatal(err)
			}
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("reload never became ready")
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
	for _, phase := range []string{"applying", "ready"} {
		if phase == "ready" {
			if _, err := rb.FinishApply(st.Token); err != nil {
				t.Fatal(err)
			}
		}
		for _, path := range []string{"reboot", "reset", "self-update", "firmware/upgrade"} {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/system/"+path, strings.NewReader(`{"confirm":"RESET"}`)))
			if rec.Code != 409 {
				t.Fatalf("%s %s: %d", phase, path, rec.Code)
			}
		}
	}
	for _, body := range []string{"", "{}", "{"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/apply/confirm", strings.NewReader(body)))
		if rec.Code != 400 || rb.Status() == nil {
			t.Fatalf("invalid confirm: %d", rec.Code)
		}
	}
	if err := rb.Confirm(st.Token); err != nil {
		t.Fatal(err)
	}
}

func TestDeferredReloadFailure(t *testing.T) {
	srv, rb := newTestServer(true, false)
	restored := false
	st, err := rb.BeginApplying("导入完整配置", func() { restored = true })
	if err != nil {
		t.Fatal(err)
	}
	if st.Phase != "applying" || rb.Confirm(st.Token) == nil || rb.Rollback(st.Token) == nil {
		t.Fatal("unready change was finalized")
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
