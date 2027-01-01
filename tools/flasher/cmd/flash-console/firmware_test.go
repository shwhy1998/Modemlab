package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	testNativeBoot    = "zwrt-zte-zx279133-zte_f7005tv3-initramfs.itb"
	testNativeUpgrade = "zwrt-zte-zx279133-zte_f7005tv3-squashfs-sysupgrade.bin"
)

func firmwareTestFIT(marker byte) []byte {
	data := make([]byte, minBootImageSize)
	for index, value := range []uint32{0xd00dfeed, 80, 56, 72, 40, 17, 16, 0, 8, 16} {
		binary.BigEndian.PutUint32(data[4*index:], value)
	}
	data[len(data)-1] = marker
	return data
}

func firmwareTestWrite(t *testing.T, base, name string, data []byte) string {
	t.Helper()
	path := filepath.Join(base, name)
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func firmwareTestDigest(name string, data []byte) string {
	return fmt.Sprintf("%x  %s\n", sha256.Sum256(data), name)
}

func TestFirmwareCandidate(t *testing.T) {
	for _, tc := range []struct {
		name string
		boot bool
		want bool
	}{
		{"TEST.ITB", true, true},
		{testNativeBoot, true, true},
		{"zwrt-f7005tv3-kernel.itb", true, false},
		{"initramfs-f7005tv3.itb", true, false},
		{"zwrt-f7005mv3-initramfs.itb", true, false},
		{"sysupgrade.bin", true, false},
		{"sysupgrade.bin", false, true},
		{strings.ToUpper(testNativeUpgrade), false, true},
		{"other-sysupgrade.bin", false, false},
		{testNativeBoot, false, false},
	} {
		if got := firmwareCandidate(tc.name, tc.boot); got != tc.want {
			t.Errorf("firmwareCandidate(%q, %v) = %v, want %v", tc.name, tc.boot, got, tc.want)
		}
	}
}

func TestFirmwareSelectIdenticalCopiesAndSnapshot(t *testing.T) {
	base := t.TempDir()
	a := &App{baseDir: base}
	image := firmwareTestFIT(1)
	first := firmwareTestWrite(t, base, "test.itb", image)
	firmwareTestWrite(t, base, filepath.Join("firmware", testNativeBoot), image)
	firmwareTestWrite(t, base, "zwrt-f7005tv3-kernel.itb", []byte("ignored"))
	got, err := a.selectFirmware(true)
	if err != nil {
		t.Fatal(err)
	}
	if got.Path != first || !bytes.Equal(got.Data, image) || got.SHA256 != fmt.Sprintf("%x", sha256.Sum256(image)) || got.Verified {
		t.Fatalf("incorrect firmware snapshot: path=%q sha256=%q verified=%v", got.Path, got.SHA256, got.Verified)
	}
	firmwareTestWrite(t, base, "test.itb", firmwareTestFIT(2))
	if !bytes.Equal(got.Data, image) {
		t.Fatal("selected snapshot changed after source file changed")
	}
	if _, err := a.selectFirmware(true); err == nil || !strings.Contains(err.Error(), "内容不同") {
		t.Fatalf("conflicting boot candidates accepted: %v", err)
	}
	firmwareTestWrite(t, base, "sysupgrade.bin", []byte("upgrade"))
	firmwareTestWrite(t, base, filepath.Join("firmware", testNativeUpgrade), []byte("other upgrade"))
	if _, err := a.selectFirmware(false); err == nil || !strings.Contains(err.Error(), "内容不同") {
		t.Fatalf("conflicting upgrade candidates accepted: %v", err)
	}
}

func TestFirmwareInvalidCandidate(t *testing.T) {
	for _, tc := range []struct {
		name string
		boot bool
		data []byte
		dir  bool
	}{
		{name: "empty boot", boot: true},
		{name: "short boot", boot: true, data: []byte{0xd0, 0x0d, 0xfe, 0xed}},
		{name: "incorrect magic", boot: true, data: make([]byte, minBootImageSize)},
		{name: "incorrect FDT length", boot: true, data: func() []byte {
			data := firmwareTestFIT(1)
			binary.BigEndian.PutUint32(data[4:], uint32(len(data)+1))
			return data
		}()},
		{name: "incorrect FDT offset", boot: true, data: func() []byte {
			data := firmwareTestFIT(1)
			binary.BigEndian.PutUint32(data[12:], 44)
			return data
		}()},
		{name: "empty upgrade"},
		{name: "directory candidate", boot: true, dir: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := t.TempDir()
			name := "sysupgrade.bin"
			if tc.boot {
				name = "test.itb"
			}
			if tc.dir {
				if err := os.Mkdir(filepath.Join(base, name), 0755); err != nil {
					t.Fatal(err)
				}
			} else {
				firmwareTestWrite(t, base, name, tc.data)
			}
			a := &App{baseDir: base}
			if _, err := a.selectFirmware(tc.boot); err == nil {
				t.Fatal("invalid candidate accepted")
			}
		})
	}
}

