package server

import (
	"encoding/json"
	"modemlab/internal/model"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestRuntimeExtensions(t *testing.T) {
	for path, cfg := range map[string]string{
		"ports/phy":       `{"name":"lan1","autoneg":false,"speed_mbps":1000}`,
		"system/acl":      `{"enabled":true,"protect_web":true,"protect_ssh":true,"allowed_cidrs":["192.0.2.0/24"]}`,
		"system/hardware": `{"governor":"schedutil","led_night_mode":true}`,
	} {
		t.Run(path, func(t *testing.T) {
			s := newExtTestServer(false)
			h := s.Handler()
			call := func(method, body string, want int) string {
				t.Helper()
				r := httptest.NewRequest(method, "/api/v1/"+path, strings.NewReader(body))
				r.RemoteAddr = "192.0.2.9:1234"
				w := httptest.NewRecorder()
				h.ServeHTTP(w, r)
				if w.Code != want {
					t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
				}
				return w.Body.String()
			}
			read := func() string { return call("GET", "", 200) }
			original := read()
			for _, opt := range []string{"", `,"dry_run":null`, `,"dry_run":true`} {
				var v model.ApplyResponse
				if err := json.Unmarshal([]byte(call("POST", `{"config":`+cfg+opt+"}", 200)), &v); err != nil || v.Applied || !v.DryRun || s.rb.Status() != nil || read() != original {
					t.Fatal("preview modified state", v, err)
				}
			}
			body := `{"config":` + cfg + `,"dry_run":false}`
			release, err := s.rb.ReserveMaintenance()
			if err != nil {
				t.Fatal(err)
			}
			call("POST", body, 409)
			release()
			if path == "system/hardware" {
				return
			}
			apply := func() string {
				t.Helper()
				var v model.ApplyResponse
				err := json.Unmarshal([]byte(call("POST", body, 200)), &v)
				if err != nil || !v.Applied || v.Rollback == nil || !v.Rollback.Pending || read() == original {
					t.Fatal("missing pending state", v, err)
				}
				return v.Rollback.Token
			}
			token := apply()
			call("POST", body, 409)
			if s.rb.Confirm("wrong") == nil {
				t.Fatal("accepted wrong token")
			}
			if err := s.rb.Rollback(token); err != nil || read() != original {
				t.Fatal("manual rollback", err)
			}
			s.rb.SetWindow(150 * time.Millisecond)
			apply()
			deadline := time.Now().Add(3 * time.Second)
			for s.rb.Status() != nil && time.Now().Before(deadline) {
				time.Sleep(10 * time.Millisecond)
			}
			if s.rb.Status() != nil || read() != original {
				t.Fatal("timeout did not restore original state")
			}
		})
	}
}
