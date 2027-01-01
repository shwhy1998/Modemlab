package main

import (
	"bufio"
	"bytes"
	"crypto/md5"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"modemlab/tools/flasher/internal/ubootenv"
)

func TestEnvPrecheckAcrossPCIP(t *testing.T) {
	const oldIP, newIP = "192.168.1.100", "192.168.1.123"
	stock, err := ubootenv.BuildEnv([][2]string{{"baudrate", "115200"}, {"ipaddr", "192.168.1.1"}})
	if err != nil {
		t.Fatal(err)
	}
	other, err := ubootenv.BuildEnv([][2]string{{"baudrate", "115200"}, {"ipaddr", "192.168.1.2"}})
	if err != nil {
		t.Fatal(err)
	}
	derive := func(src []byte, ip string) []byte {
		t.Helper()
		derived, err := ubootenv.BuildZWRTEnv(src, ip)
		if err != nil {
			t.Fatal(err)
		}
		return derived
	}
	oldFinal := derive(stock, oldIP)
	newFinal := derive(stock, newIP)
	otherFinal := derive(other, oldIP)
	tampered := bytes.Clone(oldFinal)
	tampered[len(tampered)-1] = 1
	binary.LittleEndian.PutUint32(tampered[:4], crc32.ChecksumIEEE(tampered[4:]))
	corrupt := bytes.Clone(oldFinal)
	corrupt[0] ^= 1
	for _, mode := range []string{"write", "restore"} {
		t.Run(mode, func(t *testing.T) {
			for _, tt := range []struct {
				name        string
				current     []byte
				snapshot    []byte
				wantReads   int
				wantSuccess bool
			}{
				{"stock", stock, nil, 1, true},
				{"new-IP", newFinal, nil, 1, true},
				{"old-IP", oldFinal, oldFinal, 2, true},
				{"other-stock", other, other, 2, false},
				{"other-derived", otherFinal, otherFinal, 2, false},
				{"CRC-valid-tampered-padding", tampered, tampered, 2, false},
				{"CRC-corrupt", corrupt, corrupt, 2, false},
				{"MD5-mismatch", otherFinal, oldFinal, 2, false},
				{"short-snapshot", oldFinal, oldFinal[:64], 2, false},
				{"missing-MD5", nil, nil, 1, false},
			} {
				t.Run(tt.name, func(t *testing.T) {
					commands := make(chan []string, 1)
					tc := shellPair(t, func(r *bufio.Reader, c net.Conn) {
						var got []string
						defer func() { commands <- got }()
						line, err := r.ReadString('\n')
						if err != nil {
							return
						}
						got = append(got, line)
						if tt.current != nil {
							fmt.Fprintf(c, "%x  /tmp/env_precheck.bin\r\n", md5.Sum(tt.current))
						}
						fmt.Fprint(c, "0:DONE_MARK_8787\r\n")
						line, err = r.ReadString('\n')
						if err != nil {
							return
						}
						got = append(got, line)
						fmt.Fprintf(c, "%s\r\nENV_BEGIN\r\n%s\r\nENV_END_0\r\nDONE_MARK_8787\r\n", line, base64.StdEncoding.EncodeToString(tt.snapshot))
					})
					var err error
					if mode == "write" {
						err = tc.precheckWriteEnv(stock, newFinal, newIP)
					} else {
						err = tc.precheckRestoreEnv(stock, newIP)
					}
					tc.conn.Close()
					got := <-commands
					if (err == nil) != tt.wantSuccess || len(got) != tt.wantReads {
						t.Fatalf("success=%v, commands=%d, err=%v", err == nil, len(got), err)
					}
					if !strings.Contains(got[0], "mtd_debug read /dev/mtd1 0x280000 0x20000 /tmp/env_precheck.bin && md5sum /tmp/env_precheck.bin") {
						t.Fatal("snapshot must read the exact environment region and record its MD5")
					}
					if len(got) == 2 && !strings.Contains(got[1], "base64 /tmp/env_precheck.bin") {
						t.Fatal("fallback must use the same snapshot through the current shell")
					}
				})
			}
		})
	}
	// Invalid local targets must be rejected even without a live connection.
	tc := &TelnetClient{}
	for _, tt := range []struct{ backup, final []byte }{
		{stock, oldFinal},
		{stock, otherFinal},
		{[]byte("bad"), newFinal},
		{stock, other},
	} {
		if err := tc.precheckWriteEnv(tt.backup, tt.final, newIP); err == nil {
			t.Fatal("accepted an invalid backup or conversion for a new write")
		}
	}
	if err := tc.precheckRestoreEnv(newFinal, newIP); err == nil {
		t.Fatal("accepted a converted environment as a factory restore source")
	}
}

func TestTFTPRRQOACKTimeoutSendsNoData(t *testing.T) {
	app := &App{baseDir: t.TempDir(), pcIP: "127.0.0.1", modemIP: "127.0.0.1"}
	if err := os.WriteFile(filepath.Join(app.baseDir, "test.itb"), firmwareTestFIT(4), 0600); err != nil {
		t.Fatal(err)
	}
	client, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	done := make(chan struct{})
	go func() {
		defer close(done)
		app.handleTFTPRRQ(client.LocalAddr().(*net.UDPAddr), "test.itb", map[string]string{"blksize": "1024"})
	}()
	_ = client.SetReadDeadline(time.Now().Add(13 * time.Second))
	buf := make([]byte, 1600)
	retries := 0
	for {
		n, _, err := client.ReadFromUDP(buf)
		if err != nil {
			if ne, ok := err.(net.Error); !ok || !ne.Timeout() {
				t.Fatal(err)
			}
			break
		}
		if n < 2 || binary.BigEndian.Uint16(buf[:2]) != 6 || !bytes.Contains(buf[2:n], []byte("blksize\x001024\x00")) {
			t.Fatal("unexpected packet sent before ACK 0")
		}
		retries++
		// Deliberately drop every ACK 0.
	}
	if retries != 5 {
		t.Fatalf("got %d OACK packets, expected 5", retries)
	}
	select {
	case <-done:
	default:
		t.Fatal("transfer did not terminate after OACK retries")
	}
}
