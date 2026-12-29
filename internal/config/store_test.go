package config

import (
	"strings"
	"testing"

	"modemlab/internal/model"
)

func TestParseRealBridgeUCI(t *testing.T) {
	// Sanitized F7005TV3 uci show network sample: anonymous @device[0] (br-lan) + named iptv_br (br-iptv) + non-bridge eth0
	uciOut := `network.loopback=interface
network.loopback.device='lo'
network.@device[0]=device
network.@device[0].name='br-lan'
network.@device[0].type='bridge'
network.@device[0].ports='pon' 'lan1'
network.@device[0].igmp_snooping='0'
network.iptv_br=device
network.iptv_br.name='br-iptv'
network.iptv_br.type='bridge'
network.iptv_br.ports='pon.85' 'pon.51' 'lan1.85'
network.iptv_br.igmp_snooping='0'
network.@device[1]=device
network.@device[1].name='eth0'
network.@device[1].type='normal'
`
	mgmt := model.ManagementConfig{
		BridgeName: "br-lan",
		IPAddr:     "192.168.1.1",
		Netmask:    "255.255.255.0",
	}
	cfg := parseRealBridgeUCI(uciOut, true, false, mgmt)
	if !cfg.Offload.EPONUntagged || cfg.Offload.GPONUntagged {
		t.Fatalf("unexpected offload flags: %+v", cfg.Offload)
	}
	if len(cfg.Bridges) != 2 {
		t.Fatalf("expected 2 bridges, got %d", len(cfg.Bridges))
	}

	brLan := cfg.Bridges[0]
	if brLan.Name != "br-lan" || brLan.PONMode != "untagged" || brLan.LANMode != "untagged" || len(brLan.LANPorts) != 1 || brLan.LANPorts[0] != "lan1" {
		t.Fatalf("unexpected br-lan: %+v", brLan)
	}

	brIptv := cfg.Bridges[1]
	if brIptv.Name != "br-iptv" || brIptv.PONMode != "vlan" || brIptv.PONVLAN != 85 || brIptv.McastVLAN != 51 || brIptv.LANMode != "vlan" || brIptv.LANVLAN != 85 || brIptv.IGMPSnooping {
		t.Fatalf("unexpected br-iptv: %+v", brIptv)
	}
}

func TestBridgeVLANRoundTrip(t *testing.T) {
	for _, ports := range []string{
		"pon.85 pon.51 lan1.41",
		"pon.85 pon.51 lan1.51",
		"pon.85 pon.51 lan1",
		"pon pon.51 lan1.41",
	} {
		t.Run(ports, func(t *testing.T) {
			out := "network.iptv=device\nnetwork.iptv.name='br-iptv'\nnetwork.iptv.type='bridge'\nnetwork.iptv.ports='" +
				strings.ReplaceAll(ports, " ", "' '") + "'\n"
			cfg := parseRealBridgeUCI(out, false, false, model.ManagementConfig{})
			if len(cfg.Bridges) != 1 {
				t.Fatalf("unexpected bridges: %+v", cfg.Bridges)
			}
			if got := strings.Join(buildBridgeMembers(cfg.Bridges[0]), " "); got != ports {
				t.Fatalf("rewritten ports = %q, want %q", got, ports)
			}
		})
	}
}

func TestParsePONDeviceFromNetworkUCI(t *testing.T) {
	uciOut := `network.@device[0]=device
network.@device[0].name='br-lan'
network.@device[0].type='bridge'
network.pon_dev=device
network.pon_dev.name='pon'
network.pon_dev.macaddr='00:11:22:33:44:55'
`
	sec, mac := parsePONDeviceFromNetworkUCI(uciOut)
	if sec != "pon_dev" || mac != "00:11:22:33:44:55" {
		t.Fatalf("parsePONDeviceFromNetworkUCI = (%q, %q), want (pon_dev, 00:11:22:33:44:55)", sec, mac)
	}
}

