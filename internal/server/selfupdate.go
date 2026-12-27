package server

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const (
	defaultMaxSelfUpdateBytes     int64 = 24 << 20 // 24 MiB
	defaultSelfUpdateStagePath          = "/tmp/modemlab-selfupdate.new"
	defaultSelfUpdateTargetPath         = "/usr/bin/modemlab"
	defaultSelfUpdateRestartDelay       = 400 * time.Millisecond
)

type SelfUpdateResponse struct {
	OK         bool   `json:"ok"`
	Mock       bool   `json:"mock"`
	Version    string `json:"version"`
	SHA256     string `json:"sha256"`
	SizeBytes  int64  `json:"size_bytes"`
	Restarting bool   `json:"restarting"`
	Message    string `json:"message"`
}

func defaultSelfUpdateRunner(name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	return string(out), err
}

func defaultSelfUpdateRestart() {
	if err := exec.Command("/etc/init.d/modemlab", "restart").Run(); err != nil {
		os.Exit(0)
	}
}

// SetSelfUpdateOptions overrides self-update paths, limits, runner, and restart callback (primarily for unit tests).
func (s *Server) SetSelfUpdateOptions(targetPath, stagePath string, maxBytes int64, runner func(string, ...string) (string, error), restartFn func()) {
	s.fwMu.Lock()
	defer s.fwMu.Unlock()
	if targetPath != "" {
		s.suTargetPath = targetPath
	}
	if stagePath != "" {
		s.suStagePath = stagePath
	}
	if maxBytes > 0 {
		s.suMaxBytes = maxBytes
	}
	if runner != nil {
		s.suRunner = runner
	}
	if restartFn != nil {
		s.suRestartFn = restartFn
	}
}

func validateARM64ELF(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("打开暂存文件失败: %w", err)
	}
	defer f.Close()

	var hdr [20]byte
	if _, err := io.ReadFull(f, hdr[:]); err != nil {
		return fmt.Errorf("文件过小，不是有效的 ELF 可执行文件")
	}
	if hdr[0] != 0x7f || hdr[1] != 'E' || hdr[2] != 'L' || hdr[3] != 'F' {
		return fmt.Errorf("文件不是 ELF 可执行程序")
	}
	if hdr[4] != 2 || hdr[5] != 1 {
		return fmt.Errorf("仅支持 64 位小端 ELF 可执行程序（linux/arm64）")
	}
	if machine := binary.LittleEndian.Uint16(hdr[18:20]); machine != 0x00B7 {
		return fmt.Errorf("CPU 架构不匹配（期望 AArch64 0x00b7，实际 0x%04x）", machine)
	}
	return nil
}

