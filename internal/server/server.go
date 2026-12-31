package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"modemlab/internal/apply"
	"modemlab/internal/collector"
	"modemlab/internal/config"
	"modemlab/internal/model"
	"modemlab/web"
)

const (
	maxJSONBodyBytes   int64 = 1 << 20 // 1 MiB
	defaultReloadDelay       = 300 * time.Millisecond
)

type Server struct {
	diagMu   sync.Mutex
	col      *collector.Collector
	store    *config.Store
	rb       *apply.Manager
	mock     bool
	readOnly bool
	webDir   string

	auth       *authManager
	passRunner PasswordRunner

	sysMu       sync.Mutex
	sysRunner   func(string, ...string) (string, error)
	reloadDelay time.Duration

	fwMu            sync.Mutex
	fwBusy          bool
	fwPath          string
	fwMaxBytes      int64
	fwRunner        func(string, ...string) (string, error)
	fwVerifyTimeout time.Duration
	fwState         firmwareState

	suTargetPath   string
	suStagePath    string
	suMaxBytes     int64
	suRunner       func(string, ...string) (string, error)
	suRestartFn    func()
	suRestartDelay time.Duration
}

func New(col *collector.Collector, store *config.Store, rb *apply.Manager, mock, readOnly bool) *Server {
	return &Server{
		col:            col,
		store:          store,
		rb:             rb,
		mock:           mock,
		readOnly:       readOnly,
		sysRunner:      defaultFWRunner,
		reloadDelay:    defaultReloadDelay,
		fwPath:         defaultFirmwarePath,
		fwMaxBytes:     defaultMaxFirmwareBytes,
		suTargetPath:   defaultSelfUpdateTargetPath,
		suStagePath:    defaultSelfUpdateStagePath,
		suMaxBytes:     defaultMaxSelfUpdateBytes,
		suRestartDelay: defaultSelfUpdateRestartDelay,
	}
}

// SetSystemRunner overrides system command execution for reset/reboot (primarily for unit tests).
func (s *Server) SetSystemRunner(runner func(string, ...string) (string, error)) {
	s.sysMu.Lock()
	defer s.sysMu.Unlock()
	if runner != nil {
		s.sysRunner = runner
	}
}

// SetBridgeReloadDelay overrides the async delay before running network reload (primarily for unit tests).
func (s *Server) SetBridgeReloadDelay(d time.Duration) {
	s.sysMu.Lock()
	defer s.sysMu.Unlock()
	if d >= 0 {
		s.reloadDelay = d
	}
}

func (s *Server) getSystemRunner() func(string, ...string) (string, error) {
	s.sysMu.Lock()
	defer s.sysMu.Unlock()
	if s.sysRunner == nil {
		return defaultFWRunner
	}
	return s.sysRunner
}

func (s *Server) getReloadDelay() time.Duration {
	s.sysMu.Lock()
	defer s.sysMu.Unlock()
	return s.reloadDelay
}

