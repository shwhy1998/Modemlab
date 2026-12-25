package apply

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestManagerConfirmAndTokenMismatch(t *testing.T) {
	m := NewManager(true, false)
	rolledBack := false

	st, err := m.Begin("测试变更", func() {
		rolledBack = true
	})
	if err != nil {
		t.Fatalf("Begin failed: %v", err)
	}
	if !st.Pending || st.Token == "" {
		t.Fatalf("expected pending rollback status with token, got %+v", st)
	}

	if err := m.Confirm("wrong-token"); err == nil {
		t.Fatalf("expected error for mismatched confirm token")
	}
	if m.Status() == nil {
		t.Fatalf("expected pending state to remain after mismatched token")
	}

	if err := m.Confirm(st.Token); err != nil {
		t.Fatalf("Confirm with valid token failed: %v", err)
	}
	if m.Status() != nil {
		t.Fatalf("expected nil status after Confirm")
	}
	if rolledBack {
		t.Fatalf("onRollback should not be called after Confirm")
	}
	if err := m.Confirm(st.Token); err == nil {
		t.Fatalf("expected error when confirming with no pending change")
	}
}

func TestManagerRollbackAndTokenMismatch(t *testing.T) {
	m := NewManager(true, false)
	rolledBack := false

	st, err := m.Begin("桥接变更", func() {
		rolledBack = true
	})
	if err != nil {
		t.Fatalf("Begin failed: %v", err)
	}

	if err := m.Rollback("wrong-token"); err == nil {
		t.Fatalf("expected error for mismatched rollback token")
	}
	if rolledBack {
		t.Fatalf("onRollback must not run on mismatched token")
	}

	if err := m.Rollback(st.Token); err != nil {
		t.Fatalf("Rollback with valid token failed: %v", err)
	}
	if !rolledBack {
		t.Fatalf("expected onRollback callback to run")
	}
	if m.Status() != nil {
		t.Fatalf("expected nil status after Rollback")
	}
}

func TestManagerConcurrentLock(t *testing.T) {
	m := NewManager(true, false)

	st, err := m.Begin("首次变更", nil)
	if err != nil {
		t.Fatalf("first Begin failed: %v", err)
	}
	defer func() { _ = m.Confirm(st.Token) }()

	if _, err := m.Begin("并发第二次变更", nil); err == nil {
		t.Fatalf("expected second Begin while pending to fail")
	}
}

