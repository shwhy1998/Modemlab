package main

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

type firmwareImage struct {
	Path     string
	Data     []byte
	SHA256   string
	Verified bool
}

const (
	minBootImageSize = 1 << 20
	maxBootImageSize = 128 << 20
	// The NAND device has 256 MiB in total, including non-firmware partitions.
	maxUpgradeImageSize = 256 << 20
	maxFirmwareManifest = 1 << 20
	fitHeaderSize       = 40
)

func firmwareCandidate(name string, boot bool) bool {
	name = strings.ToLower(name)
	alias, kind, ext := "sysupgrade.bin", "sysupgrade", ".bin"
	if boot {
		alias, kind, ext = "test.itb", "initramfs", ".itb"
	}
	if name == alias {
		return true
	}
	_, suffix, found := strings.Cut(name, "f7005tv3")
	return found && strings.HasSuffix(suffix, ext) && strings.Contains(suffix, kind)
}

// selectFirmware takes an immutable snapshot of one image after checking all
// candidate copies and every firmware digest manifest in the search paths.
func (a *App) selectFirmware(boot bool) (*firmwareImage, error) {
	var candidates, manifests []string
	for _, dir := range a.searchDirs() {
		entries, err := os.ReadDir(dir)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("读取固件搜索目录 %s：%w", dir, err)
		}
		for _, entry := range entries {
			path := filepath.Join(dir, entry.Name())
			if firmwareCandidate(entry.Name(), boot) {
				candidates = append(candidates, path)
			}
			if strings.EqualFold(entry.Name(), "sha256sums.txt") {
				manifests = append(manifests, path)
			}
		}
	}
	if len(candidates) == 0 {
		if boot {
			return nil, fmt.Errorf("未找到 test.itb / *f7005tv3*initramfs*.itb")
		}
		return nil, fmt.Errorf("未找到 sysupgrade.bin / *f7005tv3*sysupgrade*.bin")
	}
	var firmwareManifests []firmwareManifest
	for _, path := range manifests {
		manifest, err := readFirmwareManifest(path)
		if err != nil {
			return nil, err
		}
		if manifest != nil {
			firmwareManifests = append(firmwareManifests, *manifest)
		}
	}
	var selected *firmwareImage
	for _, path := range candidates {
		image, err := readFirmwareImage(path, boot, selected == nil)
		if err != nil {
			return nil, err
		}
		for _, manifest := range firmwareManifests {
			if err := manifest.verify(image, boot); err != nil {
				return nil, err
			}
		}
		image.Verified = len(firmwareManifests) != 0
		if selected == nil {
			selected = image
			continue
		}
		if image.SHA256 != selected.SHA256 {
			return nil, fmt.Errorf("发现内容不同的同类固件，请仅保留所需版本：%s、%s", selected.Path, image.Path)
		}
	}
	return selected, nil
}

func openRegularFirmwareFile(path string, minSize, maxSize int64) (*os.File, os.FileInfo, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil, fmt.Errorf("不是普通文件")
	}
	if info.Size() < minSize || info.Size() > maxSize {
		return nil, nil, fmt.Errorf("文件大小 %d 字节超出允许范围 %d–%d", info.Size(), minSize, maxSize)
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	opened, err := file.Stat()
	if err != nil {
		file.Close()
		return nil, nil, err
	}
	if !opened.Mode().IsRegular() || !os.SameFile(info, opened) || opened.Size() != info.Size() || !opened.ModTime().Equal(info.ModTime()) {
		file.Close()
		return nil, nil, fmt.Errorf("文件在检查期间发生变化")
	}
	return file, opened, nil
}

func checkFirmwareFileEnd(file *os.File, info os.FileInfo) error {
	var extra [1]byte
	if n, err := file.Read(extra[:]); n != 0 || err != io.EOF {
		return fmt.Errorf("文件读取期间发生变化或读取失败")
	}
	current, err := file.Stat()
	if err != nil {
		return err
	}
	if current.Size() != info.Size() || !current.ModTime().Equal(info.ModTime()) {
		return fmt.Errorf("文件读取期间发生变化")
	}
	return nil
}

func readFirmwareImage(path string, boot, snapshot bool) (*firmwareImage, error) {
	minSize, maxSize := int64(1), int64(maxUpgradeImageSize)
	if boot {
		minSize, maxSize = minBootImageSize, maxBootImageSize
	}
	file, info, err := openRegularFirmwareFile(path, minSize, maxSize)
	if err != nil {
		return nil, fmt.Errorf("固件 %s：%w", path, err)
	}
	defer file.Close()
	hash := sha256.New()
	reader := io.TeeReader(file, hash)
	image := &firmwareImage{Path: path}
	if boot {
		var header [fitHeaderSize]byte
		if _, err := io.ReadFull(reader, header[:]); err != nil {
			return nil, fmt.Errorf("读取 FIT 头 %s：%w", path, err)
		}
		if err := validateFirmwareFITHeader(header[:], info.Size()); err != nil {
			return nil, fmt.Errorf("FIT 固件 %s：%w", path, err)
		}
		if snapshot {
			image.Data = make([]byte, info.Size())
			copy(image.Data, header[:])
			_, err = io.ReadFull(reader, image.Data[fitHeaderSize:])
		} else {
			_, err = io.CopyN(io.Discard, reader, info.Size()-fitHeaderSize)
		}
	} else if snapshot {
		image.Data = make([]byte, info.Size())
		_, err = io.ReadFull(reader, image.Data)
	} else {
		_, err = io.CopyN(io.Discard, reader, info.Size())
	}
	if err != nil {
		return nil, fmt.Errorf("读取固件 %s：%w", path, err)
	}
	if err := checkFirmwareFileEnd(file, info); err != nil {
		return nil, fmt.Errorf("固件 %s：%w", path, err)
	}
	image.SHA256 = hex.EncodeToString(hash.Sum(nil))
	return image, nil
}