func (s *Server) SetWebDir(dir string) {
	s.webDir = dir
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("/api/v1/auth/status", s.handleAuthStatus)
	mux.HandleFunc("/api/v1/auth/login", s.handleAuthLogin)
	mux.HandleFunc("/api/v1/auth/logout", s.handleAuthLogout)
	mux.HandleFunc("/api/v1/auth/password", s.handleAuthPassword)

	mux.HandleFunc("/api/v1/overview", s.handleOverview)
	mux.HandleFunc("/api/v1/traffic", s.handleTraffic)
	mux.HandleFunc("/api/v1/pon", s.handlePON)
	mux.HandleFunc("/api/v1/pon/status", s.handlePONStatus)
	mux.HandleFunc("/api/v1/pon/action", s.handlePONAction)
	mux.HandleFunc("/api/v1/bridge", s.handleBridge)
	mux.HandleFunc("/api/v1/ports/phy", s.handlePortPHY)

	mux.HandleFunc("/api/v1/apply/retry", s.handleRetryRestore)
	mux.HandleFunc("/api/v1/system/diag", s.handleDiag)
	mux.HandleFunc("/api/v1/system/diag/frames", s.handleDiag)
	mux.HandleFunc("/api/v1/system/diag/iptv", s.handleDiag)
	mux.HandleFunc("/api/v1/system/ppu-selftest", s.handlePPUSelftest)
	mux.HandleFunc("/api/v1/system/ntp", s.handleNTP)
	mux.HandleFunc("/api/v1/system/ssh", s.handleSSH)

	mux.HandleFunc("/api/v1/system/hardware", s.handleHardware)
	mux.HandleFunc("/api/v1/system/export", s.handleExport)
	mux.HandleFunc("/api/v1/system/import", s.handleImport)
	mux.HandleFunc("/api/v1/system/reboot", s.handleReboot)
	mux.HandleFunc("/api/v1/system/reset", s.handleReset)
	mux.HandleFunc("/api/v1/system/firmware/verify", s.handleFirmwareVerify)
	mux.HandleFunc("/api/v1/system/firmware/upgrade", s.handleFirmwareUpgrade)
	mux.HandleFunc("/api/v1/system/self-update", s.handleSelfUpdate)

	if s.webDir != "" {
		mux.Handle("/", http.FileServer(http.Dir(s.webDir)))
	} else {
		staticFS, err := fs.Sub(web.Assets, ".")
		if err != nil {
			panic(err)
		}
		mux.Handle("/", http.FileServer(http.FS(staticFS)))
	}

	return s.withHeaders(s.withAuth(s.withBodyLimit(mux)))
}

func (s *Server) withBodyLimit(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/system/firmware/verify" &&
			r.URL.Path != "/api/v1/system/self-update" &&
			(r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodPatch) {
			r.Body = http.MaxBytesReader(w, r.Body, maxJSONBodyBytes)
		}
		next.ServeHTTP(w, r)
	})
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	if err := json.NewDecoder(r.Body).Decode(dst); err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			writeErr(w, http.StatusRequestEntityTooLarge, "请求体超出 1 MB 限制")
			return false
		}
		writeErr(w, http.StatusBadRequest, "请求体 JSON 格式错误")
		return false
	}
	return true
}

func (s *Server) withHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "same-origin")
		next.ServeHTTP(w, r)
	})
}

func (s *Server) handleOverview(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "仅支持 GET")
		return
	}
	writeJSON(w, http.StatusOK, s.col.CollectOverview(s.rb.Status(), s.readOnly))
}

func (s *Server) handleTraffic(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "仅支持 GET")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"samples": s.col.TrafficHistory(),
	})
}

func (s *Server) handlePON(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, s.store.GetPON())
	case http.MethodPost:
		var req struct {
			DryRun bool            `json:"dry_run"`
			Config model.PONConfig `json:"config"`
		}
		if !decodeJSON(w, r, &req) {
			return
		}
		steps, err := s.store.PlanPON(req.Config)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		if req.DryRun || s.readOnly {
			msg := "已生成光口变更预览（未写入设备）"
			if s.readOnly && !req.DryRun {
				msg = "当前为只读旁路模式，仅展示变更预览，未改动真机配置"
			}
			writeJSON(w, http.StatusOK, model.ApplyResponse{
				Applied:      false,
				DryRun:       true,
				Summary:      msg,
				PlannedSteps: steps,
			})
			return
		}

		prev := s.store.GetPON()
		rbStatus, err := s.rb.BeginApplying("光口认证配置", func() {
			if s.mock {
				s.store.SaveMockPON(prev)
			}
		})
		if err != nil {
			writeErr(w, http.StatusConflict, err.Error())
			return
		}
		if err := s.store.ApplyPON(req.Config); err != nil {
			s.applyFailed(w, rbStatus.Token, "光口配置写入失败", err)
			return
		}
		if !s.finishApply(w, rbStatus) {
			return
		}
		writeJSON(w, http.StatusOK, model.ApplyResponse{
			Applied:      true,
			DryRun:       false,
			Summary:      "光口配置已应用",
			PlannedSteps: steps,
		})
	default:
		writeErr(w, http.StatusMethodNotAllowed, "不支持的请求方法")
	}
}

