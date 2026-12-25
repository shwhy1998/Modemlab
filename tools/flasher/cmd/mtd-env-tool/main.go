//go:build linux

package main

import (
	"bytes"
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"os"
	"syscall"
	"unsafe"

	"modemlab/tools/flasher/internal/ubootenv"
)

const (
	mtdDevice     = "/dev/mtd1"
	expectEraseSz = ubootenv.EnvSize

	// Linux arm64 <uapi/mtd/mtd-abi.h> ioctl constants
	ioctlMemGetInfo     = 0x80204D01 // _IOR('M', 1, struct mtd_info_user)
	ioctlMemErase       = 0x40084D02 // _IOW('M', 2, struct erase_info_user)
	ioctlMemGetBadBlock = 0x40084D0B // _IOW('M', 11, int64)
)

type mtdInfoUser struct {
	Type      uint8
	_         [3]byte
	Flags     uint32
	Size      uint32
	EraseSize uint32
	WriteSize uint32
	OobSize   uint32
	Padding   uint64
}

type eraseInfoUser struct {
	Start  uint32
	Length uint32
}

func ioctl(fd uintptr, req uintptr, arg unsafe.Pointer) error {
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, req, uintptr(arg))
	if errno != 0 {
		return errno
	}
	return nil
}

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintf(os.Stderr, "usage: %s <env_image_128k.bin | --check>\n", os.Args[0])
		os.Exit(2)
	}

	if os.Args[1] == "--check" {
		f, err := os.Open(mtdDevice)
		if err != nil {
			fmt.Fprintf(os.Stderr, "open %s failed: %v\n", mtdDevice, err)
			os.Exit(1)
		}
		defer f.Close()
		var info mtdInfoUser
		if err := ioctl(f.Fd(), ioctlMemGetInfo, unsafe.Pointer(&info)); err != nil {
			fmt.Fprintf(os.Stderr, "MEMGETINFO failed: %v\n", err)
			os.Exit(1)
		}
		buf := make([]byte, ubootenv.EnvSize)
		n, err := f.ReadAt(buf, ubootenv.EnvOffset)
		if err != nil || n != ubootenv.EnvSize {
			fmt.Fprintf(os.Stderr, "read failed: n=%d err=%v\n", n, err)
			os.Exit(1)
		}
		sum := md5.Sum(buf)
		fmt.Printf("CHECK_OK size=0x%x erasesize=0x%x writesize=0x%x flags=0x%x md5=%s\n",
			info.Size, info.EraseSize, info.WriteSize, info.Flags, hex.EncodeToString(sum[:]))
		return
	}

	imgPath := os.Args[1]
	data, err := os.ReadFile(imgPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "read input %s failed: %v\n", imgPath, err)
		os.Exit(1)
	}
	storedCRC, wantMD5Hex, err := ubootenv.ValidateEnvBlob(data)
	if err != nil {
		fmt.Fprintf(os.Stderr, "invalid env image %s: %v\n", imgPath, err)
		os.Exit(1)
	}

	f, err := os.OpenFile(mtdDevice, os.O_RDWR|syscall.O_SYNC, 0)
	if err != nil {
		fmt.Fprintf(os.Stderr, "open RW %s failed: %v\n", mtdDevice, err)
		os.Exit(1)
	}
	defer f.Close()

	var info mtdInfoUser
	if err := ioctl(f.Fd(), ioctlMemGetInfo, unsafe.Pointer(&info)); err != nil {
		fmt.Fprintf(os.Stderr, "MEMGETINFO failed: %v\n", err)
		os.Exit(1)
	}
	if info.Size != ubootenv.Mtd1Size || info.EraseSize != expectEraseSz {
		fmt.Fprintf(os.Stderr, "unexpected mtd1 geometry: size=0x%x erasesize=0x%x\n", info.Size, info.EraseSize)
		os.Exit(1)
	}

	var off64 int64 = ubootenv.EnvOffset
	r1, _, errno := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), ioctlMemGetBadBlock, uintptr(unsafe.Pointer(&off64)))
	if errno != 0 {
		fmt.Fprintf(os.Stderr, "MEMGETBADBLOCK failed: %v\n", errno)
		os.Exit(1)
	}
	if r1 != 0 {
		fmt.Fprintf(os.Stderr, "ABORT: block at 0x%x is marked BAD!\n", ubootenv.EnvOffset)
		os.Exit(1)
	}

	eraseReq := eraseInfoUser{Start: ubootenv.EnvOffset, Length: ubootenv.EnvSize}
	if err := ioctl(f.Fd(), ioctlMemErase, unsafe.Pointer(&eraseReq)); err != nil {
		fmt.Fprintf(os.Stderr, "MEMERASE 0x%x+0x%x failed: %v\n", ubootenv.EnvOffset, ubootenv.EnvSize, err)
		os.Exit(1)
	}

	step := int(info.WriteSize)
	if step <= 0 || ubootenv.EnvSize%step != 0 {
		step = 2048
	}
	for off := 0; off < ubootenv.EnvSize; off += step {
		n, err := f.WriteAt(data[off:off+step], int64(ubootenv.EnvOffset+off))
		if err != nil || n != step {
			fmt.Fprintf(os.Stderr, "write failed at +0x%x: n=%d err=%v\n", off, n, err)
			os.Exit(1)
		}
	}

	readback := make([]byte, ubootenv.EnvSize)
	n, err := f.ReadAt(readback, ubootenv.EnvOffset)
	if err != nil || n != ubootenv.EnvSize {
		fmt.Fprintf(os.Stderr, "readback failed: n=%d err=%v\n", n, err)
		os.Exit(1)
	}
	gotMD5 := md5.Sum(readback)
	if !bytes.Equal(readback, data) {
		fmt.Fprintf(os.Stderr, "READBACK MISMATCH: want=%s got=%s\n",
			wantMD5Hex, hex.EncodeToString(gotMD5[:]))
		os.Exit(1)
	}

	fmt.Printf("WRITE_OK md5=%s crc32=0x%08x\n", hex.EncodeToString(gotMD5[:]), storedCRC)
}
