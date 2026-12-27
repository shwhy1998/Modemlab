package server

import (
	"context"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	sessionCookieName        = "modemlab_session"
	defaultSessionTTL        = 12 * time.Hour
	defaultMaxLoginFailures  = 5
	defaultLoginLockDuration = 60 * time.Second
	cryptB64Alphabet         = "./0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
)

// PasswordRunner updates the system root password (default: /bin/passwd root via stdin).
type PasswordRunner func(newPassword string) error

type AuthConfig struct {
	Enabled           bool
	StaticPass        string
	ShadowPath        string
	SessionTTL        time.Duration
	PasswordRunner    PasswordRunner
	MaxLoginFailures  int
	LoginLockDuration time.Duration
}

type sessionEntry struct {
	username  string
	expiresAt time.Time
}

type loginAttempt struct {
	fails       int
	lockedUntil time.Time
}

type authManager struct {
	enabled           bool
	staticPass        string
	shadowPath        string
	ttl               time.Duration
	passRunner        PasswordRunner
	maxLoginFailures  int
	loginLockDuration time.Duration

	mu            sync.Mutex
	sessions      map[string]sessionEntry
	loginAttempts map[string]loginAttempt
}

func newAuthManager(cfg AuthConfig) *authManager {
	ttl := cfg.SessionTTL
	if ttl <= 0 {
		ttl = defaultSessionTTL
	}
	shadowPath := cfg.ShadowPath
	if shadowPath == "" {
		shadowPath = "/etc/shadow"
	}
	maxFails := cfg.MaxLoginFailures
	if maxFails <= 0 {
		maxFails = defaultMaxLoginFailures
	}
	lockDur := cfg.LoginLockDuration
	if lockDur <= 0 {
		lockDur = defaultLoginLockDuration
	}
	return &authManager{
		enabled:           cfg.Enabled,
		staticPass:        cfg.StaticPass,
		shadowPath:        shadowPath,
		ttl:               ttl,
		passRunner:        cfg.PasswordRunner,
		maxLoginFailures:  maxFails,
		loginLockDuration: lockDur,
		sessions:          make(map[string]sessionEntry),
		loginAttempts:     make(map[string]loginAttempt),
	}
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err == nil && host != "" {
		return host
	}
	return strings.TrimSpace(r.RemoteAddr)
}

// checkLoginLocked returns remaining lock duration (>0) if ip is currently locked out.
func (a *authManager) checkLoginLocked(ip string) time.Duration {
	a.mu.Lock()
	defer a.mu.Unlock()
	att, ok := a.loginAttempts[ip]
	if !ok {
		return 0
	}
	rem := time.Until(att.lockedUntil)
	if rem <= 0 {
		if !att.lockedUntil.IsZero() {
			delete(a.loginAttempts, ip)
		}
		return 0
	}
	return rem
}

// recordLoginFailure tracks consecutive failures for ip and returns lock duration (>0) when threshold is hit.
func (a *authManager) recordLoginFailure(ip string) time.Duration {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := time.Now()
	att := a.loginAttempts[ip]
	if !att.lockedUntil.IsZero() && now.After(att.lockedUntil) {
		att = loginAttempt{}
	}
	att.fails++
	if att.fails >= a.maxLoginFailures {
		att.fails = 0
		att.lockedUntil = now.Add(a.loginLockDuration)
		a.loginAttempts[ip] = att
		return a.loginLockDuration
	}
	a.loginAttempts[ip] = att
	return 0
}

func (a *authManager) clearLoginFailures(ip string) {
	a.mu.Lock()
	delete(a.loginAttempts, ip)
	a.mu.Unlock()
}

func defaultPasswordRunner(newPassword string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/passwd", "root")
	cmd.Stdin = strings.NewReader(newPassword + "\n" + newPassword + "\n")
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg != "" {
			return fmt.Errorf("passwd root 失败: %w (%s)", err, msg)
		}
		return fmt.Errorf("passwd root 失败: %w", err)
	}
	return nil
}

