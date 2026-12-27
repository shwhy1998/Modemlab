package collector

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"modemlab/internal/model"
)

func boolPtr(v bool) *bool { return &v }

func (c *Collector) CollectPONDetail() model.PONDetail {
	if c.mock {
		return mockPONDetail()
	}
	out, err := c.runPONCmd("zte-ponctl", "status-json")
	if err != nil || strings.TrimSpace(out) == "" {
		return model.PONDetail{
			Factory: model.PONFactoryInfo{PONDev: "pon"},
			Flows:   []model.PONFlow{},
		}
	}
	return parsePONDetail(out)
}

func mockPONDetail() model.PONDetail {
	return model.PONDetail{
		Factory: model.PONFactoryInfo{
			Model:    "ZTE ZXHN F7005TV3",
			HWVer:    "V1.1",
			SN:       "ZTEG147BB740",
			VendorID: "ZTEG",
			MAC:      "00:11:22:33:44:55",
			PONDev:   "pon",
		},
		Signals: model.PONSignals{
			IsEPON:      true,
			Initialized: true,
			InitStage:   "ready",
			RxLOS:       false,
			OPSD:        boolPtr(true),
			TxEnabled:   true,
			PLLLocked:   true,
			CDRLocked:   true,
			DSSynced:    true,
		},
		Optical: model.PONOpticalDetail{
			Chip:           "GN28L96",
			I2CBus:         "0",
			Calibrated:     true,
			CalibStatus:    "already_calibrated",
			CalibSource:    "xgpon.bin",
			CalibPartition: "mtd4",
			A2Status:       "raw",
			DDMValid:       true,
			RxPowerDBm:     -16.52,
			TxPowerDBm:     1.70,
			TempC:          58.5,
			VccV:           3.29,
			TxBiasMA:       14.2,
			DDMRxOffset:    0,
			DDMTxOffset:    0,
		},
		Flows: []model.PONFlow{
			{
				Multicast: false,
				Held:      false,
				AllocID:   "—",
				GEMID:     "0x000c",
				UNIVID:    "Untagged",
				ANIVID:    "Untagged",
				VLANAct:   "PASS",
				PBitMask:  "Any",
				AESEnable: true,
			},
			{
				Multicast: false,
				Held:      false,
				AllocID:   "—",
				GEMID:     "0x000c",
				UNIVID:    "85",
				ANIVID:    "85",
				VLANAct:   "PASS",
				PBitMask:  "P0,4",
				AESEnable: true,
			},
			{
				Multicast: true,
				Held:      false,
				AllocID:   "—",
				GEMID:     "0x0fff",
				UNIVID:    "Untagged",
				ANIVID:    "51",
				VLANAct:   "PUSH_ANI",
				PBitMask:  "P5",
				AESEnable: false,
			},
		},
	}
}

