package server

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"modemlab/internal/apply"
	"modemlab/internal/collector"
	"modemlab/internal/config"
	"modemlab/internal/model"
)

func TestTransactionalWriteAndMidFailureRollback(t *testing.T) {
	tmp := t.TempDir()
	snapBase := filepath.Join(tmp, "snaps")
	etcDir := filepath.Join(tmp, "etc", "config")
	initDir := filepath.Join(tmp, "etc", "init.d")
	sysfsDir := filepath.Join(tmp, "sysfs")
	for _, d := range []string{etcDir, initDir, sysfsDir} {
		_ = os.MkdirAll(d, 0o755)
	}
	_ = os.WriteFile(filepath.Join(etcDir, "pon"), []byte("orig-pon"), 0o644)
	_ = os.WriteFile(filepath.Join(etcDir, "network"), []byte("orig-net"), 0o644)
	_ = os.WriteFile(filepath.Join(etcDir, "system"), []byte("orig-sys"), 0o644)

	col := collector.New(false, "0.1.0-test")
	store := config.NewStore(false)
	store.SetPaths(filepath.Join(initDir, "iptv-mcast-iso"), sysfsDir)

	rb := apply.NewManager(false, false)
	rb.SetPaths(snapBase, etcDir, filepath.Join(initDir, "iptv-mcast-iso"), sysfsDir)
	var rbCmds []string
	rb.SetRunner(func(name string, args ...string) (string, error) {
		rbCmds = append(rbCmds, name+" "+strings.Join(args, " "))
		return "", nil
	})

	// 1. Mid-write failure on PON triggers automatic rollback & returns 500
	store.SetRunner(func(name string, args ...string) (string, error) {
		if name == "uci" && len(args) > 0 && args[0] == "commit" {
			// Simulate partial file mutation before failure
			_ = os.WriteFile(filepath.Join(etcDir, "pon"), []byte("half-written-pon"), 0o644)
			return "commit failed", fmt.Errorf("exit 1")
		}
		return "", nil
	})

	srv := New(col, store, rb, false, false)
	h := srv.Handler()

	ponBody := `{"dry_run":false,"config":{"mode":"10gepon_asym","operator_id":"CTC","oam_operator":"ctc"}}`
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/pon", bytes.NewBufferString(ponBody)))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500 on mid-write failure, got %d: %s", rec.Code, rec.Body.String())
	}
	if rb.Status() != nil {
		t.Fatalf("expected rollback state cleared after auto-rollback")
	}
	gotPon, _ := os.ReadFile(filepath.Join(etcDir, "pon"))
	if string(gotPon) != "orig-pon" {
		t.Fatalf("expected /etc/config/pon restored on auto-rollback, got %q", string(gotPon))
	}

	// 2. Successful NTP write starts 60s rollback timer, then Confirm succeeds
	store.SetRunner(func(name string, args ...string) (string, error) {
		return "", nil
	})
	ntpBody := `{"dry_run":false,"enabled":true,"servers":["192.168.1.2"]}`
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/system/ntp", bytes.NewBufferString(ntpBody)))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on NTP apply, got %d: %s", rec.Code, rec.Body.String())
	}
	var res model.ApplyResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &res)
	if !res.Applied || res.DryRun || res.Rollback == nil || !res.Rollback.Pending {
		t.Fatalf("expected applied=true with pending rollback, got %+v", res)
	}
	// Confirm
	confirmBody := fmt.Sprintf(`{"token":%q}`, res.Rollback.Token)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/apply/confirm", bytes.NewBufferString(confirmBody)))
	if rec.Code != http.StatusOK || rb.Status() != nil {
		t.Fatalf("expected confirm 200 and nil rollback status, got %d", rec.Code)
	}
}

func makeMultipartFirmware(t *testing.T, filename string, payload []byte) (*bytes.Buffer, string) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile("firmware", filename)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fw.Write(payload)
	_ = mw.Close()
	return &buf, mw.FormDataContentType()
}