func TestPlanPONValidation(t *testing.T) {
	st := NewStore(true)

	// Valid GPON with PLOAM password -> masked in steps
	steps, err := st.PlanPON(model.PONConfig{
		Mode:         "gpon",
		OperatorID:   "CTC",
		OAMOperator:  "ctc",
		LOID:         "123456",
		SerialNumber: "ZTEG12345678",
		PLOAMPass:    "secret1234",
		PONMAC:       "00:11:22:33:44:55",
	})
	if err != nil {
		t.Fatalf("expected valid GPON config, got error: %v", err)
	}
	joined := strings.Join(steps, "\n")
	if !strings.Contains(joined, "uci set pon.main.registration_id='***'") {
		t.Fatalf("expected masked pon.main.registration_id step, got:\n%s", joined)
	}
	if strings.Contains(joined, "ploam_password") {
		t.Fatalf("must not emit unsupported pon.main.ploam_password key:\n%s", joined)
	}
	if !strings.Contains(joined, "uci set network.pon_dev.macaddr='00:11:22:33:44:55'") || !strings.Contains(joined, "uci commit pon") || !strings.Contains(joined, "/etc/init.d/zte-pond restart") {
		t.Fatalf("expected pon.main / network macaddr / zte-pond steps, got:\n%s", joined)
	}
	if strings.Contains(joined, "zte-pon.@pon") || strings.Contains(joined, "secret1234") {
		t.Fatalf("must not emit legacy zte-pon path or raw registration_id:\n%s", joined)
	}

	// EPON ignores PLOAM password in steps
	stepsEPON, err := st.PlanPON(model.PONConfig{
		Mode:      "10gepon_asym",
		PLOAMPass: "secret1234",
	})
	if err != nil {
		t.Fatalf("expected valid 10gepon_asym config, got error: %v", err)
	}
	if strings.Contains(strings.Join(stepsEPON, "\n"), "registration_id") || strings.Contains(strings.Join(stepsEPON, "\n"), "ploam_password") {
		t.Fatalf("EPON mode should not emit registration_id step")
	}

	invalidCases := []struct {
		name string
		cfg  model.PONConfig
	}{
		{"empty mode", model.PONConfig{Mode: ""}},
		{"unsupported xgspon", model.PONConfig{Mode: "xgspon"}},
		{"unsupported 10gepon_sym", model.PONConfig{Mode: "10gepon_sym"}},
		{"invalid mac", model.PONConfig{Mode: "epon", PONMAC: "not-a-mac"}},
		{"short mac", model.PONConfig{Mode: "epon", PONMAC: "00:11:22:33:44"}},
		{"single quote in loid", model.PONConfig{Mode: "epon", LOID: "abc';rm -rf /"}},
		{"control char in sn", model.PONConfig{Mode: "xgpon", SerialNumber: "ZTEG\n1234"}},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := st.PlanPON(tc.cfg); err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
		})
	}
}

func TestPlanBridgeValidation(t *testing.T) {
	st := NewStore(true)

	validCfg := func() model.BridgePageConfig {
		return model.BridgePageConfig{
			Bridges: []model.BridgeRule{
				{Name: "br-lan", PONMode: "untagged", LANPorts: []string{"lan1"}, LANMode: "untagged"},
				{Name: "br-iptv", PONMode: "vlan", PONVLAN: 85, McastVLAN: 51, LANPorts: []string{"lan1"}, LANMode: "vlan", LANVLAN: 85},
			},
			Offload:    model.OffloadConfig{EPONUntagged: true},
			Management: model.ManagementConfig{BridgeName: "br-lan", IPAddr: "192.168.1.1", Netmask: "255.255.255.0"},
		}
	}

	if _, err := st.PlanBridge(validCfg()); err != nil {
		t.Fatalf("expected valid bridge config, got error: %v", err)
	}

	tests := []struct {
		name   string
		mutate func(*model.BridgePageConfig)
	}{
		{"empty bridges", func(c *model.BridgePageConfig) { c.Bridges = nil }},
		{"duplicate bridge name", func(c *model.BridgePageConfig) { c.Bridges[1].Name = "br-lan" }},
		{"colliding UCI sections", func(c *model.BridgePageConfig) {
			c.Bridges[1].Name = "br-tv-a"
			c.Bridges = append(c.Bridges, model.BridgeRule{Name: "br-tv_a", PONMode: "vlan", PONVLAN: 86, LANPorts: []string{"lan2"}, LANMode: "untagged"})
		}},
		{"empty bridge suffix", func(c *model.BridgePageConfig) { c.Bridges[1].Name = "br-" }},
		{"overlong bridge name", func(c *model.BridgePageConfig) { c.Bridges[1].Name = "br-1234567890123" }},
		{"nonexistent LAN", func(c *model.BridgePageConfig) { c.Bridges[0].LANPorts = []string{"lan5"} }},
		{"PON as LAN", func(c *model.BridgePageConfig) { c.Bridges[0].LANPorts = []string{"pon"} }},
		{"management on service bridge", func(c *model.BridgePageConfig) { c.Management.BridgeName = "br-iptv" }},
		{"invalid bridge name prefix", func(c *model.BridgePageConfig) { c.Bridges[1].Name = "iptv0" }},
		{"unsafe bridge name char", func(c *model.BridgePageConfig) { c.Bridges[1].Name = "br-a'b" }},
		{"pon vlan mode missing vlan", func(c *model.BridgePageConfig) { c.Bridges[1].PONVLAN = 0 }},
		{"pon vlan out of range", func(c *model.BridgePageConfig) { c.Bridges[1].PONVLAN = 4095 }},
		{"lan vlan mode missing vlan", func(c *model.BridgePageConfig) { c.Bridges[1].LANVLAN = 0 }},
		{"mcast vlan out of range", func(c *model.BridgePageConfig) { c.Bridges[1].McastVLAN = 5000 }},
		{"same bridge unicast and multicast", func(c *model.BridgePageConfig) { c.Bridges[1].McastVLAN = 85 }},
		{"untagged multicast", func(c *model.BridgePageConfig) { c.Bridges[0].McastVLAN = 52 }},
		{"multicast before unicast", func(c *model.BridgePageConfig) {
			c.Bridges[0].PONMode, c.Bridges[0].PONVLAN, c.Bridges[0].McastVLAN = "vlan", 42, 85
		}},
		{"unicast before multicast", func(c *model.BridgePageConfig) {
			c.Bridges[0].PONMode, c.Bridges[0].PONVLAN = "vlan", 51
		}},
		{"duplicate multicast", func(c *model.BridgePageConfig) {
			c.Bridges[0].PONMode, c.Bridges[0].PONVLAN, c.Bridges[0].McastVLAN = "vlan", 42, 51
		}},
		{"invalid mgmt ip", func(c *model.BridgePageConfig) { c.Management.IPAddr = "999.1.1.1" }},
		{"invalid mgmt netmask non-contiguous", func(c *model.BridgePageConfig) { c.Management.Netmask = "255.0.255.0" }},
		{"invalid mgmt netmask zero", func(c *model.BridgePageConfig) { c.Management.Netmask = "0.0.0.0" }},
		{"invalid mgmt gateway", func(c *model.BridgePageConfig) { c.Management.Gateway = "bad-gw" }},
		{"mtu too small", func(c *model.BridgePageConfig) { c.Bridges[0].MTU = 500 }},
		{"mtu too large", func(c *model.BridgePageConfig) { c.Bridges[0].MTU = 9001 }},
		{"invalid bridge mac", func(c *model.BridgePageConfig) { c.Bridges[0].MACAddr = "not-a-mac" }},
		{"unsafe bridge mac", func(c *model.BridgePageConfig) { c.Bridges[0].MACAddr = "00:11:22:33:44:55';reboot" }},
		{"deleted management bridge", func(c *model.BridgePageConfig) { c.Bridges = c.Bridges[1:] }},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg := validCfg()
			tc.mutate(&cfg)
			if _, err := st.PlanBridge(cfg); err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
		})
	}
}

