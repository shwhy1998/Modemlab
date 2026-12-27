package apply

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"modemlab/internal/model"
)

const DefaultWindow = 60 * time.Second

// Runner executes a command with explicit argument array (never sh -c).
type Runner func(name string, args ...string) (string, error)

type Manager struct {
	mock     bool
	readOnly bool

	window       time.Duration
	run          Runner
	snapBaseDir  string
	etcConfigDir string
	iptvInitPath string
	sysfsDir     string
	authKeysPath string

	mu                     sync.Mutex
	pending                *pendingState
	preparing, maintenance bool
	syncACL                func() error
}

type fileSnapshot struct {
	SrcPath string      `json:"src_path"`
	SnapKey string      `json:"snap_key"`
	Existed bool        `json:"existed"`
	Mode    os.FileMode `json:"mode"`
}

type sysfsSnapshot struct {
	Path    string `json:"path"`
	Existed bool   `json:"existed"`
	Value   string `json:"value"`
}

type pendingState struct {
	token                       string
	scope                       string
	domain                      string
	startedAt                   time.Time
	deadlineAt                  time.Time
	snapDir                     string
	files                       []fileSnapshot
	sysfs                       []sysfsSnapshot
	timer                       *time.Timer
	onRollback                  func()
	undo, commit                func() error
	committing                  bool
	applying, restoring, failed bool
}

func NewManager(mock, readOnly bool) *Manager {
	return &Manager{
		mock:         mock,
		readOnly:     readOnly,
		window:       DefaultWindow,
		run:          defaultRunner,
		snapBaseDir:  "/tmp/modemlab-rollback",
		etcConfigDir: "/etc/config",
		iptvInitPath: "/etc/init.d/iptv-mcast-iso",
		sysfsDir:     "/sys/module/npu_pon/parameters",
		authKeysPath: "/etc/dropbear/authorized_keys",
	}
}

// SetRunner overrides command execution (primarily for unit tests).
func (m *Manager) SetRunner(r Runner) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if r != nil {
		m.run = r
	}
}

// SetWindow overrides the rollback confirmation timeout (primarily for unit tests).
func (m *Manager) SetWindow(d time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if d > 0 {
		m.window = d
	}
}

// SetPaths overrides filesystem paths (primarily for unit tests).
func (m *Manager) SetPaths(snapBaseDir, etcConfigDir, iptvInitPath, sysfsDir string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if snapBaseDir != "" {
		m.snapBaseDir = snapBaseDir
	}
	if etcConfigDir != "" {
		m.etcConfigDir = etcConfigDir
	}
	if iptvInitPath != "" {
		m.iptvInitPath = iptvInitPath
	}
	if sysfsDir != "" {
		m.sysfsDir = sysfsDir
	}
}

// SetAuthKeysPath overrides the Dropbear authorized_keys path (primarily for unit tests).
func (m *Manager) SetAuthKeysPath(path string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if path != "" {
		m.authKeysPath = path
	}
}

func defaultRunner(name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = time.Second
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func detectDomain(scope string) string {
	s := strings.ToLower(scope)
	switch {
	case strings.Contains(s, "导入") || strings.Contains(s, "import") || strings.Contains(s, "完整") || strings.Contains(s, "all"):
		return "all"
	case strings.Contains(s, "ssh") || strings.Contains(s, "dropbear"):
		return "ssh"
	case strings.Contains(s, "ntp") || strings.Contains(s, "时间"):
		return "ntp"
	case strings.Contains(s, "pon") || strings.Contains(s, "光口"):
		return "pon"
	default:
		return "bridge"
	}
}

func (m *Manager) Status() *model.RollbackStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.statusLocked()
}

func (m *Manager) statusLocked() *model.RollbackStatus {
	if m.pending == nil {
		return nil
	}
	phase := "ready"
	switch {
	case m.pending.restoring:
		phase = "restoring"
	case m.pending.failed:
		phase = "failed"
	case m.pending.applying || m.pending.committing:
		phase = "applying"
	}
	rem := int((time.Until(m.pending.deadlineAt) + time.Second - 1) / time.Second)
	if rem < 0 || phase != "ready" {
		rem = 0
	}
	return &model.RollbackStatus{
		Pending:      true,
		Phase:        phase,
		Token:        m.pending.token,
		Scope:        m.pending.scope,
		StartedAt:    m.pending.startedAt,
		DeadlineAt:   m.pending.deadlineAt,
		RemainingSec: rem,
	}
}