func TestFirmwareVerifyAndUpgrade(t *testing.T) {
	tmp := t.TempDir()
	fwPath := filepath.Join(tmp, "fw.bin")
	payload := []byte("fake-f7005tv3-sysupgrade-image-bytes")
	sum := sha256.Sum256(payload)
	wantSHA := hex.EncodeToString(sum[:])

	// 1. Readonly mode: verify runs sysupgrade -T, cleans temp file, upgrade returns 403
	roSrv, _ := newTestServer(false, true)
	roSrv.SetFirmwareOptions(fwPath, 1024, func(name string, args ...string) (string, error) {
		return "Image metadata valid", nil
	})
	roH := roSrv.Handler()

	buf, ct := makeMultipartFirmware(t, "zwrt-f7005tv3.bin", payload)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/system/firmware/verify", buf)
	req.Header.Set("Content-Type", ct)
	rec := httptest.NewRecorder()
	roH.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 verify in readonly mode, got %d: %s", rec.Code, rec.Body.String())
	}
	var vres FirmwareVerifyResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &vres)
	if !vres.Valid || !vres.ReadOnly || vres.CanUpgrade || vres.SHA256 != wantSHA {
		t.Fatalf("unexpected readonly verify response: %+v", vres)
	}
	if _, err := os.Stat(fwPath); !os.IsNotExist(err) {
		t.Fatalf("expected temp firmware removed in readonly mode")
	}

	// Readonly upgrade must return 403
	rec = httptest.NewRecorder()
	roH.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/system/firmware/upgrade", bytes.NewBufferString(fmt.Sprintf(`{"sha256":%q,"keep_config":true}`, wantSHA))))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for upgrade in readonly mode, got %d", rec.Code)
	}

	// 2. Oversized firmware (> maxBytes) returns 413
	rwSrv, _ := newTestServer(false, false)
	rwSrv.SetFirmwareOptions(fwPath, 16, func(name string, args ...string) (string, error) {
		return "ok", nil
	})
	rwH := rwSrv.Handler()
	bufBig, ctBig := makeMultipartFirmware(t, "too-big.bin", payload)
	reqBig := httptest.NewRequest(http.MethodPost, "/api/v1/system/firmware/verify", bufBig)
	reqBig.Header.Set("Content-Type", ctBig)
	rec = httptest.NewRecorder()
	rwH.ServeHTTP(rec, reqBig)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 for oversized firmware, got %d: %s", rec.Code, rec.Body.String())
	}

	// 3. Invalid image (sysupgrade -T error) returns valid=false and deletes temp file
	rwSrv.SetFirmwareOptions(fwPath, 1024, func(name string, args ...string) (string, error) {
		return "Invalid image type", fmt.Errorf("exit status 1")
	})
	bufBad, ctBad := makeMultipartFirmware(t, "bad.bin", payload)
	reqBad := httptest.NewRequest(http.MethodPost, "/api/v1/system/firmware/verify", bufBad)
	reqBad.Header.Set("Content-Type", ctBad)
	rec = httptest.NewRecorder()
	rwH.ServeHTTP(rec, reqBad)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 with valid=false, got %d", rec.Code)
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &vres)
	if vres.Valid || vres.CanUpgrade {
		t.Fatalf("expected invalid firmware response, got %+v", vres)
	}

	// 4. Valid verify in writable mode allows upgrade with matching SHA256
	rwSrv.SetFirmwareOptions(fwPath, 1024, func(name string, args ...string) (string, error) {
		return "ok", nil
	})
	bufOK, ctOK := makeMultipartFirmware(t, "good.bin", payload)
	reqOK := httptest.NewRequest(http.MethodPost, "/api/v1/system/firmware/verify", bufOK)
	reqOK.Header.Set("Content-Type", ctOK)
	rec = httptest.NewRecorder()
	rwH.ServeHTTP(rec, reqOK)
	_ = json.Unmarshal(rec.Body.Bytes(), &vres)
	if !vres.Valid || !vres.CanUpgrade || vres.SHA256 != wantSHA {
		t.Fatalf("expected valid writable verify response, got %+v", vres)
	}

	// Wrong SHA256 rejected with 400
	rec = httptest.NewRecorder()
	rwH.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/system/firmware/upgrade", bytes.NewBufferString(`{"sha256":"deadbeef","keep_config":true}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for mismatched SHA256, got %d", rec.Code)
	}

	// Matching SHA256 accepted
	rec = httptest.NewRecorder()
	rwH.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/system/firmware/upgrade", bytes.NewBufferString(fmt.Sprintf(`{"sha256":%q,"keep_config":true}`, wantSHA))))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"started":true`) {
		t.Fatalf("expected 200 started:true, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestAuthMiddlewareAndShadowCrypt(t *testing.T) {
	// Verify MD5-crypt ($1$), SHA-256-crypt ($5$), and SHA-512-crypt ($6$) round-trips
	md5Hash := md5Crypt("modemlab123", "ab12cd34")
	if !verifyCryptHash("modemlab123", md5Hash) || verifyCryptHash("wrongpass", md5Hash) {
		t.Fatalf("MD5-crypt verification failed for hash %q", md5Hash)
	}
	sha256Hash := sha256Crypt("modemlab123", "zwrt2512salt", 5000, false)
	if !verifyCryptHash("modemlab123", sha256Hash) || verifyCryptHash("wrongpass", sha256Hash) {
		t.Fatalf("SHA-256-crypt verification failed for hash %q", sha256Hash)
	}
	shaHash := sha512Crypt("modemlab123", "saltsalt", 5000, false)
	if !verifyCryptHash("modemlab123", shaHash) || verifyCryptHash("wrongpass", shaHash) {
		t.Fatalf("SHA-512-crypt verification failed for hash %q", shaHash)
	}
	// Standard Ulrich Drepper SHA-256-crypt ($5$) test vectors (default & explicit rounds)
	const (
		stdSHA256Vec1 = "$5$saltstring$5B8vYYiY.CVt1RlTTf8KbXBH3hsxY/GNooZaBBGWEc5"
		stdSHA256Vec2 = "$5$rounds=10000$saltstringsaltst$3xv.VbSHBb41AL9AvLeujZkZRBAwqFMz2.opqey6IcA"
		stdSHA256Vec3 = "$5$rounds=5000$toolongsaltstrin$Un/5jzAHMgOGZ5.mWJpuVolil07guHPvOW8mGRcvxa5"
	)
	if !verifyCryptHash("Hello world!", stdSHA256Vec1) || verifyCryptHash("Hello world?", stdSHA256Vec1) {
		t.Fatalf("standard SHA-256-crypt vector 1 mismatch")
	}
	if !verifyCryptHash("Hello world!", stdSHA256Vec2) {
		t.Fatalf("standard SHA-256-crypt vector 2 (rounds=10000) mismatch")
	}
	if !verifyCryptHash("This is just a test", stdSHA256Vec3) {
		t.Fatalf("standard SHA-256-crypt vector 3 (rounds=5000) mismatch")
	}
	// Standard Ulrich Drepper SHA-512-crypt ($6$) test vector (5000 rounds)
	const stdVec = "$6$saltstring$svn8UoSVapNtMuq1ukKS4tPQd8iKwSMHWjl/O817G3uBnIFNjnQJuesI68u4OTLiBFdcbYEdFCoEOfaS35inz1"
	if !verifyCryptHash("Hello world!", stdVec) {
		t.Fatalf("standard SHA-512-crypt vector mismatch")
	}

	// Write a temp /etc/shadow using SHA-256-crypt ($5$, matching ZWRT 25.12)
	tmp := t.TempDir()
	shadowPath := filepath.Join(tmp, "shadow")
	_ = os.WriteFile(shadowPath, []byte("root:"+sha256Hash+":19000:0:99999:7:::\ndaemon:*:0:0:99999:7:::\n"), 0o600)

	srv, _ := newTestServer(true, true)
	srv.SetAuth(AuthConfig{
		Enabled:    true,
		ShadowPath: shadowPath,
	})
	h := srv.Handler()

	// Unauthenticated API requests (including /export) must return 401
	for _, ep := range []string{"/api/v1/overview", "/api/v1/pon", "/api/v1/system/export"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, ep, nil))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 for unauthenticated %s, got %d", ep, rec.Code)
		}
	}

	// Auth status is reachable without login
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/auth/status", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"authenticated":false`) {
		t.Fatalf("unexpected auth status (%d): %s", rec.Code, rec.Body.String())
	}

	// Wrong password returns 401
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", bytes.NewBufferString(`{"username":"root","password":"wrong"}`)))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for wrong password, got %d", rec.Code)
	}

	// Correct password returns 200 and HttpOnly SameSite=Strict session cookie
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", bytes.NewBufferString(`{"username":"root","password":"modemlab123"}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on valid login, got %d: %s", rec.Code, rec.Body.String())
	}
	cookies := rec.Result().Cookies()
	if len(cookies) == 0 || cookies[0].Name != sessionCookieName || !cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteStrictMode {
		t.Fatalf("expected HttpOnly SameSite=Strict session cookie, got %+v", cookies)
	}
	sessCookie := cookies[0]

	// Authenticated requests succeed
	reqOv := httptest.NewRequest(http.MethodGet, "/api/v1/overview", nil)
	reqOv.AddCookie(sessCookie)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, reqOv)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for authenticated overview, got %d", rec.Code)
	}

	reqExp := httptest.NewRequest(http.MethodGet, "/api/v1/system/export", nil)
	reqExp.AddCookie(sessCookie)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, reqExp)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for authenticated export, got %d", rec.Code)
	}

	// Logout invalidates session
	reqOut := httptest.NewRequest(http.MethodPost, "/api/v1/auth/logout", nil)
	reqOut.AddCookie(sessCookie)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, reqOut)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on logout, got %d", rec.Code)
	}

	reqAfter := httptest.NewRequest(http.MethodGet, "/api/v1/overview", nil)
	reqAfter.AddCookie(sessCookie)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, reqAfter)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 after logout, got %d", rec.Code)
	}
}