func (a *authManager) hasStaticPass() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.staticPass != ""
}

func (a *authManager) setStaticPass(pass string) {
	a.mu.Lock()
	a.staticPass = pass
	a.mu.Unlock()
}

func (a *authManager) isEmptyPassword() bool {
	a.mu.Lock()
	hasStatic := a.staticPass != ""
	shadowPath := a.shadowPath
	a.mu.Unlock()
	if hasStatic {
		return false
	}
	return isShadowEmptyPassword(shadowPath, "root")
}

func (a *authManager) verifyCredentials(username, password string) bool {
	if username == "" {
		username = "root"
	}
	if username != "root" {
		return false
	}
	a.mu.Lock()
	staticPass := a.staticPass
	shadowPath := a.shadowPath
	a.mu.Unlock()
	if staticPass != "" {
		return subtle.ConstantTimeCompare([]byte(password), []byte(staticPass)) == 1
	}
	return verifyShadowFile(shadowPath, username, password)
}

func (a *authManager) createSession(username string) string {
	var b [32]byte
	_, _ = rand.Read(b[:])
	tok := hex.EncodeToString(b[:])

	a.mu.Lock()
	defer a.mu.Unlock()
	now := time.Now()
	for k, v := range a.sessions {
		if now.After(v.expiresAt) {
			delete(a.sessions, k)
		}
	}
	a.sessions[tok] = sessionEntry{
		username:  username,
		expiresAt: now.Add(a.ttl),
	}
	return tok
}

func (a *authManager) validateRequest(r *http.Request) (string, bool) {
	c, err := r.Cookie(sessionCookieName)
	if err != nil || c.Value == "" {
		return "", false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	ent, ok := a.sessions[c.Value]
	if !ok {
		return "", false
	}
	if time.Now().After(ent.expiresAt) {
		delete(a.sessions, c.Value)
		return "", false
	}
	return ent.username, true
}

func (a *authManager) deleteSession(r *http.Request) {
	c, err := r.Cookie(sessionCookieName)
	if err != nil || c.Value == "" {
		return
	}
	a.mu.Lock()
	delete(a.sessions, c.Value)
	a.mu.Unlock()
}

// revokeOtherSessions invalidates all sessions except the caller's current cookie session.
func (a *authManager) revokeOtherSessions(r *http.Request) int {
	keepTok := ""
	if c, err := r.Cookie(sessionCookieName); err == nil {
		keepTok = c.Value
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	revoked := 0
	for tok := range a.sessions {
		if tok == keepTok {
			continue
		}
		delete(a.sessions, tok)
		revoked++
	}
	return revoked
}

func (s *Server) SetAuth(cfg AuthConfig) {
	s.auth = newAuthManager(cfg)
}

func (s *Server) SetPasswordRunner(fn PasswordRunner) {
	s.passRunner = fn
}

func (s *Server) getPasswordRunner() PasswordRunner {
	if s.auth != nil && s.auth.passRunner != nil {
		return s.auth.passRunner
	}
	if s.passRunner != nil {
		return s.passRunner
	}
	return defaultPasswordRunner
}

func (s *Server) withAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.auth == nil || !s.auth.enabled {
			next.ServeHTTP(w, r)
			return
		}
		p := r.URL.Path
		// Static assets and public auth endpoints remain reachable without a session.
		// /api/v1/auth/password requires an authenticated session.
		if !strings.HasPrefix(p, "/api/") ||
			p == "/api/v1/auth/status" ||
			p == "/api/v1/auth/login" ||
			p == "/api/v1/auth/logout" {
			next.ServeHTTP(w, r)
			return
		}
		if _, ok := s.auth.validateRequest(r); !ok {
			writeErr(w, http.StatusUnauthorized, "未登录或会话已过期，请先登录")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) handleAuthStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "仅支持 GET")
		return
	}
	emptyPwd := false
	if s.auth != nil {
		emptyPwd = s.auth.isEmptyPassword()
	}
	if s.auth == nil || !s.auth.enabled {
		writeJSON(w, http.StatusOK, map[string]any{
			"authenticated":  true,
			"auth_required":  false,
			"username":       "root",
			"empty_password": emptyPwd,
		})
		return
	}
	user, ok := s.auth.validateRequest(r)
	writeJSON(w, http.StatusOK, map[string]any{
		"authenticated":  ok,
		"auth_required":  true,
		"username":       user,
		"empty_password": emptyPwd,
	})
}

