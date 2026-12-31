package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"modemlab/tools/flasher/internal/ubootenv"
)

func buildGenEnvBinary(t *testing.T) string {
	t.Helper()
	name := "gen-env-test"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	bin := filepath.Join(t.TempDir(), name)
	cmd := exec.Command("go", "build", "-o", bin, ".")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build gen-env failed: %v\n%s", err, out)
	}
	return bin
}

func TestGenEnvBackupProtectionAndRerun(t *testing.T) {
	bin := buildGenEnvBinary(t)
	workDir := t.TempDir()
	inDir := t.TempDir()

	stockA, err := ubootenv.BuildEnv([][2]string{
		{"baudrate", "115200"},
		{"ipaddr", "192.168.1.1"},
		{"ethaddr", "00:11:22:33:44:55"},
	})
	if err != nil {
		t.Fatal(err)
	}
	stockB, err := ubootenv.BuildEnv([][2]string{
		{"baudrate", "115200"},
		{"ipaddr", "192.168.1.1"},
		{"ethaddr", "00:11:22:33:44:66"},
	})
	if err != nil {
		t.Fatal(err)
	}

	inA := filepath.Join(inDir, "stock_a.bin")
	inB := filepath.Join(inDir, "stock_b.bin")
	if err := os.WriteFile(inA, stockA, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(inB, stockB, 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. Initial generation for device A succeeds.
	cmd := exec.Command(bin, "-in", inA, "-out-dir", workDir, "-server-ip", "192.168.1.100")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("initial gen-env failed: %v\n%s", err, out)
	}

	stockOut := filepath.Join(workDir, "backup", "env_stock.bin")
	finalOut := filepath.Join(workDir, "env_final.bin")
	gotStock, err := os.ReadFile(stockOut)
	if err != nil || !bytes.Equal(gotStock, stockA) {
		t.Fatalf("stock backup mismatch: err=%v", err)
	}
	gotFinal, err := os.ReadFile(finalOut)
	if err != nil {
		t.Fatal(err)
	}
	if err := ubootenv.ValidateFinalEnv(stockA, gotFinal, "192.168.1.100"); err != nil {
		t.Fatalf("initial final env invalid: %v", err)
	}

	// 2. Device B in the same workDir must be rejected and leave device A files untouched.
	cmd = exec.Command(bin, "-in", inB, "-out-dir", workDir, "-server-ip", "192.168.1.100")
	if out, err := cmd.CombinedOutput(); err == nil {
		t.Fatalf("expected error for different device in same out-dir, got success:\n%s", out)
	}
	afterStock, _ := os.ReadFile(stockOut)
	afterFinal, _ := os.ReadFile(finalOut)
	if !bytes.Equal(afterStock, stockA) || !bytes.Equal(afterFinal, gotFinal) {
		t.Fatalf("device A files were modified after device B rejection")
	}

	// 3. Re-running device A with a new server IP succeeds while preserving stockA.
	cmd = exec.Command(bin, "-in", inA, "-out-dir", workDir, "-server-ip", "192.168.1.150")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("rerun with new server-ip failed: %v\n%s", err, out)
	}
	newFinal, err := os.ReadFile(finalOut)
	if err != nil {
		t.Fatal(err)
	}
	if err := ubootenv.ValidateFinalEnv(stockA, newFinal, "192.168.1.150"); err != nil {
		t.Fatalf("updated final env invalid: %v", err)
	}
}
