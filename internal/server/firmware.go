package server

import (
	"context"
	"crypto/sha256"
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
	defaultMaxFirmwareBytes int64 = 64 << 20 // 64 MiB
	defaultFirmwarePath           = "/tmp/modemlab-fw.bin"
	defaultFWVerifyTimeout        = 30 * time.Second
)

var defaultFirmwareUpgradeDelay = 1 * time.Second

type firmwareState struct {
	valid      bool
	sha256     string
	filename   string
	sizeBytes  int64
	verifiedAt time.Time
}

type FirmwareVerifyResponse struct {
	Valid      bool   `json:"valid"`
	ReadOnly   bool   `json:"readonly"`
	Filename   string `json:"filename"`
	SizeBytes  int64  `json:"size_bytes"`
	SHA256     string `json:"sha256"`
	Output     string `json:"output"`
	CanUpgrade bool   `json:"can_upgrade"`
}

func defaultFWRunner(name string, args ...string) (string, error) {
	out, err := exec.Command(name, args...).CombinedOutput()
	return string(out), err
}

func defaultFWVerifyRunner(ctx context.Context, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = 2 * time.Second
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func runFWVerify(ctx context.Context, customRunner func(string, ...string) (string, error), name string, args ...string) (string, error) {
	if customRunner == nil {
		return defaultFWVerifyRunner(ctx, name, args...)
	}
	type result struct {
		out string
		err error
	}
	ch := make(chan result, 1)
	go func() {
		out, err := customRunner(name, args...)
		ch <- result{out: out, err: err}
	}()
	select {
	case res := <-ch:
		return res.out, res.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// SetFirmwareOptions overrides firmware staging path, max bytes, and runner (primarily for unit tests).
func (s *Server) SetFirmwareOptions(path string, maxBytes int64, runner func(string, ...string) (string, error)) {
	s.fwMu.Lock()
	defer s.fwMu.Unlock()
	if path != "" {
		s.fwPath = path
	}
	if maxBytes > 0 {
		s.fwMaxBytes = maxBytes
	}
	if runner != nil {
		s.fwRunner = runner
	}
}

func (s *Server) handleFirmwareVerify(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "仅支持 POST")
		return
	}

	s.fwMu.Lock()
	if s.fwBusy {
		s.fwMu.Unlock()
		writeErr(w, http.StatusConflict, "已有固件校验或刷写任务在进行中，请稍候")
		return
	}
	s.fwBusy = true
	fwPath := s.fwPath
	maxBytes := s.fwMaxBytes
	customRunner := s.fwRunner
	verifyTimeout := s.fwVerifyTimeout
	s.fwMu.Unlock()
	defer func() {
		s.fwMu.Lock()
		s.fwBusy = false
		s.fwMu.Unlock()
	}()

	if fwPath == "" {
		fwPath = defaultFirmwarePath
	}
	if maxBytes <= 0 {
		maxBytes = defaultMaxFirmwareBytes
	}
	if verifyTimeout <= 0 {
		verifyTimeout = defaultFWVerifyTimeout
	}

	// Cap total HTTP request body slightly above maxBytes to accommodate multipart framing overhead.
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes+(2<<20))

	var src io.Reader
	filename := "firmware.bin"
	ct := r.Header.Get("Content-Type")
	if strings.HasPrefix(strings.ToLower(ct), "multipart/form-data") {
		mr, err := r.MultipartReader()
		if err != nil {
			writeErr(w, http.StatusBadRequest, fmt.Sprintf("解析固件上传流失败: %v", err))
			return
		}
		for {
			part, err := mr.NextPart()
			if err == io.EOF {
				break
			}
			if err != nil {
				writeErr(w, http.StatusBadRequest, fmt.Sprintf("读取固件分片失败: %v", err))
				return
			}
			if part.FormName() == "firmware" || part.FormName() == "file" {
				if part.FileName() != "" {
					filename = filepath.Base(part.FileName())
				}
				defer part.Close()
				src = part
				break
			}
			_ = part.Close()
		}
		if src == nil {
			writeErr(w, http.StatusBadRequest, "未找到固件文件字段（firmware/file）")
			return
		}
	} else {
		src = r.Body
	}

	if err := os.MkdirAll(filepath.Dir(fwPath), 0o755); err != nil {
		writeErr(w, http.StatusInternalServerError, fmt.Sprintf("准备临时目录失败: %v", err))
		return
	}
	outFile, err := os.OpenFile(fwPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, fmt.Sprintf("创建固件临时文件失败: %v", err))
		return
	}

	hasher := sha256.New()
	written, copyErr := io.Copy(io.MultiWriter(outFile, hasher), io.LimitReader(src, maxBytes+1))
	closeErr := outFile.Close()
	if copyErr != nil {
		_ = os.Remove(fwPath)
		var maxErr *http.MaxBytesError
		if errors.As(copyErr, &maxErr) {
			writeErr(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("固件体积超出限制: %v", copyErr))
		} else {
			writeErr(w, http.StatusBadRequest, fmt.Sprintf("固件读取失败: %v", copyErr))
		}
		return
	}
	if closeErr != nil {
		_ = os.Remove(fwPath)
		writeErr(w, http.StatusInternalServerError, fmt.Sprintf("保存固件临时文件失败: %v", closeErr))
		return
	}
	if written == 0 {
		_ = os.Remove(fwPath)
		writeErr(w, http.StatusBadRequest, "上传的固件文件为空")
		return
	}
	if written > maxBytes {
		_ = os.Remove(fwPath)
		writeErr(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("固件体积超出 %d MB 限制", maxBytes/(1<<20)))
		return
	}

	sumHex := hex.EncodeToString(hasher.Sum(nil))
	var valid bool
	var outText string

	if s.mock {
		valid = true
		outText = "mock: sysupgrade -T 镜像结构校验通过（演示模式）"
	} else {
		ctx, cancel := context.WithTimeout(r.Context(), verifyTimeout)
		defer cancel()
		out, err := runFWVerify(ctx, customRunner, "sysupgrade", "-T", fwPath)
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			_ = os.Remove(fwPath)
			s.fwMu.Lock()
			s.fwState = firmwareState{}
			s.fwMu.Unlock()
			writeErr(w, http.StatusGatewayTimeout, "固件镜像校验超时，请重试")
			return
		}
		outText = strings.TrimSpace(out)
		if err == nil {
			valid = true
			if outText == "" {
				outText = "sysupgrade -T 校验通过"
			}
		} else {
			valid = false
			if outText == "" {
				outText = err.Error()
			}
		}
	}

	// Clean up temp file if verification failed or in readonly mode.
	if !valid || s.readOnly {
		_ = os.Remove(fwPath)
		s.fwMu.Lock()
		s.fwState = firmwareState{}
		s.fwMu.Unlock()
	} else {
		s.fwMu.Lock()
		s.fwState = firmwareState{
			valid:      true,
			sha256:     sumHex,
			filename:   filename,
			sizeBytes:  written,
			verifiedAt: time.Now(),
		}
		s.fwMu.Unlock()
	}

	writeJSON(w, http.StatusOK, FirmwareVerifyResponse{
		Valid:      valid,
		ReadOnly:   s.readOnly,
		Filename:   filename,
		SizeBytes:  written,
		SHA256:     sumHex,
		Output:     outText,
		CanUpgrade: valid && !s.readOnly,
	})
}

