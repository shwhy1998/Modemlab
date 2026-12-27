package server

import (
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"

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
			DryRun bool                `json:"dry_run"`
		}
		if !decodeJSON(w, r, &req) {
			return
		}
		steps, err := s.store.PlanPortPHY(req.Config)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		if req.DryRun {
			writeJSON(w, http.StatusOK, model.ApplyResponse{
				Applied:      false,
				DryRun:       true,
				Summary:      fmt.Sprintf("预览 %s 物理层配置变更（不会立即写入）", req.Config.Name),
				PlannedSteps: steps,
			})
			return
		}
		if s.readOnly {
			writeErr(w, http.StatusForbidden, "当前为只读模式，禁止修改网口 PHY 配置")
			return
		}
		if st := s.rb.Status(); st != nil && st.Pending {
			writeErr(w, http.StatusConflict, "当前存在待确认回滚事务，请先确认或回滚后再修改")
			return
		}
		if err := s.store.ApplyPortPHY(req.Config); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, model.ApplyResponse{
			Applied:      true,
			DryRun:       false,
			Summary:      fmt.Sprintf("%s 物理层配置已应用", req.Config.Name),
			PlannedSteps: steps,
		})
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
	if ip == nil || ip.IsLoopback() {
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
		writeJSON(w, http.StatusOK, s.store.GetAccessACL())
	case http.MethodPost:
		var req struct {
			Config model.AccessACLConfig `json:"config"`
			DryRun bool                  `json:"dry_run"`
		}
		if !decodeJSON(w, r, &req) {
			return
		}
		steps, err := s.store.PlanAccessACL(req.Config)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		if req.Config.Enabled && req.Config.ProtectWeb {
			if clientIP, ok := clientIPMatchesACL(r.RemoteAddr, req.Config.AllowedCIDRs); !ok {
				writeErr(w, http.StatusBadRequest, fmt.Sprintf("防锁死保护：当前访问来源 %s 不在白名单内，请先加入后再启用", clientIP))
				return
			}
		}
		if req.DryRun {
			writeJSON(w, http.StatusOK, model.ApplyResponse{
				Applied:      false,
				DryRun:       true,
				Summary:      "预览管理访问白名单变更（不会立即写入）",
				PlannedSteps: steps,
			})
			return
		}
		if s.readOnly {
			writeErr(w, http.StatusForbidden, "当前为只读模式，禁止修改管理访问白名单")
			return
		}
		if st := s.rb.Status(); st != nil && st.Pending {
			writeErr(w, http.StatusConflict, "当前存在待确认回滚事务，请先确认或回滚后再修改")
			return
		}
		var webPort string
		if _, rawPort, err := net.SplitHostPort(r.Host); err == nil {
			if p, err := strconv.Atoi(rawPort); err == nil && p >= 1 && p <= 65535 {
				webPort = strconv.Itoa(p)
			}
		}
		if err := s.store.ApplyAccessACLWithPort(req.Config, webPort); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, model.ApplyResponse{
			Applied:      true,
			DryRun:       false,
			Summary:      "管理访问白名单已应用",
			PlannedSteps: steps,
		})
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
			DryRun bool                 `json:"dry_run"`
		}
		if !decodeJSON(w, r, &req) {
			return
		}
		steps, err := s.store.PlanHardware(req.Config)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		if req.DryRun {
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
		if st := s.rb.Status(); st != nil && st.Pending {
			writeErr(w, http.StatusConflict, "当前存在待确认回滚事务，请先确认或回滚后再修改")
			return
		}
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
