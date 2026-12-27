package collector

import (
	"encoding/json"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ONUReport is safe to include in a diagnostic export. Never pass through
// driver objects or daemon messages: even redacted firmware output can
// include subscriber identifiers and packet contents.
type ONUReport struct {
	Mode     string         `json:"mode"`
	EPON     map[string]any `json:"epon"`
	Driver   map[string]any `json:"driver"`
	Pond     map[string]any `json:"pond"`
	Events   []ONUEvent     `json:"events"`
	Ports    []PortErrors   `json:"ports"`
	Warnings []string       `json:"warnings"`
}

type ONUEvent struct {
	Sequence    uint64 `json:"sequence"`
	TimestampMS int64  `json:"timestamp_ms"`
	Kind        string `json:"kind"`
	Summary     string `json:"summary"`
}

type PortErrors struct {
	Name      string  `json:"name"`
	RXErrors  *uint64 `json:"rx_errors"`
	TXErrors  *uint64 `json:"tx_errors"`
	RXDropped *uint64 `json:"rx_dropped"`
	TXDropped *uint64 `json:"tx_dropped"`
}

type FrameReport struct {
	TotalCaptured *uint64    `json:"total_captured"`
	Frames        []ONUFrame `json:"frames"`
	Warnings      []string   `json:"warnings"`
}

type ONUFrame struct {
	MonoNS   uint64 `json:"mono_ns"`
	Dir      string `json:"dir"`
	Len      uint32 `json:"len"`
	Protocol string `json:"protocol"`
	Summary  string `json:"summary"`
}

func (c *Collector) CollectONU() ONUReport {
	var raw string
	if !c.mock {
		if data, err := c.runPONCmd("zte-ponctl", "status-json"); err == nil {
			raw = data
		}
	}
	return c.CollectONUFromStatus(raw)
}

// CollectONUFromStatus reuses status-json when the caller already has it.
func (c *Collector) CollectONUFromStatus(raw string) ONUReport {
	if c.mock {
		return mockONU()
	}
	r := parseONUStatus(raw)
	data, err := c.runPONCmd("zte-pondctl", "events", "--after", "0")
	if err != nil || !r.readEvents(data) {
		r.Warnings = append(r.Warnings, "无法读取光口协议事件")
	}
	r.readPortErrors("/sys/class/net")
	return r
}

func (r *ONUReport) readPortErrors(root string) {
	partial := false
	for _, name := range []string{"pon", "lan1", "lan2", "lan3", "lan4"} {
		counter := func(field string) *uint64 {
			val, err := strconv.ParseUint(readTrim(filepath.Join(root, name, "statistics", field)), 10, 64)
			if err != nil {
				partial = true
				return nil
			}
			return &val
		}
		r.Ports = append(r.Ports, PortErrors{name, counter("rx_errors"), counter("tx_errors"), counter("rx_dropped"), counter("tx_dropped")})
	}
	if partial {
		r.Warnings = append(r.Warnings, "部分网口计数不可用")
	}
}

var ctcVersion = regexp.MustCompile(`^0[xX][0-9a-fA-F]{2}$`)

// Keep missing and malformed counters distinct from a measured zero.
func onuFields(src map[string]any, counters, flags string) map[string]any {
	out := map[string]any{}
	for _, k := range strings.Fields(counters) {
		switch v := src[k].(type) {
		case float64:
			if v >= 0 && v < 1<<53 && float64(uint64(v)) == v {
				out[k] = uint64(v)
			}
		case string:
			if n, err := strconv.ParseUint(strings.TrimSpace(v), 10, 64); err == nil {
				out[k] = n
			}
		}
	}
	for _, k := range strings.Fields(flags) {
		switch v := src[k].(type) {
		case bool:
			out[k] = v
		case float64:
			if v == 1 {
				out[k] = true
			} else if v == 0 {
				out[k] = false
			}
		case string:
			switch strings.ToLower(strings.TrimSpace(v)) {
			case "1", "true":
				out[k] = true
			case "0", "false":
				out[k] = false
			}
		}
	}
	return out
}

func parseONUStatus(raw string) ONUReport {
	var status struct {
		Driver map[string]any
		Pond   map[string]any
	}
	r := ONUReport{Warnings: []string{}, Events: []ONUEvent{}, Ports: []PortErrors{}}
	if json.Unmarshal([]byte(raw), &status) != nil || status.Driver == nil {
		status.Driver = nil
		status.Pond = nil
		r.Warnings = append(r.Warnings, "无法读取光口驱动状态")
	}
	mode, _ := status.Driver["mode"].(string)
	switch strings.ToLower(mode) {
	case "10gepon", "10gepon_asym", "epon", "gpon", "xgpon", "xgpon1", "xg-pon":
		r.Mode = strings.ToLower(mode)
	}
	r.Driver = onuFields(status.Driver,
		"irq_cnt ploam_rx_cnt ploam_tx_cnt omci_rx_cnt omci_tx_cnt fifo_recoveries omci_fifo_recoveries deactivate_cnt disable_sn_cnt o5_stall_recoveries",
		"initialized rx_los tx_enabled ds_synced service_ready")
	epon, _ := status.Driver["epon"].(map[string]any)
	if strings.Contains(r.Mode, "gpon") || r.Mode == "xg-pon" {
		// Some driver builds leave an empty set of EPON counters in GPON mode.
		epon = nil
	}
	r.EPON = onuFields(epon,
		"llid_idx assigned_llid mpcp_rx_disgate mpcp_rx_norgate mpcp_rx_register mpcp_tx_reg_req mpcp_tx_reg_ack mpcp_tx_report "+
			"fec_ok_blocks fec_corr_cwds fec_uncorr_blks rx_crc32_errs rx_oam_cnt tx_oam_cnt mpcp_nack_cnt mpcp_dereg_cnt eop_err_cnt l1_recov_cnt l2_recov_cnt",
		"registered ds_sync fec_rx_en fec_tx_en churning_active")
	if s, ok := epon["assigned_llid"].(string); ok {
		if n, err := strconv.ParseUint(s, 0, 16); err == nil {
			r.EPON["assigned_llid"] = n
		}
	}
	if status.Driver != nil && len(r.Driver) == 0 && len(r.EPON) == 0 && r.Mode == "" {
		r.Warnings = append(r.Warnings, "驱动未提供可识别的光口数据")
	} else if strings.Contains(r.Mode, "epon") && len(r.EPON) == 0 {
		r.Warnings = append(r.Warnings, "驱动未提供 EPON 统计")
	}
	r.Pond = onuFields(status.Pond, "rx_messages tx_messages parse_errors", "oam_discovery_complete oam_ctc_supported")
	if s, ok := status.Pond["oam_ctc_version"].(string); ok && ctcVersion.MatchString(s) {
		r.Pond["oam_ctc_version"] = s
	}
	if auth, ok := status.Pond["authentication_meaning"].(string); ok {
		switch auth {
		case "authenticated", "not_authenticated", "unauthenticated", "pending", "failed", "unknown", "denied", "authenticated_by_olt":
			r.Pond["authentication_meaning"] = auth
		}
	}
	if status.Driver != nil && len(r.Pond) == 0 {
		r.Warnings = append(r.Warnings, "无法读取协议守护进程状态")
	}
	return r
}

func (r *ONUReport) readEvents(raw string) bool {
	var events []struct {
		Sequence    uint64
		TimestampMS int64 `json:"timestamp_ms"`
		Kind        string
		Message     string
	}
	if json.Unmarshal([]byte(raw), &events) != nil || events == nil {
		return false
	}
	// The wall clock can jump during startup NTP sync.
	sort.SliceStable(events, func(i, j int) bool { return events[i].Sequence > events[j].Sequence })
	for _, e := range events[:min(len(events), 128)] {
		kind := strings.ToLower(e.Kind)
		switch kind {
		case "lifecycle", "oam", "omci", "mgmt", "ploam", "mpcp", "link", "auth":
		default:
			kind = "other"
		}
		r.Events = append(r.Events, ONUEvent{e.Sequence, e.TimestampMS, kind, onuEventSummary(kind, e.Message)})
	}
	return true
}

func onuEventSummary(kind, msg string) string {
	s := strings.ToLower(msg)
	has := func(part string) bool { return strings.Contains(s, part) }
	switch {
	case has("link down"):
		return "光口链路断开"
	case has("link up"):
		return "光口链路已建立"
	case has("deregister"):
		return "注册已注销"
	case has("auth") && (has("fail") || has("reject") || has("denied")):
		return "认证失败"
	case has("auth") && has("success"):
		return "认证成功"
	case has("auth"):
		return "认证交互"
	case has("oam discovery complete"):
		return "OAM 发现完成"
	case has("oam discovery"):
		return "OAM 发现交互"
	case has("service ready"):
		return "业务已就绪"
	case kind == "lifecycle" && has("started"):
		return "光口服务已启动"
	case kind == "mgmt":
		return "管理通道状态变化"
	case kind == "oam":
		return "OAM 协议事件"
	case kind == "omci":
		return "OMCI 协议事件"
	default:
		return "光口状态事件"
	}
}

// CollectFrames is intentionally separate. Reading the short driver ring is
// an on-demand operation, never part of overview or history polling.
func (c *Collector) CollectFrames() FrameReport {
	if c.mock {
		return parseONUFrames(`{"total_captured":64,"frames":[
			{"mono_ns":1000000000,"dir":"RX","len":64,"protocol":"epon_oam","oam_code":0},
			{"mono_ns":1100000000,"dir":"TX","len":128,"protocol":"epon_oam","oam_code":254}]}`)
	}
	out, err := c.runPONCmd("zte-ponctl", "omci-dump", "--json", "--redact")
	if err != nil {
		out = ""
	}
	return parseONUFrames(out)
}

func parseONUFrames(raw string) FrameReport {
	var dump struct {
		Total  *uint64 `json:"total_captured"`
		Frames []struct {
			MonoNS   uint64 `json:"mono_ns"`
			Dir      string
			Len      uint32
			Protocol string
			Code     any    `json:"oam_code"`
			CodeNum  *uint8 `json:"oam_code_num"`
		}
	}
	r := FrameReport{Frames: []ONUFrame{}, Warnings: []string{}}
	if json.Unmarshal([]byte(raw), &dump) != nil || dump.Frames == nil {
		r.Warnings = append(r.Warnings, "无法读取光口报文快照")
		return r
	}
	r.TotalCaptured = dump.Total
	for _, f := range dump.Frames {
		dir := strings.ToUpper(f.Dir)
		if dir != "RX" && dir != "TX" {
			dir = "--"
		}
		proto, summary := "unknown", "光口管理报文"
		switch strings.ToLower(f.Protocol) {
		case "epon_oam":
			proto, summary = "epon_oam", "OAM 协议报文"
			code := f.CodeNum
			if code == nil {
				switch v := f.Code.(type) {
				case float64:
					if v >= 0 && v <= 255 && v == float64(uint8(v)) {
						n := uint8(v)
						code = &n
					}
				case string:
					if n, err := strconv.ParseUint(v, 0, 8); err == nil {
						v8 := uint8(n)
						code = &v8
					}
				}
			}
			if code != nil {
				switch *code {
				case 0:
					summary = "OAM 信息"
				case 1:
					summary = "OAM 事件通知"
				case 2:
					summary = "OAM 变量请求"
				case 3:
					summary = "OAM 变量响应"
				case 4:
					summary = "OAM 环回控制"
				case 254:
					summary = "OAM 组织扩展"
				}
			}
		case "omci":
			proto, summary = "omci", "OMCI 管理报文"
		}
		r.Frames = append(r.Frames, ONUFrame{f.MonoNS, dir, f.Len, proto, summary})
	}
	sort.SliceStable(r.Frames, func(i, j int) bool { return r.Frames[i].MonoNS > r.Frames[j].MonoNS })
	r.Frames = r.Frames[:min(32, len(r.Frames))]
	return r
}

func mockONU() ONUReport {
	r := parseONUStatus(`{"driver":{"mode":"10gepon","initialized":true,"tx_enabled":true,"rx_los":false,"service_ready":true,
		"ds_synced":true,"irq_cnt":21043,"epon":{"registered":true,"ds_sync":true,"assigned_llid":12,
		"fec_rx_en":true,"fec_tx_en":false,"churning_active":false,"fec_ok_blocks":20335844,"fec_corr_cwds":0,"fec_uncorr_blks":0,
		"rx_crc32_errs":0,"eop_err_cnt":0,"l1_recov_cnt":0,"l2_recov_cnt":0,"mpcp_rx_disgate":456,
		"mpcp_rx_norgate":87052,"mpcp_rx_register":1,"mpcp_tx_reg_req":1,"mpcp_tx_reg_ack":1,
		"mpcp_tx_report":87051,"mpcp_nack_cnt":0,"mpcp_dereg_cnt":0,"rx_oam_cnt":401,"tx_oam_cnt":799}},
		"pond":{"oam_discovery_complete":true,"oam_ctc_supported":true,"oam_ctc_version":"0x30",
		"authentication_meaning":"authenticated","rx_messages":401,"tx_messages":799,"parse_errors":0}}`)
	now := time.Now().UnixMilli()
	r.Events = []ONUEvent{{4, now - 300000, "oam", "认证成功"}, {3, now - 301000, "oam", "OAM 发现完成"}, {2, now - 303000, "lifecycle", "光口链路已建立"}, {1, now - 305000, "lifecycle", "光口服务已启动"}}
	zero := uint64(0)
	for _, name := range []string{"pon", "lan1", "lan2", "lan3", "lan4"} {
		r.Ports = append(r.Ports, PortErrors{name, &zero, &zero, &zero, &zero})
	}
	return r
}