func (s *Server) handlePONStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "仅支持 GET")
		return
	}
	writeJSON(w, http.StatusOK, s.col.CollectPONDetail())
}

func (s *Server) handlePONAction(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "仅支持 POST")
		return
	}
	if s.readOnly {
		writeErr(w, http.StatusForbidden, "当前为只读模式，禁止执行光口控制操作")
		return
	}
	if rb := s.rb.Status(); rb != nil && rb.Pending {
		writeErr(w, http.StatusConflict, "配置正在应用或等待恢复，请稍后再执行光口操作")
		return
	}
	var req struct {
		Action string `json:"action"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	action := strings.TrimSpace(req.Action)
	switch action {
	case "register", "calibrate", "reinit":
	default:
		writeErr(w, http.StatusBadRequest, "不支持的光口操作")
		return
	}
	msg, err := s.store.RunPONAction(action)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"action":  action,
		"message": msg,
	})
}

func (s *Server) handleBridge(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, s.store.GetBridge(s.col.CollectPPU()))
	case http.MethodPost:
		var req struct {
			DryRun         bool                   `json:"dry_run"`
			Config         model.BridgePageConfig `json:"config"`
			ManagementOnly bool                   `json:"management_only"`
		}
		if !decodeJSON(w, r, &req) {
			return
		}
		scope := "桥接配置"
		if req.ManagementOnly {
			scope = "管理网络"
			m := req.Config.Management
			req.Config = s.store.GetBridge(s.col.CollectPPU())
			if m.BridgeName != "br-lan" || req.Config.Management.BridgeName != m.BridgeName {
				writeErr(w, http.StatusBadRequest, "管理网络必须挂载在 br-lan")
				return
			}
			req.Config.Management = m
		}
		steps, err := s.store.PlanBridge(req.Config)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		msg := "已生成桥接与硬件卸载预览（未写入设备）"
		if req.ManagementOnly {
			msg = "已生成管理网络预览（未写入设备）"
			steps = []string{"备份网络配置", "更新 br-lan 管理地址、掩码和网关", "提交配置并重载网络"}
		}
		if req.DryRun || s.readOnly {
			if s.readOnly && !req.DryRun {
				msg = "当前为只读旁路模式，仅展示变更预览，未改动真机配置"
			}
			writeJSON(w, http.StatusOK, model.ApplyResponse{
				Applied:      false,
				DryRun:       true,
				Summary:      msg,
				PlannedSteps: steps,
			})
			return
		}

		prev := s.store.GetBridge(s.col.CollectPPU())
		rbStatus, err := s.rb.BeginApplying(scope, func() {
			if s.mock {
				s.store.SaveMockBridge(prev)
			}
		})
		if err != nil {
			writeErr(w, http.StatusConflict, err.Error())
			return
		}
		var reloadFn func() error
		if req.ManagementOnly {
			reloadFn, err = s.store.ApplyManagementDeferred(req.Config)
		} else {
			reloadFn, err = s.store.ApplyBridgeDeferred(req.Config, !s.mock)
		}
		if err != nil {
			s.applyFailed(w, rbStatus.Token, scope+"写入失败", err)
			return
		}
		newMgmtIP := ""
		if req.Config.Management.IPAddr != "" && req.Config.Management.IPAddr != prev.Management.IPAddr {
			newMgmtIP = req.Config.Management.IPAddr
		}
		summary := scope + "已提交"
		if newMgmtIP != "" {
			summary = fmt.Sprintf(scope+"已提交，生效后管理 IP 将切换为 %s，请使用新地址登录", newMgmtIP)
		}
		var pending *model.RollbackStatus
		if reloadFn != nil {
			pending = rbStatus
		} else {
			if !s.finishApply(w, rbStatus) {
				return
			}
		}
		writeJSON(w, http.StatusOK, model.ApplyResponse{
			Applied:         true,
			DryRun:          false,
			Summary:         summary,
			PlannedSteps:    steps,
			Rollback:        pending,
			NewManagementIP: newMgmtIP,
		})
		if fl, ok := w.(http.Flusher); ok {
			fl.Flush()
		}
		if reloadFn != nil {
			delay := s.getReloadDelay()
			time.AfterFunc(delay, func() {
				s.finishReload(rbStatus.Token, reloadFn)
			})
		}
	default:
		writeErr(w, http.StatusMethodNotAllowed, "不支持的请求方法")
	}
}

func (s *Server) applyFailed(w http.ResponseWriter, token, step string, cause error) {
	if err := s.rb.AbortApply(token); err != nil {
		writeErr(w, http.StatusInternalServerError, fmt.Sprintf("%s: %v；自动回滚失败，快照已保留，请重试恢复: %v", step, cause, err))
		return
	}
	writeErr(w, http.StatusInternalServerError, fmt.Sprintf("%s并已自动回滚: %v", step, cause))
}

func (s *Server) finishApply(w http.ResponseWriter, status *model.RollbackStatus) bool {
	if err := s.rb.FinishApply(status.Token); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return false
	}
	return true
}

func (s *Server) finishReload(token string, reload func() error) {
	if err := reload(); err != nil {
		if restoreErr := s.rb.AbortApply(token); restoreErr != nil {
			log.Printf("网络重载失败，自动回滚失败，快照已保留: %v", restoreErr)
		} else {
			log.Print("网络重载失败，已自动回滚")
		}
		return
	}
	if err := s.rb.FinishApply(token); err != nil {
		log.Printf("网络重载后无法完成配置保存: %v", err)
	}
}

func (s *Server) handleRetryRestore(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "仅支持 POST")
		return
	}
	var req struct {
		Token string `json:"token"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if err := s.rb.RetryRestore(req.Token); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"rolled_back": true, "message": "已恢复原配置"})
}

