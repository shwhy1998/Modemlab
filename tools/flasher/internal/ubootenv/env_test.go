package ubootenv

import (
	"bytes"
	"strings"
	"testing"
)

func TestBuildParseValidateRoundTrip(t *testing.T) {
	input := [][2]string{
		{"baudrate", "115200"},
		{"ipaddr", "192.168.1.1"},
		{"ethaddr", "02:00:00:00:00:01"},
		{"bootdelay", "3"},
	}
	blob, err := BuildEnv(input)
	if err != nil {
		t.Fatalf("BuildEnv failed: %v", err)
	}
	if len(blob) != EnvSize {
		t.Fatalf("expected size %d, got %d", EnvSize, len(blob))
	}

	stored, md5Hex, err := ValidateEnvBlob(blob)
	if err != nil {
		t.Fatalf("ValidateEnvBlob failed: %v", err)
	}
	if len(md5Hex) != 32 {
		t.Fatalf("expected 32-char md5 hex, got %q", md5Hex)
	}

	got, parsedStored, parsedCalc, err := ParseEnv(blob)
	if err != nil {
		t.Fatalf("ParseEnv failed: %v", err)
	}
	if parsedStored != stored || parsedCalc != stored {
		t.Fatalf("CRC mismatch: validate=0x%08x stored=0x%08x calc=0x%08x", stored, parsedStored, parsedCalc)
	}
	if len(got) != len(input) {
		t.Fatalf("expected %d keys, got %d", len(input), len(got))
	}
	for i := range input {
		if got[i] != input[i] {
			t.Fatalf("index %d: got %v, want %v", i, got[i], input[i])
		}
	}
}

func TestValidateEnvBlobErrors(t *testing.T) {
	if _, _, err := ValidateEnvBlob([]byte("short")); err == nil {
		t.Fatalf("expected error for wrong size")
	}

	blob, err := BuildEnv([][2]string{{"a", "1"}})
	if err != nil {
		t.Fatal(err)
	}
	blob[10] ^= 0xff
	if _, _, err := ValidateEnvBlob(blob); err == nil {
		t.Fatalf("expected error for corrupted CRC")
	}
}

func TestExtractStockEnv(t *testing.T) {
	envBlob, err := BuildEnv([][2]string{
		{"baudrate", "115200"},
		{"ipaddr", "192.168.1.1"},
	})
	if err != nil {
		t.Fatal(err)
	}

	// 128 KiB direct dump
	got128, err := ExtractStockEnv(envBlob)
	if err != nil {
		t.Fatalf("ExtractStockEnv(128KiB) failed: %v", err)
	}
	if !bytes.Equal(got128, envBlob) {
		t.Fatalf("128KiB extracted blob differs from input")
	}

	// 3 MiB mtd1 dump with env placed at EnvOffset
	mtd1 := make([]byte, Mtd1Size)
	copy(mtd1[EnvOffset:EnvOffset+EnvSize], envBlob)
	gotMtd, err := ExtractStockEnv(mtd1)
	if err != nil {
		t.Fatalf("ExtractStockEnv(3MiB) failed: %v", err)
	}
	if !bytes.Equal(gotMtd, envBlob) {
		t.Fatalf("3MiB extracted blob differs from embedded env")
	}

	// Invalid size
	if _, err := ExtractStockEnv(make([]byte, EnvSize-1)); err == nil {
		t.Fatalf("expected error for invalid dump size")
	}
}

func TestBuildZWRTEnvPreservesStockKeys(t *testing.T) {
	stock := [][2]string{
		{"baudrate", "115200"},
		{"ethaddr", "02:00:00:00:00:02"},
		{"ipaddr", "192.168.1.1"},
		{"serverip", "192.168.1.2"},
		{"bootcmd", "old_boot"},
	}
	stockBlob, err := BuildEnv(stock)
	if err != nil {
		t.Fatal(err)
	}

	// Empty serverIP falls back to DefaultServerIP
	outDefault, err := BuildZWRTEnv(stockBlob, "")
	if err != nil {
		t.Fatalf("BuildZWRTEnv default failed: %v", err)
	}
	kvs, stored, calc, err := ParseEnv(outDefault)
	if err != nil {
		t.Fatalf("ParseEnv output failed: %v", err)
	}
	if stored != calc {
		t.Fatalf("output CRC mismatch: 0x%08x != 0x%08x", stored, calc)
	}

	wantOrder := []string{"baudrate", "ethaddr", "ipaddr", "serverip", "bootcmd", "mtdparts"}
	if len(kvs) != len(wantOrder) {
		t.Fatalf("expected %d keys, got %d: %v", len(wantOrder), len(kvs), kvs)
	}
	m := make(map[string]string, len(kvs))
	for i, kv := range kvs {
		if kv[0] != wantOrder[i] {
			t.Fatalf("order[%d]: got %q, want %q", i, kv[0], wantOrder[i])
		}
		m[kv[0]] = kv[1]
	}
	if m["baudrate"] != "115200" || m["ethaddr"] != "02:00:00:00:00:02" || m["ipaddr"] != "192.168.1.1" {
		t.Fatalf("stock keys were not preserved: %v", m)
	}
	if m["serverip"] != DefaultServerIP {
		t.Fatalf("expected serverip=%q, got %q", DefaultServerIP, m["serverip"])
	}
	if m["mtdparts"] != F7005TV3MtdParts {
		t.Fatalf("unexpected mtdparts: %q", m["mtdparts"])
	}
	if m["bootcmd"] != F7005TV3BootCmd {
		t.Fatalf("unexpected bootcmd: %q", m["bootcmd"])
	}

	// Invalid serverIP rejected
	for _, bad := range []string{"not-an-ip", "999.1.1.1", "::1"} {
		if _, err := BuildZWRTEnv(stockBlob, bad); err == nil {
			t.Fatalf("expected error for invalid serverIP %q", bad)
		}
	}
}

func TestBuildEnvOverflow(t *testing.T) {
	big := strings.Repeat("A", EnvSize)
	if _, err := BuildEnv([][2]string{{"big", big}}); err == nil {
		t.Fatalf("expected overflow error from BuildEnv")
	}
}