func TestFirmwareManifestRootAndAlias(t *testing.T) {
	base := t.TempDir()
	a := &App{baseDir: base}
	boot := firmwareTestFIT(1)
	upgrade := []byte("device checks this with sysupgrade -T")
	firmwareTestWrite(t, base, filepath.Join("firmware", "test.itb"), boot)
	firmwareTestWrite(t, base, filepath.Join("firmware", "sysupgrade.bin"), upgrade)
	manifest := firmwareTestDigest(testNativeBoot, boot) + firmwareTestDigest("test.itb", boot) + firmwareTestDigest(testNativeUpgrade, upgrade)
	firmwareTestWrite(t, base, "Sha256Sums.txt", []byte(strings.ReplaceAll(manifest, "\n", "\r\n")))
	toolManifest := firmwareTestDigest("flash-console-windows-amd64.exe", []byte("tool")) + firmwareTestDigest("mtd-env-tool-linux-arm64", []byte("tool"))
	firmwareTestWrite(t, base, filepath.Join("tools", "SHA256SUMS.txt"), []byte("\ufeff"+strings.ReplaceAll(toolManifest, "  ", " *")))
	for _, boot := range []bool{true, false} {
		got, err := a.selectFirmware(boot)
		if err != nil || !got.Verified {
			t.Fatalf("firmware manifest not verified (boot=%v): %v", boot, err)
		}
	}
}

func TestFirmwareToolManifestDoesNotVerifyFirmware(t *testing.T) {
	base := t.TempDir()
	a := &App{baseDir: base}
	firmwareTestWrite(t, base, "test.itb", firmwareTestFIT(1))
	firmwareTestWrite(t, base, "SHA256SUMS.txt", []byte(firmwareTestDigest("flash-console-windows-amd64.exe", []byte("tool"))))
	got, err := a.selectFirmware(true)
	if err != nil || got.Verified {
		t.Fatalf("tool-only manifest should permit unverified firmware: verified=%v err=%v", err == nil && got.Verified, err)
	}
}

func TestFirmwareManifestRejectsInvalidOrMissingRecords(t *testing.T) {
	boot := firmwareTestFIT(1)
	other := firmwareTestFIT(2)
	for _, tc := range []struct {
		name     string
		manifest string
	}{
		{"empty", ""},
		{"malformed", "invalid test.itb\n"},
		{"bad hex", strings.Repeat("z", 64) + "  test.itb\n"},
		{"missing boot", firmwareTestDigest(testNativeUpgrade, []byte("upgrade"))},
		{"wrong digest", firmwareTestDigest("test.itb", other)},
		{"duplicate mismatch", firmwareTestDigest("test.itb", boot) + firmwareTestDigest("TEST.ITB", other)},
		{"same kind mismatch", firmwareTestDigest("test.itb", boot) + firmwareTestDigest(testNativeBoot, other)},
		{"unrelated unknown record", firmwareTestDigest("unrelated.bin", []byte("unknown"))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := t.TempDir()
			a := &App{baseDir: base}
			firmwareTestWrite(t, base, filepath.Join("firmware", "test.itb"), boot)
			firmwareTestWrite(t, base, "sha256sums.txt", []byte(tc.manifest))
			if _, err := a.selectFirmware(true); err == nil {
				t.Fatal("invalid firmware manifest accepted")
			}
		})
	}
}
