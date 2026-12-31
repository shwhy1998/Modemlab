package config

import (
	"encoding/json"
	"strings"
	"testing"

	"modemlab/internal/model"
)

func TestExportBundleIncludesHardwareAndPHY(t *testing.T) {
	s, d := newTestPHY(t, "lan1")
	d.uci["cpufreq.cpufreq.governor0"] = "performance"
	d.uci["modemlab.hardware.led_night_mode"] = "1"
	d.uci["modemlab.phy_lan1"] = "phy"
	d.uci["modemlab.phy_lan1.autoneg"] = "1"
	d.uci["modemlab.phy_lan1.eee"] = "0"

	bundle := s.ExportBundle(model.PPUStatus{})
	if bundle.Hardware == nil || bundle.Hardware.Governor != "performance" || !bundle.Hardware.LEDNightMode {
		t.Fatalf("unexpected exported hardware: %+v", bundle.Hardware)
	}
	if len(bundle.PortPHY) != 1 || bundle.PortPHY[0].Name != "lan1" || !bundle.PortPHY[0].AutoNeg || bundle.PortPHY[0].EEE {
		t.Fatalf("unexpected exported port_phy: %+v", bundle.PortPHY)
	}

	raw, err := json.Marshal(bundle)
	if err != nil {
		t.Fatal(err)
	}
	var decoded model.ConfigBundle
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Hardware == nil || len(decoded.PortPHY) != 1 {
		t.Fatalf("round-trip lost hardware/port_phy: %+v", decoded)
	}
}

func TestImportBundleLegacyCompatAndPHYValidation(t *testing.T) {
	legacy := `{"schema_version":1,"pon":{},"bridge":{},"ntp":{}}`
	var decoded model.ConfigBundle
	if err := json.Unmarshal([]byte(legacy), &decoded); err != nil {
		t.Fatalf("legacy json failed: %v", err)
	}
	if decoded.Hardware != nil || len(decoded.PortPHY) != 0 {
		t.Fatalf("legacy json should keep hardware/port_phy empty: %+v", decoded)
	}

	s, d := newTestPHY(t, "lan1")
	d.link = "Speed: 2500Mb/s\nDuplex: Full\nAuto-negotiation: on\n\tSupported pause frame use: No"

	if _, err := s.PlanPortPHYImport([]model.PortPHYConfig{{Name: "lan9", AutoNeg: true}}); err == nil {
		t.Fatal("expected error for invalid port name")
	}
	if _, err := s.PlanPortPHYImport([]model.PortPHYConfig{
		{Name: "lan1", AutoNeg: true},
		{Name: "lan1", AutoNeg: false, SpeedMbps: 1000},
	}); err == nil {
		t.Fatal("expected error for duplicate port")
	}
	if _, err := s.PlanPortPHYImport([]model.PortPHYConfig{{Name: "lan2", AutoNeg: false, SpeedMbps: 2500}}); err == nil {
		t.Fatal("expected error for unsupported speed on lan2")
	}

	// Apply should gracefully skip unsupported pause on lan1 while applying EEE=off and persisting.
	if err := s.ApplyPortPHYImport([]model.PortPHYConfig{
		{Name: "lan1", AutoNeg: true, EEE: false, Pause: true},
	}); err != nil {
		t.Fatalf("ApplyPortPHYImport failed: %v", err)
	}
	if got := strings.Join(d.writes, ";"); got != "--set-eee lan1 eee off" {
		t.Fatalf("writes = %q, want --set-eee lan1 eee off", got)
	}
	if d.uci["modemlab.phy_lan1.eee"] != "0" {
		t.Fatalf("expected persisted eee=0, got %+v", d.uci)
	}
	if _, hasPause := d.uci["modemlab.phy_lan1.pause"]; hasPause {
		t.Fatalf("unsupported pause should not be persisted: %+v", d.uci)
	}
}
