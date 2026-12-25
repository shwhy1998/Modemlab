package collector

import "testing"

func TestIsPONOnline(t *testing.T) {
	tests := []struct {
		name      string
		linkState string
		authState string
		want      bool
	}{
		{"epon up authenticated", "EPON_LINK_UP", "authenticated", true},
		{"gpon O5 empty auth", "O5", "", true},
		{"unauthenticated only", "", "unauthenticated", false},
		{"link up but unauthenticated", "EPON_LINK_UP", "unauthenticated", false},
		{"link up but auth failed", "EPON_LINK_UP", "AUTH_FAILED", false},
		{"link down but authenticated", "EPON_LINK_DOWN", "authenticated", false},
		{"los state", "LOS", "", false},
		{"unknown states", "UNKNOWN", "unknown", false},
		{"auth_ok only", "", "auth_ok", true},
		{"auth pending", "", "AUTH_PENDING", false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := isPONOnline(tc.linkState, tc.authState); got != tc.want {
				t.Fatalf("isPONOnline(%q, %q) = %v, want %v", tc.linkState, tc.authState, got, tc.want)
			}
		})
	}
}

func TestParsePONJSON(t *testing.T) {
	onlineRaw := `{
		"mode": "10gepon_asym",
		"operator": "CTC",
		"link_state": "EPON_LINK_UP",
		"auth_state": "authenticated",
		"llid": "0x000c",
		"rx_power_dbm": -16.52,
		"tx_power_dbm": -0.45,
		"temp_c": 58.5,
		"voltage_v": 3.28,
		"bias_ma": 13.1,
		"crc32": 2,
		"eop_err": 1
	}`
	st := parsePONJSON(onlineRaw)
	if !st.Online {
		t.Fatalf("expected online=true, got false")
	}
	if st.OpticalGrade != "ok" {
		t.Fatalf("expected optical_grade=ok, got %q", st.OpticalGrade)
	}
	if st.TxPowerDBm != -0.45 || st.VoltageV != 3.28 || st.BiasMA != 13.1 || st.CRC32Err != 2 || st.EOPErr != 1 {
		t.Fatalf("unexpected parsed fields: %+v", st)
	}

	unauthRaw := `{
		"mode": "10gepon_asym",
		"link_state": "EPON_LINK_UP",
		"auth_state": "unauthenticated",
		"rx_power_dbm": -18.0
	}`
	stUnauth := parsePONJSON(unauthRaw)
	if stUnauth.Online {
		t.Fatalf("expected unauthenticated PON to be offline")
	}
	if stUnauth.OpticalGrade != "loss" {
		t.Fatalf("expected offline PON optical_grade=loss, got %q", stUnauth.OpticalGrade)
	}

	// Sanitized F7005TV3 zte-ponctl status-json (schema_version=2) sample
	schemaV2Raw := `{
		"schema_version": 2,
		"driver": {
			"mode": "10gepon",
			"onu_state": "EPON_LINK_UP",
			"onu_id": "12 (0x000c)",
			"epon": {
				"assigned_llid": "0x000c",
				"rx_crc32_errs": 3,
				"eop_err_cnt": 1
			}
		},
		"pond": {
			"oam_profile": "ctc",
			"authentication_meaning": "authenticated"
		},
		"optical": {
			"rx_power_dbm": -16.84,
			"tx_power_dbm": 1.82,
			"temp_c": 56.2,
			"vcc_v": 3.312,
			"tx_bias_ma": 11.76
		}
	}`
	stV2 := parsePONJSON(schemaV2Raw)
	if !stV2.Online || stV2.Mode != "10gepon" || stV2.Operator != "ctc" || stV2.LinkState != "EPON_LINK_UP" || stV2.AuthState != "authenticated" {
		t.Fatalf("unexpected schema v2 core fields: %+v", stV2)
	}
	if stV2.LLID != "12 (0x000c)" || stV2.VoltageV != 3.312 || stV2.BiasMA != 11.76 || stV2.CRC32Err != 3 || stV2.EOPErr != 1 || stV2.OpticalGrade != "ok" {
		t.Fatalf("unexpected schema v2 optical/err fields: %+v", stV2)
	}
}