func (s *Server) handleFirmwareUpgrade(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "仅支持 POST")
		return
	}
	if s.readOnly {
		writeErr(w, http.StatusForbidden, "当前为只读旁路模式，禁止刷写固件")
		return
	}

	release, err := s.rb.ReserveMaintenance()
	if err != nil {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	scheduled := false
	defer func() {
		if !scheduled {
			release()
		}
	}()
	var req struct {
		SHA256     string `json:"sha256"`
		KeepConfig bool   `json:"keep_config"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}

	s.fwMu.Lock()
	if s.fwBusy {
		s.fwMu.Unlock()
		writeErr(w, http.StatusConflict, "已有固件校验或刷写任务在进行中，请稍候")
		return
	}
	st := s.fwState
	fwPath := s.fwPath
	runner := s.fwRunner
	if fwPath == "" {
		fwPath = defaultFirmwarePath
	}
	if runner == nil {
		runner = defaultFWRunner
	}

	if !st.valid || st.sha256 == "" || !strings.EqualFold(strings.TrimSpace(req.SHA256), st.sha256) {
		s.fwMu.Unlock()
		writeErr(w, http.StatusBadRequest, "固件尚未通过校验或 SHA256 不匹配，请先执行镜像校验")
		return
	}
	if _, err := os.Stat(fwPath); err != nil {
		s.fwMu.Unlock()
		writeErr(w, http.StatusBadRequest, "暂存固件文件已失效，请重新上传校验")
		return
	}

	if s.mock {
		s.fwMu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{
			"started": false,
			"mock":    true,
			"message": "演示模式校验一致，未执行真实刷写",
		})
		return
	}

	args := []string{}
	if !req.KeepConfig {
		args = append(args, "-n")
	}
	args = append(args, fwPath)

	// Mark busy and clear verified state atomically so concurrent verify/upgrade cannot race or trigger twice.
	s.fwBusy = true
	s.fwState = firmwareState{}
	delay := defaultFirmwareUpgradeDelay
	s.fwMu.Unlock()

	scheduled = true
	time.AfterFunc(delay, func() {
		if _, err := runner("sysupgrade", args...); err != nil {
			release()
			s.fwMu.Lock()
			s.fwBusy = false
			s.fwMu.Unlock()
		}
	})

	writeJSON(w, http.StatusOK, map[string]any{
		"started": true,
		"message": "固件刷写已启动，设备将在刷写完成后自动重启",
	})
}