func validateFirmwareFITHeader(header []byte, fileSize int64) error {
	if len(header) < fitHeaderSize || binary.BigEndian.Uint32(header) != 0xd00dfeed {
		return fmt.Errorf("无效的 FDT/FIT 魔数")
	}
	total := uint64(binary.BigEndian.Uint32(header[4:]))
	offStruct := uint64(binary.BigEndian.Uint32(header[8:]))
	offStrings := uint64(binary.BigEndian.Uint32(header[12:]))
	offReserve := uint64(binary.BigEndian.Uint32(header[16:]))
	version := binary.BigEndian.Uint32(header[20:])
	lastCompatibleVersion := binary.BigEndian.Uint32(header[24:])
	stringsSize := uint64(binary.BigEndian.Uint32(header[32:]))
	structSize := uint64(binary.BigEndian.Uint32(header[36:]))
	if total < fitHeaderSize || total > uint64(fileSize) || version < 17 || lastCompatibleVersion > 17 || lastCompatibleVersion > version ||
		offReserve < fitHeaderSize || offReserve%8 != 0 || offStruct%4 != 0 || offReserve+16 > offStruct ||
		structSize == 0 || offStruct+structSize > offStrings || stringsSize == 0 || offStrings+stringsSize > total {
		return fmt.Errorf("FDT/FIT 长度、版本或数据区偏移无效")
	}
	return nil
}

type firmwareManifest struct {
	path    string
	digests map[string]string
}

func readFirmwareManifest(path string) (*firmwareManifest, error) {
	file, info, err := openRegularFirmwareFile(path, 1, maxFirmwareManifest)
	if err != nil {
		return nil, fmt.Errorf("SHA256 清单 %s：%w", path, err)
	}
	defer file.Close()
	data := make([]byte, info.Size())
	if _, err := io.ReadFull(file, data); err != nil {
		return nil, fmt.Errorf("读取 SHA256 清单 %s：%w", path, err)
	}
	if err := checkFirmwareFileEnd(file, info); err != nil {
		return nil, fmt.Errorf("SHA256 清单 %s：%w", path, err)
	}
	manifest := &firmwareManifest{path: path, digests: make(map[string]string)}
	toolOnly := true
	for lineIndex, line := range strings.Split(strings.TrimPrefix(string(data), "\ufeff"), "\n") {
		line = strings.TrimSuffix(line, "\r")
		if line == "" {
			continue
		}
		if len(line) < 67 || line[64] != ' ' || (line[65] != ' ' && line[65] != '*') {
			return nil, fmt.Errorf("SHA256 清单 %s 第 %d 行格式错误", path, lineIndex+1)
		}
		if _, err := hex.DecodeString(line[:64]); err != nil {
			return nil, fmt.Errorf("SHA256 清单 %s 第 %d 行哈希无效", path, lineIndex+1)
		}
		name := strings.ToLower(line[66:])
		if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\:\x00") {
			return nil, fmt.Errorf("SHA256 清单 %s 第 %d 行文件名无效", path, lineIndex+1)
		}
		digest := strings.ToLower(line[:64])
		if previous, found := manifest.digests[name]; found && previous != digest {
			return nil, fmt.Errorf("SHA256 清单 %s 存在冲突的重复记录：%s", path, name)
		}
		manifest.digests[name] = digest
		switch name {
		case "flash-console-windows-amd64.exe", "mtd-env-tool-linux-arm64", "modemlab-linux-arm64":
		default:
			toolOnly = false
		}
	}
	if len(manifest.digests) == 0 {
		return nil, fmt.Errorf("SHA256 清单 %s 为空", path)
	}
	// Firmware and tool releases use filenames that differ only in case on Windows.
	if toolOnly {
		return nil, nil
	}
	return manifest, nil
}

func (m firmwareManifest) verify(image *firmwareImage, boot bool) error {
	name := strings.ToLower(filepath.Base(image.Path))
	alias := "sysupgrade.bin"
	if boot {
		alias = "test.itb"
	}
	var stageDigest string
	for entryName, digest := range m.digests {
		if !firmwareCandidate(entryName, boot) {
			continue
		}
		if stageDigest != "" && stageDigest != digest {
			return fmt.Errorf("SHA256 清单 %s 中存在内容不同的同类固件记录", m.path)
		}
		stageDigest = digest
	}
	if stageDigest == "" || (name != alias && m.digests[name] == "") {
		return fmt.Errorf("SHA256 清单 %s 缺少固件 %s 对应记录", m.path, name)
	}
	if stageDigest != image.SHA256 {
		return fmt.Errorf("固件 %s 与清单 %s 的 SHA256 不匹配", image.Path, m.path)
	}
	return nil
}
