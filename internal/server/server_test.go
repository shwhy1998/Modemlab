package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"modemlab/internal/apply"
	"modemlab/internal/collector"
	"modemlab/internal/config"
	"modemlab/internal/model"
)

func newTestServer(mock, readOnly bool) (*Server, *apply.Manager) {
	col := collector.New(mock, "0.1.0-test")
	store := config.NewStore(mock)
	rb := apply.NewManager(mock, readOnly)
	return New(col, store, rb, mock, readOnly), rb
}

func newTestHandler() http.Handler {
	srv, _ := newTestServer(true, false)
	return srv.Handler()
}

func TestOverviewAndStatic(t *testing.T) {
	h := newTestHandler()

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Modemlab") {
		t.Fatalf("expected index.html 200, got %d", rec.Code)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/overview", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("overview status=%d", rec.Code)
	}
	var ov model.OverviewResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &ov); err != nil {
		t.Fatalf("decode overview: %v", err)
	}
	if !ov.PON.Online || !ov.PPU.PPUArmed {
		t.Fatalf("expected mock PON online and PPU armed")
	}
}

func TestRemovedManagementEndpoints(t *testing.T) {
	h := newTestHandler()
	for _, path := range []string{"apply/confirm", "apply/rollback", "system/acl"} {
		for _, method := range []string{http.MethodGet, http.MethodPost} {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(method, "/api/v1/"+path, nil))
			if rec.Code != http.StatusNotFound {
				t.Fatalf("%s %s still routed: %d", method, path, rec.Code)
			}
		}
	}
}

func TestConsecutiveWritesNeedNoConfirmation(t *testing.T) {
	srv, rb := newTestServer(true, false)
	h := srv.Handler()
	for _, tc := range []struct {
		path, config, expected string
	}{
		{"pon", `{"mode":"gpon"}`, `"mode":"gpon"`},
		{"bridge", `{"bridges":[{"name":"br-lan","pon_mode":"untagged","lan_ports":["lan1"],"lan_mode":"untagged"}],"offload":{"epon_untagged":true},"management":{"bridge_name":"br-lan","ip_addr":"192.168.3.1","netmask":"255.255.255.0"}}`, `"ip_addr":"192.168.3.1"`},
	} {
		path := "/api/v1/" + tc.path
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"dry_run":false,"config":`+tc.config+`}`)))
		var result model.ApplyResponse
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &result) != nil || !result.Applied || result.Rollback != nil || rb.Status() != nil {
			t.Fatalf("%s not completed on write: %d %s", path, rec.Code, rec.Body.String())
		}
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), tc.expected) {
			t.Fatalf("%s did not retain changes: %s", path, rec.Body.String())
		}
	}
}

func TestReadOnlyProtection(t *testing.T) {
	srv, rb := newTestServer(false, true)
	h := srv.Handler()

	// Overview reports readonly=true
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/overview", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("overview status=%d", rec.Code)
	}
	var ov model.OverviewResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &ov); err != nil {
		t.Fatalf("decode overview: %v", err)
	}
	if !ov.ReadOnly || ov.MockMode {
		t.Fatalf("expected readonly=true mock_mode=false, got readonly=%v mock=%v", ov.ReadOnly, ov.MockMode)
	}

	// Non-dry-run PON write stays preview-only.
	ponBody := `{"dry_run":false,"config":{"mode":"10gepon_asym","operator_id":"CTC","oam_operator":"ctc"}}`
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/pon", bytes.NewBufferString(ponBody)))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 preview in readonly mode, got %d: %s", rec.Code, rec.Body.String())
	}
	var ponRes model.ApplyResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &ponRes)
	if ponRes.Applied || !ponRes.DryRun || rb.Status() != nil {
		t.Fatalf("readonly PON must not start a write: res=%+v rb=%+v", ponRes, rb.Status())
	}

	// Non-dry-run bridge write stays preview-only.
	brBody := `{"dry_run":false,"config":{"bridges":[{"name":"br-lan","pon_mode":"untagged","lan_ports":["lan1"],"lan_mode":"untagged"}],"offload":{"epon_untagged":true},"management":{"bridge_name":"br-lan","ip_addr":"192.168.1.1","netmask":"255.255.255.0"}}}`
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/bridge", bytes.NewBufferString(brBody)))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 preview in readonly mode, got %d: %s", rec.Code, rec.Body.String())
	}
	var brRes model.ApplyResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &brRes)
	if brRes.Applied || !brRes.DryRun || rb.Status() != nil {
		t.Fatalf("readonly bridge must not start a write: res=%+v rb=%+v", brRes, rb.Status())
	}

	// Reboot does not execute in readonly mode
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/system/reboot", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"scheduled":false`) {
		t.Fatalf("expected scheduled:false in readonly reboot, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestBridgeDryRunValidation(t *testing.T) {
	h := newTestHandler()

	invalidBodies := []struct {
		name string
		body string
	}{
		{
			"invalid bridge name",
			`{"dry_run":true,"config":{"bridges":[{"name":"lan0","pon_mode":"untagged","lan_ports":["lan1"],"lan_mode":"untagged"}],"offload":{"epon_untagged":true},"management":{"bridge_name":"br-lan","ip_addr":"192.168.1.1","netmask":"255.255.255.0"}}}`,
		},
		{
			"missing vlan when pon_mode is vlan",
			`{"dry_run":true,"config":{"bridges":[{"name":"br-lan","pon_mode":"vlan","pon_vlan":0,"lan_ports":["lan1"],"lan_mode":"untagged"}],"offload":{"epon_untagged":true},"management":{"bridge_name":"br-lan","ip_addr":"192.168.1.1","netmask":"255.255.255.0"}}}`,
		},
		{
			"duplicate bridge names",
			`{"dry_run":true,"config":{"bridges":[{"name":"br-lan","pon_mode":"untagged","lan_ports":["lan1"],"lan_mode":"untagged"},{"name":"br-lan","pon_mode":"untagged","lan_ports":["lan1"],"lan_mode":"untagged"}],"offload":{"epon_untagged":true},"management":{"bridge_name":"br-lan","ip_addr":"192.168.1.1","netmask":"255.255.255.0"}}}`,
		},
		{
			"deleted management bridge",
			`{"dry_run":true,"config":{"bridges":[{"name":"br-iptv","pon_mode":"vlan","pon_vlan":85,"lan_ports":["lan1"],"lan_mode":"vlan","lan_vlan":85}],"offload":{"epon_untagged":true},"management":{"bridge_name":"br-lan","ip_addr":"192.168.1.1","netmask":"255.255.255.0"}}}`,
		},
	}

	for _, tc := range invalidBodies {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/bridge", bytes.NewBufferString(tc.body)))
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("expected 400 for %s, got %d: %s", tc.name, rec.Code, rec.Body.String())
			}
		})
	}

	// Valid dry-run
	goodBody := `{"dry_run":true,"config":{"bridges":[{"name":"br-lan","pon_mode":"untagged","lan_ports":["lan1"],"lan_mode":"untagged"},{"name":"br-iptv","pon_mode":"vlan","pon_vlan":85,"mcast_vlan":51,"lan_ports":["lan1"],"lan_mode":"vlan","lan_vlan":85}],"offload":{"epon_untagged":true},"management":{"bridge_name":"br-lan","ip_addr":"192.168.1.1","netmask":"255.255.255.0"}}}`
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/bridge", bytes.NewBufferString(goodBody)))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for valid dry-run, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestImportNTPPresence(t *testing.T) {
	for _, format := range []string{"direct", "envelope"} {
		for _, tc := range []struct {
			name, ntp   string
			wantEnabled bool
		}{
			{"disabled", `,"ntp":{"enabled":false,"servers":[]}`, false},
			{"missing", "", true},
			{"null", `,"ntp":null`, true},
		} {
			t.Run(format+"/"+tc.name, func(t *testing.T) {
				srv, _ := newTestServer(true, false)
				srv.store.SaveMockNTP(model.NTPConfig{Enabled: true, Servers: []string{"time.example.org"}})
				body := `{"pon":{"mode":"gpon"},"bridge":{"bridges":[{"name":"br-lan","pon_mode":"untagged","lan_ports":["lan1"],"lan_mode":"untagged"}],"management":{"bridge_name":"br-lan","ip_addr":"192.168.1.1","netmask":"255.255.255.0"}}` + tc.ntp + `}`
				path := "/api/v1/system/import"
				if format == "envelope" {
					body = `{"dry_run":false,"bundle":` + body + `}`
				} else {
					path += "?dry_run=false"
				}
				rec := httptest.NewRecorder()
				srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, strings.NewReader(body)))
				var result model.ApplyResponse
				if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &result) != nil || !result.Applied {
					t.Fatalf("import failed: %d %s", rec.Code, rec.Body.String())
				}
				if got := srv.store.GetNTP().Enabled; got != tc.wantEnabled {
					t.Fatalf("NTP enabled=%v, want %v", got, tc.wantEnabled)
				}
			})
		}
	}
}

