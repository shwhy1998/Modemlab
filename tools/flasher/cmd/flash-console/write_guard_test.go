package main

import (
	"bufio"
	"bytes"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWriteGuard(t *testing.T) {
	const boot = "01234567-89ab-cdef-0123-456789abcdef"
	const sum = "0123456789abcdef0123456789abcdef"
	const other = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	for _, tc := range []struct {
		scenario             string
		restore, pending, ok bool
		writes               int
	}{
		{"success", false, false, true, 1},
		{"already-target", false, false, true, 0},
		{"wrong-boot", false, false, false, 0},
		{"incompatible-writer", false, false, false, 0},
		{"prior-marker", false, true, false, 0},
		{"disconnect", false, true, false, 1},
		{"missing-write-ok", false, true, false, 1},
		{"bad-readback", false, true, false, 1},
		{"confirm-failed", false, true, false, 1},
		{"still-busy", true, true, false, 0},
		{"restore", true, false, true, 1},
		{"already-stock", true, false, true, 0},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			a := &App{envPending: tc.restore}
			done := make(chan int, 1)
			client := shellPair(t, func(r *bufio.Reader, c net.Conn) {
				writes := 0
				defer func() { done <- writes }()
				for {
					cmd, err := r.ReadString('\n')
					if err != nil {
						return
					}
					cmd, _, _ = strings.Cut(cmd, "; rc=")
					answer, status := "", 0
					switch {
					case strings.HasPrefix(cmd, "cat /proc/sys/kernel/random/boot_id"):
						answer = boot
						if tc.scenario == "wrong-boot" {
							answer = "10000000" + boot[8:]
						}
					case cmd == "/tmp/mtd_env_tool --idle":
						answer = "IDLE_OK"
						if tc.scenario == "still-busy" {
							status = 1
						}
						if tc.scenario == "incompatible-writer" {
							answer = "old tool"
						}
					case strings.HasPrefix(cmd, "mkdir "):
						if tc.scenario == "prior-marker" {
							status = 1
						}
					case strings.HasPrefix(cmd, "/tmp/mtd_env_tool /tmp/env_") && strings.HasSuffix(cmd, " "+sum):
						writes++
						if tc.scenario == "disconnect" {
							return
						}
						answer = "WRITER_LOCKED\r\nWRITE_OK md5=" + sum + " crc32=0"
						if tc.scenario == "missing-write-ok" {
							answer = "WRITER_LOCKED"
						}
					case strings.Contains(cmd, "mtd_debug read"):
						digest := sum
						if tc.scenario == "bad-readback" || (tc.scenario != "already-stock" && tc.scenario != "already-target" && writes == 0) {
							digest = other
						}
						answer = digest + "  " + envPrecheckPath
					case cmd == "/tmp/mtd_env_tool --confirm "+sum:
						answer = "CONFIRM_OK"
						if tc.scenario == "confirm-failed" {
							status = 1
						}
					default:
						t.Errorf("unexpected command: %q", cmd)
						return
					}
					fmt.Fprintf(c, "%s\r\n%d:DONE_MARK_8787\r\n", answer, status)
				}
			})
			name := "env_final.bin"
			if tc.restore {
				name = "env_stock.bin"
			}
			err := a.writeAndVerify(client, boot, name, sum, tc.restore)
			client.conn.Close()
			n := <-done
			if (err == nil) != tc.ok || a.envPending != tc.pending || n != tc.writes {
				t.Fatalf("err=%v pending=%v writes=%d", err, a.envPending, n)
			}
		})
	}
}

func TestPendingBlocksRepeatRequests(t *testing.T) {
	for _, upgrade := range []bool{false, true} {
		a := &App{envPending: !upgrade, step1OK: true}
		paths := []string{"step0/prepare-env", "step1/write-env", "step2/reboot", "step3/sysupgrade"}
		if upgrade {
			a.markUpgradePending("boot")
			paths = append(paths, "step1/restore-env")
		}
		h := a.handler()
		for _, p := range paths {
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/"+p, nil))
			if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "待核查") || a.busy {
				t.Fatalf("%s escaped pending guard: %s", p, w.Body)
			}
		}
	}
}

func TestPinnedBootAndConfirmedDigest(t *testing.T) {
	a := &App{baseDir: t.TempDir()}
	first := firmwareTestFIT(1)
	firmwareTestWrite(t, a.baseDir, "test.itb", first)
	boot, _ := a.firmwareStatus()
	if boot.Verified || boot.Size != len(first) || boot.Name != "test.itb" {
		t.Fatal(boot)
	}
	selected, err := a.confirmFirmware(true, boot.SHA256)
	if err != nil {
		t.Fatal(err)
	}
	a.pinnedBoot = selected
	firmwareTestWrite(t, a.baseDir, "test.itb", firmwareTestFIT(2))
	if _, err := a.confirmFirmware(true, boot.SHA256); err == nil {
		t.Fatal("stale confirmation accepted")
	}
	data, err := a.tftpPayload("test.itb", nil)
	if err != nil || !bytes.Equal(data, first) {
		t.Fatal("TFTP lost its pinned image", err)
	}
	if err := a.stopTFTP(); err != nil {
		t.Fatal(err)
	}
	next, _ := a.firmwareStatus()
	if next.SHA256 == boot.SHA256 || next.SHA256 == "" {
		t.Fatal("stale status")
	}
	firmwareTestWrite(t, a.baseDir, "sha256sums.txt", []byte(firmwareTestDigest("test.itb", first)))
	invalid, _ := a.firmwareStatus()
	if invalid.SHA256 != "" || invalid.Error == "" {
		t.Fatal("invalid manifest ignored")
	}
}
