package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

func TestDiagEndpointsAndAssets(t *testing.T) {
	srv, _ := newTestServer(true, false)
	h := srv.Handler()

	// Main diagnostic bundle
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/system/diag", nil))
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("diag status=%d cache=%q body=%s", rec.Code, rec.Header().Get("Cache-Control"), rec.Body.String())
	}
	var diag struct {
		PONRaw  string         `json:"pon_raw"`
		ONU     map[string]any `json:"onu"`
		IPTV    map[string]any `json:"iptv"`
		History []any          `json:"history"`
		At      int64          `json:"at"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &diag); err != nil {
		t.Fatalf("decode diag: %v", err)
	}
	if diag.At <= 0 || diag.ONU == nil || diag.IPTV == nil || diag.History == nil || diag.PONRaw == "" {
		t.Fatalf("incomplete diag payload: %+v", diag)
	}

	// Frames snapshot endpoint
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/system/diag/frames", nil))
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("frames status=%d cache=%q", rec.Code, rec.Header().Get("Cache-Control"))
	}
	var frames struct {
		Frames []any `json:"frames"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &frames); err != nil || len(frames.Frames) == 0 {
		t.Fatalf("unexpected frames response: err=%v body=%s", err, rec.Body.String())
	}

	// IPTV refresh endpoint includes device timestamp
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/system/diag/iptv", nil))
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("iptv status=%d cache=%q", rec.Code, rec.Header().Get("Cache-Control"))
	}
	var iptv struct {
		At      int64 `json:"at"`
		Bridges []any `json:"bridges"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &iptv); err != nil || iptv.At <= 0 || len(iptv.Bridges) == 0 {
		t.Fatalf("unexpected iptv response: err=%v body=%s", err, rec.Body.String())
	}

	// Method guard
	for _, path := range []string{"/api/v1/system/diag", "/api/v1/system/diag/frames", "/api/v1/system/diag/iptv"} {
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, nil))
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("expected 405 for POST %s, got %d", path, rec.Code)
		}
	}

	// Resolve hashed asset URLs from the embedded Vite entry point.
	getAsset := func(path string) string {
		t.Helper()
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK || rec.Body.Len() == 0 || rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("expected 200 non-empty %s with no-store, got status=%d len=%d cache=%q", path, rec.Code, rec.Body.Len(), rec.Header().Get("Cache-Control"))
		}
		return rec.Body.String()
	}
	index := getAsset("/")
	required := map[string]bool{".js": false, ".css": false, "/mark.svg": false}
	for _, match := range regexp.MustCompile(`(?:href|src)="(/[^"]+)"`).FindAllStringSubmatch(index, -1) {
		path := match[1]
		getAsset(path)
		for suffix := range required {
			if strings.HasSuffix(path, suffix) {
				required[suffix] = true
			}
		}
	}
	for suffix, found := range required {
		if !found {
			t.Errorf("missing embedded asset reference ending in %q", suffix)
		}
	}
}

func TestDiagAuthAndConcurrency(t *testing.T) {
	srv, _ := newTestServer(true, false)
	srv.SetAuth(AuthConfig{Enabled: true, StaticPass: "secret"})
	h := srv.Handler()

	// Unauthenticated requests rejected
	for _, path := range []string{"/api/v1/system/diag", "/api/v1/system/diag/frames", "/api/v1/system/diag/iptv"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 for unauthenticated %s, got %d", path, rec.Code)
		}
	}

	// Concurrency lock returns 429
	srv.SetAuth(AuthConfig{Enabled: false})
	srv.diagMu.Lock()
	defer srv.diagMu.Unlock()
	for _, path := range []string{"/api/v1/system/diag", "/api/v1/system/diag/frames", "/api/v1/system/diag/iptv"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusTooManyRequests {
			t.Fatalf("expected 429 when busy for %s, got %d", path, rec.Code)
		}
	}
}