func TestPlanNTPAndExportBundle(t *testing.T) {
	st := NewStore(true)

	steps, err := st.PlanNTP(model.NTPConfig{Enabled: true, Servers: []string{"192.168.1.2", "ntp.aliyun.com"}})
	if err != nil {
		t.Fatalf("expected valid NTP config, got error: %v", err)
	}
	if !strings.Contains(strings.Join(steps, "\n"), "system.ntp.enabled='1'") {
		t.Fatalf("expected enabled='1' in steps: %v", steps)
	}

	offSteps, err := st.PlanNTP(model.NTPConfig{Enabled: false})
	if err != nil {
		t.Fatalf("expected disabled NTP to succeed, got error: %v", err)
	}
	if !strings.Contains(strings.Join(offSteps, "\n"), "system.ntp.enabled='0'") {
		t.Fatalf("expected enabled='0' in steps: %v", offSteps)
	}

	if _, err := st.PlanNTP(model.NTPConfig{Enabled: true, Servers: nil}); err == nil {
		t.Fatalf("expected error for enabled NTP with empty servers")
	}
	if _, err := st.PlanNTP(model.NTPConfig{Enabled: true, Servers: []string{"192.168.1.2';reboot"}}); err == nil {
		t.Fatalf("expected error for NTP server with single quote")
	}

	bundle := st.ExportBundle(model.PPUStatus{})
	if !bundle.NTP.Enabled || len(bundle.NTP.Servers) == 0 {
		t.Fatalf("expected ExportBundle to include NTP config, got %+v", bundle.NTP)
	}
}

func TestPlanSSHAndParseDropbearInterface(t *testing.T) {
	st := NewStore(true)
	stepsAll, err := st.PlanSSH(model.SSHConfig{
		Enabled:          true,
		Port:             22,
		PasswordAuth:     true,
		RootPasswordAuth: true,
		Interface:        "all",
	})
	if err != nil {
		t.Fatalf("expected Interface=all to succeed, got %v", err)
	}
	if !strings.Contains(strings.Join(stepsAll, "\n"), "uci delete dropbear.main.Interface") {
		t.Fatalf("expected Interface=all to emit uci delete, got %v", stepsAll)
	}
	if _, err := st.PlanSSH(model.SSHConfig{
		Enabled:          true,
		Port:             22,
		PasswordAuth:     true,
		RootPasswordAuth: true,
		Interface:        "wan';reboot",
	}); err == nil {
		t.Fatalf("expected invalid SSH Interface to be rejected")
	}
	_, parsed := ParseDropbearUCI("dropbear.main=dropbear\ndropbear.main.enable='1'\ndropbear.main.Port='22'\n")
	if parsed.Interface != "all" {
		t.Fatalf("expected omitted Interface in dropbear UCI to parse as 'all', got %q", parsed.Interface)
	}
}
