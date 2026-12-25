package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os/exec"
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

	fwMu       sync.Mutex
	fwBusy     bool
	fwPath     string
	fwMaxBytes int64
	fwRunner   func(string, ...string) (string, error)
	fwState    firmwareState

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
		fwRunner:       defaultFWRunner,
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
	mux.HandleFunc("/api/v1/pon", s.handlePON)
	mux.HandleFunc("/api/v1/bridge", s.handleBridge)
	mux.HandleFunc("/api/v1/apply/confirm", s.handleConfirm)
	mux.HandleFunc("/api/v1/apply/rollback", s.handleRollback)
	mux.HandleFunc("/api/v1/system/diag", s.handleDiag)
	mux.HandleFunc("/api/v1/system/ntp", s.handleNTP)
	mux.HandleFunc("/api/v1/system/ssh", s.handleSSH)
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
		if s.webDir != "" || (len(r.URL.Path) >= 4 && r.URL.Path[:4] == "/api") {
			w.Header().Set("Cache-Control", "no-store")
		}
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

		// Strict transactional order: snapshot + 60s timer -> apply -> auto-rollback on error.
		prev := s.store.GetPON()
		rbStatus, err := s.rb.Begin("光口认证配置", func() {
			if s.mock {
				s.store.SaveMockPON(prev)
			}
		})
		if err != nil {
			writeErr(w, http.StatusConflict, err.Error())
			return
		}
		if err := s.store.ApplyPON(req.Config); err != nil {
			_ = s.rb.Rollback(rbStatus.Token)
			writeErr(w, http.StatusInternalServerError, fmt.Sprintf("光口配置写入失败并已自动回滚: %v", err))
			return
		}
		writeJSON(w, http.StatusOK, model.ApplyResponse{
			Applied:      true,
			DryRun:       false,
			Summary:      "光口配置已应用，请在 60 秒内确认连通",
			PlannedSteps: steps,
			Rollback:     rbStatus,
		})
	default:
		writeErr(w, http.StatusMethodNotAllowed, "不支持的请求方法")
	}
}

func (s *Server) handleBridge(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, s.store.GetBridge(s.col.CollectPPU()))
	case http.MethodPost:
		var req struct {
			DryRun bool                   `json:"dry_run"`
			Config model.BridgePageConfig `json:"config"`
		}
		if !decodeJSON(w, r, &req) {
			return
		}
		steps, err := s.store.PlanBridge(req.Config)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		if req.DryRun || s.readOnly {
			msg := "已生成桥接与硬件卸载预览（未写入设备）"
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

		// Strict transactional order: snapshot + 60s timer -> apply -> flush response -> async network reload.
		prev := s.store.GetBridge(s.col.CollectPPU())
		rbStatus, err := s.rb.Begin("桥接与管理口配置", func() {
			if s.mock {
				s.store.SaveMockBridge(prev)
			}
		})
		if err != nil {
			writeErr(w, http.StatusConflict, err.Error())
			return
		}
		reloadFn, err := s.store.ApplyBridgeDeferred(req.Config, !s.mock)
		if err != nil {
			_ = s.rb.Rollback(rbStatus.Token)
			writeErr(w, http.StatusInternalServerError, fmt.Sprintf("桥接配置写入失败并已自动回滚: %v", err))
			return
		}
		newMgmtIP := ""
		if req.Config.Management.IPAddr != "" && req.Config.Management.IPAddr != prev.Management.IPAddr {
			newMgmtIP = req.Config.Management.IPAddr
		}
		summary := "桥接配置已应用，请在 60 秒内确认连通"
		if newMgmtIP != "" {
			summary = fmt.Sprintf("桥接配置已应用，管理 IP 将切换为 %s，请在 60 秒内于新地址确认连通", newMgmtIP)
		}
		writeJSON(w, http.StatusOK, model.ApplyResponse{
			Applied:         true,
			DryRun:          false,
			Summary:         summary,
			PlannedSteps:    steps,
			Rollback:        rbStatus,
			NewManagementIP: newMgmtIP,
		})
		if fl, ok := w.(http.Flusher); ok {
			fl.Flush()
		}
		if reloadFn != nil {
			delay := s.getReloadDelay()
			time.AfterFunc(delay, func() {
				_ = reloadFn()
			})
		}
	default:
		writeErr(w, http.StatusMethodNotAllowed, "不支持的请求方法")
	}
}

func (s *Server) handleConfirm(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "仅支持 POST")
		return
	}
	var req struct {
		Token string `json:"token"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	if err := s.rb.Confirm(req.Token); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"confirmed": true, "message": "变更已正式落盘"})
}

func (s *Server) handleRollback(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "仅支持 POST")
		return
	}
	var req struct {
		Token string `json:"token"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	if err := s.rb.Rollback(req.Token); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"rolled_back": true, "message": "已回滚到上一个快照"})
}

