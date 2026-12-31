package apply

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func TestIPTVBootRollback(t *testing.T) {
	for _, scope := range []string{"桥接配置", "配置导入", "管理网络"} {
		t.Run(scope, func(t *testing.T) {
			base := t.TempDir()
			etc := filepath.Join(base, "etc")
			init := filepath.Join(etc, "init.d", "iptv-mcast-iso")
			conf := filepath.Join(etc, "sysupgrade.conf")
			legacy := filepath.Join(etc, "rc.d", legacyIPTVLink)
			current := filepath.Join(etc, "rc.d", currentIPTVLink)
			write := func(path, value string) {
				t.Helper()
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(value), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			write(init, "old")
			if scope != "配置导入" {
				write(conf, "/etc/custom\n")
			}
			m := NewManager(false, false)
			m.SetPaths(filepath.Join(base, "snap"), filepath.Join(etc, "config"), init, filepath.Join(base, "sys"))
			m.SetAuthKeysPath(filepath.Join(etc, "dropbear", "authorized_keys"))
			m.SetRunner(func(name string, args ...string) (string, error) {
				if name == "uci" && strings.Contains(strings.Join(args, " "), "sysupgrade.conf") {
					t.Fatal("sysupgrade.conf is not a UCI package")
				}
				return "", nil
			})
			st, err := m.BeginApplying(scope, nil)
			if err != nil {
				t.Fatal(err)
			}
			write(conf, "new")
			write(current, "unexpected")
			err = m.AbortApply(st.Token)
			data, readErr := os.ReadFile(current)
			if readErr != nil || string(data) != "unexpected" {
				t.Fatal("unexpected regular file changed")
			}
			if scope == "管理网络" {
				if data, e := os.ReadFile(conf); err != nil || e != nil || string(data) != "new" {
					t.Fatalf("management rollback affected IPTV: %v %v %q", err, e, data)
				}
				return
			}
			if err == nil || m.Status().Phase != "failed" {
				t.Fatal("expected retryable failure")
			}
			if err := os.Remove(current); err != nil {
				t.Fatal(err)
			}
			if err := m.RetryRestore(st.Token); err != nil {
				t.Fatal(err)
			}
			data, readErr = os.ReadFile(conf)
			if scope == "配置导入" {
				if !os.IsNotExist(readErr) {
					t.Fatal("new sysupgrade.conf survived rollback")
				}
			} else if readErr != nil || string(data) != "/etc/custom\n" {
				t.Fatalf("sysupgrade.conf not restored: %v %q", readErr, data)
			}

			t.Run("links", func(t *testing.T) {
				target := filepath.Join("..", "init.d", "iptv-mcast-iso")
				if err := os.Symlink(target, legacy); err != nil {
					// ERROR_PRIVILEGE_NOT_HELD is only named on Windows.
					if runtime.GOOS == "windows" && errors.Is(err, syscall.Errno(1314)) {
						t.Skipf("symlink unavailable: %v", err)
					}
					t.Fatal(err)
				}
				st, err := m.BeginApplying(scope, nil)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(legacy, current); err != nil {
					t.Fatal(err)
				}
				if err := m.AbortApply(st.Token); err != nil {
					t.Fatal(err)
				}
				if got, err := os.Readlink(legacy); err != nil || got != target {
					t.Fatalf("legacy link not restored: %q %v", got, err)
				}
				if _, err := os.Lstat(current); !os.IsNotExist(err) {
					t.Fatal("new link survived rollback")
				}
			})
		})
	}
}

func TestManagerFinishApplyAndTokenMismatch(t *testing.T) {
	m := NewManager(true, false)
	rolledBack := false

	st, err := m.BeginApplying("测试变更", func() {
		rolledBack = true
	})
	if err != nil {
		t.Fatalf("Begin failed: %v", err)
	}
	if !st.Pending || st.Token == "" {
		t.Fatalf("expected pending rollback status with token, got %+v", st)
	}

	if err := m.FinishApply("wrong-token"); err == nil {
		t.Fatalf("expected error for mismatched finish token")
	}
	if m.Status() == nil {
		t.Fatalf("expected pending state to remain after mismatched token")
	}

	if err := m.FinishApply(st.Token); err != nil {
		t.Fatalf("FinishApply with valid token failed: %v", err)
	}
	if m.Status() != nil {
		t.Fatalf("expected nil status after FinishApply")
	}
	if m.AbortApply(st.Token) == nil || m.RetryRestore(st.Token) == nil {
		t.Fatal("completed change still reversible")
	}
	if rolledBack {
		t.Fatalf("onRollback should not be called after FinishApply")
	}
	if err := m.FinishApply(st.Token); err == nil {
		t.Fatalf("expected error when finishing with no pending change")
	}
}

func TestManagerRollbackAndTokenMismatch(t *testing.T) {
	m := NewManager(true, false)
	rolledBack := false

	st, err := m.BeginApplying("桥接变更", func() {
		rolledBack = true
	})
	if err != nil {
		t.Fatalf("Begin failed: %v", err)
	}

	if err := m.AbortApply("wrong-token"); err == nil {
		t.Fatalf("expected error for mismatched rollback token")
	}
	if rolledBack {
		t.Fatalf("onRollback must not run on mismatched token")
	}

	if err := m.AbortApply(st.Token); err != nil {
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

	st, err := m.BeginApplying("首次变更", nil)
	if err != nil {
		t.Fatalf("first Begin failed: %v", err)
	}
	defer func() { _ = m.FinishApply(st.Token) }()

	if _, err := m.BeginApplying("并发第二次变更", nil); err == nil {
		t.Fatalf("expected second Begin while pending to fail")
	}
}

func TestRealSnapshotCleanupAndWriteFailureRecovery(t *testing.T) {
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

	// 1. Begin -> FinishApply cleans up snapshot directory
	st, err := m.BeginApplying("NTP 时间同步配置", nil)
	if err != nil {
		t.Fatalf("Begin failed: %v", err)
	}
	snapDir := filepath.Join(snapBase, st.Token)
	if _, err := os.Stat(filepath.Join(snapDir, "network")); err != nil {
		t.Fatalf("expected network snapshot file: %v", err)
	}
	if err := m.FinishApply(st.Token); err != nil {
		t.Fatalf("FinishApply failed: %v", err)
	}
	if _, err := os.Stat(snapDir); !os.IsNotExist(err) {
		t.Fatalf("expected snapshot dir removed after FinishApply")
	}

	// 2. Begin bridge -> mutate files & create iptv-mcast-iso -> Rollback restores all & deletes new file
	st2, err := m.BeginApplying("桥接与管理口配置", nil)
	if err != nil {
		t.Fatalf("Begin bridge failed: %v", err)
	}
	_ = os.WriteFile(filepath.Join(etcDir, "network"), []byte("mutated-network"), 0o644)
	_ = os.WriteFile(iptvInit, []byte("#!/bin/sh\n"), 0o755)
	_ = os.WriteFile(filepath.Join(sysfsDir, "l2br_epon_untagged"), []byte("N\n"), 0o644)

	if err := m.AbortApply(st2.Token); err != nil {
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

func TestPONWriteFailureRecovery(t *testing.T) {
	tmp := t.TempDir()
	snapBase := filepath.Join(tmp, "snaps")
	etcDir := filepath.Join(tmp, "etc", "config")
	initDir := filepath.Join(tmp, "etc", "init.d")
	sysfsDir := filepath.Join(tmp, "sysfs")
	for _, d := range []string{etcDir, initDir, sysfsDir} {
		_ = os.MkdirAll(d, 0o755)
	}
	_ = os.WriteFile(filepath.Join(etcDir, "pon"), []byte("orig-pon"), 0o644)

	var cmds []string
	var cmdMu sync.Mutex

	m := NewManager(false, false)
	m.SetPaths(snapBase, etcDir, filepath.Join(initDir, "iptv-mcast-iso"), sysfsDir)
	m.SetRunner(func(name string, args ...string) (string, error) {
		cmdMu.Lock()
		cmds = append(cmds, name+" "+strings.Join(args, " "))
		cmdMu.Unlock()
		return "", nil
	})

	st, err := m.BeginApplying("光口认证配置", nil)
	if err != nil {
		t.Fatalf("Begin failed: %v", err)
	}
	_ = os.WriteFile(filepath.Join(etcDir, "pon"), []byte("broken-pon"), 0o644)

	if err := m.AbortApply(st.Token); err != nil {
		t.Fatal(err)
	}
	if st := m.Status(); st != nil {
		t.Fatalf("rollback did not complete: %s", st.Phase)
	}
	got, _ := os.ReadFile(filepath.Join(etcDir, "pon"))
	if string(got) != "orig-pon" {
		t.Fatalf("expected pon restored after write failure, got %q", string(got))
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
	st, err := m.BeginApplying("SSH 访问与公钥配置", nil)
	if err != nil {
		t.Fatalf("Begin ssh failed: %v", err)
	}
	_ = os.WriteFile(filepath.Join(etcDir, "dropbear"), []byte("broken-dropbear"), 0o644)
	_ = os.WriteFile(authKeys, []byte("broken-key\n"), 0o644)
	if err := m.AbortApply(st.Token); err != nil {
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
	stAll, err := m.BeginApplying("导入完整配置", nil)
	if err != nil {
		t.Fatalf("Begin all failed: %v", err)
	}
	if err := m.AbortApply(stAll.Token); err != nil {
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
	if _, err := m.BeginApplying("ntp", nil); err == nil || m.Status() != nil {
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
	st, err := m.BeginApplying("ntp", nil)
	if err != nil {
		t.Fatal(err)
	}
	write(cfg, "changed")
	snap := filepath.Join(base, "snap", st.Token, "system")
	assertRetry := func(recoverConfig func(string) error) {
		t.Helper()
		if err := recoverConfig(st.Token); err == nil || m.Status() == nil || m.Status().Phase != "failed" {
			t.Fatal("failed rollback must keep pending")
		}
		if err := m.FinishApply(st.Token); err == nil {
			t.Fatal("must not finish failed rollback")
		}
		if _, err := m.BeginApplying("ssh", nil); err == nil {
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
	assertRetry(m.AbortApply)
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
	assertRetry(m.RetryRestore)
	if err := os.Remove(cfg); err != nil {
		t.Fatal(err)
	}
	m.SetRunner(func(name string, args ...string) (string, error) {
		if name == "/etc/init.d/sysntpd" {
			if _, err := m.BeginApplying("ssh", nil); err == nil {
				t.Fatal("must exclude writes during recovery")
			}
			if err := m.FinishApply(st.Token); err == nil {
				t.Fatal("must exclude completion during recovery")
			}
			return "", os.ErrPermission
		}
		return "", nil
	})
	assertRetry(m.RetryRestore)
	m.SetRunner(func(string, ...string) (string, error) { return "", nil })
	if err := m.RetryRestore(st.Token); err != nil || m.Status() != nil {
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
	if _, err := m.BeginApplying("ssh", nil); err == nil {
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
	if _, err := m.BeginApplying("ssh", nil); err == nil {
		t.Fatal("stale release dropped newer reservation")
	}
	next()
	st, err := m.BeginApplying("ssh", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.ReserveMaintenance(); err == nil {
		t.Fatal("maintenance during pending change")
	}
	if err := m.FinishApply(st.Token); err != nil {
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

func TestRuntimeFinishReleasesImmediately(t *testing.T) {
	m := NewManager(false, false)
	st, err := m.BeginRuntime("PHY", func() error {
		t.Error("unexpected undo")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if m.RetryRestore(st.Token) == nil {
		t.Fatal("accepted retry before failure")
	}
	if err := m.FinishApply(st.Token); err != nil || m.Status() != nil {
		t.Fatalf("expected immediate completion: %v", err)
	}
	if m.AbortApply(st.Token) == nil || m.RetryRestore(st.Token) == nil {
		t.Fatal("accepted stale token")
	}
}

func TestRuntimeRecoveryExcludesConcurrentChangesAndSupportsRetry(t *testing.T) {
	m := NewManager(false, false)
	entered, release := make(chan struct{}), make(chan struct{})
	attempts := 0
	st, err := m.BeginRuntime("PHY", func() error {
		attempts++
		if status := m.Status(); status == nil || status.Phase != "restoring" {
			t.Errorf("not restoring: %+v", status)
		}
		if attempts == 1 {
			close(entered)
			<-release
			return os.ErrPermission
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- m.AbortApply(st.Token) }()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("recovery callback blocked")
	}
	if m.FinishApply(st.Token) == nil || m.AbortApply(st.Token) == nil || m.RetryRestore(st.Token) == nil {
		t.Error("overlapping completion or recovery")
	}
	if _, err := m.BeginApplying("bridge", nil); err == nil {
		t.Error("accepted bridge change during recovery")
	}
	if _, err := m.BeginRuntime("PHY", func() error { return nil }); err == nil {
		t.Error("accepted runtime change during recovery")
	}
	if _, err := m.ReserveMaintenance(); err == nil {
		t.Error("accepted maintenance during recovery")
	}
	close(release)
	if err := <-done; !errors.Is(err, os.ErrPermission) {
		t.Fatalf("missing recovery error: %v", err)
	}
	if status := m.Status(); status == nil || status.Phase != "failed" || m.FinishApply(st.Token) == nil {
		t.Fatal("failed recovery released its reservation")
	}
	if _, err := m.ReserveMaintenance(); err == nil {
		t.Fatal("maintenance during failed recovery")
	}
	if m.AbortApply(st.Token) == nil || m.RetryRestore("wrong-token") == nil {
		t.Fatal("invalid retry accepted")
	}
	if err := m.RetryRestore(st.Token); err != nil || attempts != 2 || m.Status() != nil {
		t.Fatalf("retry failed: %v", err)
	}
}

func TestAllDomainRollbackRestoresAndCleansModemlabAndCpufreq(t *testing.T) {
	t.Run("restore_existing", func(t *testing.T) {
		base := t.TempDir()
		etcDir := filepath.Join(base, "etc", "config")
		initPath := filepath.Join(base, "etc", "init.d", "iptv-mcast-iso")
		if err := os.MkdirAll(etcDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(initPath), 0o755); err != nil {
			t.Fatal(err)
		}
		modemlabPath := filepath.Join(etcDir, "modemlab")
		cpufreqPath := filepath.Join(etcDir, "cpufreq")
		if err := os.WriteFile(modemlabPath, []byte("orig-modemlab\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(cpufreqPath, []byte("orig-cpufreq\n"), 0o640); err != nil {
			t.Fatal(err)
		}

		var cmds []string
		m := NewManager(false, false)
		m.SetPaths(filepath.Join(base, "snap"), etcDir, initPath, filepath.Join(base, "sys"))
		m.SetAuthKeysPath(filepath.Join(base, "etc", "dropbear", "authorized_keys"))
		m.SetRunner(func(name string, args ...string) (string, error) {
			cmd := name + " " + strings.Join(args, " ")
			cmds = append(cmds, cmd)
			if cmd == "uci changes modemlab" {
				return "modemlab.hardware.led_night_mode='1'\n", nil
			}
			if cmd == "uci changes cpufreq" {
				return "cpufreq.cpufreq.governor0='performance'\n", nil
			}
			return "", nil
		})

		st, err := m.BeginApplying("导入完整配置", nil)
		if err != nil {
			t.Fatal(err)
		}
		_ = os.WriteFile(modemlabPath, []byte("mutated-modemlab\n"), 0o644)
		_ = os.WriteFile(cpufreqPath, []byte("mutated-cpufreq\n"), 0o644)

		if err := m.AbortApply(st.Token); err != nil {
			t.Fatalf("AbortApply failed: %v", err)
		}
		if got, err := os.ReadFile(modemlabPath); err != nil || string(got) != "orig-modemlab\n" {
			t.Fatalf("modemlab not restored: %v %q", err, got)
		}
		if got, err := os.ReadFile(cpufreqPath); err != nil || string(got) != "orig-cpufreq\n" {
			t.Fatalf("cpufreq not restored: %v %q", err, got)
		}
		joined := strings.Join(cmds, "\n")
		for _, want := range []string{"uci revert modemlab", "uci revert cpufreq"} {
			if !strings.Contains(joined, want) {
				t.Fatalf("expected %q in rollback commands, got:\n%s", want, joined)
			}
		}
	})

	t.Run("remove_created_when_missing", func(t *testing.T) {
		base := t.TempDir()
		etcDir := filepath.Join(base, "etc", "config")
		initPath := filepath.Join(base, "etc", "init.d", "iptv-mcast-iso")
		if err := os.MkdirAll(etcDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(initPath), 0o755); err != nil {
			t.Fatal(err)
		}
		modemlabPath := filepath.Join(etcDir, "modemlab")
		cpufreqPath := filepath.Join(etcDir, "cpufreq")

		var cmds []string
		m := NewManager(false, false)
		m.SetPaths(filepath.Join(base, "snap"), etcDir, initPath, filepath.Join(base, "sys"))
		m.SetAuthKeysPath(filepath.Join(base, "etc", "dropbear", "authorized_keys"))
		m.SetRunner(func(name string, args ...string) (string, error) {
			cmd := name + " " + strings.Join(args, " ")
			cmds = append(cmds, cmd)
			if cmd == "uci changes modemlab" {
				return "modemlab.hardware.led_night_mode='1'\n", nil
			}
			if cmd == "uci changes cpufreq" {
				return "cpufreq.cpufreq.governor0='performance'\n", nil
			}
			return "", nil
		})

		st, err := m.BeginApplying("导入完整配置", nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(modemlabPath, []byte("new-modemlab\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(cpufreqPath, []byte("new-cpufreq\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		if err := m.AbortApply(st.Token); err != nil {
			t.Fatalf("AbortApply failed: %v", err)
		}
		if _, err := os.Stat(modemlabPath); !os.IsNotExist(err) {
			t.Fatalf("expected newly created modemlab removed on rollback, err=%v", err)
		}
		if _, err := os.Stat(cpufreqPath); !os.IsNotExist(err) {
			t.Fatalf("expected newly created cpufreq removed on rollback, err=%v", err)
		}
		joined := strings.Join(cmds, "\n")
		for _, want := range []string{"uci revert modemlab", "uci revert cpufreq"} {
			if !strings.Contains(joined, want) {
				t.Fatalf("expected %q for newly created config rollback, got:\n%s", want, joined)
			}
		}
	})
}