func TestPONAndNTPEndpoints(t *testing.T) {
	h := newTestHandler()

	// Reject unsupported xgspon
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/pon", bytes.NewBufferString(`{"dry_run":true,"config":{"mode":"xgspon"}}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for xgspon, got %d", rec.Code)
	}

	// Valid GPON with ploam_password returns masked pon.main.registration_id step and zte-pond restart
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/pon", bytes.NewBufferString(`{"dry_run":true,"config":{"mode":"gpon","ploam_password":"mysecret","pon_mac":"00:11:22:33:44:55"}}`)))
	body := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(body, "pon.main.registration_id='***'") || !strings.Contains(body, "/etc/init.d/zte-pond restart") || strings.Contains(body, "mysecret") {
		t.Fatalf("unexpected GPON preview response (%d): %s", rec.Code, body)
	}

	// GET /api/v1/system/ntp
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/system/ntp", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "192.168.1.2") {
		t.Fatalf("unexpected GET /api/v1/system/ntp (%d): %s", rec.Code, rec.Body.String())
	}

	// POST /api/v1/system/ntp invalid server
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/system/ntp", bytes.NewBufferString(`{"enabled":true,"servers":["bad'host"]}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid NTP server, got %d", rec.Code)
	}

	// POST /api/v1/system/ntp disabled
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/system/ntp", bytes.NewBufferString(`{"enabled":false,"servers":[]}`)))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "enabled='0'") {
		t.Fatalf("unexpected disabled NTP response (%d): %s", rec.Code, rec.Body.String())
	}

	// GET /api/v1/system/export includes ntp
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/system/export", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ntp"`) {
		t.Fatalf("expected export bundle to include ntp (%d): %s", rec.Code, rec.Body.String())
	}
}