func parsePONDetail(raw string) model.PONDetail {
	d := model.PONDetail{
		Factory: model.PONFactoryInfo{PONDev: "pon"},
		Flows:   []model.PONFlow{},
	}
	var root map[string]any
	if err := json.Unmarshal([]byte(raw), &root); err != nil {
		return d
	}

	if fac, ok := root["factory"].(map[string]any); ok {
		d.Factory.Model = mapStr(fac, "model")
		d.Factory.HWVer = mapStr(fac, "hw_ver")
		d.Factory.SN = mapStr(fac, "sn")
		d.Factory.VendorID = mapStr(fac, "vendor_id")
		d.Factory.MAC = mapStr(fac, "mac")
	}
	if netdevs, ok := root["netdevs"].(map[string]any); ok {
		if pon, ok := netdevs["pon"].(map[string]any); ok {
			if name := mapStr(pon, "name"); name != "" {
				d.Factory.PONDev = name
			}
		}
	}

	drv, _ := root["driver"].(map[string]any)
	pond, _ := root["pond"].(map[string]any)
	mode := strings.ToLower(mapStr(drv, "mode"))
	proto := strings.ToLower(mapStr(pond, "protocol"))
	isEPON := strings.Contains(mode, "epon") || proto == "oam" || proto == "epon_oam" || drv["epon"] != nil

	d.Signals = model.PONSignals{
		IsEPON:      isEPON,
		Initialized: mapBool(drv, "initialized"),
		InitStage:   mapStr(drv, "init_stage"),
		RxLOS:       mapBool(drv, "rx_los"),
		TxEnabled:   mapBool(drv, "tx_enabled"),
		PLLLocked:   mapBool(drv, "pll_locked"),
		CDRLocked:   mapBool(drv, "cdr_locked"),
		DSSynced:    mapBool(drv, "ds_synced"),
	}
	if _, has := drv["bosa_opsd"]; has && drv["bosa_opsd"] != nil && drv["bosa_opsd"] != "" {
		d.Signals.OPSD = boolPtr(mapBool(drv, "bosa_opsd"))
	}
	if !isEPON {
		d.Signals.KeysDerived = boolPtr(mapBool(drv, "keys_derived"))
		d.Signals.OMCIMICVerified = boolPtr(mapBool(drv, "omci_mic_verified"))
	}

	if opt, ok := root["optical"].(map[string]any); ok {
		calibStatus := mapStr(opt, "calib_status")
		calibrated := mapBool(opt, "calibrated")
		if _, explicit := opt["calibrated"]; !explicit {
			calibrated = calibStatus == "applied" || calibStatus == "already_calibrated"
		}
		a2 := mapStr(opt, "a2_status")
		ddmValid := calibrated && !mapBool(opt, "calib_busy") && a2 == "raw"
		if v, ok := opt["ddm_valid"].(bool); ok {
			ddmValid = ddmValid && v
		}
		d.Optical = model.PONOpticalDetail{
			Chip:           mapStr(opt, "chip"),
			I2CBus:         mapScalarStr(opt, "i2c_bus"),
			Calibrated:     calibrated,
			CalibStatus:    calibStatus,
			CalibSource:    mapStr(opt, "calib_source"),
			CalibPartition: mapStr(opt, "calib_partition"),
			A2Status:       a2,
			DDMValid:       ddmValid,
			RxPowerDBm:     mapFloat(opt, "rx_power_dbm"),
			TxPowerDBm:     mapFloat(opt, "tx_power_dbm"),
			TempC:          mapFloat(opt, "temp_c"),
			VccV:           mapFloat(opt, "vcc_v"),
			TxBiasMA:       mapFloat(opt, "tx_bias_ma"),
			DDMRxOffset:    mapFloat(opt, "ddm_rx_offset"),
			DDMTxOffset:    mapFloat(opt, "ddm_tx_offset"),
		}
	}

	if dp, ok := root["datapath"].(map[string]any); ok {
		if cands, ok := dp["candidates"].([]any); ok {
			for _, item := range cands {
				f, ok := item.(map[string]any)
				if !ok {
					continue
				}
				isMc := mapBool(f, "multicast")
				act := strings.ToUpper(mapStr(f, "vlan_act_str"))
				if act == "" {
					act = "PASS"
				}
				uniRaw, hasUni := f["uni_vid"]
				if !hasUni {
					uniRaw = f["vlan_id"]
				}
				aniRaw, hasAni := f["ani_vid"]
				if !hasAni {
					aniRaw = f["vlan_id"]
				}
				allocStr := "—"
				if !isMc {
					if s := mapScalarStr(f, "alloc_id"); s != "" {
						allocStr = s
					}
				}
				gemStr := "—"
				if g := mapFloat(f, "gem_id"); g > 0 {
					gemStr = fmt.Sprintf("%d (0x%x)", int64(g), int64(g))
				} else if s := mapScalarStr(f, "gem_id"); s != "" {
					gemStr = s
				}
				d.Flows = append(d.Flows, model.PONFlow{
					Multicast: isMc,
					Held:      mapBool(f, "held"),
					AllocID:   allocStr,
					GEMID:     gemStr,
					UNIVID:    formatFlowVID(uniRaw),
					ANIVID:    formatFlowVID(aniRaw),
					VLANAct:   act,
					PBitMask:  formatPBitMask(f["pbit_mask"]),
					AESEnable: mapBool(f, "aes_enable"),
				})
			}
		}
	}

	return d
}

func mapStr(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	if s, ok := m[key].(string); ok {
		return strings.TrimSpace(s)
	}
	return ""
}

func mapScalarStr(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	switch v := m[key].(type) {
	case string:
		return strings.TrimSpace(v)
	case float64:
		return strconv.FormatInt(int64(v), 10)
	case int:
		return strconv.Itoa(v)
	}
	return ""
}

func mapFloat(m map[string]any, key string) float64 {
	if m == nil {
		return 0
	}
	switch v := m[key].(type) {
	case float64:
		return v
	case string:
		f, _ := strconv.ParseFloat(strings.TrimSpace(v), 64)
		return f
	}
	return 0
}

func mapBool(m map[string]any, key string) bool {
	if m == nil {
		return false
	}
	switch v := m[key].(type) {
	case bool:
		return v
	case float64:
		return v != 0
	case string:
		s := strings.ToLower(strings.TrimSpace(v))
		return s == "1" || s == "true" || s == "yes" || s == "on"
	}
	return false
}

func formatFlowVID(v any) string {
	var n int64
	switch x := v.(type) {
	case float64:
		n = int64(x)
	case string:
		parsed, err := strconv.ParseInt(strings.TrimSpace(x), 10, 64)
		if err != nil {
			return strings.TrimSpace(x)
		}
		n = parsed
	default:
		return "Any"
	}
	if n == 65534 {
		return "Untagged"
	}
	if n <= 0 || n == 4096 || n == 65535 {
		return "Any"
	}
	return strconv.FormatInt(n, 10)
}

func formatPBitMask(v any) string {
	var n int
	switch x := v.(type) {
	case float64:
		n = int(x)
	case string:
		parsed, err := strconv.Atoi(strings.TrimSpace(x))
		if err != nil {
			return "—"
		}
		n = parsed
	default:
		return "—"
	}
	if n <= 0 {
		return "—"
	}
	if (n & 0xff) == 0xff {
		return "Any"
	}
	var bits []string
	for i := 0; i < 8; i++ {
		if n&(1<<i) != 0 {
			bits = append(bits, strconv.Itoa(i))
		}
	}
	return "P" + strings.Join(bits, ",")
}