func (s *Server) handleDiag(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "仅支持 GET")
		return
	}
	if !s.diagMu.TryLock() {
		writeErr(w, http.StatusTooManyRequests, "诊断采集中，请稍后刷新")
		return
	}
	defer s.diagMu.Unlock()
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.Path == "/api/v1/system/diag/frames" {
		writeJSON(w, http.StatusOK, s.col.CollectFrames())
		return
	}
	iptv := s.col.CollectIPTV(s.store.GetBridge(model.PPUStatus{}))
	if r.URL.Path == "/api/v1/system/diag/iptv" {
		writeJSON(w, http.StatusOK, struct {
			collector.IPTVReport
			At int64 `json:"at"`
		}{iptv, time.Now().Unix()})
		return
	}
	raw := s.col.CollectDiag()
	writeJSON(w, http.StatusOK, struct {
		model.DiagResponse
		ONU     collector.ONUReport       `json:"onu"`
		IPTV    collector.IPTVReport      `json:"iptv"`
		History []collector.OpticalSample `json:"history"`
		At      int64                     `json:"at"`
	}{raw, s.col.CollectONUFromStatus(raw.PONRaw), iptv, s.col.History(), time.Now().Unix()})
}

func (s *Server) handleExport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "仅支持 GET")
		return
	}
	bundle := s.store.ExportBundle(s.col.CollectPPU())
	w.Header().Set("Content-Disposition", `attachment; filename="modemlab-config.json"`)
	writeJSON(w, http.StatusOK, bundle)
}

