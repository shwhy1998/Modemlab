package ubootenv

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ValidateStockEnv rejects malformed environments and known ZWRT markers,
// including partial conversions. A first dump cannot prove factory provenance.
func ValidateStockEnv(stock []byte) error {
	if _, _, err := ValidateEnvBlob(stock); err != nil {
		return err
	}
	kvs, _, _, err := ParseEnv(stock)
	if err != nil {
		return err
	}
	if len(kvs) == 0 {
		return errors.New("empty stock environment")
	}
	pos := 4
	for _, kv := range kvs {
		// ParseEnv tolerates a missing '='; reserializing such an entry
		// would change a variable outside the three permitted updates.
		if stock[pos+len(kv[0])] != '=' {
			return errors.New("malformed stock environment entry")
		}
		pos += len(kv[0]) + len(kv[1]) + 2
		switch kv[0] {
		case "mtdparts":
			if strings.Contains(kv[1], "16m@0x1700000(kernel)") ||
				strings.Contains(kv[1], "216m@0x2700000(ubi)") {
				return errors.New("ZWRT partition layout cannot be used as stock")
			}
		case "bootcmd":
			if strings.Contains(kv[1], "test.itb") || strings.Contains(kv[1], "0x88000000#config-1") ||
				strings.Contains(kv[1], "mtd read kernel 0x88000000") {
				return errors.New("ZWRT boot command cannot be used as stock")
			}
		}
	}
	if pos >= len(stock) || stock[pos] != 0 {
		return errors.New("missing stock environment terminator")
	}
	return nil
}

// ValidateFinalEnv checks every byte against a fresh build for this host.
func ValidateFinalEnv(stock, final []byte, serverIP string) error {
	if err := ValidateStockEnv(stock); err != nil {
		return err
	}
	want, err := BuildZWRTEnv(stock, serverIP)
	if err != nil {
		return errors.New("cannot derive ZWRT environment for this server IP")
	}
	if !bytes.Equal(want, final) {
		return errors.New("environment does not match the stock backup and server IP")
	}
	return nil
}

// ValidateDeviceEnv also allows a previous exact conversion using the IPv4
// address in the device dump. Use ValidateFinalEnv for new writes.
func ValidateDeviceEnv(stock, current []byte) error {
	if bytes.Equal(stock, current) {
		return ValidateStockEnv(stock)
	}
	kvs, _, _, err := ParseEnv(current)
	if err != nil {
		return err
	}
	for _, kv := range kvs {
		if kv[0] == "serverip" {
			return ValidateFinalEnv(stock, current, kv[1])
		}
	}
	return errors.New("device environment differs from the stock backup")
}

// EnsureStockBackup returns the original bytes, never a converted device dump.
// An unreadable or unrelated existing backup blocks use of this directory.
func EnsureStockBackup(path string, current []byte) ([]byte, error) {
	info, err := os.Lstat(path)
	if err == nil {
		if !info.Mode().IsRegular() || info.Size() != EnvSize {
			return nil, errors.New("invalid stock backup file")
		}
		stock, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		if err := ValidateDeviceEnv(stock, current); err != nil {
			return nil, fmt.Errorf("cannot reuse stock backup; verify the device and working directory: %w", err)
		}
		return stock, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if err := ValidateStockEnv(current); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	tmp, err := stageEnv(path, current)
	if err != nil {
		return nil, err
	}
	defer os.Remove(tmp)
	// Link publishes the complete file without replacing a concurrent backup.
	// Filesystems without hard links still require exclusive creation.
	if err := os.Link(tmp, path); err != nil {
		if errors.Is(err, os.ErrExist) {
			return nil, err
		}
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return nil, err
		}
		if err := writeAndClose(f, current); err != nil {
			return nil, err
		}
	}
	return bytes.Clone(current), nil
}

// WriteFinalEnv replaces the output entry without truncating any linked backup.
func WriteFinalEnv(path string, stock, final []byte, serverIP string) error {
	if err := ValidateFinalEnv(stock, final, serverIP); err != nil {
		return err
	}
	tmp, err := stageEnv(path, final)
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	return os.Rename(tmp, path)
}

func stageEnv(path string, data []byte) (string, error) {
	f, err := os.CreateTemp(filepath.Dir(path), ".env-*")
	if err != nil {
		return "", err
	}
	if err := writeAndClose(f, data); err != nil {
		os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

func writeAndClose(f *os.File, data []byte) error {
	_, err := f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	return errors.Join(err, f.Close())
}
