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

// Run the actual probe and apply in separate shells. Plain files stand in
// for /proc links so the fixture also works on Windows without symlink rights.
func TestUBIHealth(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil && runtime.GOOS == "windows" {
		sh = filepath.Join(os.Getenv("ProgramFiles"), "Git", "bin", "sh.exe")
		_, err = os.Stat(sh)
	}
	if err != nil {
		t.Skip("requires a POSIX shell")
	}
	const boot = "f69c26ac-418b-43d8-b175-e7d2288d4567"
	const mtd = `dev:    size   erasesize  name
mtd2: 00400000 00020000 "parameter tags"
mtd6: 01000000 00020000 "kernel"
mtd7: 0d800000 00020000 "ubi"
`
	const daemon = "/usr/sbin/ubihealthd"
	const argv = daemon + "\x00-f\x00-d\x00/dev/ubi0\x00"
	const commands = `
readlink() { cat "$1"; }
sleep() {
	echo wait >>trace
	if [ "$scenario" = delayed ]; then mv proc/3340 stopped; fi
}
service_stub() {
	echo "$1" >>trace
	if [ "$1" = start ]; then [ "$scenario" != restart-fail ]; return; fi
	case "$scenario" in
		stuck|delayed) return 0 ;;
		stop-fail) return 1 ;;
	esac
	mv proc/3340 stopped || exit 2
	case "$scenario" in
		interrupted) exit 82 ;;
		remapped) echo 6 >sys/class/ubi/ubi0/mtd_num ;;
		reboot) echo changed >proc/sys/kernel/random/boot_id ;;
		layout) echo changed >>proc/mtd ;;
		image) echo changed >>tmp/sysupgrade.bin ;;
		mounted|restart-fail) echo 'ubi0:data /mnt ubifs rw 0 0' >>proc/mounts ;;
	esac
	return 0
}
ubidetach() {
	echo detach >>trace
	[ "$scenario" != detach-fail ] || return 1
	mv sys/class/ubi/ubi0 detached || exit 2
	if [ "$scenario" = after-detach ]; then echo changed >>proc/mtd; fi
}
ubiformat() { echo format >>trace; }
sysupgrade() {
	printf '%s\n' "$1" >>trace
	if [ "$1" = -T ]; then
		case "$scenario" in
			incompatible) return 1 ;;
			new-owner) echo /dev/mtd7 >proc/3340/fd/5 ;;
			reappeared) if [ -d stopped ]; then mv stopped proc/3340; fi ;;
		esac
	else
		echo 'Commencing upgrade. Closing all shell sessions.'
	fi
}
`
	const ok = "-T stop -T detach format -n"
	for _, tc := range []struct{ name, trace, message string }{
		{"success", ok, ""},
		{"delayed", "-T stop wait -T detach format -n", ""},
		{"wrong-exe", "", "busy"},
		{"wrong-device", "", "busy"},
		{"extra-args", "", "busy"},
		{"no-service", "", "service unavailable"},
		{"wrong-mapping", "", "busy"},
		{"another-device", "", "multiple UBI"},
		{"another-daemon", "", "multiple ubihealthd"},
		{"another-owner", "", "busy"},
		{"volume", "", "busy"},
		{"raw", "", "busy"},
		{"incompatible", "-T", "sysupgrade -T"},
		{"new-owner", "-T", "busy"},
		{"stop-fail", "-T stop", "未重复启动"},
		{"stuck", "-T stop wait wait wait wait wait", "busy"},
		{"mounted", "-T stop start", "flash mounted"},
		{"restart-fail", "-T stop start", "ubihealthd 恢复失败"},
		{"image", "-T stop start", "SHA256 mismatch"},
		{"reboot", "-T stop", "ubihealthd 未恢复"},
		{"remapped", "-T stop", "ubihealthd 未恢复"},
		{"layout", "-T stop start", "SHA256 mismatch"},
		{"reappeared", "-T stop -T", "busy"},
		{"detach-fail", "-T stop -T detach start", "ubidetach"},
		{"after-detach", "-T stop -T detach", "ubihealthd 未恢复"},
		{"interrupted", "-T stop start", "已请求恢复"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			write := func(file, content string) {
				name := filepath.Join(dir, file)
				if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(name, []byte(content), 0700); err != nil {
					t.Fatal(err)
				}
			}
			trace := func() string {
				data, err := os.ReadFile(filepath.Join(dir, "trace"))
				if err != nil {
					t.Fatal(err)
				}
				return strings.Join(strings.Fields(string(data)), " ")
			}
			write("trace", "")
			write("proc/sys/kernel/random/boot_id", boot+"\n")
			write("proc/mtd", mtd)
			write("proc/mounts", "rootfs / rootfs rw 0 0\n")
			write("tmp/sysinfo/board_name", "zte,f7005tv3\n")
			write("sys/class/ubi/ubi0/mtd_num", "7\n")
			write("proc/3340/fd/4", "/dev/ubi0")
			write("proc/3340/fd/9", "/dev/null")
			write("proc/3340/exe", daemon)
			write("proc/3340/cmdline", argv)
			if tc.name != "no-service" {
				write("service", "#!/bin/sh\nexit 2\n")
			}
			switch tc.name {
			case "wrong-exe":
				write("proc/3340/exe", "/tmp/ubihealthd")
			case "wrong-device":
				write("proc/3340/cmdline", strings.Replace(argv, "ubi0", "ubi1", 1))
			case "extra-args":
				write("proc/3340/cmdline", argv+"-i\x0060\x00")
			case "wrong-mapping":
				write("sys/class/ubi/ubi0/mtd_num", "6\n")
			case "another-device":
				write("sys/class/ubi/ubi1/mtd_num", "6\n")
			case "another-daemon":
				write("proc/4100/exe", daemon)
			case "another-owner":
				write("proc/4100/fd/5", "/dev/ubi0")
			case "volume":
				write("proc/3340/fd/5", "/dev/ubi0_1")
			case "raw":
				write("proc/3340/fd/5", "/dev/mtd7ro")
			}
			run := func(script string, stdin io.Reader) (string, error) {
				script = strings.NewReplacer(
					"/tmp/", "./tmp/", "/proc/", "./proc/", "/sys/class/", "./sys/class/",
					"-c /dev/mtd7", "-c /dev/null", `-c "$fd"`, `-f "$fd"`,
					"-x /etc/init.d/ubihealthd", "-x ./service", "/etc/init.d/ubihealthd", "service_stub",
				).Replace(script)
				cmd := exec.Command(sh, "-c", commands+script)
				cmd.Dir, cmd.Stdin = dir, stdin
				cmd.Env = append(os.Environ(), "scenario="+tc.name)
				out, err := cmd.CombinedOutput()
				if stdin == nil && (trace() != "" || (err == nil && string(out) != "MODEMLAB_BOOT "+boot+"\n"+mtd)) {
					t.Fatalf("probe trace=%q output=%q", trace(), out)
				}
				return string(out), err
			}
			a := new(App)
			err := a.runUpgrade(run, strings.NewReader("abc"), fmt.Sprintf("%x", sha256.Sum256([]byte("abc"))))
			if trace() != tc.trace || (err == nil) != (tc.message == "") || (err != nil && !strings.Contains(err.Error(), tc.message)) {
				t.Fatalf("trace=%q err=%v, want %q and %q", trace(), err, tc.trace, tc.message)
			}
			pending := err == nil || tc.name == "interrupted"
			_, statErr := os.Stat(filepath.Join(dir, "tmp/.modemlab-upgrade-"+boot))
			if pending != (a.upgradePending == boot) || pending != (statErr == nil) {
				t.Fatalf("expected pending=%v, local=%q guard=%v", pending, a.upgradePending, statErr)
			}
		})
	}
}