func (s *Server) handleImport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "仅支持 POST")
		return
	}
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			writeErr(w, http.StatusRequestEntityTooLarge, "请求体超出 1 MB 限制")
			return
		}
		writeErr(w, http.StatusBadRequest, "读取配置包失败")
		return
	}

	// A disabled NTP service with no servers is distinct from a legacy backup
	// without NTP settings. Preserve that distinction only while importing.
	type importBundle struct {
		model.ConfigBundle
		NTP *model.NTPConfig `json:"ntp"`
	}
	var envelope struct {
		DryRun *bool         `json:"dry_run"`
		Bundle *importBundle `json:"bundle"`
	}
	var bundle importBundle
	dryRun := r.URL.Query().Get("dry_run") != "false"
	if err := json.Unmarshal(raw, &envelope); err == nil && envelope.Bundle != nil {
		bundle = *envelope.Bundle
		if envelope.DryRun != nil {
			dryRun = *envelope.DryRun
		}
	} else if err := json.Unmarshal(raw, &bundle); err != nil {
		writeErr(w, http.StatusBadRequest, "配置文件 JSON 解析失败")
		return
	}

	ponSteps, err := s.store.PlanPON(bundle.PON)
	if err != nil {
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("光口配置校验失败: %v", err))
		return
	}
	brSteps, err := s.store.PlanBridge(bundle.Bridge)
	if err != nil {
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("桥接配置校验失败: %v", err))
		return
	}
	all := append(ponSteps, brSteps...)
	if bundle.NTP != nil {
		ntpSteps, err := s.store.PlanNTP(*bundle.NTP)
		if err != nil {
			writeErr(w, http.StatusBadRequest, fmt.Sprintf("NTP 配置校验失败: %v", err))
			return
		}
		all = append(all, ntpSteps...)
	}
	if bundle.SSH != nil {
		sshSteps, err := s.store.PlanSSH(*bundle.SSH)
		if err != nil {
			writeErr(w, http.StatusBadRequest, fmt.Sprintf("SSH 配置校验失败: %v", err))
			return
		}
		all = append(all, sshSteps...)
	}
	if bundle.Hardware != nil {
		hwSteps, err := s.store.PlanHardware(*bundle.Hardware)
		if err != nil {
			writeErr(w, http.StatusBadRequest, fmt.Sprintf("硬件与电源配置校验失败: %v", err))
			return
		}
		all = append(all, hwSteps...)
	}
	if len(bundle.PortPHY) > 0 {
		phySteps, err := s.store.PlanPortPHYImport(bundle.PortPHY)
		if err != nil {
			writeErr(w, http.StatusBadRequest, fmt.Sprintf("网口 PHY 配置校验失败: %v", err))
			return
		}
		all = append(all, phySteps...)
	}

	if dryRun || s.readOnly {
		msg := "配置包校验通过（已解析为变更预览，可在预览窗确认后一键恢复）"
		if s.readOnly && !dryRun {
			msg = "当前为只读旁路模式，仅展示配置包恢复预览，未改动真机配置"
		}
		writeJSON(w, http.StatusOK, model.ApplyResponse{
			Applied:      false,
			DryRun:       true,
			Summary:      msg,
			PlannedSteps: all,
		})
		return
	}

	prevPON := s.store.GetPON()
	prevBridge := s.store.GetBridge(s.col.CollectPPU())
	prevNTP := s.store.GetNTP()
	prevSSH := s.store.GetSSH()
	prevHW := s.store.GetHardwareConfig()
	prevPHY := s.store.ExportPortPHY()
	rbStatus, err := s.rb.BeginApplying("导入完整配置", func() {
		if s.mock {
			s.store.SaveMockPON(prevPON)
			s.store.SaveMockBridge(prevBridge)
			s.store.SaveMockNTP(prevNTP)
			s.store.SaveMockSSH(prevSSH)
			s.store.SaveMockHardware(prevHW)
			s.store.SaveMockPHY(prevPHY)
			return
		}
		_ = s.store.RestorePersistedHardware()
	})
	if err != nil {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	if err := s.store.ApplyPON(bundle.PON); err != nil {
		s.applyFailed(w, rbStatus.Token, "导入光口配置失败", err)
		return
	}
	reloadFn, err := s.store.ApplyBridgeDeferred(bundle.Bridge, !s.mock)
	if err != nil {
		s.applyFailed(w, rbStatus.Token, "导入桥接配置失败", err)
		return
	}
	if bundle.NTP != nil {
		if err := s.store.ApplyNTP(*bundle.NTP); err != nil {
			s.applyFailed(w, rbStatus.Token, "导入 NTP 配置失败", err)
			return
		}
	}
	if bundle.SSH != nil {
		if err := s.store.ApplySSH(*bundle.SSH); err != nil {
			s.applyFailed(w, rbStatus.Token, "导入 SSH 配置失败", err)
			return
		}
	}
	if bundle.Hardware != nil {
		if err := s.store.ApplyHardware(*bundle.Hardware); err != nil {
			s.applyFailed(w, rbStatus.Token, "导入硬件与电源配置失败", err)
			return
		}
	}
	if len(bundle.PortPHY) > 0 {
		if err := s.store.ApplyPortPHYImport(bundle.PortPHY); err != nil {
			s.applyFailed(w, rbStatus.Token, "导入网口 PHY 配置失败", err)
			return
		}
	}

	newMgmtIP := ""
	if bundle.Bridge.Management.IPAddr != "" && bundle.Bridge.Management.IPAddr != prevBridge.Management.IPAddr {
		newMgmtIP = bundle.Bridge.Management.IPAddr
	}
	summary := "配置包已提交"
	if newMgmtIP != "" {
		summary = fmt.Sprintf("配置包已提交，生效后管理 IP 将切换为 %s，请使用新地址登录", newMgmtIP)
	}
	var pending *model.RollbackStatus
	if reloadFn != nil {
		pending = rbStatus
	} else {
		if !s.finishApply(w, rbStatus) {
			return
		}
	}
	writeJSON(w, http.StatusOK, model.ApplyResponse{
		Applied:         true,
		DryRun:          false,
		Summary:         summary,
		PlannedSteps:    all,
		Rollback:        pending,
		NewManagementIP: newMgmtIP,
	})
	if fl, ok := w.(http.Flusher); ok {
		fl.Flush()
	}
	if reloadFn != nil {
		delay := s.getReloadDelay()
		time.AfterFunc(delay, func() {
			s.finishReload(rbStatus.Token, reloadFn)
		})
	}
}

