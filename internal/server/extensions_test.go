package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"modemlab/internal/apply"
	"modemlab/internal/collector"
	"modemlab/internal/config"
	"modemlab/internal/model"
)

func newExtTestServer(readonly bool) *Server {
	col := collector.New(true, "test")
	store := config.NewStore(true)
	rb := apply.NewManager(true, false)
	srv := New(col, store, rb, true, readonly)
	srv.SetAuth(AuthConfig{Enabled: false})
	return srv
}

func TestExtensionsEndpoints(t *testing.T) {
	srv := newExtTestServer(false)
	h := srv.Handler()

	// 1. GET /api/v1/ports/phy
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/ports/phy", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/ports/phy status=%d body=%s", rec.Code, rec.Body.String())
	}
	var phyResp struct {
		Ports []model.PortPHYInfo `json:"ports"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &phyResp); err != nil || len(phyResp.Ports) != 4 {
		t.Fatalf("expected 4 PHY ports, got %d err=%v", len(phyResp.Ports), err)
	}

	// 2. POST /api/v1/ports/phy dry_run & apply
	body, _ := json.Marshal(map[string]any{
		"config":  model.PortPHYConfig{Name: "lan1", AutoNeg: true, SpeedMbps: 0, EEE: false, Pause: true},
		"dry_run": false,
	})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/ports/phy", bytes.NewReader(body)))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/ports/phy status=%d body=%s", rec.Code, rec.Body.String())
	}

	if srv.rb.Status() != nil {
		t.Fatal("PHY still pending")
	}
	// 3. POST /api/v1/system/ppu-selftest
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/system/ppu-selftest", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/system/ppu-selftest status=%d body=%s", rec.Code, rec.Body.String())
	}
	var st model.PPUSelftestResult
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil || !st.Passed || len(st.Items) == 0 {
		t.Fatalf("unexpected selftest result: %+v err=%v", st, err)
	}

	// 4. GET & POST /api/v1/system/hardware
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/system/hardware", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/system/hardware status=%d", rec.Code)
	}
	var hw model.HardwareStatus
	if err := json.Unmarshal(rec.Body.Bytes(), &hw); err != nil || len(hw.MTD) == 0 {
		t.Fatalf("unexpected hardware status: %+v err=%v", hw, err)
	}
	hwBody, _ := json.Marshal(map[string]any{
		"config":  model.HardwareConfig{Governor: "performance", LEDNightMode: true},
		"dry_run": false,
	})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/system/hardware", bytes.NewReader(hwBody)))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/system/hardware status=%d body=%s", rec.Code, rec.Body.String())
	}

}