func TestRealSnapshotConfirmAndManualRollback(t *testing.T) {
	tmp := t.TempDir()
	snapBase := filepath.Join(tmp, "snaps")
	etcDir := filepath.Join(tmp, "etc", "config")
	initDir := filepath.Join(tmp, "etc", "init.d")
	sysfsDir := filepath.Join(tmp, "sysfs")
	for _, d := range []string{etcDir, initDir, sysfsDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	iptvInit := filepath.Join(initDir, "iptv-mcast-iso")

	// Seed original files & sysfs
	_ = os.WriteFile(filepath.Join(etcDir, "network"), []byte("orig-network"), 0o644)
	_ = os.WriteFile(filepath.Join(etcDir, "pon"), []byte("orig-pon"), 0o644)
	_ = os.WriteFile(filepath.Join(etcDir, "system"), []byte("orig-system"), 0o644)
	_ = os.WriteFile(filepath.Join(sysfsDir, "l2br_epon_untagged"), []byte("Y\n"), 0o644)
	_ = os.WriteFile(filepath.Join(sysfsDir, "l2br_gpon_untagged"), []byte("N\n"), 0o644)
	// Note: iptvInit intentionally does NOT exist before Begin, to test deletion on rollback.

	var cmds []string
	var cmdMu sync.Mutex
	m := NewManager(false, false)
	m.SetPaths(snapBase, etcDir, iptvInit, sysfsDir)
	m.SetRunner(func(name string, args ...string) (string, error) {
		cmdMu.Lock()
		cmds = append(cmds, name+" "+strings.Join(args, " "))
		cmdMu.Unlock()
		return "", nil
	})

	// 1. Begin -> Confirm cleans up snapshot directory
	st, err := m.Begin("NTP 时间同步配置", nil)
	if err != nil {
		t.Fatalf("Begin failed: %v", err)
	}
	snapDir := filepath.Join(snapBase, st.Token)
	if _, err := os.Stat(filepath.Join(snapDir, "network")); err != nil {
		t.Fatalf("expected network snapshot file: %v", err)
	}
	if err := m.Confirm(st.Token); err != nil {
		t.Fatalf("Confirm failed: %v", err)
	}
	if _, err := os.Stat(snapDir); !os.IsNotExist(err) {
		t.Fatalf("expected snapshot dir removed after Confirm")
	}

	// 2. Begin bridge -> mutate files & create iptv-mcast-iso -> Rollback restores all & deletes new file
	st2, err := m.Begin("桥接与管理口配置", nil)
	if err != nil {
		t.Fatalf("Begin bridge failed: %v", err)
	}
	_ = os.WriteFile(filepath.Join(etcDir, "network"), []byte("mutated-network"), 0o644)
	_ = os.WriteFile(iptvInit, []byte("#!/bin/sh\n"), 0o755)
	_ = os.WriteFile(filepath.Join(sysfsDir, "l2br_epon_untagged"), []byte("N\n"), 0o644)

	if err := m.Rollback(st2.Token); err != nil {
		t.Fatalf("Rollback failed: %v", err)
	}
	gotNet, _ := os.ReadFile(filepath.Join(etcDir, "network"))
	if string(gotNet) != "orig-network" {
		t.Fatalf("expected network restored, got %q", string(gotNet))
	}
	if _, err := os.Stat(iptvInit); !os.IsNotExist(err) {
		t.Fatalf("expected newly created iptv-mcast-iso removed on rollback")
	}
	gotEpon, _ := os.ReadFile(filepath.Join(sysfsDir, "l2br_epon_untagged"))
	if strings.TrimSpace(string(gotEpon)) != "Y" {
		t.Fatalf("expected sysfs restored to Y, got %q", string(gotEpon))
	}
	cmdMu.Lock()
	joined := strings.Join(cmds, "\n")
	cmdMu.Unlock()
	if !strings.Contains(joined, "/etc/init.d/network reload") {
		t.Fatalf("expected network reload on bridge rollback, got:\n%s", joined)
	}
	if !strings.Contains(joined, iptvInit+" disable") {
		t.Fatalf("expected iptv-mcast-iso disable on bridge rollback when newly created, got:\n%s", joined)
	}
	if !strings.Contains(joined, "nft delete table bridge iptv_mcast_iso") {
		t.Fatalf("expected nft delete table bridge iptv_mcast_iso on bridge rollback when newly created, got:\n%s", joined)
	}
}

func TestTimeoutAutoRollback(t *testing.T) {
	tmp := t.TempDir()
	snapBase := filepath.Join(tmp, "snaps")
	etcDir := filepath.Join(tmp, "etc", "config")
	initDir := filepath.Join(tmp, "etc", "init.d")
	sysfsDir := filepath.Join(tmp, "sysfs")
	for _, d := range []string{etcDir, initDir, sysfsDir} {
		_ = os.MkdirAll(d, 0o755)
	}
	_ = os.WriteFile(filepath.Join(etcDir, "pon"), []byte("orig-pon"), 0o644)

	done := make(chan struct{}, 1)
	var cmds []string
	var cmdMu sync.Mutex

	m := NewManager(false, false)
	m.SetPaths(snapBase, etcDir, filepath.Join(initDir, "iptv-mcast-iso"), sysfsDir)
	m.SetWindow(40 * time.Millisecond)
	m.SetRunner(func(name string, args ...string) (string, error) {
		cmdMu.Lock()
		cmds = append(cmds, name+" "+strings.Join(args, " "))
		cmdMu.Unlock()
		return "", nil
	})

	_, err := m.Begin("光口认证配置", func() {
		done <- struct{}{}
	})
	if err != nil {
		t.Fatalf("Begin failed: %v", err)
	}
	_ = os.WriteFile(filepath.Join(etcDir, "pon"), []byte("broken-pon"), 0o644)

	select {
	case <-done:
	case <-time.After(1 * time.Second):
		t.Fatalf("timeout waiting for auto-rollback")
	}

	// Wait briefly for post-callback file restore & service restarts
	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		got, _ := os.ReadFile(filepath.Join(etcDir, "pon"))
		cmdMu.Lock()
		joined := strings.Join(cmds, "\n")
		cmdMu.Unlock()
		if string(got) == "orig-pon" && strings.Contains(joined, "/etc/init.d/zte-pond restart") {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	got, _ := os.ReadFile(filepath.Join(etcDir, "pon"))
	if string(got) != "orig-pon" {
		t.Fatalf("expected pon restored after timeout, got %q", string(got))
	}
	cmdMu.Lock()
	joined := strings.Join(cmds, "\n")
	cmdMu.Unlock()
	if !strings.Contains(joined, "/etc/init.d/zte-pond restart") {
		t.Fatalf("expected zte-pond restart on PON rollback, got:\n%s", joined)
	}
}

func TestSSHDomainAndAllDomainRollback(t *testing.T) {
	tmp := t.TempDir()
	snapBase := filepath.Join(tmp, "snaps")
	etcDir := filepath.Join(tmp, "etc", "config")
	dropbearDir := filepath.Join(tmp, "etc", "dropbear")
	initDir := filepath.Join(tmp, "etc", "init.d")
	sysfsDir := filepath.Join(tmp, "sysfs")
	for _, d := range []string{etcDir, dropbearDir, initDir, sysfsDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	authKeys := filepath.Join(dropbearDir, "authorized_keys")
	iptvInit := filepath.Join(initDir, "iptv-mcast-iso")
	_ = os.WriteFile(filepath.Join(etcDir, "dropbear"), []byte("orig-dropbear"), 0o644)
	_ = os.WriteFile(authKeys, []byte("ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOrigKey orig@host\n"), 0o600)
	_ = os.WriteFile(iptvInit, []byte("#!/bin/sh\n"), 0o755)

	var cmds []string
	var cmdMu sync.Mutex
	m := NewManager(false, false)
	m.SetPaths(snapBase, etcDir, iptvInit, sysfsDir)
	m.SetAuthKeysPath(authKeys)
	m.SetRunner(func(name string, args ...string) (string, error) {
		cmdMu.Lock()
		cmds = append(cmds, name+" "+strings.Join(args, " "))
		cmdMu.Unlock()
		return "", nil
	})

	// 1. SSH domain rollback restores dropbear + authorized_keys and restarts dropbear only
	st, err := m.Begin("SSH 访问与公钥配置", nil)
	if err != nil {
		t.Fatalf("Begin ssh failed: %v", err)
	}
	_ = os.WriteFile(filepath.Join(etcDir, "dropbear"), []byte("broken-dropbear"), 0o644)
	_ = os.WriteFile(authKeys, []byte("broken-key\n"), 0o644)
	if err := m.Rollback(st.Token); err != nil {
		t.Fatalf("Rollback ssh failed: %v", err)
	}
	gotDB, _ := os.ReadFile(filepath.Join(etcDir, "dropbear"))
	gotKeys, _ := os.ReadFile(authKeys)
	if string(gotDB) != "orig-dropbear" || !strings.Contains(string(gotKeys), "IOrigKey") {
		t.Fatalf("expected dropbear & authorized_keys restored, got %q / %q", string(gotDB), string(gotKeys))
	}
	cmdMu.Lock()
	sshJoined := strings.Join(cmds, "\n")
	cmds = nil
	cmdMu.Unlock()
	if strings.TrimSpace(sshJoined) != "/etc/init.d/dropbear restart" {
		t.Fatalf("expected only dropbear restart on ssh rollback, got:\n%s", sshJoined)
	}

	// 2. All domain rollback restarts all services in order
	stAll, err := m.Begin("导入完整配置", nil)
	if err != nil {
		t.Fatalf("Begin all failed: %v", err)
	}
	if err := m.Rollback(stAll.Token); err != nil {
		t.Fatalf("Rollback all failed: %v", err)
	}
	cmdMu.Lock()
	allJoined := strings.Join(cmds, "\n")
	cmdMu.Unlock()
	for _, want := range []string{
		"/etc/init.d/network reload",
		iptvInit + " start",
		"/etc/init.d/zte-pond restart",
		"/etc/init.d/sysntpd restart",
		"/etc/init.d/dropbear restart",
	} {
		if !strings.Contains(allJoined, want) {
			t.Fatalf("missing %q in all-domain rollback commands:\n%s", want, allJoined)
		}
	}
}
