package collector

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func assertNoONULeak(t *testing.T, report any) {
	t.Helper()
	raw, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"SECRET", "secret", "src_mac", "dst_mac", "mac_addr", "hex", "loid", "password", "message\""} {
		if strings.Contains(string(raw), forbidden) {
			t.Fatalf("unexpected field or leaked value %q", forbidden)
		}
	}
}

func TestONUStatusWhitelist(t *testing.T) {
	r := parseONUStatus(`{
		"driver":{"mode":"10gepon","sn":"SECRET","loid":"SECRET","irq_cnt":123,"rx_los":false,
		"epon":{"assigned_llid":"0x000a","mac_addr":"SECRET","registered":true,"ds_sync":1,
		"fec_ok_blocks":4294967295,"fec_corr_cwds":0,"fec_uncorr_blks":1,"mpcp_tx_report":222,
		"l1_recov_cnt":2,"l2_recov_cnt":3,"rx_oam_cnt":77,"tx_oam_cnt":88}},
		"pond":{"oam_ctc_supported":true,"oam_ctc_version":"0x30","authentication_meaning":"authenticated",
		"last_transaction":{"data":"SECRET"},"parse_errors":0},"factory":{"password":"SECRET"}}`)
	assertNoONULeak(t, r)
	if len(r.Warnings) > 0 || r.Mode != "10gepon" || r.Driver["irq_cnt"] != uint64(123) || r.Driver["rx_los"] != false || r.Pond["oam_ctc_version"] != "0x30" || r.EPON["registered"] != true || r.EPON["ds_sync"] != true {
		t.Fatalf("unexpected report %+v", r)
	}
	for k, want := range map[string]uint64{"assigned_llid": 10, "fec_ok_blocks": 4294967295, "fec_corr_cwds": 0, "fec_uncorr_blks": 1, "mpcp_tx_report": 222, "l1_recov_cnt": 2, "l2_recov_cnt": 3, "rx_oam_cnt": 77, "tx_oam_cnt": 88} {
		if r.EPON[k] != want {
			t.Fatalf("%s=%v, want %d", k, r.EPON[k], want)
		}
	}
}

func TestONUStatusStringFlagsAndCounters(t *testing.T) {
	r := parseONUStatus(`{
		"driver":{"mode":"10gepon","initialized":"1","tx_enabled":"1","rx_los":"0","ds_synced":"1","service_ready":"1","omci_rx_cnt":"62059","fifo_recoveries":"0"},
		"pond":{"oam_discovery_complete":true,"parse_errors":0}}`)
	if r.Driver["tx_enabled"] != true || r.Driver["rx_los"] != false || r.Driver["service_ready"] != true || r.Driver["initialized"] != true || r.Driver["ds_synced"] != true {
		t.Fatalf("string flags not parsed: %+v", r.Driver)
	}
	if r.Driver["omci_rx_cnt"] != uint64(62059) || r.Driver["fifo_recoveries"] != uint64(0) {
		t.Fatalf("string counters not parsed: %+v", r.Driver)
	}
}

func TestONUUnavailableNotZero(t *testing.T) {
	for _, raw := range []string{"", "null", "{}", `{"driver":{"mode":"epon"}}`,
		`{"driver":{"mode":"SECRET","epon":{"fec_ok_blocks":-1,"fec_uncorr_blks":1.25,"registered":{"key":"SECRET"},"assigned_llid":"SECRET"}},"pond":{"oam_ctc_version":"SECRET","authentication_meaning":"SECRET"}}`} {
		r := parseONUStatus(raw)
		assertNoONULeak(t, r)
		if len(r.Warnings) == 0 || len(r.EPON) != 0 {
			t.Fatalf("unavailable counters=%+v", r)
		}
	}
	gpon := parseONUStatus(`{"driver":{"mode":"gpon","omci_rx_cnt":3,"fifo_recoveries":2,"epon":{"registered":false}},"pond":{"parse_errors":0}}`)
	if len(gpon.Warnings) > 0 || len(gpon.EPON) > 0 || gpon.Driver["fifo_recoveries"] != uint64(2) {
		t.Fatalf("unexpected GPON report %+v", gpon)
	}
}

