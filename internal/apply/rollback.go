package apply

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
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

	mu      sync.Mutex
	pending *pendingState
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
	token      string
	scope      string
	domain     string
	startedAt  time.Time
	deadlineAt time.Time
	snapDir    string
	files      []fileSnapshot
	sysfs      []sysfsSnapshot
	timer      *time.Timer
	onRollback func()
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
	out, err := exec.Command(name, args...).CombinedOutput()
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
	if m.pending == nil {
		return nil
	}
	rem := int(time.Until(m.pending.deadlineAt).Seconds())
	if rem < 0 {
		rem = 0
	}
	return &model.RollbackStatus{
		Pending:      true,
		Token:        m.pending.token,
		Scope:        m.pending.scope,
		StartedAt:    m.pending.startedAt,
		DeadlineAt:   m.pending.deadlineAt,
		RemainingSec: rem,
	}
}

func (m *Manager) Begin(scope string, onRollback func()) (*model.RollbackStatus, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.pending != nil {
		return nil, fmt.Errorf("已有待确认的变更（%s），请先确认或回滚", m.pending.scope)
	}

	tok := randomToken()
	snapDir := filepath.Join(m.snapBaseDir, tok)
	var files []fileSnapshot
	var sysfs []sysfsSnapshot

	if !m.mock && !m.readOnly {
		if err := os.MkdirAll(snapDir, 0o700); err != nil {
			return nil, fmt.Errorf("创建快照目录失败: %w", err)
		}

		authKeysPath := m.authKeysPath
		if authKeysPath == "" {
			authKeysPath = "/etc/dropbear/authorized_keys"
		}
		targets := []struct {
			src  string
			key  string
			mode os.FileMode
		}{
			{filepath.Join(m.etcConfigDir, "network"), "network", 0o644},
			{filepath.Join(m.etcConfigDir, "pon"), "pon", 0o644},
			{filepath.Join(m.etcConfigDir, "system"), "system", 0o644},
			{filepath.Join(m.etcConfigDir, "dropbear"), "dropbear", 0o644},
			{authKeysPath, "authorized_keys", 0o600},
			{m.iptvInitPath, "iptv-mcast-iso", 0o755},
		}
		for _, t := range targets {
			fsnap := fileSnapshot{SrcPath: t.src, SnapKey: t.key, Mode: t.mode}
			if data, err := os.ReadFile(t.src); err == nil {
				fsnap.Existed = true
				if info, statErr := os.Stat(t.src); statErr == nil {
					fsnap.Mode = info.Mode().Perm()
				}
				if werr := os.WriteFile(filepath.Join(snapDir, t.key), data, 0o600); werr != nil {
					_ = os.RemoveAll(snapDir)
					return nil, fmt.Errorf("备份文件 %s 失败: %w", t.src, werr)
				}
			}
			files = append(files, fsnap)
		}

		for _, param := range []string{"l2br_epon_untagged", "l2br_gpon_untagged"} {
			p := filepath.Join(m.sysfsDir, param)
			ss := sysfsSnapshot{Path: p}
			if data, err := os.ReadFile(p); err == nil {
				ss.Existed = true
				ss.Value = strings.TrimSpace(string(data))
			}
			sysfs = append(sysfs, ss)
		}
		if meta, err := json.MarshalIndent(struct {
			Files []fileSnapshot  `json:"files"`
			Sysfs []sysfsSnapshot `json:"sysfs"`
		}{Files: files, Sysfs: sysfs}, "", "  "); err == nil {
			_ = os.WriteFile(filepath.Join(snapDir, "meta.json"), meta, 0o600)
		}
	}

	now := time.Now()
	st := &pendingState{
		token:      tok,
		scope:      scope,
		domain:     detectDomain(scope),
		startedAt:  now,
		deadlineAt: now.Add(m.window),
		snapDir:    snapDir,
		files:      files,
		sysfs:      sysfs,
		onRollback: onRollback,
	}
	st.timer = time.AfterFunc(m.window, func() {
		_ = m.Rollback(tok)
	})
	m.pending = st

	return &model.RollbackStatus{
		Pending:      true,
		Token:        st.token,
		Scope:        st.scope,
		StartedAt:    st.startedAt,
		DeadlineAt:   st.deadlineAt,
		RemainingSec: int(m.window.Seconds()),
	}, nil
}

func (m *Manager) Confirm(token string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.pending == nil {
		return fmt.Errorf("当前没有待确认的配置变更")
	}
	if token != "" && token != m.pending.token {
		return fmt.Errorf("确认令牌不匹配")
	}
	if m.pending.timer != nil {
		m.pending.timer.Stop()
	}
	if !m.mock && !m.readOnly && m.pending.snapDir != "" {
		_ = os.RemoveAll(m.pending.snapDir)
	}
	m.pending = nil
	return nil
}

func (m *Manager) Rollback(token string) error {
	m.mu.Lock()
	st := m.pending
	if st == nil {
		m.mu.Unlock()
		return nil
	}
	if token != "" && token != st.token {
		m.mu.Unlock()
		return fmt.Errorf("回滚令牌不匹配")
	}
	if st.timer != nil {
		st.timer.Stop()
	}
	run := m.run
	iptvInitPath := m.iptvInitPath
	m.pending = nil
	m.mu.Unlock()

	if st.onRollback != nil {
		st.onRollback()
	}
	if !m.mock && !m.readOnly && st.snapDir != "" {
		for _, f := range st.files {
			if f.Existed {
				if data, err := os.ReadFile(filepath.Join(st.snapDir, f.SnapKey)); err == nil {
					mode := f.Mode
					if mode == 0 {
						mode = 0o644
					}
					if f.SnapKey == "authorized_keys" {
						mode = 0o600
						_ = os.MkdirAll(filepath.Dir(f.SrcPath), 0o700)
					} else {
						_ = os.MkdirAll(filepath.Dir(f.SrcPath), 0o755)
					}
					_ = os.WriteFile(f.SrcPath, data, mode)
					_ = os.Chmod(f.SrcPath, mode)
				}
			} else {
				if f.SnapKey == "iptv-mcast-iso" {
					if _, err := os.Stat(f.SrcPath); err == nil {
						_, _ = run(f.SrcPath, "disable")
					}
					_, _ = run("nft", "delete", "table", "bridge", "iptv_mcast_iso")
				}
				_ = os.Remove(f.SrcPath)
			}
		}
		for _, s := range st.sysfs {
			if s.Existed {
				_ = os.WriteFile(s.Path, []byte(s.Value+"\n"), 0o644)
			}
		}

		switch st.domain {
		case "all":
			_, _ = run("/etc/init.d/network", "reload")
			if _, err := os.Stat(iptvInitPath); err == nil {
				_, _ = run(iptvInitPath, "start")
			}
			_, _ = run("/etc/init.d/zte-pond", "restart")
			_, _ = run("/etc/init.d/sysntpd", "restart")
			_, _ = run("/etc/init.d/dropbear", "restart")
		case "ssh":
			_, _ = run("/etc/init.d/dropbear", "restart")
		case "ntp":
			_, _ = run("/etc/init.d/sysntpd", "restart")
		case "pon":
			_, _ = run("/etc/init.d/network", "reload")
			_, _ = run("/etc/init.d/zte-pond", "restart")
		default: // bridge
			_, _ = run("/etc/init.d/network", "reload")
			if _, err := os.Stat(iptvInitPath); err == nil {
				_, _ = run(iptvInitPath, "start")
			}
		}
		_ = os.RemoveAll(st.snapDir)
	}
	return nil
}

func randomToken() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