func writeLoginLimit(w http.ResponseWriter, remaining time.Duration, message string) {
	seconds := int(1 + (remaining-1)/time.Second)
	w.Header().Set("Retry-After", strconv.Itoa(seconds))
	writeErr(w, http.StatusTooManyRequests, fmt.Sprintf(message, seconds))
}

func (s *Server) handleAuthLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "仅支持 POST")
		return
	}
	if s.auth == nil || !s.auth.enabled {
		writeJSON(w, http.StatusOK, map[string]any{
			"authenticated": true,
			"username":      "root",
		})
		return
	}
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	ip := clientIP(r)
	if rem := s.auth.checkLoginLocked(ip); rem > 0 {
		writeLoginLimit(w, rem, "登录失败次数过多，请在 %d 秒后重试")
		return
	}
	if req.Username == "" {
		req.Username = "root"
	}
	if !s.auth.verifyCredentials(req.Username, req.Password) {
		if lock := s.auth.recordLoginFailure(ip); lock > 0 {
			writeLoginLimit(w, lock, "连续登录失败次数过多，已锁定 %d 秒")
			return
		}
		writeErr(w, http.StatusUnauthorized, "用户名或密码错误")
		return
	}
	s.auth.clearLoginFailures(ip)
	tok := s.auth.createSession(req.Username)
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    tok,
		Path:     "/",
		HttpOnly: true,
		Secure:   r.TLS != nil,
		SameSite: http.SameSiteStrictMode,
		MaxAge:   int(s.auth.ttl.Seconds()),
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"authenticated":  true,
		"username":       req.Username,
		"empty_password": s.auth.isEmptyPassword(),
	})
}

func (s *Server) handleAuthLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "仅支持 POST")
		return
	}
	if s.auth != nil {
		s.auth.deleteSession(r)
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   r.TLS != nil,
		SameSite: http.SameSiteStrictMode,
		MaxAge:   -1,
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"authenticated": false,
	})
}

func validateNewPassword(newPass, confirmPass string) string {
	if len(newPass) < 4 || len(newPass) > 128 {
		return "新密码长度需在 4 ~ 128 个字符之间"
	}
	for _, r := range newPass {
		if r == '\r' || r == '\n' || r == 0 || r < 0x20 || r == 0x7f {
			return "新密码不能包含换行或控制字符"
		}
	}
	if newPass != confirmPass {
		return "两次输入的新密码不一致"
	}
	return ""
}