func (m *Manager) ReserveMaintenance() (release func(), err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.preparing || m.pending != nil || m.maintenance {
		return nil, fmt.Errorf("存在未完成的配置变更或维护任务")
	}
	m.maintenance = true
	return sync.OnceFunc(func() {
		m.mu.Lock()
		m.maintenance = false
		m.mu.Unlock()
	}), nil
}

// SetACLSync runs after restoring Dropbear configuration, before restarting it.
func (m *Manager) SetACLSync(syncACL func() error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.syncACL = syncACL
}

// BeginRuntime reserves the same exclusive slot for scoped, in-memory snapshots.
// The caller captures the device state before its first write. No unrelated
// config files or services should be touched when reversing these operations.
func (m *Manager) BeginRuntime(scope string, undo, commit func() error) (*model.RollbackStatus, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.readOnly || undo == nil || m.preparing || m.pending != nil || m.maintenance {
		return nil, errors.New("只读模式或存在未完成的配置变更或维护任务")
	}
	m.pending = &pendingState{scope: scope, token: randomToken(), startedAt: time.Now(), applying: true, undo: undo, commit: commit}
	return m.statusLocked(), nil
}

func (m *Manager) BeginApplying(scope string, onRollback func()) (*model.RollbackStatus, error) {
	m.mu.Lock()
	if m.preparing || m.pending != nil || m.maintenance {
		m.mu.Unlock()
		return nil, fmt.Errorf("存在未完成的配置变更或维护任务")
	}
	m.preparing = true
	cfg, init, keys, sysDir := m.etcConfigDir, m.iptvInitPath, m.authKeysPath, m.sysfsDir
	run := m.run
	tok := randomToken()
	snapDir := filepath.Join(m.snapBaseDir, tok)
	m.mu.Unlock()

	var files []fileSnapshot
	var sysfs []sysfsSnapshot
	var err error
	if !m.mock && !m.readOnly {
		changes, runErr := run("uci", "changes")
		if runErr != nil {
			err = fmt.Errorf("检查 UCI 待提交变更失败: %w", runErr)
		} else if strings.TrimSpace(changes) != "" {
			err = errors.New("存在未提交的 UCI 变更，请先处理")
		}
		if err == nil {
			files, sysfs, err = snapshot(snapDir, cfg, init, keys, sysDir)
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.preparing = false
	if err != nil {
		return nil, fmt.Errorf("备份配置失败: %w", err)
	}

	now := time.Now()
	st := &pendingState{
		token:      tok,
		scope:      scope,
		domain:     detectDomain(scope),
		startedAt:  now,
		applying:   true,
		files:      files,
		sysfs:      sysfs,
		onRollback: onRollback,
	}
	if !m.mock && !m.readOnly {
		st.snapDir = snapDir
	}
	m.pending = st
	return m.statusLocked(), nil
}

// FinishApply starts the full confirmation window only after all writes and reloads succeeded.
func (m *Manager) FinishApply(token string) (*model.RollbackStatus, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.pending
	if st == nil || st.token != token || !st.applying {
		return nil, errors.New("配置未处于生效阶段")
	}
	st.applying = false
	st.startedAt = time.Now()
	st.deadlineAt = st.startedAt.Add(m.window)
	st.timer = time.AfterFunc(m.window, func() { _ = m.Rollback(token) })
	return m.statusLocked(), nil
}

func snapshot(dir, cfg, init, keys, sysDir string) (files []fileSnapshot, sysfs []sysfsSnapshot, err error) {
	if err = os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		return
	}
	if err = os.Mkdir(dir, 0o700); err != nil {
		return
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(dir)
		}
	}()

	for _, t := range []struct{ src, key string }{
		{filepath.Join(cfg, "network"), "network"},
		{filepath.Join(cfg, "pon"), "pon"},
		{filepath.Join(cfg, "system"), "system"},
		{filepath.Join(cfg, "dropbear"), "dropbear"},
		{keys, "authorized_keys"},
		{init, "iptv-mcast-iso"},
	} {
		f := fileSnapshot{SrcPath: t.src, SnapKey: t.key}
		info, statErr := os.Lstat(t.src)
		if statErr == nil {
			if !info.Mode().IsRegular() {
				return nil, nil, fmt.Errorf("配置路径非普通文件: %s", t.src)
			}
			f.Existed = true
			f.Mode = info.Mode().Perm()
			data, readErr := os.ReadFile(t.src)
			if readErr != nil {
				return nil, nil, readErr
			}
			if err = os.WriteFile(filepath.Join(dir, t.key), data, 0o600); err != nil {
				return
			}
		} else if !os.IsNotExist(statErr) {
			return nil, nil, statErr
		}
		files = append(files, f)
	}
	for _, param := range []string{"l2br_epon_untagged", "l2br_gpon_untagged"} {
		ss := sysfsSnapshot{Path: filepath.Join(sysDir, param)}
		if data, readErr := os.ReadFile(ss.Path); readErr == nil {
			ss.Existed = true
			ss.Value = strings.TrimSpace(string(data))
		} else if !os.IsNotExist(readErr) {
			return nil, nil, readErr
		}
		sysfs = append(sysfs, ss)
	}
	meta, err := json.MarshalIndent(struct {
		Files []fileSnapshot  `json:"files"`
		Sysfs []sysfsSnapshot `json:"sysfs"`
	}{files, sysfs}, "", "  ")
	if err == nil {
		err = os.WriteFile(filepath.Join(dir, "meta.json"), meta, 0o600)
	}
	return
}

