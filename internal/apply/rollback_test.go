package apply

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"modemlab/internal/model"
)

func (m *Manager) Begin(scope string, onRollback func()) (*model.RollbackStatus, error) {
	st, err := m.BeginApplying(scope, onRollback)
	if err != nil {
		return nil, err
	}
	return m.FinishApply(st.Token)
}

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

	// Wait for the atomic replacement to finish before opening the target on Windows.
	deadline := time.Now().Add(2 * time.Second)
	for m.Status() != nil && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if st := m.Status(); st != nil {
		t.Fatalf("rollback did not complete: %s", st.Phase)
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
	if strings.TrimSpace(sshJoined) != "uci changes\nuci changes dropbear\n/etc/init.d/dropbear restart" {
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

func TestSnapshotFailuresRetainPendingForRetry(t *testing.T) {
	base := t.TempDir()
	m := NewManager(false, false)
	m.SetPaths(filepath.Join(base, "snap"), base, filepath.Join(base, "iptv"), base)
	m.SetAuthKeysPath(filepath.Join(base, "keys"))
	m.SetRunner(func(string, ...string) (string, error) { return "", nil })
	cfg := filepath.Join(base, "system")
	if err := os.Mkdir(cfg, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Begin("ntp", nil); err == nil || m.Status() != nil {
		t.Fatal("bad source must abort before publishing a transaction")
	}
	if err := os.Remove(cfg); err != nil {
		t.Fatal(err)
	}
	write := func(path, data string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(cfg, "original")
	st, err := m.Begin("ntp", nil)
	if err != nil {
		t.Fatal(err)
	}
	write(cfg, "changed")
	snap := filepath.Join(base, "snap", st.Token, "system")
	assertRetry := func() {
		t.Helper()
		if err := m.Rollback(st.Token); err == nil || m.Status() == nil {
			t.Fatal("failed rollback must keep pending")
		}
		if err := m.Confirm(st.Token); err == nil {
			t.Fatal("must not confirm failed rollback")
		}
		if _, err := m.Begin("ssh", nil); err == nil {
			t.Fatal("previous recovery still pending")
		}
		if _, err := m.ReserveMaintenance(); err == nil {
			t.Fatal("maintenance must wait for recovery")
		}
		if _, err := os.Stat(filepath.Join(filepath.Dir(snap), "meta.json")); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Remove(snap); err != nil {
		t.Fatal(err)
	}
	assertRetry()
	if got, err := os.ReadFile(cfg); err != nil || string(got) != "changed" {
		t.Fatalf("unreadable backup changed current file: %q %v", got, err)
	}
	write(snap, "original")
	if err := os.Remove(cfg); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(cfg, 0o700); err != nil {
		t.Fatal(err)
	}
	assertRetry()
	if err := os.Remove(cfg); err != nil {
		t.Fatal(err)
	}
	m.SetRunner(func(name string, args ...string) (string, error) {
		if name == "/etc/init.d/sysntpd" {
			if _, err := m.Begin("ssh", nil); err == nil {
				t.Fatal("must exclude writes during recovery")
			}
			if err := m.Confirm(st.Token); err == nil {
				t.Fatal("must exclude confirmation during recovery")
			}
			return "", os.ErrPermission
		}
		return "", nil
	})
	assertRetry()
	m.SetRunner(func(string, ...string) (string, error) { return "", nil })
	if err := m.Rollback(st.Token); err != nil || m.Status() != nil {
		t.Fatalf("retry failed: %v", err)
	}
	if got, err := os.ReadFile(cfg); err != nil || string(got) != "original" {
		t.Fatalf("original not recovered: %q %v", got, err)
	}
	if _, err := os.Stat(filepath.Dir(snap)); !os.IsNotExist(err) {
		t.Fatal("snapshot not cleaned after retry")
	}
}

func TestMaintenanceReservation(t *testing.T) {
	m := NewManager(true, false)
	release, err := m.ReserveMaintenance()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Begin("ssh", nil); err == nil {
		t.Fatal("write during maintenance")
	}
	if _, err := m.ReserveMaintenance(); err == nil {
		t.Fatal("overlapping maintenance")
	}
	release()
	next, err := m.ReserveMaintenance()
	if err != nil {
		t.Fatal(err)
	}
	release()
	if _, err := m.Begin("ssh", nil); err == nil {
		t.Fatal("stale release dropped newer reservation")
	}
	next()
	st, err := m.Begin("ssh", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.ReserveMaintenance(); err == nil {
		t.Fatal("maintenance during pending change")
	}
	if err := m.Confirm(st.Token); err != nil {
		t.Fatal(err)
	}
}

func TestUncommittedChangesBlockSnapshot(t *testing.T) {
	m := NewManager(false, false)
	m.SetRunner(func(string, ...string) (string, error) { return "network.lan.proto=static", nil })
	if _, err := m.BeginApplying("bridge", nil); err == nil || m.Status() != nil {
		t.Fatal("pre-existing UCI changes must not be overwritten")
	}
}

func TestConfirmationWindowStartsAfterReload(t *testing.T) {
	m := NewManager(true, false)
	m.SetWindow(30 * time.Millisecond)
	st, err := m.BeginApplying("bridge", nil)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	if got := m.Status(); got == nil || got.Phase != "applying" || !got.DeadlineAt.IsZero() {
		t.Fatalf("premature countdown: %+v", got)
	}
	ready, err := m.FinishApply(st.Token)
	if err != nil || ready.Phase != "ready" || ready.DeadlineAt.Sub(ready.StartedAt) != 30*time.Millisecond {
		t.Fatalf("bad window: %+v %v", ready, err)
	}
	deadline := time.Now().Add(time.Second)
	for m.Status() != nil && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if m.Status() != nil {
		t.Fatal("timeout did not roll back")
	}
}

func TestRuntimeCommitExcludesConcurrentChanges(t *testing.T) {
	m := NewManager(false, false)
	entered, release := make(chan struct{}), make(chan struct{})
	st, err := m.BeginRuntime("ACL", func() error {
		t.Error("unexpected undo")
		return nil
	}, func() error {
		// Reenter Status to verify callbacks run without the manager lock.
		_ = m.Status()
		close(entered)
		<-release
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if m.Confirm(st.Token) == nil || m.Rollback(st.Token) == nil {
		t.Fatal("accepted early confirmation or rollback")
	}
	if _, err := m.FinishApply(st.Token); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- m.Confirm(st.Token) }()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("commit callback blocked")
	}
	if status := m.Status(); status == nil || status.Phase != "applying" || status.RemainingSec != 0 {
		t.Errorf("unexpected status during commit: %+v", status)
	}
	if m.Confirm(st.Token) == nil || m.AbortApply(st.Token) == nil || m.Rollback(st.Token) == nil {
		t.Error("overlapping commit or rollback")
	}
	if _, err := m.BeginApplying("bridge", nil); err == nil {
		t.Error("accepted bridge change during commit")
	}
	if _, err := m.BeginRuntime("PHY", func() error { return nil }, nil); err == nil {
		t.Error("accepted runtime change during commit")
	}
	if _, err := m.ReserveMaintenance(); err == nil {
		t.Error("accepted maintenance during commit")
	}
	close(release)
	if err := <-done; err != nil || m.Status() != nil {
		t.Fatalf("commit failed: %v", err)
	}
	if err := m.Rollback(st.Token); err == nil {
		t.Fatal("stale rollback reported success")
	}
}

func TestRuntimeCommitFailureAndUndoRetry(t *testing.T) {
	for _, failUndo := range []bool{false, true} {
		m := NewManager(false, false)
		attempts := 0
		st, err := m.BeginRuntime("ACL", func() error {
			attempts++
			if status := m.Status(); status == nil || status.Phase != "restoring" {
				t.Fatalf("not restoring: %+v", status)
			}
			if failUndo && attempts == 1 {
				return os.ErrPermission
			}
			return nil
		}, func() error { return os.ErrInvalid })
		if err != nil {
			t.Fatal(err)
		}
		if _, err := m.FinishApply(st.Token); err != nil {
			t.Fatal(err)
		}
		err = m.Confirm(st.Token)
		if !errors.Is(err, os.ErrInvalid) || errors.Is(err, os.ErrPermission) != failUndo || attempts != 1 {
			t.Fatalf("missing commit/undo result: %v, attempts %d", err, attempts)
		}
		if failUndo {
			if status := m.Status(); status == nil || status.Phase != "failed" || m.Confirm(st.Token) == nil {
				t.Fatal("failed rollback released its reservation")
			}
			if _, err := m.ReserveMaintenance(); err == nil {
				t.Fatal("maintenance during failed rollback")
			}
			if err := m.Rollback(st.Token); err != nil || attempts != 2 {
				t.Fatalf("retry failed: %v", err)
			}
		}
		if m.Status() != nil {
			t.Fatal("reservation not released after recovery")
		}
	}
}

func TestSSHRecoveryRequiresRestoredACL(t *testing.T) {
	base := t.TempDir()
	path := filepath.Join(base, "dropbear")
	m := NewManager(false, false)
	m.SetPaths(filepath.Join(base, "snap"), base, filepath.Join(base, "iptv"), base)
	m.SetAuthKeysPath(filepath.Join(base, "keys"))
	restarts, syncs := 0, 0
	m.SetRunner(func(name string, args ...string) (string, error) {
		if name == "/etc/init.d/dropbear" {
			restarts++
		}
		return "", nil
	})
	m.SetACLSync(func() error {
		syncs++
		if got, err := os.ReadFile(path); err != nil || string(got) != "old" {
			t.Fatal("ACL sync ran before dropbear was restored")
		}
		if syncs == 1 {
			return os.ErrPermission
		}
		return nil
	})
	if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := m.Begin("ssh", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := m.Rollback(st.Token); !errors.Is(err, os.ErrPermission) || restarts != 0 || m.Status() == nil {
		t.Fatalf("restarted with unsynchronized ACL: %v", err)
	}
	if err := m.Rollback(st.Token); err != nil || restarts != 1 || syncs != 2 || m.Status() != nil {
		t.Fatalf("SSH recovery retry: %v, restarts=%d syncs=%d", err, restarts, syncs)
	}
}