func TestONUEventsSafeAndOrdered(t *testing.T) {
	r := ONUReport{}
	if r.readEvents("null") || r.readEvents("{") || !r.readEvents("[]") {
		t.Fatal("event availability")
	}
	ok := r.readEvents(`[
		{"sequence":2,"timestamp_ms":20,"kind":"oam","message":"CTC auth SUCCESS SECRET"},
		{"sequence":3,"timestamp_ms":10,"kind":"oam","message":"CTC auth failed SECRET"},
		{"sequence":1,"kind":"SECRET","message":"SECRET"}]`)
	assertNoONULeak(t, r)
	if !ok || len(r.Events) != 3 || r.Events[0].TimestampMS != 10 || r.Events[0].Summary != "认证失败" || r.Events[1].Summary != "认证成功" || r.Events[2].Kind != "other" {
		t.Fatalf("events %+v", r.Events)
	}
}

func TestONUFramesRedactionAndBounds(t *testing.T) {
	dump := parseONUFrames(`{"total_captured":34,"frames":[
	{"protocol":"epon_oam","mono_ns":6,"len":64,"dir":"rx","oam_code":"0xfe","src_mac":"SECRET","summary":"SECRET","hex":"SECRET"},
	{"protocol":"SECRET","dir":"SECRET","mono_ns":2,"dst_mac":"SECRET"},
	{"protocol":"epon_oam","mono_ns":7,"oam_code_num":0,"oam_code_name":"SECRET","dir":"TX"}]}`)
	assertNoONULeak(t, dump)
	if dump.TotalCaptured == nil || *dump.TotalCaptured != 34 || len(dump.Frames) != 3 || dump.Frames[0].Summary != "OAM 信息" || dump.Frames[1].Summary != "OAM 组织扩展" || dump.Frames[1].Dir != "RX" || dump.Frames[2].Protocol != "unknown" {
		t.Fatalf("unexpected frames %+v", dump)
	}
	var frames []string
	for i := range 50 {
		frames = append(frames, fmt.Sprintf(`{"mono_ns":%d,"protocol":"omci","dir":"TX","len":44}`, i))
	}
	full := parseONUFrames(`{"frames":[` + strings.Join(frames, ",") + `]}`)
	if len(full.Frames) != 32 || full.Frames[0].MonoNS != 49 || full.Frames[31].MonoNS != 18 {
		t.Fatal("wrong snapshot window")
	}
	if len(parseONUFrames("{}").Warnings) == 0 || len(parseONUFrames(`{"frames":[]}`).Warnings) > 0 {
		t.Fatal("empty snapshot must differ from unavailable")
	}
}

func TestONUPhysicalPortCounters(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "pon", "statistics")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for name, val := range map[string]string{"tx_errors": "42\n", "rx_errors": "0", "rx_dropped": "bad"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(val), 0600); err != nil {
			t.Fatal(err)
		}
	}
	r := ONUReport{}
	r.readPortErrors(root)
	if len(r.Ports) != 5 || len(r.Warnings) == 0 {
		t.Fatalf("ports %+v", r)
	}
	p := r.Ports[0]
	if p.Name != "pon" || p.TXErrors == nil || *p.TXErrors != 42 || p.RXErrors == nil || *p.RXErrors != 0 || p.RXDropped != nil || p.TXDropped != nil {
		t.Fatalf("port values %+v", p)
	}
}

func TestONUMock(t *testing.T) {
	c := New(true, "test")
	r := c.CollectONU()
	f := c.CollectFrames()
	if len(r.Warnings)+len(f.Warnings) > 0 || len(r.Events) == 0 || len(f.Frames) == 0 || len(r.Ports) != 5 {
		t.Fatal("mock is incomplete")
	}
}