func TestClassifyOptical(t *testing.T) {
	tests := []struct {
		online bool
		rx     float64
		want   string
	}{
		{false, -16.0, "loss"},
		{true, 0, "loss"},
		{true, -32.0, "loss"},
		{true, -35.0, "loss"},
		{true, -24.5, "ok"},
		{true, -16.5, "ok"},
		{true, -8.0, "ok"},
		{true, -26.0, "warn"},
		{true, -5.0, "warn"},
	}

	for _, tc := range tests {
		if got := classifyOptical(tc.online, tc.rx); got != tc.want {
			t.Fatalf("classifyOptical(%v, %v) = %q, want %q", tc.online, tc.rx, got, tc.want)
		}
	}
}

func TestParsePPUDebug(t *testing.T) {
	sample := `ppu_armed=1 d13u_armed=1 vid_key_active=1 active_wan_port=6 active_count=2 pon_active_count=2 fdb_cache=29 fdb_hw=25 ovf=0
slot[0]: br-iptv mode=pon pon=pon.85 mcast=pon.51 lan=lan1.85 fdb_sw=4 fdb_hw=0
slot[1]: br-lan mode=pon-untagged l3=1 pon=pon lan=lan1 fdb_sw=25 fdb_hw=25`

	st := parsePPUDebug(sample)
	if !st.Available || !st.PPUArmed || !st.D13UArmed || !st.VidKeyActive {
		t.Fatalf("expected PPU flags armed, got %+v", st)
	}
	if st.ActiveCount != 2 || st.PONActiveCount != 2 || st.FDBCache != 29 || st.FDBHW != 25 || st.Overflow != 0 {
		t.Fatalf("unexpected PPU counters: %+v", st)
	}
	if len(st.Slots) != 2 {
		t.Fatalf("expected 2 slots, got %d", len(st.Slots))
	}
	if st.Slots[0].Bridge != "br-iptv" || st.Slots[0].PONDev != "pon.85" || st.Slots[0].McastDev != "pon.51" || st.Slots[0].LANDev != "lan1.85" {
		t.Fatalf("unexpected slot[0]: %+v", st.Slots[0])
	}
	if st.Slots[1].Bridge != "br-lan" || !st.Slots[1].L3 || st.Slots[1].Mode != "pon-untagged" || st.Slots[1].FDBHW != 25 {
		t.Fatalf("unexpected slot[1]: %+v", st.Slots[1])
	}

	// Sanitized F7005TV3 /sys/kernel/debug/zx279133-l2br real sample (no colon after slot[n], ports=..., mcast=-)
	realSample := `ppu_armed=1 d13u_armed=1 vid_key_active=1 active_wan_port=6 active_count=2 pon_active_count=2 fdb_cache=45 fdb_hw=43 ovf=0
slot[0] mode=pon l3=0 br=br-iptv pon=pon.85 mcast=pon.51 ports=lan1.85 fdb_sw=4 fdb_hw=2
slot[1] mode=pon-untagged l3=1 br=br-lan pon=pon mcast=- ports=lan1 fdb_sw=41 fdb_hw=41`

	stReal := parsePPUDebug(realSample)
	if len(stReal.Slots) != 2 {
		t.Fatalf("expected 2 real slots, got %d", len(stReal.Slots))
	}
	if stReal.Slots[0].Bridge != "br-iptv" || stReal.Slots[0].PONDev != "pon.85" || stReal.Slots[0].McastDev != "pon.51" || stReal.Slots[0].LANDev != "lan1.85" || stReal.Slots[0].FDBHW != 2 {
		t.Fatalf("unexpected real slot[0]: %+v", stReal.Slots[0])
	}
	if stReal.Slots[1].Bridge != "br-lan" || !stReal.Slots[1].L3 || stReal.Slots[1].PONDev != "pon" || stReal.Slots[1].McastDev != "" || stReal.Slots[1].LANDev != "lan1" || stReal.Slots[1].FDBHW != 41 {
		t.Fatalf("unexpected real slot[1]: %+v", stReal.Slots[1])
	}
}

func TestFormatTimezone(t *testing.T) {
	if got := formatTimezone("Asia/Shanghai\n", "CST-8\n"); got != "Asia/Shanghai (CST-8)" {
		t.Fatalf("both present: got %q", got)
	}
	if got := formatTimezone("'UTC'\n", ""); got != "UTC" {
		t.Fatalf("zonename only: got %q", got)
	}
	if got := formatTimezone("", "CST-8"); got != "CST-8" {
		t.Fatalf("etcTZ only: got %q", got)
	}
	if got := formatTimezone("", ""); got == "" {
		t.Fatalf("empty fallback should not be empty")
	}
}
