package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

type firmwareInfo struct {
	Name     string `json:"name"`
	Size     int    `json:"size"`
	SHA256   string `json:"sha256"`
	Verified bool   `json:"verified"`
	Error    string `json:"error,omitempty"`
}

type firmwareCache struct {
	mu            sync.Mutex
	key           string
	boot, upgrade firmwareInfo
}

func describeFirmware(image *firmwareImage, err error) firmwareInfo {
	if err != nil {
		return firmwareInfo{Error: err.Error()}
	}
	return firmwareInfo{Name: filepath.Base(image.Path), Size: len(image.Data), SHA256: image.SHA256, Verified: image.Verified}
}

// Cache only display metadata across UI polls. Actions always reopen, validate
// and compare an immutable snapshot to the digest confirmed by the user.
func (a *App) firmwareStatus() (firmwareInfo, firmwareInfo) {
	c := &a.fwCache
	c.mu.Lock()
	defer c.mu.Unlock()
	var key strings.Builder
	key.WriteString("files")
	for _, dir := range a.searchDirs() {
		entries, err := os.ReadDir(dir)
		if err != nil {
			fmt.Fprintf(&key, "%q:%v;", dir, err)
			continue
		}
		for _, entry := range entries {
			n := entry.Name()
			if !firmwareCandidate(n, true) && !firmwareCandidate(n, false) && !strings.EqualFold(n, "sha256sums.txt") {
				continue
			}
			info, err := entry.Info()
			fmt.Fprintf(&key, "%q:%v;", filepath.Join(dir, n), err)
			if err == nil {
				fmt.Fprintf(&key, "%d:%d:%d;", info.Mode(), info.Size(), info.ModTime().UnixNano())
			}
		}
	}
	if c.key != key.String() {
		c.boot = describeFirmware(a.selectFirmware(true))
		c.upgrade = describeFirmware(a.selectFirmware(false))
		c.key = key.String()
	}
	return c.boot, c.upgrade
}

func (a *App) confirmFirmware(boot bool, expected string) (*firmwareImage, error) {
	img, err := a.selectFirmware(boot)
	if err != nil || img.SHA256 != expected {
		a.fwCache.mu.Lock()
		a.fwCache.key = ""
		a.fwCache.mu.Unlock()
		if err != nil {
			return nil, err
		}
		return nil, errors.New("固件已改变或缺少确认摘要，请刷新页面后重新核对")
	}
	a.logf("INFO", "已选定 %s (%d B, SHA256=%s)", filepath.Base(img.Path), len(img.Data), img.SHA256)
	return img, nil
}

func (a *App) tftpPayload(name string, tr *fileTransfer) ([]byte, error) {
	if tr != nil {
		if path := a.resolveTFTPFile(name, tr); path != "" {
			return os.ReadFile(path)
		}
	} else if firmwareCandidate(name, true) && !strings.ContainsAny(name, "/\\") {
		a.mu.Lock()
		image := a.pinnedBoot
		a.mu.Unlock()
		if image == nil {
			var err error
			image, err = a.selectFirmware(true)
			if err != nil {
				return nil, err
			}
		}
		if strings.EqualFold(name, "test.itb") || strings.EqualFold(name, filepath.Base(image.Path)) {
			return image.Data, nil
		}
	}
	return nil, errors.New("文件未授权或不存在")
}