func TestAuthEmptyPasswordAndChangePassword(t *testing.T) {
	tmp := t.TempDir()
	shadowPath := filepath.Join(tmp, "shadow")
	if err := os.WriteFile(shadowPath, []byte("root::19000:0:99999:7:::\ndaemon:*:0:0:99999:7:::\n"), 0o600); err != nil {
		t.Fatalf("write temp shadow: %v", err)
	}

	// 1. Readonly server blocks password change with 403
	roSrv, _ := newTestServer(false, true)
	roCalled := false
	roSrv.SetAuth(AuthConfig{
		Enabled:    true,
		ShadowPath: shadowPath,
		PasswordRunner: func(newPassword string) error {
			roCalled = true
			return nil
		},
	})
	roH := roSrv.Handler()

	// Empty password detection in /api/v1/auth/status
	rec := httptest.NewRecorder()
	roH.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/auth/status", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"empty_password":true`) {
		t.Fatalf("expected empty_password:true, got %d: %s", rec.Code, rec.Body.String())
	}

	// Unauthenticated POST /api/v1/auth/password returns 401
	rec = httptest.NewRecorder()
	roH.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/auth/password", bytes.NewBufferString(`{"current_password":"","new_password":"NewPass!2026","confirm_password":"NewPass!2026"}`)))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated password change, got %d", rec.Code)
	}

	// Login with empty password succeeds
	rec = httptest.NewRecorder()
	roH.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", bytes.NewBufferString(`{"username":"root","password":""}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for empty password login, got %d: %s", rec.Code, rec.Body.String())
	}
	roCookie := rec.Result().Cookies()[0]

	// Authenticated password change in readonly mode returns 403
	reqRO := httptest.NewRequest(http.MethodPost, "/api/v1/auth/password", bytes.NewBufferString(`{"current_password":"","new_password":"NewPass!2026","confirm_password":"NewPass!2026"}`))
	reqRO.AddCookie(roCookie)
	rec = httptest.NewRecorder()
	roH.ServeHTTP(rec, reqRO)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 in readonly mode, got %d: %s", rec.Code, rec.Body.String())
	}
	if roCalled {
		t.Fatalf("PasswordRunner must not be invoked in readonly mode")
	}

	// 2. Non-readonly real mode: validation, first-time setup, session revocation, and old-password check
	var appliedPasswords []string
	rwSrv, _ := newTestServer(false, false)
	rwSrv.SetAuth(AuthConfig{
		Enabled:    true,
		ShadowPath: shadowPath,
		PasswordRunner: func(newPassword string) error {
			appliedPasswords = append(appliedPasswords, newPassword)
			return nil
		},
	})
	rwH := rwSrv.Handler()

	// Create two sessions (A = current device, B = other device)
	login := func(pwd string) *http.Cookie {
		r := httptest.NewRecorder()
		rwH.ServeHTTP(r, httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", bytes.NewBufferString(fmt.Sprintf(`{"username":"root","password":%q}`, pwd))))
		if r.Code != http.StatusOK {
			t.Fatalf("login failed (%d): %s", r.Code, r.Body.String())
		}
		return r.Result().Cookies()[0]
	}
	sessA := login("")
	sessB := login("")

	// Invalid new passwords -> 400
	badBodies := []struct {
		name string
		body string
	}{
		{"too_short", `{"current_password":"","new_password":"123","confirm_password":"123"}`},
		{"newline", `{"current_password":"","new_password":"abc\ndef","confirm_password":"abc\ndef"}`},
		{"carriage_return", `{"current_password":"","new_password":"abc\rdef","confirm_password":"abc\rdef"}`},
		{"nul_char", `{"current_password":"","new_password":"abc\u0000def","confirm_password":"abc\u0000def"}`},
		{"mismatch", `{"current_password":"","new_password":"NewPass!2026","confirm_password":"OtherPass!2026"}`},
	}
	for _, tc := range badBodies {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/password", bytes.NewBufferString(tc.body))
		req.AddCookie(sessA)
		r := httptest.NewRecorder()
		rwH.ServeHTTP(r, req)
		if r.Code != http.StatusBadRequest {
			t.Fatalf("%s: expected 400, got %d: %s", tc.name, r.Code, r.Body.String())
		}
	}

	// First-time setup (empty current_password) succeeds and revokes sessB while keeping sessA
	reqSet := httptest.NewRequest(http.MethodPost, "/api/v1/auth/password", bytes.NewBufferString(`{"current_password":"","new_password":"NewPass!2026","confirm_password":"NewPass!2026"}`))
	reqSet.AddCookie(sessA)
	rec = httptest.NewRecorder()
	rwH.ServeHTTP(rec, reqSet)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"changed":true`) || !strings.Contains(rec.Body.String(), `"revoked_sessions":1`) {
		t.Fatalf("expected 200 changed:true revoked_sessions:1, got %d: %s", rec.Code, rec.Body.String())
	}
	if len(appliedPasswords) != 1 || appliedPasswords[0] != "NewPass!2026" {
		t.Fatalf("expected PasswordRunner called with NewPass!2026, got %v", appliedPasswords)
	}

	// sessA remains valid, sessB is revoked (401)
	reqCheckA := httptest.NewRequest(http.MethodGet, "/api/v1/pon", nil)
	reqCheckA.AddCookie(sessA)
	rec = httptest.NewRecorder()
	rwH.ServeHTTP(rec, reqCheckA)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected caller session A to remain valid, got %d", rec.Code)
	}
	reqCheckB := httptest.NewRequest(http.MethodGet, "/api/v1/pon", nil)
	reqCheckB.AddCookie(sessB)
	rec = httptest.NewRecorder()
	rwH.ServeHTTP(rec, reqCheckB)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected other session B to be revoked (401), got %d", rec.Code)
	}

	// Simulate /etc/shadow updated by /bin/passwd with $5$ hash of NewPass!2026
	newHash := sha256Crypt("NewPass!2026", "zwrt2512salt", 5000, false)
	if err := os.WriteFile(shadowPath, []byte("root:"+newHash+":19000:0:99999:7:::\n"), 0o600); err != nil {
		t.Fatalf("update temp shadow: %v", err)
	}

	// empty_password is now false
	rec = httptest.NewRecorder()
	rwH.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/auth/status", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"empty_password":false`) {
		t.Fatalf("expected empty_password:false, got %d: %s", rec.Code, rec.Body.String())
	}

	// Wrong current_password returns 401 and does not invoke PasswordRunner
	reqWrong := httptest.NewRequest(http.MethodPost, "/api/v1/auth/password", bytes.NewBufferString(`{"current_password":"WrongOld","new_password":"Updated#99","confirm_password":"Updated#99"}`))
	reqWrong.AddCookie(sessA)
	rec = httptest.NewRecorder()
	rwH.ServeHTTP(rec, reqWrong)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for wrong current_password, got %d: %s", rec.Code, rec.Body.String())
	}
	if len(appliedPasswords) != 1 {
		t.Fatalf("PasswordRunner should not run on wrong current_password")
	}

	// Correct current_password updates password via PasswordRunner
	reqOK := httptest.NewRequest(http.MethodPost, "/api/v1/auth/password", bytes.NewBufferString(`{"current_password":"NewPass!2026","new_password":"Updated#99","confirm_password":"Updated#99"}`))
	reqOK.AddCookie(sessA)
	rec = httptest.NewRecorder()
	rwH.ServeHTTP(rec, reqOK)
	if rec.Code != http.StatusOK || len(appliedPasswords) != 2 || appliedPasswords[1] != "Updated#99" {
		t.Fatalf("expected second password update to succeed, got %d (%v): %s", rec.Code, appliedPasswords, rec.Body.String())
	}

	// 3. Static --auth-pass mode updates in-memory password without calling OS runner
	staticSrv, _ := newTestServer(true, false)
	staticRunnerCalled := false
	staticSrv.SetAuth(AuthConfig{
		Enabled:    true,
		StaticPass: "initpass",
		ShadowPath: shadowPath,
		PasswordRunner: func(newPassword string) error {
			staticRunnerCalled = true
			return nil
		},
	})
	stH := staticSrv.Handler()

	rec = httptest.NewRecorder()
	stH.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", bytes.NewBufferString(`{"username":"root","password":"initpass"}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("static login failed: %d", rec.Code)
	}
	stCookie := rec.Result().Cookies()[0]

	reqSt := httptest.NewRequest(http.MethodPost, "/api/v1/auth/password", bytes.NewBufferString(`{"current_password":"initpass","new_password":"mempass2","confirm_password":"mempass2"}`))
	reqSt.AddCookie(stCookie)
	rec = httptest.NewRecorder()
	stH.ServeHTTP(rec, reqSt)
	if rec.Code != http.StatusOK || staticRunnerCalled {
		t.Fatalf("expected static password update in memory without OS runner, code=%d called=%v body=%s", rec.Code, staticRunnerCalled, rec.Body.String())
	}

	// Old password fails, new password succeeds
	rec = httptest.NewRecorder()
	stH.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", bytes.NewBufferString(`{"username":"root","password":"initpass"}`)))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected old static password to fail, got %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	stH.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", bytes.NewBufferString(`{"username":"root","password":"mempass2"}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected new static password to succeed, got %d", rec.Code)
	}
}

func TestDropbearSSHConfigAndEndpoints(t *testing.T) {
	// 1. Verify ParseDropbearUCI with dropbear.main (ZWRT 25.12) and @dropbear[0] fallback
	mainUCI := strings.Join([]string{
		"dropbear.main=dropbear",
		"dropbear.main.enable='1'",
		"dropbear.main.Port='2222'",
		"dropbear.main.PasswordAuth='on'",
		"dropbear.main.RootPasswordAuth='off'",
		"dropbear.main.Interface='lan'",
	}, "\n")
	sec, cfg := config.ParseDropbearUCI(mainUCI)
	if sec != "main" || !cfg.Enabled || cfg.Port != 2222 || !cfg.PasswordAuth || cfg.RootPasswordAuth || cfg.Interface != "lan" {
		t.Fatalf("unexpected dropbear.main parse: sec=%q cfg=%+v", sec, cfg)
	}

	anonUCI := strings.Join([]string{
		"dropbear.@dropbear[0]=dropbear",
		"dropbear.@dropbear[0].enable='0'",
		"dropbear.@dropbear[0].Port='2200'",
		"dropbear.@dropbear[0].PasswordAuth='off'",
		"dropbear.@dropbear[0].RootPasswordAuth='off'",
	}, "\n")
	sec2, cfg2 := config.ParseDropbearUCI(anonUCI)
	if sec2 != "@dropbear[0]" || cfg2.Enabled || cfg2.Port != 2200 || cfg2.PasswordAuth || cfg2.RootPasswordAuth {
		t.Fatalf("unexpected @dropbear[0] fallback parse: sec=%q cfg=%+v", sec2, cfg2)
	}

	// 2. Setup non-mock store with fake UCI runner & temp authorized_keys path
	tmp := t.TempDir()
	authKeysPath := filepath.Join(tmp, "dropbear", "authorized_keys")
	validKey := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIJO7vmkqceF6GVAv8IflVkCwI5zzlY4i6AzNa/VgAvQ9 test@modemlab"

	var calls [][]string
	makeRunner := func() config.CmdRunner {
		return func(name string, args ...string) (string, error) {
			calls = append(calls, append([]string{name}, args...))
			if name == "uci" && len(args) == 2 && args[0] == "show" && args[1] == "dropbear" {
				return mainUCI, nil
			}
			return "", nil
		}
	}

	// Readonly mode: GET works, POST dry_run=false still only previews and never writes
	roSrv, _ := newTestServer(false, true)
	roSrv.store.SetRunner(makeRunner())
	roSrv.store.SetAuthKeysPath(authKeysPath)
	roH := roSrv.Handler()

	rec := httptest.NewRecorder()
	roH.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/system/ssh", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/system/ssh failed: %d %s", rec.Code, rec.Body.String())
	}
	var gotSSH model.SSHConfig
	if err := json.Unmarshal(rec.Body.Bytes(), &gotSSH); err != nil {
		t.Fatalf("unmarshal ssh config: %v", err)
	}
	if gotSSH.Port != 2222 || !gotSSH.Enabled {
		t.Fatalf("unexpected GET ssh config: %+v", gotSSH)
	}

	calls = nil
	rec = httptest.NewRecorder()
	roH.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/system/ssh", bytes.NewBufferString(fmt.Sprintf(`{"dry_run":false,"config":{"enabled":true,"port":22,"password_auth":false,"root_password_auth":false,"authorized_keys":[%q]}}`, validKey))))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"dry_run":true`) || !strings.Contains(rec.Body.String(), `"applied":false`) {
		t.Fatalf("expected readonly preview, got %d: %s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(authKeysPath); !os.IsNotExist(err) {
		t.Fatalf("readonly mode must not write authorized_keys")
	}

	// 3. Non-readonly mode: validation, anti-lockout guard, and real command array execution + 0600 write
	calls = nil
	rwSrv, _ := newTestServer(false, false)
	rwSrv.rb.SetPaths(filepath.Join(tmp, "snaps"), tmp, filepath.Join(tmp, "init"), tmp)
	rwSrv.rb.SetAuthKeysPath(authKeysPath)
	rwSrv.rb.SetRunner(apply.Runner(makeRunner()))
	rwSrv.store.SetRunner(makeRunner())
	rwSrv.store.SetAuthKeysPath(authKeysPath)
	rwH := rwSrv.Handler()

	invalidCases := []struct {
		name string
		body string
	}{
		{"port_zero", `{"dry_run":false,"config":{"enabled":true,"port":0,"password_auth":true,"root_password_auth":true}}`},
		{"port_overflow", `{"dry_run":false,"config":{"enabled":true,"port":70000,"password_auth":true,"root_password_auth":true}}`},
		{"bad_key_prefix", `{"dry_run":false,"config":{"enabled":true,"port":22,"password_auth":true,"root_password_auth":true,"authorized_keys":["ssh-dss AAAAB3NzaC1kc3MAAACBAInvalidKeyPrefix123456"]}}`},
		{"key_with_newline", `{"dry_run":false,"config":{"enabled":true,"port":22,"password_auth":true,"root_password_auth":true,"authorized_keys":["ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAITestKey\nsecond"]}}`},
		{"lockout_no_keys_pw_off", `{"dry_run":false,"config":{"enabled":true,"port":22,"password_auth":false,"root_password_auth":true,"authorized_keys":[]}}`},
		{"lockout_no_keys_root_pw_off", `{"dry_run":false,"config":{"enabled":true,"port":22,"password_auth":true,"root_password_auth":false,"authorized_keys":[]}}`},
	}
	for _, tc := range invalidCases {
		r := httptest.NewRecorder()
		rwH.ServeHTTP(r, httptest.NewRequest(http.MethodPost, "/api/v1/system/ssh", bytes.NewBufferString(tc.body)))
		if r.Code != http.StatusBadRequest {
			t.Fatalf("%s: expected 400, got %d: %s", tc.name, r.Code, r.Body.String())
		}
	}

	// Valid real write with public key & password auth disabled
	calls = nil
	rec = httptest.NewRecorder()
	rwH.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/system/ssh", bytes.NewBufferString(fmt.Sprintf(`{"dry_run":false,"config":{"enabled":true,"port":2202,"password_auth":false,"root_password_auth":false,"authorized_keys":[%q]}}`, validKey))))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"applied":true`) {
		t.Fatalf("expected 200 applied:true, got %d: %s", rec.Code, rec.Body.String())
	}

	confirmWhenReady(t, rwSrv.rb, rwSrv.rb.Status().Token)
	// Verify exact uci argument arrays and dropbear restart (and never sh -c)
	wantSub := []string{
		"uci set dropbear.main.enable=1",
		"uci set dropbear.main.Port=2202",
		"uci set dropbear.main.PasswordAuth=off",
		"uci set dropbear.main.RootPasswordAuth=off",
		"uci commit dropbear",
		"/etc/init.d/dropbear restart",
	}
	var joined []string
	for _, c := range calls {
		if len(c) > 0 && (c[0] == "sh" || c[0] == "/bin/sh") {
			t.Fatalf("forbidden shell invocation detected: %v", c)
		}
		joined = append(joined, strings.Join(c, " "))
	}
	for _, w := range wantSub {
		found := false
		for _, got := range joined {
			if got == w {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("missing expected command %q in %v", w, joined)
		}
	}

	// Verify authorized_keys content and 0600 mode (on POSIX)
	content, err := os.ReadFile(authKeysPath)
	if err != nil {
		t.Fatalf("read written authorized_keys: %v", err)
	}
	if strings.TrimSpace(string(content)) != validKey {
		t.Fatalf("unexpected authorized_keys content: %q", string(content))
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(authKeysPath)
		if err != nil {
			t.Fatalf("stat authorized_keys: %v", err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("expected 0600 permissions, got %o", info.Mode().Perm())
		}
	}
}

func TestLoginRateLimitAndJSONBodyLimit(t *testing.T) {
	srv, _ := newTestServer(true, false)
	srv.SetAuth(AuthConfig{
		Enabled:           true,
		StaticPass:        "correctpass",
		MaxLoginFailures:  5,
		LoginLockDuration: 150 * time.Millisecond,
	})
	h := srv.Handler()

	// 4 wrong attempts return 401; 5th returns 429 lockout
	for i := 1; i <= 5; i++ {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", bytes.NewBufferString(`{"username":"root","password":"wrong"}`))
		req.RemoteAddr = "192.168.1.100:12345"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		want := http.StatusUnauthorized
		if i == 5 {
			want = http.StatusTooManyRequests
			if got := rec.Header().Get("Retry-After"); got != "1" {
				t.Fatalf("lockout triggered: Retry-After = %q, want 1", got)
			}
		}
		if rec.Code != want {
			t.Fatalf("attempt %d: got %d, want %d (%s)", i, rec.Code, want, rec.Body.String())
		}
	}

	// While locked, even the correct password is rejected with 429
	reqLocked := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", bytes.NewBufferString(`{"username":"root","password":"correctpass"}`))
	reqLocked.RemoteAddr = "192.168.1.100:54321"
	recLocked := httptest.NewRecorder()
	h.ServeHTTP(recLocked, reqLocked)
	if recLocked.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 during lockout, got %d", recLocked.Code)
	}
	if got := recLocked.Header().Get("Retry-After"); got != "1" {
		t.Fatalf("during lockout: Retry-After = %q, want 1", got)
	}

	// Wait for lockout expiration -> login succeeds
	time.Sleep(180 * time.Millisecond)
	reqOK := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", bytes.NewBufferString(`{"username":"root","password":"correctpass"}`))
	reqOK.RemoteAddr = "192.168.1.100:54322"
	recOK := httptest.NewRecorder()
	h.ServeHTTP(recOK, reqOK)
	if recOK.Code != http.StatusOK {
		t.Fatalf("expected 200 after lockout expires, got %d: %s", recOK.Code, recOK.Body.String())
	}
	cookie := recOK.Result().Cookies()[0]

	// Oversized JSON (> 1 MiB) returns 413
	huge := `{"dry_run":true,"pad":"` + strings.Repeat("a", 1<<20) + `"}`
	reqHuge := httptest.NewRequest(http.MethodPost, "/api/v1/system/ntp", bytes.NewBufferString(huge))
	reqHuge.AddCookie(cookie)
	recHuge := httptest.NewRecorder()
	h.ServeHTTP(recHuge, reqHuge)
	if recHuge.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 for >1MB JSON payload, got %d: %s", recHuge.Code, recHuge.Body.String())
	}
}