func (m *Manager) Confirm(token string) error {
	m.mu.Lock()
	st := m.pending
	if st == nil {
		m.mu.Unlock()
		return fmt.Errorf("当前没有待确认的配置变更")
	}
	if token == "" || token != st.token {
		m.mu.Unlock()
		return fmt.Errorf("确认令牌不匹配")
	}
	if st.applying || st.committing {
		m.mu.Unlock()
		return errors.New("配置尚未生效，无法确认")
	}
	if st.restoring || st.failed || !time.Now().Before(st.deadlineAt) {
		m.mu.Unlock()
		return fmt.Errorf("已进入回滚流程，无法确认")
	}
	if st.timer != nil {
		st.timer.Stop()
	}
	if st.commit != nil {
		st.committing = true
		m.mu.Unlock()
		err := st.commit()
		m.mu.Lock()
		st.committing = false
		if err != nil {
			// Transfer ownership directly to recovery. A timer cannot report
			// whether the rollback succeeded or needs a manual retry.
			if restoreErr := m.restoreLocked(st); restoreErr != nil {
				return fmt.Errorf("保存失败: %w；%w", err, restoreErr)
			}
			return fmt.Errorf("保存失败，已自动回滚: %w", err)
		}
	}
	m.pending = nil
	m.mu.Unlock()
	if st.snapDir != "" {
		return os.RemoveAll(st.snapDir)
	}
	return nil
}

func (m *Manager) Rollback(token string) error   { return m.rollback(token, false) }
func (m *Manager) AbortApply(token string) error { return m.rollback(token, true) }
func (m *Manager) rollback(token string, abort bool) error {
	m.mu.Lock()
	st := m.pending
	if st == nil {
		m.mu.Unlock()
		return errors.New("当前没有待回滚的配置变更")
	}
	if token == "" || token != st.token {
		m.mu.Unlock()
		return fmt.Errorf("回滚令牌不匹配")
	}
	if st.committing || st.applying != abort {
		m.mu.Unlock()
		return errors.New("配置阶段已变化，请刷新后重试")
	}
	if st.restoring {
		m.mu.Unlock()
		return fmt.Errorf("正在回滚配置")
	}
	return m.restoreLocked(st)
}

