package main

import (
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Each attempt runs in a fresh shell and may use a fresh console. Replaying
// an earlier successful probe simulates a competitor losing the mkdir race.
func TestUpgradeDeviceGuard(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil && runtime.GOOS == "windows" {
		sh = filepath.Join(os.Getenv("ProgramFiles"), "Git", "bin", "sh.exe")
		_, err = os.Stat(sh)
	}
	if err != nil {
		t.Skip("requires a POSIX shell")
	}
	const boot = "f69c26ac-418b-43d8-b175-e7d2288d4567"
	const bootFile = "proc/sys/kernel/random/boot_id"
	const commands = `
ubidetach() { exit 2; }
ubiformat() {
	echo format >>trace
	[ "$scenario" != fail ]
}
sysupgrade() {
	if [ "$1" = -T ]; then
		[ "$scenario" != reject ]
	else
		echo 'Commencing upgrade. Closing all shell sessions.'
	fi
}
`
	for _, scenario := range []string{"success", "fail", "disconnect", "reject"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			write := func(name, data string) {
				p := filepath.Join(dir, name)
				if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(data), 0600); err != nil {
					t.Fatal(err)
				}
			}
			write(bootFile, boot+"\n")
			write("proc/mtd", `dev:    size   erasesize  name
mtd2: 00400000 00020000 "parameter tags"
mtd6: 01000000 00020000 "kernel"
mtd7: 0d800000 00020000 "ubi"
`)
			write("proc/mounts", "rootfs / rootfs rw 0 0\ntmpfs /tmp tmpfs rw 0 0\n")
			write("tmp/sysinfo/board_name", "zte,f7005tv3\n")
			write("sys/class/ubi/version", "1\n")
			write("trace", "")
			var probe string
			stale := false
			run := func(script string, stdin io.Reader) (string, error) {
				if stale && stdin == nil {
					return probe, nil
				}
				script = strings.NewReplacer("/tmp/", "./tmp/", "/proc/", "./proc/", "/sys/class/", "./sys/class/", "-c /dev/mtd7", "-c /dev/null").Replace(script)
				cmd := exec.Command(sh, "-c", commands+script)
				cmd.Dir, cmd.Stdin = dir, stdin
				cmd.Env = append(os.Environ(), "scenario="+scenario)
				out, err := cmd.CombinedOutput()
				if stdin == nil && err == nil {
					probe = string(out)
				}
				if stdin != nil && scenario == "disconnect" {
					return "", io.ErrUnexpectedEOF
				}
				return string(out), err
			}
			attempt := func(a *App, image string) error {
				return a.runUpgrade(run, strings.NewReader(image), fmt.Sprintf("%x", sha256.Sum256([]byte(image))))
			}
			a := new(App)
			err := attempt(a, "original")
			if (err == nil) != (scenario == "success") {
				t.Fatalf("first attempt: %v", err)
			}
			if scenario == "reject" {
				if a.upgradePending != "" || !strings.Contains(err.Error(), "未格式化") {
					t.Fatalf("preflight was not retryable: pending=%q, err=%v", a.upgradePending, err)
				}
				scenario = "success"
				if err := attempt(a, "original"); err != nil {
					t.Fatalf("retry after rejected preflight: %v", err)
				}
			}
			if a.upgradePending != boot {
				t.Fatalf("missing local guard: %q", a.upgradePending)
			}
			scenario = "success"
			for _, stale = range []bool{false, true} {
				b := new(App)
				if err := attempt(b, "replacement"); err == nil || b.upgradePending != boot || !strings.Contains(err.Error(), "阻止") {
					t.Fatalf("stale probe=%t: pending=%q, err=%v", stale, b.upgradePending, err)
				}
			}
			for name, want := range map[string]string{"tmp/sysupgrade.bin": "original", "trace": "format\n"} {
				if got, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(got) != want {
					t.Fatalf("%s = %q (%v), want %q", name, got, err, want)
				}
			}
			stale = false
			write(bootFile, "a69c26ac-418b-43d8-b175-e7d2288d4567\n")
			if err := attempt(new(App), "new boot"); err != nil {
				t.Fatalf("new boot refused: %v", err)
			}
		})
	}
}