func TestFirmwareVerifyConcurrencyConflict(t *testing.T) {
	tmp := t.TempDir()
	fwPath := filepath.Join(tmp, "fw.bin")
	srv, _ := newTestServer(false, true)
	started := make(chan struct{})
	release := make(chan struct{})
	srv.SetFirmwareOptions(fwPath, 1024, func(name string, args ...string) (string, error) {
		close(started)
		<-release
		return "ok", nil
	})
	h := srv.Handler()

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		buf, ct := makeMultipartFirmware(t, "first.bin", []byte("firmware-payload-1"))
		req := httptest.NewRequest(http.MethodPost, "/api/v1/system/firmware/verify", buf)
		req.Header.Set("Content-Type", ct)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
	}()

	<-started
	buf2, ct2 := makeMultipartFirmware(t, "second.bin", []byte("firmware-payload-2"))
	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/system/firmware/verify", buf2)
	req2.Header.Set("Content-Type", ct2)
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusConflict {
		close(release)
		wg.Wait()
		t.Fatalf("expected 409 for concurrent firmware verify, got %d: %s", rec2.Code, rec2.Body.String())
	}
	close(release)
	wg.Wait()
}

func TestSSHRollbackAndBridgeDeferredReloadAndExportImportAndReset(t *testing.T) {
	tmp := t.TempDir()
	snapBase := filepath.Join(tmp, "snaps")
	etcDir := filepath.Join(tmp, "etc", "config")
	dropbearDir := filepath.Join(tmp, "etc", "dropbear")
	initDir := filepath.Join(tmp, "etc", "init.d")
	sysfsDir := filepath.Join(tmp, "sysfs")
	for _, d := range []string{etcDir, dropbearDir, initDir, sysfsDir} {
		_ = os.MkdirAll(d, 0o755)
	}
	authKeys := filepath.Join(dropbearDir, "authorized_keys")
	iptvInit := filepath.Join(initDir, "iptv-mcast-iso")
	sysupConf := filepath.Join(tmp, "etc", "sysupgrade.conf")
	_ = os.WriteFile(filepath.Join(etcDir, "network"), []byte("orig-net"), 0o644)
	_ = os.WriteFile(filepath.Join(etcDir, "pon"), []byte("orig-pon"), 0o644)
	_ = os.WriteFile(filepath.Join(etcDir, "system"), []byte("orig-sys"), 0o644)
	_ = os.WriteFile(filepath.Join(etcDir, "dropbear"), []byte("orig-dropbear"), 0o644)
	_ = os.WriteFile(authKeys, []byte("ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOrigKey orig@host\n"), 0o600)

	col := collector.New(false, "0.1.0-test")
	store := config.NewStore(false)
	store.SetPaths(iptvInit, sysfsDir)
	store.SetAuthKeysPath(authKeys)
	store.SetSysupgradeConfPath(sysupConf)

	rb := apply.NewManager(false, false)
	rb.SetPaths(snapBase, etcDir, iptvInit, sysfsDir)
	rb.SetAuthKeysPath(authKeys)
	var rbCmds []string
	var cmdMu sync.Mutex
	rb.SetRunner(func(name string, args ...string) (string, error) {
		cmdMu.Lock()
		rbCmds = append(rbCmds, name+" "+strings.Join(args, " "))
		cmdMu.Unlock()
		return "", nil
	})

	srv := New(col, store, rb, false, false)
	srv.SetBridgeReloadDelay(15 * time.Millisecond)

	// 1. SSH write failure triggers rollback restoring dropbear & authorized_keys
	store.SetRunner(func(name string, args ...string) (string, error) {
		if name == "uci" && len(args) == 2 && args[0] == "show" && args[1] == "dropbear" {
			return "dropbear.main=dropbear\ndropbear.main.enable='1'\ndropbear.main.Port='22'\n", nil
		}
		if name == "/etc/init.d/dropbear" && len(args) == 1 && args[0] == "restart" {
			return "restart failed", fmt.Errorf("exit 1")
		}
		return "", nil
	})
	h := srv.Handler()
	validKey := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIG5ntjPvGD41Rvykwhi2a2sydrNSEDkULxxh8bFAYGQX new@host"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/system/ssh", bytes.NewBufferString(fmt.Sprintf(`{"dry_run":false,"config":{"enabled":true,"port":2222,"password_auth":true,"root_password_auth":true,"authorized_keys":[%q]}}`, validKey))))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500 on SSH restart failure, got %d: %s", rec.Code, rec.Body.String())
	}
	if rb.Status() != nil {
		t.Fatalf("expected rollback cleared after SSH auto-rollback")
	}
	gotKeys, _ := os.ReadFile(authKeys)
	if !strings.Contains(string(gotKeys), "IOrigKey") {
		t.Fatalf("expected authorized_keys restored on SSH rollback, got %q", string(gotKeys))
	}

	// 2. Bridge management IP change returns new_management_ip and reloads asynchronously
	reloadCh := make(chan struct{}, 1)
	store.SetRunner(func(name string, args ...string) (string, error) {
		if name == "uci" && len(args) == 2 && args[0] == "show" && args[1] == "network" {
			return "network.@device[0]=device\nnetwork.@device[0].name='br-lan'\nnetwork.@device[0].type='bridge'\n", nil
		}
		if name == "/etc/init.d/network" && len(args) == 1 && args[0] == "reload" {
			select {
			case reloadCh <- struct{}{}:
			default:
			}
		}
		return "", nil
	})
	brBody := `{"dry_run":false,"config":{"bridges":[{"name":"br-lan","pon_mode":"untagged","lan_ports":["lan1"],"lan_mode":"untagged"}],"offload":{"epon_untagged":true},"management":{"bridge_name":"br-lan","ip_addr":"192.168.2.1","netmask":"255.255.255.0"}}}`
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/bridge", bytes.NewBufferString(brBody)))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on bridge apply, got %d: %s", rec.Code, rec.Body.String())
	}
	var brRes model.ApplyResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &brRes)
	if !brRes.Applied || brRes.NewManagementIP != "192.168.2.1" || brRes.Rollback == nil {
		t.Fatalf("unexpected bridge apply response: %+v", brRes)
	}
	select {
	case <-reloadCh:
	case <-time.After(1 * time.Second):
		t.Fatalf("expected deferred network reload to execute")
	}
	confirmWhenReady(t, rb, brRes.Rollback.Token)

	// 3. Export includes ssh; import dry_run=false applies transactionally & rolls back on failure
	recExp := httptest.NewRecorder()
	h.ServeHTTP(recExp, httptest.NewRequest(http.MethodGet, "/api/v1/system/export", nil))
	if recExp.Code != http.StatusOK || !strings.Contains(recExp.Body.String(), `"ssh"`) {
		t.Fatalf("expected export to include ssh, got %d: %s", recExp.Code, recExp.Body.String())
	}

	failSSH := true
	store.SetRunner(func(name string, args ...string) (string, error) {
		if name == "uci" && len(args) == 2 && args[0] == "show" && args[1] == "network" {
			return "network.@device[0]=device\nnetwork.@device[0].name='br-lan'\nnetwork.@device[0].type='bridge'\n", nil
		}
		if name == "uci" && len(args) == 2 && args[0] == "show" && args[1] == "dropbear" {
			return "dropbear.main=dropbear\ndropbear.main.enable='1'\ndropbear.main.Port='22'\n", nil
		}
		if failSSH && name == "/etc/init.d/dropbear" && len(args) == 1 && args[0] == "restart" {
			return "fail", fmt.Errorf("exit 1")
		}
		return "", nil
	})
	bundleJSON := `{"dry_run":false,"bundle":{"schema_version":1,"pon":{"mode":"10gepon_asym","operator_id":"CTC","oam_operator":"ctc"},"bridge":{"bridges":[{"name":"br-lan","pon_mode":"untagged","lan_ports":["lan1"],"lan_mode":"untagged"}],"offload":{"epon_untagged":true},"management":{"bridge_name":"br-lan","ip_addr":"192.168.1.1","netmask":"255.255.255.0"}},"ntp":{"enabled":true,"servers":["192.168.1.2"]},"ssh":{"enabled":true,"port":22,"password_auth":true,"root_password_auth":true,"authorized_keys":[]}}}`
	recImpFail := httptest.NewRecorder()
	h.ServeHTTP(recImpFail, httptest.NewRequest(http.MethodPost, "/api/v1/system/import", bytes.NewBufferString(bundleJSON)))
	if recImpFail.Code != http.StatusInternalServerError || rb.Status() != nil {
		t.Fatalf("expected 500 and rollback cleared on import failure, got %d: %s", recImpFail.Code, recImpFail.Body.String())
	}

	failSSH = false
	recImpOK := httptest.NewRecorder()
	h.ServeHTTP(recImpOK, httptest.NewRequest(http.MethodPost, "/api/v1/system/import", bytes.NewBufferString(bundleJSON)))
	if recImpOK.Code != http.StatusOK || !strings.Contains(recImpOK.Body.String(), `"applied":true`) {
		t.Fatalf("expected 200 applied:true on import, got %d: %s", recImpOK.Code, recImpOK.Body.String())
	}
	var impRes model.ApplyResponse
	_ = json.Unmarshal(recImpOK.Body.Bytes(), &impRes)
	confirmWhenReady(t, rb, impRes.Rollback.Token)

	// 4. Factory reset: readonly 403, wrong confirm 400, valid RESET runs firstboot -y + reboot
	roSrv, _ := newTestServer(false, true)
	recRO := httptest.NewRecorder()
	roSrv.Handler().ServeHTTP(recRO, httptest.NewRequest(http.MethodPost, "/api/v1/system/reset", bytes.NewBufferString(`{"confirm":"RESET"}`)))
	if recRO.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for readonly reset, got %d", recRO.Code)
	}

	recBad := httptest.NewRecorder()
	h.ServeHTTP(recBad, httptest.NewRequest(http.MethodPost, "/api/v1/system/reset", bytes.NewBufferString(`{"confirm":"nope"}`)))
	if recBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for wrong reset confirm, got %d", recBad.Code)
	}

	var resetCmds []string
	var resetMu sync.Mutex
	resetDone := make(chan struct{}, 1)
	srv.SetSystemRunner(func(name string, args ...string) (string, error) {
		resetMu.Lock()
		resetCmds = append(resetCmds, name+" "+strings.Join(args, " "))
		if name == "reboot" {
			select {
			case resetDone <- struct{}{}:
			default:
			}
		}
		resetMu.Unlock()
		return "", nil
	})
	recReset := httptest.NewRecorder()
	h.ServeHTTP(recReset, httptest.NewRequest(http.MethodPost, "/api/v1/system/reset", bytes.NewBufferString(`{"confirm":"RESET"}`)))
	if recReset.Code != http.StatusOK || !strings.Contains(recReset.Body.String(), `"started":true`) {
		t.Fatalf("expected 200 started:true on reset, got %d: %s", recReset.Code, recReset.Body.String())
	}
	select {
	case <-resetDone:
	case <-time.After(2 * time.Second):
		t.Fatalf("timeout waiting for async reset commands")
	}
	resetMu.Lock()
	gotReset := strings.Join(resetCmds, "\n")
	resetMu.Unlock()
	if !strings.Contains(gotReset, "firstboot -y") || !strings.Contains(gotReset, "reboot") {
		t.Fatalf("expected firstboot -y and reboot, got:\n%s", gotReset)
	}
}

