package server

import (
	"fmt"
	"net"
	"net/http"
	"strings"

	"modemlab/internal/config"
	"modemlab/internal/model"
)

func (s *Server) handlePortPHY(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		ports := s.col.CollectPortPHY(s.store.GetPortPHYOverrides())
		writeJSON(w, http.StatusOK, map[string]any{"ports": ports})
	case http.MethodPost:
		var req struct {
			Config model.PortPHYConfig `json:"config"`
			DryRun *bool               `json:"dry_run"`
		}
		if !decodeJSON(w, r, &req) {
			return
		}
		s.runtimeChange(w, req.DryRun, strings.ToUpper(req.Config.Name)+" 物理层", func() (config.RuntimeChange, error) { return s.store.PreparePHY(req.Config) })
	default:
		writeErr(w, http.StatusMethodNotAllowed, "仅支持 GET / POST")
	}
}

func (s *Server) handlePPUSelftest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost && r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "仅支持 GET / POST")
		return
	}
	res := s.col.RunPPUSelftest()
	writeJSON(w, http.StatusOK, res)
}

func clientIPMatchesACL(remoteAddr string, cidrs []string) (string, bool) {
	host := remoteAddr
	if h, _, err := net.SplitHostPort(remoteAddr); err == nil {
		host = h
	}
	ip := net.ParseIP(strings.TrimSpace(host))
	if ip == nil {
		return host, false
	}
	if ip.IsLoopback() {
		return host, true
	}
	for _, raw := range cidrs {
		t := strings.TrimSpace(raw)
		if t == "" {
			continue
		}
		if !strings.Contains(t, "/") {
			t += "/32"
		}
		if _, netCIDR, err := net.ParseCIDR(t); err == nil && netCIDR.Contains(ip) {
			return host, true
		}
	}
	return host, false
}

func (s *Server) handleAccessACL(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		cfg, err := s.store.GetAccessACL()
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, cfg)
	case http.MethodPost:
		var req struct {
			Config model.AccessACLConfig `json:"config"`
			DryRun *bool                 `json:"dry_run"`
		}
		if !decodeJSON(w, r, &req) {
			return
		}
		if req.Config.Enabled && req.Config.ProtectWeb {
			if clientIP, ok := clientIPMatchesACL(r.RemoteAddr, req.Config.AllowedCIDRs); !ok {
				writeErr(w, http.StatusBadRequest, fmt.Sprintf("防锁死保护：当前访问来源 %s 不在白名单内，请先加入后再启用", clientIP))
				return
			}
		}
		s.runtimeChange(w, req.DryRun, "管理访问白名单", func() (config.RuntimeChange, error) { return s.store.PrepareACL(req.Config) })
	default:
		writeErr(w, http.StatusMethodNotAllowed, "仅支持 GET / POST")
	}
}

func (s *Server) handleHardware(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		hwCfg := s.store.GetHardwareConfig()
		st := s.col.CollectHardwareStatus(hwCfg)
		writeJSON(w, http.StatusOK, st)
	case http.MethodPost:
		var req struct {
			Config model.HardwareConfig `json:"config"`
			DryRun *bool                `json:"dry_run"`
		}
		if !decodeJSON(w, r, &req) {
			return
		}
		steps, err := s.store.PlanHardware(req.Config)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		if req.DryRun == nil || *req.DryRun {
			writeJSON(w, http.StatusOK, model.ApplyResponse{
				Applied:      false,
				DryRun:       true,
				Summary:      "预览硬件与电源配置变更（不会立即写入）",
				PlannedSteps: steps,
			})
			return
		}
		if s.readOnly {
			writeErr(w, http.StatusForbidden, "当前为只读模式，禁止修改硬件与电源配置")
			return
		}
		release, err := s.rb.ReserveMaintenance()
		if err != nil {
			writeErr(w, http.StatusConflict, err.Error())
			return
		}
		defer release()
		if err := s.store.ApplyHardware(req.Config); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, model.ApplyResponse{
			Applied:      true,
			DryRun:       false,
			Summary:      "硬件与电源配置已应用",
			PlannedSteps: steps,
		})
	default:
		writeErr(w, http.StatusMethodNotAllowed, "仅支持 GET / POST")
	}
}

func (s *Server) runtimeChange(w http.ResponseWriter, dry *bool, scope string, prepare func() (config.RuntimeChange, error)) {
	if dry == nil || *dry {
		ch, err := prepare()
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, model.ApplyResponse{DryRun: true, Summary: "预览" + scope + "变更，应用后请在 60 秒内确认连通", PlannedSteps: ch.Steps})
		return
	}
	if s.readOnly {
		writeErr(w, http.StatusForbidden, "当前为只读模式")
		return
	}
	var ch config.RuntimeChange
	st, err := s.rb.BeginRuntime(scope, func() error {
		if ch.Undo != nil {
			return ch.Undo()
		}
		return nil
	}, func() error {
		if ch.Commit != nil {
			return ch.Commit()
		}
		return nil
	})
	if err != nil {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	// A failed preparation has made no writes. Only install the callbacks
	// after a complete reversible plan has been captured.
	plan, err := prepare()
	if err != nil || plan.Apply == nil || plan.Undo == nil {
		if abortErr := s.rb.AbortApply(st.Token); abortErr != nil {
			writeErr(w, http.StatusInternalServerError, abortErr.Error())
			return
		}
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
		} else {
			writeErr(w, http.StatusInternalServerError, "缺少应用或回滚步骤，已停止操作")
		}
		return
	}
	ch = plan
	if err = ch.Apply(); err != nil {
		s.applyFailed(w, st.Token, scope+"应用失败", err)
		return
	}
	if !s.finishApply(w, st) {
		return
	}
	writeJSON(w, http.StatusOK, model.ApplyResponse{Applied: true, Summary: scope + "已应用，请在 60 秒内确认连通", PlannedSteps: ch.Steps, Rollback: st})
}
