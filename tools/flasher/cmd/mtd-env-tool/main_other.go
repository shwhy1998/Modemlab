//go:build !linux

package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "mtd-env-tool is a Linux SPI-NAND utility and must be cross-compiled with GOOS=linux GOARCH=arm64 CGO_ENABLED=0 for the F7005TV3.")
	os.Exit(2)
}