func TestFirmwareUpgradeLocksVerify(t *testing.T) {
	origDelay := defaultFirmwareUpgradeDelay
	defaultFirmwareUpgradeDelay = 10 * time.Millisecond
	t.Cleanup(func() {
		defaultFirmwareUpgradeDelay = origDelay
	})

	tmp := t.TempDir()
	fwPath := filepath.Join(tmp, "fw-lock.bin")
	payload := []byte("fake-f7005tv3-image-for-lock-test")
	sum := sha256.Sum256(payload)
	wantSHA := hex.EncodeToString(sum[:])

	started := make(chan struct{})
	release := make(chan struct{})
	var startOnce sync.Once

	srv, _ := newTestServer(false, false)
	srv.SetFirmwareOptions(fwPath, 1024, func(name string, args ...string) (string, error) {
		if name == "sysupgrade" && len(args) > 0 && args[0] == "-T" {
			return "ok", nil
		}
		if name == "sysupgrade" {
			startOnce.Do(func() { close(started) })
			<-release
			return "boom", fmt.Errorf("exit 1")
		}
		return "", nil
	})
	h := srv.Handler()

	// 1. Verify succeeds and returns SHA256
	buf, ct := makeMultipartFirmware(t, "zwrt-lock.bin", payload)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/system/firmware/verify", buf)
	req.Header.Set("Content-Type", ct)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on initial verify, got %d: %s", rec.Code, rec.Body.String())
	}
	var vres FirmwareVerifyResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &vres)
	if !vres.Valid || vres.SHA256 != wantSHA {
		t.Fatalf("unexpected verify response: %+v", vres)
	}

	// 2. Trigger upgrade
	upBody := fmt.Sprintf(`{"sha256":%q,"keep_config":true}`, wantSHA)
	recUp := httptest.NewRecorder()
	h.ServeHTTP(recUp, httptest.NewRequest(http.MethodPost, "/api/v1/system/firmware/upgrade", bytes.NewBufferString(upBody)))
	if recUp.Code != http.StatusOK || !strings.Contains(recUp.Body.String(), `"started":true`) {
		t.Fatalf("expected 200 started:true on upgrade, got %d: %s", recUp.Code, recUp.Body.String())
	}

	// 3. Wait for async sysupgrade to start and block
	select {
	case <-started:
	case <-time.After(1 * time.Second):
		t.Fatalf("timeout waiting for async sysupgrade start")
	}

	// 4. Concurrent verify while upgrade is running must return 409 Conflict
	buf2, ct2 := makeMultipartFirmware(t, "zwrt-lock2.bin", payload)
	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/system/firmware/verify", buf2)
	req2.Header.Set("Content-Type", ct2)
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict while upgrade in progress, got %d: %s", rec2.Code, rec2.Body.String())
	}

	// 5. Release upgrade to fail -> fwBusy must be cleared so subsequent verify returns 200 OK
	close(release)
	deadline := time.Now().Add(1 * time.Second)
	for {
		buf3, ct3 := makeMultipartFirmware(t, "zwrt-lock3.bin", payload)
		req3 := httptest.NewRequest(http.MethodPost, "/api/v1/system/firmware/verify", buf3)
		req3.Header.Set("Content-Type", ct3)
		rec3 := httptest.NewRecorder()
		h.ServeHTTP(rec3, req3)
		if rec3.Code == http.StatusOK {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("fwBusy remained locked after failed upgrade; last status=%d body=%s", rec3.Code, rec3.Body.String())
		}
		time.Sleep(15 * time.Millisecond)
	}
}
