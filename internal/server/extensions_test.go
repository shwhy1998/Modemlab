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

	confirmExtension(t, srv, rec)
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

	// 4. GET & POST /api/v1/system/acl
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/system/acl", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/system/acl status=%d", rec.Code)
	}
	aclBody, _ := json.Marshal(map[string]any{
		"config":  model.AccessACLConfig{Enabled: true, AllowedCIDRs: []string{"192.168.1.0/24"}, ProtectWeb: true, ProtectSSH: true},
		"dry_run": false,
	})
	aclReq := httptest.NewRequest(http.MethodPost, "/api/v1/system/acl", bytes.NewReader(aclBody))
	aclReq.RemoteAddr = "192.168.1.10:54321"
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, aclReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/system/acl status=%d body=%s", rec.Code, rec.Body.String())
	}

	confirmExtension(t, srv, rec)
	// 5. GET & POST /api/v1/system/hardware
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

	// 6. ACL anti-lockout guard: non-matching LAN client IP must be rejected with 400
	lockoutBody, _ := json.Marshal(map[string]any{
		"config":  model.AccessACLConfig{Enabled: true, AllowedCIDRs: []string{"192.168.2.0/24"}, ProtectWeb: true, ProtectSSH: true},
		"dry_run": false,
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/system/acl", bytes.NewReader(lockoutBody))
	req.RemoteAddr = "192.168.1.99:54321"
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 anti-lockout rejection for non-matching client IP, got %d body=%s", rec.Code, rec.Body.String())
	}

	// 7. ACL IPv6 CIDR must be rejected (nft ruleset uses IPv4-only ip saddr)
	ipv6Body, _ := json.Marshal(map[string]any{
		"config":  model.AccessACLConfig{Enabled: true, AllowedCIDRs: []string{"fe80::/10"}, ProtectWeb: true, ProtectSSH: false},
		"dry_run": true,
	})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/system/acl", bytes.NewReader(ipv6Body)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for IPv6 CIDR in ACL, got %d body=%s", rec.Code, rec.Body.String())
	}

	// 8. Malicious Host header port must not be injected into nftables rules
	injReq := httptest.NewRequest(http.MethodPost, "/api/v1/system/acl", bytes.NewReader(aclBody))
	injReq.RemoteAddr = "192.168.1.10:54321"
	injReq.Host = "192.168.1.1:8080 } accept; #"
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, injReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected malicious Host port to be safely ignored, got %d body=%s", rec.Code, rec.Body.String())
	}
}

func confirmExtension(t *testing.T, srv *Server, rec *httptest.ResponseRecorder) {
	t.Helper()
	var res model.ApplyResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil || res.Rollback == nil || res.Rollback.Phase != "ready" || res.Rollback.RemainingSec != 60 {
		t.Fatalf("missing 60s confirmation: %s", rec.Body.String())
	}
	if err := srv.rb.Confirm(res.Rollback.Token); err != nil {
		t.Fatal(err)
	}
}