// restoreLocked takes ownership of m.mu and always returns unlocked.
// Keep the pending slot reserved, but never hold the mutex over callbacks or I/O.
func (m *Manager) restoreLocked(st *pendingState) error {
	st.applying = false
	st.restoring = true
	if st.timer != nil {
		st.timer.Stop()
	}
	run, syncACL := m.run, m.syncACL
	m.mu.Unlock()
	if st.onRollback != nil {
		st.onRollback()
	}
	var err error
	if st.undo != nil {
		err = st.undo()
	} else if !m.mock && !m.readOnly {
		err = st.restore(run, syncACL)
		if err == nil {
			err = os.RemoveAll(st.snapDir)
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err != nil {
		st.restoring = false
		st.failed = true
		return fmt.Errorf("回滚未完成，请重试: %w", err)
	}
	m.pending = nil
	return nil
}

// Restore only files touched by this transaction.
func (st *pendingState) affects(key string) bool {
	switch key {
	case "dropbear", "authorized_keys":
		return st.domain == "all" || st.domain == "ssh"
	case "system":
		return st.domain == "all" || st.domain == "ntp"
	case "network":
		return st.domain == "all" || st.domain == "bridge" || st.domain == "pon"
	case "pon":
		return st.domain == "all" || st.domain == "pon"
	case "iptv-mcast-iso":
		return st.domain == "all" || st.domain == "bridge"
	}
	return false
}

func restoreFile(f fileSnapshot, dir string) error {
	if !f.Existed {
		err := os.Remove(f.SrcPath)
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	data, err := os.ReadFile(filepath.Join(dir, f.SnapKey))
	if err != nil {
		return err
	}
	parent := filepath.Dir(f.SrcPath)
	mode := os.FileMode(0o755)
	if f.SnapKey == "authorized_keys" {
		mode = 0o700
		f.Mode = 0o600
	}
	if err = os.MkdirAll(parent, mode); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(parent, ".modemlab-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err = tmp.Write(data); err == nil {
		err = tmp.Chmod(f.Mode)
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), f.SrcPath)
}

func (st *pendingState) restore(run Runner, syncACL func() error) error {
	var errs []error
	check := func(err error) {
		if err != nil {
			errs = append(errs, err)
		}
	}
	command := func(name string, args ...string) {
		if _, err := run(name, args...); err != nil {
			check(fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), err))
		}
	}
	var init string
	for _, f := range st.files {
		if !st.affects(f.SnapKey) {
			continue
		}
		if f.SnapKey == "iptv-mcast-iso" {
			if f.Existed {
				init = f.SrcPath
			} else if _, err := os.Stat(f.SrcPath); err == nil {
				if _, err = run(f.SrcPath, "disable"); err != nil {
					check(err)
					continue
				}
				if out, err := run("nft", "delete", "table", "bridge", "iptv_mcast_iso"); err != nil && !strings.Contains(out, "No such file or directory") {
					check(err)
					continue
				}
			} else if !os.IsNotExist(err) {
				check(err)
				continue
			}
		}
		if err := restoreFile(f, st.snapDir); err != nil {
			check(err)
			continue
		}
		// Uncommitted UCI changes otherwise override the restored config.
		if f.Existed && f.SnapKey != "authorized_keys" && f.SnapKey != "iptv-mcast-iso" {
			out, err := run("uci", "changes", f.SnapKey)
			if err != nil {
				check(err)
			} else if strings.TrimSpace(out) != "" {
				command("uci", "revert", f.SnapKey)
			}
		}
	}
	if st.affects("iptv-mcast-iso") {
		for _, ss := range st.sysfs {
			if ss.Existed {
				check(os.WriteFile(ss.Path, []byte(ss.Value+"\n"), 0o644))
			}
		}
	}
	if len(errs) > 0 {
		return errors.Join(errs...)
	}
	if st.affects("network") {
		command("/etc/init.d/network", "reload")
	}
	if init != "" {
		command(init, "start")
	}
	if st.affects("pon") {
		command("/etc/init.d/zte-pond", "restart")
	}
	if st.affects("system") {
		command("/etc/init.d/sysntpd", "restart")
	}
	if st.affects("dropbear") {
		if syncACL != nil {
			if err := syncACL(); err != nil {
				check(fmt.Errorf("同步 SSH 白名单失败: %w", err))
				return errors.Join(errs...)
			}
		}
		command("/etc/init.d/dropbear", "restart")
	}
	return errors.Join(errs...)
}

func randomToken() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
