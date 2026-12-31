package ubootenv

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func fixtureStock(t *testing.T, label string) []byte {
	t.Helper()
	stock, err := BuildEnv([][2]string{{"label", label}, {"bootcmd", "original"}, {"baudrate", "115200"}})
	if err != nil {
		t.Fatal(err)
	}
	return stock
}

func fixtureFinal(t *testing.T, stock []byte, ip string) []byte {
	t.Helper()
	final, err := BuildZWRTEnv(stock, ip)
	if err != nil {
		t.Fatal(err)
	}
	return final
}

func assertContents(t *testing.T, path string, want []byte) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("unexpected contents at %s (read error %v)", path, err)
	}
}

func TestEnsureStockBackup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "backup", "env_stock.bin")
	stock, other := fixtureStock(t, "A"), fixtureStock(t, "B")
	final := fixtureFinal(t, stock, "192.0.2.1")
	if _, err := EnsureStockBackup(path, final); err == nil {
		t.Fatal("saved final as stock")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("unexpected initial file: %v", err)
	}
	for _, current := range [][]byte{stock, stock, final} {
		got, err := EnsureStockBackup(path, current)
		if err != nil || !bytes.Equal(got, stock) {
			t.Fatalf("failed to recover stock: %v", err)
		}
		assertContents(t, path, stock)
	}
	for _, current := range [][]byte{other, fixtureFinal(t, other, ""), nil} {
		if _, err := EnsureStockBackup(path, current); err == nil {
			t.Fatal("allowed unrelated or invalid device")
		}
		assertContents(t, path, stock)
	}
}

func TestBackupFailsClosed(t *testing.T) {
	stock := fixtureStock(t, "A")
	badCRC := bytes.Clone(stock)
	badCRC[0] ^= 1
	empty, err := BuildEnv(nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][]byte{nil, empty, badCRC, fixtureFinal(t, stock, "")} {
		path := filepath.Join(t.TempDir(), "env_stock.bin")
		if err := os.WriteFile(path, bad, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := EnsureStockBackup(path, stock); err == nil {
			t.Fatal("accepted bad backup")
		}
		assertContents(t, path, bad)
	}
	if _, err := EnsureStockBackup(t.TempDir(), stock); err == nil {
		t.Fatal("accepted directory as backup")
	}
}

func TestConcurrentFirstBackup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "env_stock.bin")
	start := make(chan struct{})
	type result struct {
		data []byte
		err  error
	}
	done := make(chan result, 2)
	for _, stock := range [][]byte{fixtureStock(t, "A"), fixtureStock(t, "B")} {
		go func() {
			<-start
			_, err := EnsureStockBackup(path, stock)
			done <- result{stock, err}
		}()
	}
	close(start)
	first, second := <-done, <-done
	if (first.err == nil) == (second.err == nil) {
		t.Fatalf("expected one successful backup, got errors %v, %v", first.err, second.err)
	}
	if first.err != nil {
		first = second
	}
	assertContents(t, path, first.data)
}

func TestRejectPartialConversionAsStock(t *testing.T) {
	for _, kv := range [][2]string{
		{"bootcmd", "tftpboot 0x88000000 test.itb"},
		{"bootcmd", "bootm 0x88000000#config-1"},
		{"mtdparts", F7005TV3MtdParts},
	} {
		partial, err := BuildEnv([][2]string{kv})
		if err != nil {
			t.Fatal(err)
		}
		if ValidateStockEnv(partial) == nil {
			t.Fatalf("accepted partial conversion of %s", kv[0])
		}
	}
}

func TestValidateStrictDerivation(t *testing.T) {
	stock := fixtureStock(t, "A")
	final := fixtureFinal(t, stock, "")
	if err := ValidateFinalEnv(stock, final, DefaultServerIP); err != nil {
		t.Fatal(err)
	}
	if ValidateFinalEnv(stock, final, "192.0.2.1") == nil || ValidateFinalEnv(final, final, "") == nil {
		t.Fatal("accepted stale address or non-stock base")
	}
	for _, field := range [][2]string{
		{"bootcmd", "tftpboot 0x88000000 test.itb; bootm 0x88000000#config-1"},
		{"mtdparts", "wrong"}, {"label", "B"}, {"serverip", "invalid"},
	} {
		kvs, _, _, err := ParseEnv(final)
		if err != nil {
			t.Fatal(err)
		}
		for i := range kvs {
			if kvs[i][0] == field[0] {
				kvs[i] = field
			}
		}
		modified, err := BuildEnv(kvs)
		if err != nil {
			t.Fatal(err)
		}
		if ValidateStockEnv(modified) == nil || ValidateFinalEnv(stock, modified, "") == nil || ValidateDeviceEnv(stock, modified) == nil {
			t.Fatalf("accepted altered %s", field[0])
		}
	}
}

func TestWriteFinalEnvDoesNotWriteThroughHardLink(t *testing.T) {
	dir := t.TempDir()
	path, out := filepath.Join(dir, "env_stock.bin"), filepath.Join(dir, "env_final.bin")
	stock := fixtureStock(t, "A")
	final := fixtureFinal(t, stock, "")
	if err := os.WriteFile(path, stock, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(path, out); err != nil {
		t.Skipf("hard links unavailable: %v", err)
	}
	if err := WriteFinalEnv(out, stock, final, "192.0.2.1"); err == nil {
		t.Fatal("wrote stale final")
	}
	assertContents(t, out, stock)
	if err := WriteFinalEnv(out, stock, final, ""); err != nil {
		t.Fatal(err)
	}
	assertContents(t, path, stock)
	assertContents(t, out, final)
}