func copyFileAtomic(srcPath, dstPath string) error {
	if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
		return err
	}
	src, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer src.Close()

	tmpPath := dstPath + ".tmp"
	dst, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(dst, src); err != nil {
		_ = dst.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := dst.Sync(); err != nil {
		_ = dst.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := dst.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Chmod(tmpPath, 0o755); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, dstPath); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

func (s *Server) handleSelfUpdate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "仅支持 POST")
		return
	}
	if s.readOnly {
		writeErr(w, http.StatusForbidden, "当前为只读旁路模式，禁止热更新控制台程序")
		return
	}

	release, err := s.rb.ReserveMaintenance()
	if err != nil {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	releaseBusy := true
	defer func() {
		if releaseBusy {
			release()
		}
	}()
	s.fwMu.Lock()
	if s.fwBusy {
		s.fwMu.Unlock()
		writeErr(w, http.StatusConflict, "已有固件校验、刷写或热更新任务在进行中，请稍候")
		return
	}
	s.fwBusy = true
	targetPath := s.suTargetPath
	stagePath := s.suStagePath
	maxBytes := s.suMaxBytes
	customRunner := s.suRunner
	restartFn := s.suRestartFn
	restartDelay := s.suRestartDelay
	s.fwMu.Unlock()

	defer func() {
		if releaseBusy {
			s.fwMu.Lock()
			s.fwBusy = false
			s.fwMu.Unlock()
		}
	}()

	if targetPath == "" {
		targetPath = defaultSelfUpdateTargetPath
	}
	if stagePath == "" {
		stagePath = defaultSelfUpdateStagePath
	}
	if maxBytes <= 0 {
		maxBytes = defaultMaxSelfUpdateBytes
	}
	if restartDelay <= 0 {
		restartDelay = defaultSelfUpdateRestartDelay
	}
	if restartFn == nil {
		restartFn = defaultSelfUpdateRestart
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxBytes+(2<<20))

	var src io.Reader
	ct := r.Header.Get("Content-Type")
	if strings.HasPrefix(strings.ToLower(ct), "multipart/form-data") {
		mr, err := r.MultipartReader()
		if err != nil {
			writeErr(w, http.StatusBadRequest, fmt.Sprintf("解析上传流失败: %v", err))
			return
		}
		for {
			part, err := mr.NextPart()
			if err == io.EOF {
				break
			}
			if err != nil {
				writeErr(w, http.StatusBadRequest, fmt.Sprintf("读取上传分片失败: %v", err))
				return
			}
			if part.FormName() == "binary" || part.FormName() == "file" {
				defer part.Close()
				src = part
				break
			}
			_ = part.Close()
		}
		if src == nil {
			writeErr(w, http.StatusBadRequest, "未找到可执行文件字段（binary/file）")
			return
		}
	} else {
		src = r.Body
	}

	if err := os.MkdirAll(filepath.Dir(stagePath), 0o755); err != nil {
		writeErr(w, http.StatusInternalServerError, fmt.Sprintf("准备临时目录失败: %v", err))
		return
	}
	outFile, err := os.OpenFile(stagePath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, fmt.Sprintf("创建暂存文件失败: %v", err))
		return
	}
	defer func() { _ = os.Remove(stagePath) }()

	hasher := sha256.New()
	written, copyErr := io.Copy(io.MultiWriter(outFile, hasher), io.LimitReader(src, maxBytes+1))
	closeErr := outFile.Close()
	if copyErr != nil {
		var maxErr *http.MaxBytesError
		if errors.As(copyErr, &maxErr) {
			writeErr(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("文件体积超出限制: %v", copyErr))
		} else {
			writeErr(w, http.StatusBadRequest, fmt.Sprintf("文件读取失败: %v", copyErr))
		}
		return
	}
	if closeErr != nil {
		writeErr(w, http.StatusInternalServerError, fmt.Sprintf("保存暂存文件失败: %v", closeErr))
		return
	}
	if written == 0 {
		writeErr(w, http.StatusBadRequest, "上传的文件为空")
		return
	}
	if written > maxBytes {
		writeErr(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("文件体积超出 %d MB 限制", maxBytes/(1<<20)))
		return
	}

	if err := validateARM64ELF(stagePath); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}

	sumHex := hex.EncodeToString(hasher.Sum(nil))
	if s.mock && customRunner == nil {
		writeJSON(w, http.StatusOK, SelfUpdateResponse{
			OK:         true,
			Mock:       true,
			Version:    "Modemlab mock",
			SHA256:     sumHex,
			SizeBytes:  written,
			Restarting: false,
			Message:    "演示模式校验通过（未替换本地程序）",
		})
		return
	}

	runner := customRunner
	if runner == nil {
		runner = defaultSelfUpdateRunner
	}
	out, err := runner(stagePath, "--version")
	ver := strings.TrimSpace(out)
	if err != nil || !strings.HasPrefix(ver, "Modemlab ") {
		detail := ver
		if detail == "" && err != nil {
			detail = err.Error()
		}
		if detail == "" {
			detail = "输出不符合 Modemlab 版本格式"
		}
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("新程序 --version 试跑校验失败: %s", detail))
		return
	}

	if err := copyFileAtomic(stagePath, targetPath); err != nil {
		writeErr(w, http.StatusInternalServerError, fmt.Sprintf("原子替换 %s 失败: %v", targetPath, err))
		return
	}

	releaseBusy = false
	go func() {
		time.Sleep(restartDelay)
		defer func() {
			s.fwMu.Lock()
			s.fwBusy = false
			s.fwMu.Unlock()
		}()
		restartFn()
		release()
	}()

	writeJSON(w, http.StatusOK, SelfUpdateResponse{
		OK:         true,
		Mock:       s.mock,
		Version:    ver,
		SHA256:     sumHex,
		SizeBytes:  written,
		Restarting: true,
		Message:    fmt.Sprintf("已校验并替换（%s），正在重启控制台服务…", ver),
	})
}
