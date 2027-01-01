package main

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
)

const handoffStart = "verifying sysupgrade tar file integrity\nThu Jan 1 08:52:41 CST 1970 upgrade: Commencing upgrade. Closing all shell sessions.\n"
const handoffDisconnect = `Command failed: ubus call system sysupgrade { "prefix": "\/tmp\/root", "path": "\/tmp\/sysupgrade.bin", "command": "\/lib\/upgrade\/do_stage2", "options": { "save_partitions": 1, "add_provisioning": 0 } } (Connection failed)`

func TestSysupgradeHandoff(t *testing.T) {
	if code, err := strconv.Atoi(os.Getenv("MODEMLAB_TEST_UBUS_EXIT")); err == nil {
		os.Exit(code)
	}
	exit := func(code int) error {
		t.Helper()
		cmd := exec.Command(os.Args[0], "-test.run=^TestSysupgradeHandoff$")
		cmd.Env = append(os.Environ(), "MODEMLAB_TEST_UBUS_EXIT="+strconv.Itoa(code))
		var e *exec.ExitError
		if !errors.As(cmd.Run(), &e) || e.ExitCode() != code {
			t.Fatal("could not simulate exit", code)
		}
		return e
	}
	const output = handoffStart + handoffDisconnect + "\n"
	ubusExit := exit(246)
	sshExit := exit(255)
	for _, err := range []error{nil, ubusExit, exit(10), sshExit} {
		for _, log := range []string{output, strings.ReplaceAll(output, "\n", "\r\n"), strings.ReplaceAll(output, "\\/", "/")} {
			if got := isExpectedSysupgradeResult(log, err); got != nil {
				t.Errorf("expected pending handoff for %q (%v), got %v", log, err, got)
			}
		}
	}
	for name, log := range map[string]string{
		"no start":         handoffDisconnect,
		"reversed":         handoffDisconnect + "\n" + handoffStart,
		"wrong call":       strings.Replace(output, "system sysupgrade", "system reboot", 1),
		"wrong path":       strings.Replace(output, "sysupgrade.bin", "other.bin", 1),
		"wrong command":    strings.Replace(output, "do_stage2", "other", 1),
		"truncated":        strings.TrimSuffix(output, ")\n"),
		"timeout":          strings.Replace(output, "Connection failed", "Request timed out", 1),
		"prior error":      "Image check failed.\n" + output,
		"subsequent error": output + "Firmware upgrade request failed (ubus status 10).\n",
		"duplicate":        output + handoffDisconnect,
	} {
		for _, err := range []error{nil, ubusExit, sshExit} {
			if got := isExpectedSysupgradeResult(log, err); got == nil || !strings.Contains(got.Error(), strings.TrimSpace(log)) {
				t.Errorf("%s: missing original error for %v: %v", name, err, got)
			}
		}
	}
	if isExpectedSysupgradeResult(handoffStart, ubusExit) == nil || isExpectedSysupgradeResult(output, exit(1)) == nil || isExpectedSysupgradeResult(output, io.ErrUnexpectedEOF) == nil {
		t.Error("unexpected exit or missing handoff evidence must not be accepted")
	}
}

func TestSysupgradeHandoffPending(t *testing.T) {
	const boot = "f69c26ac-418b-43d8-b175-e7d2288d4567"
	const probe = "MODEMLAB_BOOT " + boot + "\n" + `dev:    size   erasesize  name
mtd2: 00400000 00020000 "parameter tags"
mtd6: 01000000 00020000 "kernel"
mtd7: 0d800000 00020000 "ubi"
`
	for _, marker := range []string{"MODEMLAB_FORMATTED\n", "MODEMLAB_FORMATTED\r\n", "MODEMLAB_FORMAT_FAILED\n", ""} {
		run := func(_ string, stdin io.Reader) (string, error) {
			if stdin == nil {
				return probe, nil
			}
			return "MODEMLAB_FORMATTING\n" + marker + handoffStart + handoffDisconnect, nil
		}
		a := &App{step1OK: true}
		err := a.runUpgrade(run, strings.NewReader("image"), strings.Repeat("a", 64))
		expectPending := strings.TrimSpace(marker) == "MODEMLAB_FORMATTED"
		if (err == nil) != expectPending || a.upgradePending != boot || a.step1OK {
			t.Errorf("%q: err=%v pending=%q step1OK=%v", marker, err, a.upgradePending, a.step1OK)
		}
		last := a.logs[len(a.logs)-1]
		if expectPending && (last.Level != "WARN" || !strings.Contains(last.Msg, "待核实") || !strings.Contains(last.Msg, "自动重启")) {
			t.Errorf("missing pending verification notice: %v", last)
		}
		if retry := a.runStep3Sysupgrade(""); retry == nil || !strings.Contains(retry.Error(), "禁止重复刷写") {
			t.Fatalf("guard missing after %q: %v", marker, retry)
		}
	}
}