func (s *Server) handleDiag(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "仅支持 GET")
		return
	}
	writeJSON(w, http.StatusOK, s.col.CollectDiag())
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

	var envelope struct {
		DryRun *bool               `json:"dry_run"`
		Bundle *model.ConfigBundle `json:"bundle"`
	}
	var bundle model.ConfigBundle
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
	hasNTP := bundle.NTP.Enabled || len(bundle.NTP.Servers) > 0
	if hasNTP {
		ntpSteps, err := s.store.PlanNTP(bundle.NTP)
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
	rbStatus, err := s.rb.Begin("导入完整配置", func() {
		if s.mock {
			s.store.SaveMockPON(prevPON)
			s.store.SaveMockBridge(prevBridge)
			s.store.SaveMockNTP(prevNTP)
			s.store.SaveMockSSH(prevSSH)
		}
	})
	if err != nil {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	if err := s.store.ApplyPON(bundle.PON); err != nil {
		_ = s.rb.Rollback(rbStatus.Token)
		writeErr(w, http.StatusInternalServerError, fmt.Sprintf("导入光口配置失败并已自动回滚: %v", err))
		return
	}
	reloadFn, err := s.store.ApplyBridgeDeferred(bundle.Bridge, !s.mock)
	if err != nil {
		_ = s.rb.Rollback(rbStatus.Token)
		writeErr(w, http.StatusInternalServerError, fmt.Sprintf("导入桥接配置失败并已自动回滚: %v", err))
		return
	}
	if hasNTP {
		if err := s.store.ApplyNTP(bundle.NTP); err != nil {
			_ = s.rb.Rollback(rbStatus.Token)
			writeErr(w, http.StatusInternalServerError, fmt.Sprintf("导入 NTP 配置失败并已自动回滚: %v", err))
			return
		}
	}
	if bundle.SSH != nil {
		if err := s.store.ApplySSH(*bundle.SSH); err != nil {
			_ = s.rb.Rollback(rbStatus.Token)
			writeErr(w, http.StatusInternalServerError, fmt.Sprintf("导入 SSH 配置失败并已自动回滚: %v", err))
			return
		}
	}

	newMgmtIP := ""
	if bundle.Bridge.Management.IPAddr != "" && bundle.Bridge.Management.IPAddr != prevBridge.Management.IPAddr {
		newMgmtIP = bundle.Bridge.Management.IPAddr
	}
	summary := "配置包已应用，请在 60 秒内确认连通"
	if newMgmtIP != "" {
		summary = fmt.Sprintf("配置包已应用，管理 IP 将切换为 %s，请在 60 秒内于新地址确认连通", newMgmtIP)
	}
	writeJSON(w, http.StatusOK, model.ApplyResponse{
		Applied:         true,
		DryRun:          false,
		Summary:         summary,
		PlannedSteps:    all,
		Rollback:        rbStatus,
		NewManagementIP: newMgmtIP,
	})
	if fl, ok := w.(http.Flusher); ok {
		fl.Flush()
	}
	if reloadFn != nil {
		delay := s.getReloadDelay()
		time.AfterFunc(delay, func() {
			_ = reloadFn()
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

		// Strict transactional order: snapshot + 60s timer -> apply -> auto-rollback on error.
		prev := s.store.GetNTP()
		rbStatus, err := s.rb.Begin("NTP 时间同步配置", func() {
			if s.mock {
				s.store.SaveMockNTP(prev)
			}
		})
		if err != nil {
			writeErr(w, http.StatusConflict, err.Error())
			return
		}
		if err := s.store.ApplyNTP(cfg); err != nil {
			_ = s.rb.Rollback(rbStatus.Token)
			writeErr(w, http.StatusInternalServerError, fmt.Sprintf("NTP 配置写入失败并已自动回滚: %v", err))
			return
		}
		writeJSON(w, http.StatusOK, model.ApplyResponse{
			Applied:      true,
			DryRun:       false,
			Summary:      "NTP 配置已应用，请在 60 秒内确认连通",
			PlannedSteps: steps,
			Rollback:     rbStatus,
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

		// Strict transactional order: snapshot + 60s timer -> apply -> auto-rollback on error.
		prev := s.store.GetSSH()
		rbStatus, err := s.rb.Begin("SSH 访问与公钥配置", func() {
			if s.mock {
				s.store.SaveMockSSH(prev)
			}
		})
		if err != nil {
			writeErr(w, http.StatusConflict, err.Error())
			return
		}
		if err := s.store.ApplySSH(cfg); err != nil {
			_ = s.rb.Rollback(rbStatus.Token)
			writeErr(w, http.StatusInternalServerError, fmt.Sprintf("SSH 配置写入失败并已自动回滚: %v", err))
			return
		}
		writeJSON(w, http.StatusOK, model.ApplyResponse{
			Applied:      true,
			DryRun:       false,
			Summary:      "SSH 访问配置与公钥已更新并重启 Dropbear，请在 60 秒内确认连通",
			PlannedSteps: steps,
			Rollback:     rbStatus,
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
	time.AfterFunc(2*time.Second, func() {
		_ = exec.Command("reboot").Start()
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
	runner := s.getSystemRunner()
	time.AfterFunc(1*time.Second, func() {
		_, _ = runner("firstboot", "-y")
		_, _ = runner("reboot")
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
