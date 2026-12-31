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

// Runner executes a command with explicit argument array (never sh -c).
type Runner func(name string, args ...string) (string, error)

type Manager struct {
	mock     bool
	readOnly bool

	run          Runner
	snapBaseDir  string
	etcConfigDir string
	iptvInitPath string
	sysfsDir     string
	authKeysPath string

	mu                     sync.Mutex
	pending                *pendingState
	preparing, maintenance bool
}

type fileSnapshot struct {
	SrcPath    string      `json:"src_path"`
	SnapKey    string      `json:"snap_key"`
	Existed    bool        `json:"existed"`
	Mode       os.FileMode `json:"mode"`
	LinkTarget string      `json:"link_target,omitempty"`
}

type sysfsSnapshot struct {
	Path    string `json:"path"`
	Existed bool   `json:"existed"`
	Value   string `json:"value"`
}

type pendingState struct {
	token  string
	scope  string
	domain string

	snapDir string
	files   []fileSnapshot
	sysfs   []sysfsSnapshot

	onRollback        func()
	undo              func() error
	finishing         bool
	restoring, failed bool
}

func NewManager(mock, readOnly bool) *Manager {
	return &Manager{
		mock:     mock,
		readOnly: readOnly,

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
	case scope == "管理网络":
		return "management"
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
	phase := "applying"
	switch {
	case m.pending.restoring:
		phase = "restoring"
	case m.pending.failed:
		phase = "failed"
	}
	return &model.RollbackStatus{
		Pending: true,
		Phase:   phase,
		Token:   m.pending.token,
		Scope:   m.pending.scope,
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

// BeginRuntime reserves the same exclusive slot for scoped, in-memory snapshots.
// The caller captures the device state before its first write. No unrelated
// config files or services should be touched when reversing these operations.
func (m *Manager) BeginRuntime(scope string, undo func() error) (*model.RollbackStatus, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.readOnly || undo == nil || m.preparing || m.pending != nil || m.maintenance {
		return nil, errors.New("只读模式或存在未完成的配置变更或维护任务")
	}
	m.pending = &pendingState{scope: scope, token: randomToken(), undo: undo}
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
	domain := detectDomain(scope)
	if !m.mock && !m.readOnly {
		changes, runErr := run("uci", "changes")
		if runErr != nil {
			err = fmt.Errorf("检查 UCI 待提交变更失败: %w", runErr)
		} else if strings.TrimSpace(changes) != "" {
			err = errors.New("存在未提交的 UCI 变更，请先处理")
		}
		if err == nil {
			files, sysfs, err = snapshot(snapDir, cfg, init, keys, sysDir, domain == "bridge" || domain == "all")
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.preparing = false
	if err != nil {
		return nil, fmt.Errorf("备份配置失败: %w", err)
	}

	st := &pendingState{
		token:  tok,
		scope:  scope,
		domain: domain,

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

const (
	legacyIPTVLink  = "S95iptv-mcast-iso"
	currentIPTVLink = "S99iptv-mcast-iso"
)

func (f fileSnapshot) isBootLink() bool {
	return f.SnapKey == legacyIPTVLink || f.SnapKey == currentIPTVLink
}

// Readlink preserves relative targets and also works for dangling links.
func readBootLink(path string) (string, error) {
	target, err := os.Readlink(path)
	if os.IsNotExist(err) {
		return "", nil
	}
	return target, err
}

func snapshot(dir, cfg, init, keys, sysDir string, bridge bool) (files []fileSnapshot, sysfs []sysfsSnapshot, err error) {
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

	type source struct{ src, key string }
	sources := []source{
		{filepath.Join(cfg, "network"), "network"},
		{filepath.Join(cfg, "pon"), "pon"},
		{filepath.Join(cfg, "system"), "system"},
		{filepath.Join(cfg, "dropbear"), "dropbear"},
		{filepath.Join(cfg, "modemlab"), "modemlab"},
		{filepath.Join(cfg, "cpufreq"), "cpufreq"},
		{keys, "authorized_keys"},
		{init, "iptv-mcast-iso"},
	}
	if bridge && filepath.Base(filepath.Dir(init)) == "init.d" && filepath.Base(init) == "iptv-mcast-iso" {
		etc := filepath.Dir(filepath.Dir(init))
		sources = append(sources, source{filepath.Join(etc, "sysupgrade.conf"), "sysupgrade.conf"})
		for _, name := range []string{legacyIPTVLink, currentIPTVLink} {
			path := filepath.Join(etc, "rc.d", name)
			target, readErr := readBootLink(path)
			if readErr != nil {
				return nil, nil, readErr
			}
			files = append(files, fileSnapshot{SrcPath: path, SnapKey: name, Existed: target != "", LinkTarget: target})
		}
	}
	for _, t := range sources {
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

// FinishApply commits immediately after the last write or deferred reload.
func (m *Manager) FinishApply(token string) error {
	m.mu.Lock()
	st := m.pending
	if st == nil || token == "" || token != st.token || st.finishing || st.restoring || st.failed {
		m.mu.Unlock()
		return errors.New("配置未处于生效阶段")
	}
	st.finishing = true
	m.mu.Unlock()
	var err error
	if st.snapDir != "" {
		if cleanupErr := os.RemoveAll(st.snapDir); cleanupErr != nil {
			err = fmt.Errorf("配置已生效，但清理临时快照失败: %w", cleanupErr)
		}
	}
	m.mu.Lock()
	m.pending = nil
	m.mu.Unlock()
	return err
}

// AbortApply is called only by the writer on a write or reload error.
func (m *Manager) AbortApply(token string) error { return m.restore(token, false) }

// RetryRestore may only resume a previously failed automatic recovery.
func (m *Manager) RetryRestore(token string) error { return m.restore(token, true) }

func (m *Manager) restore(token string, retry bool) error {
	m.mu.Lock()
	st := m.pending
	if st == nil || token == "" || token != st.token || st.finishing || st.restoring || st.failed != retry {
		m.mu.Unlock()
		return errors.New("配置阶段已变化，请刷新后重试")
	}
	return m.restoreLocked(st)
}

// restoreLocked takes ownership of m.mu and always returns unlocked.
// Keep the pending slot reserved, but never hold the mutex over callbacks or I/O.
func (m *Manager) restoreLocked(st *pendingState) error {
	st.restoring = true
	run := m.run
	m.mu.Unlock()
	var err error
	if st.undo != nil {
		if st.onRollback != nil {
			st.onRollback()
		}
		err = st.undo()
	} else {
		if !m.mock && !m.readOnly {
			err = st.restore(run)
			if err == nil {
				err = os.RemoveAll(st.snapDir)
			}
		}
		if err == nil && st.onRollback != nil {
			st.onRollback()
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err != nil {
		st.restoring = false
		st.failed = true
		return fmt.Errorf("配置恢复未完成，请重试: %w", err)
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
		return st.domain == "management" || st.domain == "all" || st.domain == "bridge" || st.domain == "pon"
	case "pon":
		return st.domain == "all" || st.domain == "pon"
	case "modemlab", "cpufreq":
		return st.domain == "all"
	case "iptv-mcast-iso", "sysupgrade.conf", legacyIPTVLink, currentIPTVLink:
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

func restoreBootLink(f fileSnapshot) error {
	current, err := readBootLink(f.SrcPath)
	if err != nil || current == f.LinkTarget {
		return err
	}
	if current != "" {
		if err := os.Remove(f.SrcPath); err != nil {
			return err
		}
	}
	if !f.Existed {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(f.SrcPath), 0o755); err != nil {
		return err
	}
	return os.Symlink(f.LinkTarget, f.SrcPath)
}

func (st *pendingState) restore(run Runner) error {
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
	// Refuse unexpected files before invoking rc.common disable, which removes links.
	for _, f := range st.files {
		if f.isBootLink() {
			if _, err := readBootLink(f.SrcPath); err != nil {
				return err
			}
		}
	}
	for _, f := range st.files {
		if !st.affects(f.SnapKey) || f.isBootLink() {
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
		// Uncommitted UCI changes otherwise override the restored config or block the next BeginApplying.
		if f.SnapKey != "authorized_keys" && f.SnapKey != "iptv-mcast-iso" && f.SnapKey != "sysupgrade.conf" {
			out, err := run("uci", "changes", f.SnapKey)
			if err != nil {
				if f.Existed {
					check(err)
				}
			} else if strings.TrimSpace(out) != "" {
				command("uci", "revert", f.SnapKey)
			}
		}
	}
	if st.affects("iptv-mcast-iso") {
		for _, f := range st.files {
			if f.isBootLink() {
				check(restoreBootLink(f))
			}
		}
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
		command("/etc/init.d/dropbear", "restart")
	}
	if st.affects("cpufreq") {
		if _, err := os.Stat("/etc/init.d/cpufreq"); err == nil {
			command("/etc/init.d/cpufreq", "restart")
		}
	}
	return errors.Join(errs...)
}

func randomToken() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
