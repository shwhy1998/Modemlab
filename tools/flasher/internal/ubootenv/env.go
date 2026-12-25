package ubootenv

import (
	"bytes"
	"crypto/md5"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/crc32"
	"net"
	"strings"
)

const (
	EnvOffset       = 0x280000
	EnvSize         = 0x20000
	Mtd1Size        = 0x300000
	DefaultServerIP = "192.168.1.100"

	F7005TV3MtdParts = "mtdparts=spi-nand0:256m@0x0(whole flash),3m@0x0(u-boot),2m@0x300000(others),4m@0x500000(parameter tags),4m@0x900000(wlan),8m@0xd00000(usercfg),2m@0x1500000(dbus),16m@0x1700000(kernel),216m@0x2700000(ubi),1m@0xff00000(bbt_reserved)"
	F7005TV3BootCmd  = "mtd read kernel 0x88000000; bootm 0x88000000#config-1; tftpboot 0x88000000 test.itb; bootm 0x88000000#config-1"
)

// ExtractStockEnv extracts and CRC-validates the 128 KiB U-Boot environment blob
// from either a raw 128 KiB env dump or a full 3 MiB mtd1_u-boot dump.
func ExtractStockEnv(raw []byte) ([]byte, error) {
	var src []byte
	switch len(raw) {
	case EnvSize:
		src = raw
	case Mtd1Size:
		src = raw[EnvOffset : EnvOffset+EnvSize]
	default:
		return nil, fmt.Errorf("invalid input size %d bytes: expected %d (env) or %d (mtd1)", len(raw), EnvSize, Mtd1Size)
	}

	out := make([]byte, EnvSize)
	copy(out, src)
	if _, _, err := ValidateEnvBlob(out); err != nil {
		return nil, err
	}
	return out, nil
}

// ValidateEnvBlob verifies blob length and little-endian IEEE CRC32 header.
// It returns (storedCRC, md5Hex, nil) when valid.
func ValidateEnvBlob(blob []byte) (uint32, string, error) {
	if len(blob) != EnvSize {
		return 0, "", fmt.Errorf("invalid env blob size %d bytes: expected %d", len(blob), EnvSize)
	}
	stored := binary.LittleEndian.Uint32(blob[:4])
	calc := crc32.ChecksumIEEE(blob[4:])
	if stored != calc {
		return 0, "", fmt.Errorf("env CRC32 mismatch: stored 0x%08x, calculated 0x%08x", stored, calc)
	}
	sum := md5.Sum(blob)
	return stored, hex.EncodeToString(sum[:]), nil
}

// ParseEnv parses a 128 KiB U-Boot env blob into ordered key/value pairs
// and returns (kvs, storedCRC, calcCRC, nil).
func ParseEnv(blob []byte) ([][2]string, uint32, uint32, error) {
	if len(blob) != EnvSize {
		return nil, 0, 0, fmt.Errorf("invalid env blob size %d bytes: expected %d", len(blob), EnvSize)
	}
	stored := binary.LittleEndian.Uint32(blob[:4])
	calc := crc32.ChecksumIEEE(blob[4:])

	var kvs [][2]string
	data := blob[4:]
	for len(data) > 0 {
		nul := bytes.IndexByte(data, 0)
		if nul < 0 {
			return nil, stored, calc, errors.New("env data is missing terminating NUL byte")
		}
		if nul == 0 {
			break
		}
		entry := string(data[:nul])
		data = data[nul+1:]
		eq := strings.IndexByte(entry, '=')
		if eq <= 0 {
			kvs = append(kvs, [2]string{entry, ""})
			continue
		}
		kvs = append(kvs, [2]string{entry[:eq], entry[eq+1:]})
	}
	return kvs, stored, calc, nil
}

// BuildEnv serializes ordered key/value pairs into a CRC-signed 128 KiB U-Boot env blob.
func BuildEnv(kvs [][2]string) ([]byte, error) {
	buf := make([]byte, EnvSize)
	pos := 4
	maxEnd := EnvSize - 1 // reserve final NUL terminator

	for _, kv := range kvs {
		k, v := kv[0], kv[1]
		if k == "" {
			return nil, errors.New("env key must not be empty")
		}
		if strings.IndexByte(k, '=') >= 0 {
			return nil, fmt.Errorf("env key %q must not contain '='", k)
		}
		if strings.IndexByte(k, 0) >= 0 || strings.IndexByte(v, 0) >= 0 {
			return nil, fmt.Errorf("env entry %q must not contain NUL bytes", k)
		}
		need := len(k) + 1 + len(v) + 1
		if pos+need > maxEnd {
			return nil, fmt.Errorf("env payload exceeds capacity (%d bytes)", EnvSize-4)
		}
		pos += copy(buf[pos:], k)
		buf[pos] = '='
		pos++
		pos += copy(buf[pos:], v)
		buf[pos] = 0
		pos++
	}

	crc := crc32.ChecksumIEEE(buf[4:])
	binary.LittleEndian.PutUint32(buf[:4], crc)
	return buf, nil
}

// BuildZWRTEnv preserves all existing variables from stockBlob in their original order
// while updating only serverip, mtdparts, and bootcmd for F7005TV3 ZWRT boot.
func BuildZWRTEnv(stockBlob []byte, serverIP string) ([]byte, error) {
	if _, _, err := ValidateEnvBlob(stockBlob); err != nil {
		return nil, err
	}
	ipStr := strings.TrimSpace(serverIP)
	if ipStr == "" {
		ipStr = DefaultServerIP
	}
	ip := net.ParseIP(ipStr)
	if ip == nil || ip.To4() == nil || strings.Contains(ipStr, ":") {
		return nil, fmt.Errorf("invalid IPv4 server IP %q", serverIP)
	}
	ipStr = ip.To4().String()

	kvs, _, _, err := ParseEnv(stockBlob)
	if err != nil {
		return nil, err
	}

	updatesOrder := [3][2]string{
		{"serverip", ipStr},
		{"mtdparts", F7005TV3MtdParts},
		{"bootcmd", F7005TV3BootCmd},
	}
	updates := map[string]string{
		"serverip": ipStr,
		"mtdparts": F7005TV3MtdParts,
		"bootcmd":  F7005TV3BootCmd,
	}
	applied := make(map[string]bool, 3)

	next := make([][2]string, 0, len(kvs)+3)
	for _, kv := range kvs {
		if newVal, ok := updates[kv[0]]; ok {
			if !applied[kv[0]] {
				next = append(next, [2]string{kv[0], newVal})
				applied[kv[0]] = true
			}
			continue
		}
		next = append(next, kv)
	}
	for _, u := range updatesOrder {
		if !applied[u[0]] {
			next = append(next, u)
		}
	}

	out, err := BuildEnv(next)
	if err != nil {
		return nil, err
	}
	if _, _, err := ValidateEnvBlob(out); err != nil {
		return nil, err
	}
	return out, nil
}