func (s *Server) handleAuthPassword(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "仅支持 POST")
		return
	}
	if s.readOnly {
		writeErr(w, http.StatusForbidden, "当前为只读旁路模式，禁止修改管理员密码")
		return
	}
	var req struct {
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
		ConfirmPassword string `json:"confirm_password"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if errMsg := validateNewPassword(req.NewPassword, req.ConfirmPassword); errMsg != "" {
		writeErr(w, http.StatusBadRequest, errMsg)
		return
	}

	emptyPwd := s.auth != nil && s.auth.isEmptyPassword()
	if s.auth != nil {
		if emptyPwd {
			if req.CurrentPassword != "" {
				writeErr(w, http.StatusUnauthorized, "当前密码为空，请留空后直接设置新密码")
				return
			}
		} else if s.auth.enabled || s.auth.hasStaticPass() {
			if !s.auth.verifyCredentials("root", req.CurrentPassword) {
				writeErr(w, http.StatusUnauthorized, "当前密码错误")
				return
			}
		} else if !s.mock {
			if !verifyShadowFile(s.auth.shadowPath, "root", req.CurrentPassword) {
				writeErr(w, http.StatusUnauthorized, "当前密码错误")
				return
			}
		}
	}

	var msg string
	if s.mock || (s.auth != nil && s.auth.hasStaticPass()) {
		if s.auth != nil {
			s.auth.setStaticPass(req.NewPassword)
		}
		msg = "已更新内存管理员密码（模拟/静态密码模式，未改动系统 /etc/shadow）"
	} else {
		if err := s.getPasswordRunner()(req.NewPassword); err != nil {
			writeErr(w, http.StatusInternalServerError, fmt.Sprintf("修改系统密码失败: %v", err))
			return
		}
		msg = "管理员密码已更新（已同步 Web 与 SSH root 密码）"
	}

	revoked := 0
	if s.auth != nil {
		revoked = s.auth.revokeOtherSessions(r)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"changed":          true,
		"revoked_sessions": revoked,
		"empty_password":   false,
		"message":          msg,
	})
}

// readShadowHash returns the password hash field for username in shadowPath.
func readShadowHash(shadowPath, username string) (string, bool) {
	raw, err := os.ReadFile(shadowPath)
	if err != nil {
		return "", false
	}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Split(line, ":")
		if len(fields) < 2 || fields[0] != username {
			continue
		}
		return fields[1], true
	}
	return "", false
}

func isShadowEmptyPassword(shadowPath, username string) bool {
	hash, ok := readShadowHash(shadowPath, username)
	return ok && hash == ""
}

// verifyShadowFile verifies username/password against a Linux/OpenWrt /etc/shadow file.
func verifyShadowFile(shadowPath, username, password string) bool {
	hash, ok := readShadowHash(shadowPath, username)
	if !ok {
		return false
	}
	if hash == "" {
		return password == ""
	}
	if strings.HasPrefix(hash, "!") || strings.HasPrefix(hash, "*") {
		return false
	}
	return verifyCryptHash(password, hash)
}

// verifyCryptHash supports OpenWrt/Linux $1$ (MD5-crypt), $5$ (SHA-256-crypt), and $6$ (SHA-512-crypt) hashes.
func verifyCryptHash(password, fullHash string) bool {
	switch {
	case strings.HasPrefix(fullHash, "$1$"):
		rest := strings.TrimPrefix(fullHash, "$1$")
		idx := strings.IndexByte(rest, '$')
		if idx < 0 {
			return false
		}
		salt := rest[:idx]
		computed := md5Crypt(password, salt)
		return subtle.ConstantTimeCompare([]byte(computed), []byte(fullHash)) == 1
	case strings.HasPrefix(fullHash, "$5$"):
		salt, rounds, customRounds, ok := parseSHACryptParams(strings.TrimPrefix(fullHash, "$5$"))
		if !ok {
			return false
		}
		computed := sha256Crypt(password, salt, rounds, customRounds)
		return subtle.ConstantTimeCompare([]byte(computed), []byte(fullHash)) == 1
	case strings.HasPrefix(fullHash, "$6$"):
		salt, rounds, customRounds, ok := parseSHACryptParams(strings.TrimPrefix(fullHash, "$6$"))
		if !ok {
			return false
		}
		computed := sha512Crypt(password, salt, rounds, customRounds)
		return subtle.ConstantTimeCompare([]byte(computed), []byte(fullHash)) == 1
	default:
		return false
	}
}

func parseSHACryptParams(rest string) (salt string, rounds int, customRounds bool, ok bool) {
	rounds = 5000
	if strings.HasPrefix(rest, "rounds=") {
		idx := strings.IndexByte(rest, '$')
		if idx < 0 {
			return "", 0, false, false
		}
		rVal, err := strconv.Atoi(strings.TrimPrefix(rest[:idx], "rounds="))
		if err != nil {
			return "", 0, false, false
		}
		rounds = rVal
		customRounds = true
		rest = rest[idx+1:]
	}
	idx := strings.IndexByte(rest, '$')
	if idx < 0 {
		return "", 0, false, false
	}
	return rest[:idx], rounds, customRounds, true
}

func cryptB64Encode(b2, b1, b0 byte, n int) string {
	v := (uint32(b2) << 16) | (uint32(b1) << 8) | uint32(b0)
	var out [4]byte
	for i := 0; i < n; i++ {
		out[i] = cryptB64Alphabet[v&0x3f]
		v >>= 6
	}
	return string(out[:n])
}

// md5Crypt implements POSIX/OpenWrt MD5-crypt ($1$salt$hash).
func md5Crypt(password, salt string) string {
	if len(salt) > 8 {
		salt = salt[:8]
	}
	pw := []byte(password)
	sb := []byte(salt)

	alt := md5.New()
	alt.Write(pw)
	alt.Write(sb)
	alt.Write(pw)
	altSum := alt.Sum(nil)

	ctx := md5.New()
	ctx.Write(pw)
	ctx.Write([]byte("$1$"))
	ctx.Write(sb)

	for i := len(pw); i > 0; i -= 16 {
		if i > 16 {
			ctx.Write(altSum)
		} else {
			ctx.Write(altSum[:i])
		}
	}
	for i := len(pw); i > 0; i >>= 1 {
		if i&1 != 0 {
			ctx.Write([]byte{0})
		} else {
			ctx.Write(pw[:1])
		}
	}
	final := ctx.Sum(nil)

	for i := 0; i < 1000; i++ {
		c := md5.New()
		if i&1 != 0 {
			c.Write(pw)
		} else {
			c.Write(final)
		}
		if i%3 != 0 {
			c.Write(sb)
		}
		if i%7 != 0 {
			c.Write(pw)
		}
		if i&1 != 0 {
			c.Write(final)
		} else {
			c.Write(pw)
		}
		final = c.Sum(nil)
	}

	var b strings.Builder
	b.WriteString("$1$")
	b.WriteString(salt)
	b.WriteByte('$')
	b.WriteString(cryptB64Encode(final[0], final[6], final[12], 4))
	b.WriteString(cryptB64Encode(final[1], final[7], final[13], 4))
	b.WriteString(cryptB64Encode(final[2], final[8], final[14], 4))
	b.WriteString(cryptB64Encode(final[3], final[9], final[15], 4))
	b.WriteString(cryptB64Encode(final[4], final[10], final[5], 4))
	b.WriteString(cryptB64Encode(0, 0, final[11], 2))
	return b.String()
}

// sha256Crypt implements Ulrich Drepper's SHA-256-crypt ($5$[rounds=N$]salt$hash).
func sha256Crypt(password, salt string, rounds int, explicitRounds bool) string {
	if rounds < 1000 {
		rounds = 1000
	} else if rounds > 999999999 {
		rounds = 999999999
	}
	if len(salt) > 16 {
		salt = salt[:16]
	}
	pw := []byte(password)
	sb := []byte(salt)

	// Digest B
	hB := sha256.New()
	hB.Write(pw)
	hB.Write(sb)
	hB.Write(pw)
	sumB := hB.Sum(nil)

	// Digest A
	hA := sha256.New()
	hA.Write(pw)
	hA.Write(sb)
	for i := len(pw); i > 0; i -= 32 {
		if i > 32 {
			hA.Write(sumB)
		} else {
			hA.Write(sumB[:i])
		}
	}
	for i := len(pw); i > 0; i >>= 1 {
		if i&1 != 0 {
			hA.Write(sumB)
		} else {
			hA.Write(pw)
		}
	}
	sumA := hA.Sum(nil)

	// Digest DP -> byte sequence P
	hDP := sha256.New()
	for i := 0; i < len(pw); i++ {
		hDP.Write(pw)
	}
	sumDP := hDP.Sum(nil)
	seqP := make([]byte, 0, len(pw))
	for i := len(pw); i > 0; i -= 32 {
		if i > 32 {
			seqP = append(seqP, sumDP...)
		} else {
			seqP = append(seqP, sumDP[:i]...)
		}
	}

	// Digest DS -> byte sequence S
	hDS := sha256.New()
	for i := 0; i < 16+int(sumA[0]); i++ {
		hDS.Write(sb)
	}
	sumDS := hDS.Sum(nil)
	seqS := make([]byte, 0, len(sb))
	for i := len(sb); i > 0; i -= 32 {
		if i > 32 {
			seqS = append(seqS, sumDS...)
		} else {
			seqS = append(seqS, sumDS[:i]...)
		}
	}

	// Rounds
	sumC := sumA
	for i := 0; i < rounds; i++ {
		c := sha256.New()
		if i&1 != 0 {
			c.Write(seqP)
		} else {
			c.Write(sumC)
		}
		if i%3 != 0 {
			c.Write(seqS)
		}
		if i%7 != 0 {
			c.Write(seqP)
		}
		if i&1 != 0 {
			c.Write(sumC)
		} else {
			c.Write(seqP)
		}
		sumC = c.Sum(nil)
	}

	var b strings.Builder
	b.WriteString("$5$")
	if explicitRounds {
		b.WriteString("rounds=")
		b.WriteString(strconv.Itoa(rounds))
		b.WriteByte('$')
	}
	b.WriteString(salt)
	b.WriteByte('$')
	b.WriteString(cryptB64Encode(sumC[0], sumC[10], sumC[20], 4))
	b.WriteString(cryptB64Encode(sumC[21], sumC[1], sumC[11], 4))
	b.WriteString(cryptB64Encode(sumC[12], sumC[22], sumC[2], 4))
	b.WriteString(cryptB64Encode(sumC[3], sumC[13], sumC[23], 4))
	b.WriteString(cryptB64Encode(sumC[24], sumC[4], sumC[14], 4))
	b.WriteString(cryptB64Encode(sumC[15], sumC[25], sumC[5], 4))
	b.WriteString(cryptB64Encode(sumC[6], sumC[16], sumC[26], 4))
	b.WriteString(cryptB64Encode(sumC[27], sumC[7], sumC[17], 4))
	b.WriteString(cryptB64Encode(sumC[18], sumC[28], sumC[8], 4))
	b.WriteString(cryptB64Encode(sumC[9], sumC[19], sumC[29], 4))
	b.WriteString(cryptB64Encode(0, sumC[31], sumC[30], 3))
	return b.String()
}

// sha512Crypt implements Ulrich Drepper's SHA-512-crypt ($6$[rounds=N$]salt$hash).
func sha512Crypt(password, salt string, rounds int, explicitRounds bool) string {
	if rounds < 1000 {
		rounds = 1000
	} else if rounds > 999999999 {
		rounds = 999999999
	}
	if len(salt) > 16 {
		salt = salt[:16]
	}
	pw := []byte(password)
	sb := []byte(salt)

	// Digest B
	hB := sha512.New()
	hB.Write(pw)
	hB.Write(sb)
	hB.Write(pw)
	sumB := hB.Sum(nil)

	// Digest A
	hA := sha512.New()
	hA.Write(pw)
	hA.Write(sb)
	for i := len(pw); i > 0; i -= 64 {
		if i > 64 {
			hA.Write(sumB)
		} else {
			hA.Write(sumB[:i])
		}
	}
	for i := len(pw); i > 0; i >>= 1 {
		if i&1 != 0 {
			hA.Write(sumB)
		} else {
			hA.Write(pw)
		}
	}
	sumA := hA.Sum(nil)

	// Digest DP -> byte sequence P
	hDP := sha512.New()
	for i := 0; i < len(pw); i++ {
		hDP.Write(pw)
	}
	sumDP := hDP.Sum(nil)
	seqP := make([]byte, 0, len(pw))
	for i := len(pw); i > 0; i -= 64 {
		if i > 64 {
			seqP = append(seqP, sumDP...)
		} else {
			seqP = append(seqP, sumDP[:i]...)
		}
	}

	// Digest DS -> byte sequence S
	hDS := sha512.New()
	for i := 0; i < 16+int(sumA[0]); i++ {
		hDS.Write(sb)
	}
	sumDS := hDS.Sum(nil)
	seqS := make([]byte, 0, len(sb))
	for i := len(sb); i > 0; i -= 64 {
		if i > 64 {
			seqS = append(seqS, sumDS...)
		} else {
			seqS = append(seqS, sumDS[:i]...)
		}
	}

	sumC := sumA
	for i := 0; i < rounds; i++ {
		hC := sha512.New()
		if i&1 != 0 {
			hC.Write(seqP)
		} else {
			hC.Write(sumC)
		}
		if i%3 != 0 {
			hC.Write(seqS)
		}
		if i%7 != 0 {
			hC.Write(seqP)
		}
		if i&1 != 0 {
			hC.Write(sumC)
		} else {
			hC.Write(seqP)
		}
		sumC = hC.Sum(nil)
	}

	var b strings.Builder
	b.WriteString("$6$")
	if explicitRounds {
		b.WriteString("rounds=")
		b.WriteString(strconv.Itoa(rounds))
		b.WriteByte('$')
	}
	b.WriteString(salt)
	b.WriteByte('$')
	b.WriteString(cryptB64Encode(sumC[0], sumC[21], sumC[42], 4))
	b.WriteString(cryptB64Encode(sumC[22], sumC[43], sumC[1], 4))
	b.WriteString(cryptB64Encode(sumC[44], sumC[2], sumC[23], 4))
	b.WriteString(cryptB64Encode(sumC[3], sumC[24], sumC[45], 4))
	b.WriteString(cryptB64Encode(sumC[25], sumC[46], sumC[4], 4))
	b.WriteString(cryptB64Encode(sumC[47], sumC[5], sumC[26], 4))
	b.WriteString(cryptB64Encode(sumC[6], sumC[27], sumC[48], 4))
	b.WriteString(cryptB64Encode(sumC[28], sumC[49], sumC[7], 4))
	b.WriteString(cryptB64Encode(sumC[50], sumC[8], sumC[29], 4))
	b.WriteString(cryptB64Encode(sumC[9], sumC[30], sumC[51], 4))
	b.WriteString(cryptB64Encode(sumC[31], sumC[52], sumC[10], 4))
	b.WriteString(cryptB64Encode(sumC[53], sumC[11], sumC[32], 4))
	b.WriteString(cryptB64Encode(sumC[12], sumC[33], sumC[54], 4))
	b.WriteString(cryptB64Encode(sumC[34], sumC[55], sumC[13], 4))
	b.WriteString(cryptB64Encode(sumC[56], sumC[14], sumC[35], 4))
	b.WriteString(cryptB64Encode(sumC[15], sumC[36], sumC[57], 4))
	b.WriteString(cryptB64Encode(sumC[37], sumC[58], sumC[16], 4))
	b.WriteString(cryptB64Encode(sumC[59], sumC[17], sumC[38], 4))
	b.WriteString(cryptB64Encode(sumC[18], sumC[39], sumC[60], 4))
	b.WriteString(cryptB64Encode(sumC[40], sumC[61], sumC[19], 4))
	b.WriteString(cryptB64Encode(sumC[62], sumC[20], sumC[41], 4))
	b.WriteString(cryptB64Encode(0, 0, sumC[63], 2))
	return b.String()
}