func (s *Server) handleNTP(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, s.store.GetNTP())
	case http.MethodPost:
		var req struct {
			DryRun  *bool            `json:"dry_run"`
			Config  *model.NTPConfig `json:"config"`
			Enabled bool             `json:"enabled"`
			Servers []string         `json:"servers"`
		}
		if !decodeJSON(w, r, &req) {
			return
		}
		var cfg model.NTPConfig
		if req.Config != nil {
			cfg = *req.Config
		} else {
			cfg = model.NTPConfig{Enabled: req.Enabled, Servers: req.Servers}
		}
		dryRun := true
		if req.DryRun != nil {
			dryRun = *req.DryRun
		}

		steps, err := s.store.PlanNTP(cfg)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		if dryRun || s.readOnly {
			msg := "已生成 NTP 时间同步变更预览（未写入设备）"
			if s.readOnly && !dryRun {
				msg = "当前为只读旁路模式，仅展示 NTP 变更预览，未改动真机配置"
			}
			writeJSON(w, http.StatusOK, model.ApplyResponse{
				Applied:      false,
				DryRun:       true,
				Summary:      msg,
				PlannedSteps: steps,
			})
			return
		}

		prev := s.store.GetNTP()
		rbStatus, err := s.rb.BeginApplying("NTP 时间同步配置", func() {
			if s.mock {
				s.store.SaveMockNTP(prev)
			}
		})
		if err != nil {
			writeErr(w, http.StatusConflict, err.Error())
			return
		}
		if err := s.store.ApplyNTP(cfg); err != nil {
			s.applyFailed(w, rbStatus.Token, "NTP 配置写入失败", err)
			return
		}
		if !s.finishApply(w, rbStatus) {
			return
		}
		writeJSON(w, http.StatusOK, model.ApplyResponse{
			Applied:      true,
			DryRun:       false,
			Summary:      "NTP 配置已应用",
			PlannedSteps: steps,
		})
	default:
		writeErr(w, http.StatusMethodNotAllowed, "不支持的请求方法")
	}
}

