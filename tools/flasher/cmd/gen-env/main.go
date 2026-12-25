package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"modemlab/tools/flasher/internal/ubootenv"
)

func main() {
	inPath := flag.String("in", "", "path to 3 MiB mtd1_u-boot.bin or 128 KiB env_stock.bin")
	outDir := flag.String("out-dir", ".", "output directory for backup/env_stock.bin and env_final.bin")
	serverIP := flag.String("server-ip", ubootenv.DefaultServerIP, "TFTP server IPv4 address for bootcmd recovery")
	flag.Parse()

	if *inPath == "" {
		fmt.Fprintln(os.Stderr, "error: -in is required")
		flag.Usage()
		os.Exit(2)
	}

	raw, err := os.ReadFile(*inPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: read input: %v\n", err)
		os.Exit(1)
	}

	stockBlob, err := ubootenv.ExtractStockEnv(raw)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: extract stock env: %v\n", err)
		os.Exit(1)
	}
	stockCRC, stockMD5, err := ubootenv.ValidateEnvBlob(stockBlob)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: validate stock env: %v\n", err)
		os.Exit(1)
	}

	finalBlob, err := ubootenv.BuildZWRTEnv(stockBlob, *serverIP)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: build zwrt env: %v\n", err)
		os.Exit(1)
	}
	finalCRC, finalMD5, err := ubootenv.ValidateEnvBlob(finalBlob)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: validate final env: %v\n", err)
		os.Exit(1)
	}

	backupDir := filepath.Join(*outDir, "backup")
	if err := os.MkdirAll(backupDir, 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "error: create backup dir: %v\n", err)
		os.Exit(1)
	}
	stockOut := filepath.Join(backupDir, "env_stock.bin")
	if existing, err := os.ReadFile(stockOut); err != nil || !bytes.Equal(existing, stockBlob) {
		if err := os.WriteFile(stockOut, stockBlob, 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "error: write %s: %v\n", stockOut, err)
			os.Exit(1)
		}
	}

	finalOut := filepath.Join(*outDir, "env_final.bin")
	if err := os.WriteFile(finalOut, finalBlob, 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "error: write %s: %v\n", finalOut, err)
		os.Exit(1)
	}

	printSummary("stock", stockOut, stockBlob, stockCRC, stockMD5)
	printSummary("final", finalOut, finalBlob, finalCRC, finalMD5)
}

func printSummary(label, path string, data []byte, crc uint32, md5Hex string) {
	sum256 := sha256.Sum256(data)
	fmt.Printf("[%s] %s size=%d crc32=0x%08x md5=%s sha256=%s\n",
		label, path, len(data), crc, md5Hex, hex.EncodeToString(sum256[:]))
}