func (s *Server) handleSSH(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, s.store.GetSSH())
	case http.MethodPost:
		var req struct {
			DryRun           *bool            `json:"dry_run"`
			Config           *model.SSHConfig `json:"config"`
			Enabled          bool             `json:"enabled"`
			Port             int              `json:"port"`
			PasswordAuth     bool             `json:"password_auth"`
			RootPasswordAuth bool             `json:"root_password_auth"`
			Interface        string           `json:"interface"`
			IdleTimeout      int              `json:"idle_timeout"`
			GatewayPorts     bool             `json:"gateway_ports"`
			AuthorizedKeys   []string         `json:"authorized_keys"`
		}
		if !decodeJSON(w, r, &req) {
			return
		}
		var cfg model.SSHConfig
		if req.Config != nil {
			cfg = *req.Config
		} else {
			cfg = model.SSHConfig{
				Enabled:          req.Enabled,
				Port:             req.Port,
				PasswordAuth:     req.PasswordAuth,
				RootPasswordAuth: req.RootPasswordAuth,
				Interface:        req.Interface,
				IdleTimeout:      req.IdleTimeout,
				GatewayPorts:     req.GatewayPorts,
				AuthorizedKeys:   req.AuthorizedKeys,
			}
		}
		dryRun := true
		if req.DryRun != nil {
			dryRun = *req.DryRun
		}

		steps, err := s.store.PlanSSH(cfg)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		if dryRun || s.readOnly {
			msg := "已生成 SSH (Dropbear) 变更预览（未写入设备）"
			if s.readOnly && !dryRun {
				msg = "当前为只读旁路模式，仅展示 SSH 变更预览，未改动真机配置"
			}
			writeJSON(w, http.StatusOK, model.ApplyResponse{
				Applied:      false,
				DryRun:       true,
				Summary:      msg,
				PlannedSteps: steps,
			})
			return
		}

		prev := s.store.GetSSH()
		rbStatus, err := s.rb.BeginApplying("SSH 访问与公钥配置", func() {
			if s.mock {
				s.store.SaveMockSSH(prev)
			}
		})
		if err != nil {
			writeErr(w, http.StatusConflict, err.Error())
			return
		}
		if err := s.store.ApplySSH(cfg); err != nil {
			s.applyFailed(w, rbStatus.Token, "SSH 配置写入失败", err)
			return
		}
		if !s.finishApply(w, rbStatus) {
			return
		}
		writeJSON(w, http.StatusOK, model.ApplyResponse{
			Applied:      true,
			DryRun:       false,
			Summary:      "SSH 访问配置与公钥已更新并重启 Dropbear",
			PlannedSteps: steps,
		})
	default:
		writeErr(w, http.StatusMethodNotAllowed, "不支持的请求方法")
	}
}

func (s *Server) handleReboot(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "仅支持 POST")
		return
	}
	if s.mock || s.readOnly {
		writeJSON(w, http.StatusOK, map[string]any{"scheduled": false, "message": "当前为只读/演示模式，未执行真实重启"})
		return
	}

	release, err := s.rb.ReserveMaintenance()
	if err != nil {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	runner := s.getSystemRunner()
	time.AfterFunc(2*time.Second, func() {
		if _, err := runner("reboot"); err != nil {
			release()
		}
	})
	writeJSON(w, http.StatusOK, map[string]any{"scheduled": true, "message": "设备将在 2 秒后重启"})
}

func (s *Server) handleReset(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "仅支持 POST")
		return
	}
	if s.readOnly {
		writeErr(w, http.StatusForbidden, "当前为只读旁路模式，禁止恢复出厂设置")
		return
	}
	var req struct {
		Confirm string `json:"confirm"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Confirm != "RESET" {
		writeErr(w, http.StatusBadRequest, "确认口令错误，请输入 RESET 确认恢复出厂设置")
		return
	}
	if s.mock {
		writeJSON(w, http.StatusOK, map[string]any{
			"started": false,
			"mock":    true,
			"message": "演示模式已通过口令校验，未执行真实恢复出厂设置",
		})
		return
	}

	release, err := s.rb.ReserveMaintenance()
	if err != nil {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	runner := s.getSystemRunner()
	time.AfterFunc(1*time.Second, func() {
		_, _ = runner("firstboot", "-y")
		if _, err := runner("reboot"); err != nil {
			release()
		}
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"started": true,
		"message": "已启动恢复出厂设置，设备将清空配置并自动重启",
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
