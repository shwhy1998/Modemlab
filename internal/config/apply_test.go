package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"modemlab/internal/model"
)

func TestApplyNTP(t *testing.T) {
	st := NewStore(false)
	var cmds []string
	st.SetRunner(func(name string, args ...string) (string, error) {
		cmd := name + " " + strings.Join(args, " ")
		cmds = append(cmds, cmd)
		if cmd == "uci delete system.ntp.server" {
			return "uci: Entry not found\n", fmt.Errorf("exit status 1")
		}
		return "", nil
	})

	err := st.ApplyNTP(model.NTPConfig{
		Enabled: true,
		Servers: []string{"192.168.1.2", "ntp.aliyun.com"},
	})
	if err != nil {
		t.Fatalf("ApplyNTP failed: %v", err)
	}
	joined := strings.Join(cmds, "\n")
	for _, want := range []string{
		"uci set system.ntp.enabled=1",
		"uci delete system.ntp.server",
		"uci add_list system.ntp.server=192.168.1.2",
		"uci add_list system.ntp.server=ntp.aliyun.com",
		"uci commit system",
		"/etc/init.d/sysntpd restart",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing expected cmd %q in:\n%s", want, joined)
		}
	}
	if strings.Contains(joined, "sh -c") {
		t.Fatalf("must never invoke sh -c: %s", joined)
	}
}

func TestApplyNTPDeleteFailure(t *testing.T) {
	st := NewStore(false)
	st.SetRunner(func(name string, args ...string) (string, error) {
		cmd := name + " " + strings.Join(args, " ")
		switch cmd {
		case "uci set system.ntp.enabled=1":
			return "", nil
		case "uci delete system.ntp.server":
			return "I/O error", fmt.Errorf("exit status 1")
		default:
			t.Fatalf("unexpected command after delete failure: %s", cmd)
			return "", nil
		}
	})
	err := st.ApplyNTP(model.NTPConfig{Enabled: true, Servers: []string{"192.168.1.2"}})
	if err == nil || !strings.Contains(err.Error(), "system.ntp.server") {
		t.Fatalf("expected NTP server deletion error, got %v", err)
	}
}

func TestApplyPON(t *testing.T) {
	st := NewStore(false)
	var cmds []string
	st.SetRunner(func(name string, args ...string) (string, error) {
		line := name + " " + strings.Join(args, " ")
		cmds = append(cmds, line)
		if name == "uci" && len(args) == 2 && args[0] == "show" && args[1] == "network" {
			return "network.pon_dev=device\nnetwork.pon_dev.name='pon'\nnetwork.pon_dev.macaddr='00:11:22:33:44:55'\n", nil
		}
		return "", nil
	})

	err := st.ApplyPON(model.PONConfig{
		Mode:         "gpon",
		OperatorID:   "CTC",
		OAMOperator:  "ctc",
		LOID:         "10000001",
		LOIDPassword: "", // blank must NOT overwrite existing password
		SerialNumber: "ZTEG00000001",
		PLOAMPass:    "testploam",
		PONMAC:       "00:11:22:33:44:66",
	})
	if err != nil {
		t.Fatalf("ApplyPON failed: %v", err)
	}
	joined := strings.Join(cmds, "\n")
	for _, want := range []string{
		"uci set pon.main.mode=gpon",
		"uci set pon.main.loid=10000001",
		"uci set pon.main.registration_id=testploam",
		"uci set network.pon_dev.macaddr=00:11:22:33:44:66",
		"uci commit network",
		"uci commit pon",
		"/etc/init.d/zte-pond restart",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing expected cmd %q in:\n%s", want, joined)
		}
	}
	if strings.Contains(joined, "ploam_password") {
		t.Fatalf("must not write unsupported pon.main.ploam_password:\n%s", joined)
	}
	if strings.Contains(joined, "loid_password") {
		t.Fatalf("empty loid_password should not be written:\n%s", joined)
	}

	// Empty LOID and SerialNumber must NOT overwrite existing UCI values (P0-1)
	cmds = nil
	if err := st.ApplyPON(model.PONConfig{
		Mode:        "10gepon_asym",
		OperatorID:  "CTC",
		OAMOperator: "ctc",
	}); err != nil {
		t.Fatalf("ApplyPON with empty LOID/SN failed: %v", err)
	}
	emptyJoined := strings.Join(cmds, "\n")
	if strings.Contains(emptyJoined, "pon.main.loid=") || strings.Contains(emptyJoined, "pon.main.serial_number=") {
		t.Fatalf("blank LOID/SN must not overwrite UCI:\n%s", emptyJoined)
	}
}

func TestSensitiveUCIWriteError(t *testing.T) {
	st := NewStore(false)
	st.SetRunner(func(name string, args ...string) (string, error) {
		return "stdout-secret", fmt.Errorf("runner-secret")
	})
	for _, field := range []string{"pon.main.loid", "pon.main.loid_password", "pon.main.serial_number", "pon.main.registration_id", "network.@device[0].macaddr"} {
		err := st.runStep("uci", "set", field+"=value-secret")
		if err == nil || !strings.Contains(err.Error(), field) || strings.Contains(err.Error(), "secret") {
			t.Fatalf("expected only field name in error for %s, got %v", field, err)
		}
	}
}

func TestBridgeWriteGuards(t *testing.T) {
	cfg := model.BridgePageConfig{
		Bridges: []model.BridgeRule{
			{Name: "br-lan", PONMode: "untagged", LANMode: "untagged", LANPorts: []string{"lan1"}},
			{Name: "br-a_b", PONMode: "vlan", PONVLAN: 85, LANMode: "untagged", LANPorts: []string{"lan2"}},
		},
		Management: model.ManagementConfig{BridgeName: "br-lan", IPAddr: "192.168.1.1", Netmask: "255.255.255.0"},
	}
	for _, tc := range []struct{ key, network string }{
		{"br_a_b", "network.br_a_b=device\nnetwork.br_a_b.name='br-a-b'\nnetwork.br_a_b.type='bridge'"},
		{"br_a_b", "network.br_a_b=route"},
		{"if_br_a_b", "network.if_br_a_b=interface\nnetwork.if_br_a_b.proto='static'"},
		{"br_lan.ports", ""},
		{"br_lan.mtu", ""},
		{"br_lan.macaddr", ""},
	} {
		t.Run(tc.key, func(t *testing.T) {
			st := NewStore(false)
			tmp := t.TempDir()
			st.SetPaths(filepath.Join(tmp, "init"), tmp)
			st.SetSysupgradeConfPath(filepath.Join(tmp, "sysupgrade.conf"))
			failed := false
			st.SetRunner(func(name string, args ...string) (string, error) {
				cmd := name + " " + strings.Join(args, " ")
				if cmd == "uci show network" {
					return tc.network, nil
				}
				if tc.network != "" || failed || cmd == "uci commit network" {
					t.Fatalf("unexpected write: %s", cmd)
				}
				if cmd == "uci delete network."+tc.key {
					failed = true
					return "I/O error", fmt.Errorf("exit status 1")
				}
				return "", nil
			})
			reload, err := st.ApplyBridgeDeferred(cfg, true)
			if reload != nil || err == nil || !strings.Contains(err.Error(), tc.key) {
				t.Fatalf("expected rejection for %s, got %v", tc.key, err)
			}
		})
	}
}

func TestApplyBridge(t *testing.T) {
	tmp := t.TempDir()
	sysfsDir := filepath.Join(tmp, "sysfs")
	initPath := filepath.Join(tmp, "etc", "init.d", "iptv-mcast-iso")
	sysupConf := filepath.Join(tmp, "etc", "sysupgrade.conf")
	if err := os.MkdirAll(sysfsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(sysfsDir, "l2br_epon_untagged"), []byte("N\n"), 0o644)
	_ = os.WriteFile(filepath.Join(sysfsDir, "l2br_gpon_untagged"), []byte("N\n"), 0o644)

	st := NewStore(false)
	st.SetPaths(initPath, sysfsDir)
	st.SetSysupgradeConfPath(sysupConf)
	var cmds []string
	st.SetRunner(func(name string, args ...string) (string, error) {
		line := name + " " + strings.Join(args, " ")
		cmds = append(cmds, line)
		if name == "uci" && len(args) == 2 && args[0] == "show" && args[1] == "network" {
			return `network.@device[0]=device
network.@device[0].name='br-lan'
network.@device[0].type='bridge'
network.@device[1]=device
network.@device[1].name='br-del1'
network.@device[1].type='bridge'
network.@device[2]=device
network.@device[2].name='br-del2'
network.@device[2].type='bridge'
network.iptv_br=device
network.iptv_br.name='br-iptv'
network.iptv_br.type='bridge'
network.old_br=device
network.old_br.name='br-old'
network.old_br.type='bridge'
network.if_old=interface
network.if_old.proto='none'
network.if_old.device='br-old'
`, nil
		}
		if strings.HasPrefix(line, "uci delete network.br_voip.") {
			return "uci: Entry not found\n", fmt.Errorf("exit status 1")
		}
		return "", nil
	})

	err := st.ApplyBridge(model.BridgePageConfig{
		Bridges: []model.BridgeRule{
			{Name: "br-lan", PONMode: "untagged", LANPorts: []string{"lan1"}, LANMode: "untagged"},
			{Name: "br-iptv", PONMode: "vlan", PONVLAN: 85, McastVLAN: 51, LANPorts: []string{"lan1"}, LANMode: "vlan", LANVLAN: 85},
			{Name: "br-voip", PONMode: "vlan", PONVLAN: 46, LANPorts: []string{"lan1"}, LANMode: "vlan", LANVLAN: 46},
		},
		Offload:    model.OffloadConfig{EPONUntagged: true, GPONUntagged: false},
		Management: model.ManagementConfig{BridgeName: "br-lan", IPAddr: "192.168.1.1", Netmask: "255.255.255.0"},
	})
	if err != nil {
		t.Fatalf("ApplyBridge failed: %v", err)
	}

	joined := strings.Join(cmds, "\n")
	for _, want := range []string{
		"uci add_list network.@device[0].ports=pon",
		"uci add_list network.iptv_br.ports=pon.85",
		"uci add_list network.iptv_br.ports=pon.51",
		"uci set network.br_voip=device",
		"uci set network.if_br_iptv=interface",
		"uci set network.if_br_iptv.proto=none",
		"uci set network.if_br_iptv.device=br-iptv",
		"uci set network.if_br_voip=interface",
		"uci delete network.if_old",
		"uci delete network.old_br",
		"uci set network.lan.ipaddr=192.168.1.1",
		initPath + " enable",
		"uci commit network",
		"/etc/init.d/network reload",
		initPath + " start",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing expected cmd %q in:\n%s", want, joined)
		}
	}

	// Verify anonymous @device[2] is deleted BEFORE @device[1] to avoid index shift (P0-2)
	idxDel2 := strings.Index(joined, "uci delete network.@device[2]")
	idxDel1 := strings.Index(joined, "uci delete network.@device[1]")
	if idxDel2 < 0 || idxDel1 < 0 || idxDel2 > idxDel1 {
		t.Fatalf("expected @device[2] deleted before @device[1], got idx2=%d idx1=%d in:\n%s", idxDel2, idxDel1, joined)
	}

	// Verify /etc/sysupgrade.conf contains iptv-mcast-iso exactly once (idempotent W5-3)
	if err := ensureSysupgradeConfLine(sysupConf, initPath); err != nil {
		t.Fatalf("idempotent sysupgrade.conf update failed: %v", err)
	}
	confBytes, _ := os.ReadFile(sysupConf)
	if strings.Count(string(confBytes), initPath) != 1 {
		t.Fatalf("expected exactly 1 sysupgrade.conf entry, got:\n%s", string(confBytes))
	}

	eponVal, _ := os.ReadFile(filepath.Join(sysfsDir, "l2br_epon_untagged"))
	if strings.TrimSpace(string(eponVal)) != "Y" {
		t.Fatalf("expected l2br_epon_untagged=Y, got %q", string(eponVal))
	}
	scriptBytes, err := os.ReadFile(initPath)
	if err != nil {
		t.Fatalf("expected iptv-mcast-iso script written: %v", err)
	}
	script := string(scriptBytes)
	if strings.Contains(script, "USE_PROCD") {
		t.Fatalf("iptv-mcast-iso must not define USE_PROCD:\n%s", script)
	}
	if !strings.Contains(script, "while [ ! -w /sys/class/net/pon.51/brport/learning ]") {
		t.Fatalf("expected brport/learning bounded wait loop in iptv-mcast-iso:\n%s", script)
	}
	atomicHeader := "table bridge iptv_mcast_iso\ndelete table bridge iptv_mcast_iso\ntable bridge iptv_mcast_iso {"
	if !strings.Contains(script, atomicHeader) || !strings.Contains(script, `iifname "pon.51" oifname "pon.85" drop`) {
		t.Fatalf("unexpected iptv-mcast-iso content:\n%s", script)
	}

	// Verify ApplyBridgeDeferred defers network reload + iptv-mcast-iso start (W5-2)
	cmds = nil
	reloadFn, err := st.ApplyBridgeDeferred(model.BridgePageConfig{
		Bridges:    []model.BridgeRule{{Name: "br-lan", PONMode: "untagged", LANPorts: []string{"lan1"}, LANMode: "untagged"}},
		Offload:    model.OffloadConfig{EPONUntagged: true},
		Management: model.ManagementConfig{BridgeName: "br-lan", IPAddr: "192.168.1.2", Netmask: "255.255.255.0"},
	}, true)
	if err != nil {
		t.Fatalf("ApplyBridgeDeferred failed: %v", err)
	}
	if reloadFn == nil {
		t.Fatalf("expected non-nil reloadFn")
	}
	preReload := strings.Join(cmds, "\n")
	if strings.Contains(preReload, "/etc/init.d/network reload") || strings.Contains(preReload, initPath+" start") {
		t.Fatalf("deferred ApplyBridge must not reload network prematurely:\n%s", preReload)
	}
	if err := reloadFn(); err != nil {
		t.Fatalf("deferred reloadFn failed: %v", err)
	}
	postReload := strings.Join(cmds, "\n")
	if !strings.Contains(postReload, "/etc/init.d/network reload") || !strings.Contains(postReload, initPath+" start") {
		t.Fatalf("expected reloadFn to invoke network reload and iptv-mcast-iso start:\n%s", postReload)
	}
	noMcastBytes, err := os.ReadFile(initPath)
	if err != nil {
		t.Fatalf("expected updated iptv-mcast-iso script: %v", err)
	}
	noMcastScript := string(noMcastBytes)
	if strings.Contains(noMcastScript, "USE_PROCD") {
		t.Fatalf("updated iptv-mcast-iso must not define USE_PROCD:\n%s", noMcastScript)
	}
	if !strings.Contains(noMcastScript, "nft delete table bridge iptv_mcast_iso 2>/dev/null || true") {
		t.Fatalf("expected delete table command when no McastVLAN:\n%s", noMcastScript)
	}

	// Verify mid-write failure propagates error cleanly
	stFail := NewStore(false)
	stFail.SetRunner(func(name string, args ...string) (string, error) {
		if name == "uci" && len(args) >= 1 && args[0] == "commit" {
			return "disk full", fmt.Errorf("exit status 1")
		}
		return "", nil
	})
	if err := stFail.ApplyNTP(model.NTPConfig{Enabled: true, Servers: []string{"192.168.1.2"}}); err == nil {
		t.Fatalf("expected error when uci commit fails")
	}
}

func TestGetBridgeIgnoresLocalOnlyPPUSlot(t *testing.T) {
	st := NewStore(true)

	// Local-only slot (mode=local, pon=-) must NOT light up br-lan as PPU PON offload.
	cfgLocal := st.GetBridge(model.PPUStatus{
		Available: true,
		Slots: []model.PPUSlot{
			{Index: 0, Bridge: "br-lan", Mode: "local", PONDev: "-", LANDev: "lan1,lan4,lan3,lan2"},
		},
	})
	byName := make(map[string]model.BridgeRule, len(cfgLocal.Bridges))
	for _, b := range cfgLocal.Bridges {
		byName[b.Name] = b
	}
	if byName["br-lan"].PPUHit {
		t.Fatalf("expected br-lan PPUHit=false for mode=local slot, got true (%s)", byName["br-lan"].PPUSlot)
	}
	if byName["br-iptv"].PPUHit {
		t.Fatalf("expected br-iptv PPUHit=false when absent from PPU slots")
	}

	// Real PON offload slots must light up both br-iptv and br-lan.
	cfgPON := st.GetBridge(model.PPUStatus{
		Available: true,
		Slots: []model.PPUSlot{
			{Index: 0, Bridge: "br-iptv", Mode: "pon", PONDev: "pon.85", McastDev: "pon.51", LANDev: "lan1.85"},
			{Index: 1, Bridge: "br-lan", Mode: "pon-untagged", PONDev: "pon", LANDev: "lan1"},
		},
	})
	byName = make(map[string]model.BridgeRule, len(cfgPON.Bridges))
	for _, b := range cfgPON.Bridges {
		byName[b.Name] = b
	}
	if !byName["br-lan"].PPUHit || !byName["br-iptv"].PPUHit {
		t.Fatalf("expected both br-lan (%v) and br-iptv (%v) PPUHit=true for PON offload slots", byName["br-lan"].PPUHit, byName["br-iptv"].PPUHit)
	}
}

func TestPlanBridgeMultiPortAndConflict(t *testing.T) {
	st := NewStore(true)
	baseMgmt := model.ManagementConfig{BridgeName: "br-lan", IPAddr: "192.168.1.1", Netmask: "255.255.255.0"}

	// Pass 1: split untagged ports across bridges (br-lan on lan1+lan4, br-iptv on lan2).
	if _, err := st.PlanBridge(model.BridgePageConfig{
		Management: baseMgmt,
		Bridges: []model.BridgeRule{
			{Name: "br-lan", PONMode: "untagged", LANMode: "untagged", LANPorts: []string{"lan1", "lan4"}},
			{Name: "br-iptv", PONMode: "vlan", PONVLAN: 85, McastVLAN: 51, LANMode: "untagged", LANPorts: []string{"lan2"}},
		},
	}); err != nil {
		t.Fatalf("expected split untagged ports to pass, got: %v", err)
	}

	// Pass 2: single-wire mux on lan1 (untagged broadband + VLAN 85 IPTV).
	if _, err := st.PlanBridge(model.BridgePageConfig{
		Management: baseMgmt,
		Bridges: []model.BridgeRule{
			{Name: "br-lan", PONMode: "untagged", LANMode: "untagged", LANPorts: []string{"lan1"}},
			{Name: "br-iptv", PONMode: "vlan", PONVLAN: 85, McastVLAN: 51, LANMode: "vlan", LANVLAN: 85, LANPorts: []string{"lan1"}},
		},
	}); err != nil {
		t.Fatalf("expected single-wire mux to pass, got: %v", err)
	}

	// Fail 1: two bridges claiming untagged lan1.
	if _, err := st.PlanBridge(model.BridgePageConfig{
		Management: baseMgmt,
		Bridges: []model.BridgeRule{
			{Name: "br-lan", PONMode: "untagged", LANMode: "untagged", LANPorts: []string{"lan1"}},
			{Name: "br-iptv", PONMode: "vlan", PONVLAN: 85, LANMode: "untagged", LANPorts: []string{"lan1"}},
		},
	}); err == nil || !strings.Contains(err.Error(), "网口冲突") {
		t.Fatalf("expected LAN untagged conflict error, got: %v", err)
	}

	// Fail 2: two bridges claiming lan1.85.
	if _, err := st.PlanBridge(model.BridgePageConfig{
		Management: baseMgmt,
		Bridges: []model.BridgeRule{
			{Name: "br-lan", PONMode: "vlan", PONVLAN: 41, LANMode: "vlan", LANVLAN: 85, LANPorts: []string{"lan1"}},
			{Name: "br-iptv", PONMode: "vlan", PONVLAN: 85, LANMode: "vlan", LANVLAN: 85, LANPorts: []string{"lan1"}},
		},
	}); err == nil || !strings.Contains(err.Error(), "网口冲突") {
		t.Fatalf("expected LAN VLAN conflict error, got: %v", err)
	}

	// Fail 3: duplicate port within the same bridge.
	if _, err := st.PlanBridge(model.BridgePageConfig{
		Management: baseMgmt,
		Bridges: []model.BridgeRule{
			{Name: "br-lan", PONMode: "untagged", LANMode: "untagged", LANPorts: []string{"lan1", "lan1"}},
		},
	}); err == nil || !strings.Contains(err.Error(), "重复网口") {
		t.Fatalf("expected duplicate port error, got: %v", err)
	}

	// Fail 4: two bridges claiming untagged pon.
	if _, err := st.PlanBridge(model.BridgePageConfig{
		Management: baseMgmt,
		Bridges: []model.BridgeRule{
			{Name: "br-lan", PONMode: "untagged", LANMode: "untagged", LANPorts: []string{"lan1"}},
			{Name: "br-iptv", PONMode: "untagged", LANMode: "untagged", LANPorts: []string{"lan2"}},
		},
	}); err == nil || !strings.Contains(err.Error(), "光口入站冲突") {
		t.Fatalf("expected PON inbound conflict error, got: %v", err)
	}
}

func TestManagementOnlyWritesLAN(t *testing.T) {
	cfg := NewStore(true).GetBridge(model.PPUStatus{})
	st := NewStore(false)
	var cmds []string
	st.SetRunner(func(name string, args ...string) (string, error) {
		cmds = append(cmds, name+" "+strings.Join(args, " "))
		return "", nil
	})
	reload, err := st.ApplyManagementDeferred(cfg)
	if err != nil || reload == nil {
		t.Fatalf("management: %v", err)
	}
	want := []string{"uci set network.lan.device=br-lan", "uci set network.lan.ipaddr=192.168.1.1", "uci set network.lan.netmask=255.255.255.0", "uci delete network.lan.gateway", "uci commit network"}
	if strings.Join(cmds, "\n") != strings.Join(want, "\n") {
		t.Fatalf("unexpected writes: %v", cmds)
	}
	if err := reload(); err != nil || len(cmds) != 6 || cmds[5] != "/etc/init.d/network reload" {
		t.Fatalf("reload %v: %v", err, cmds)
	}
	cfg.Management.BridgeName = "br-iptv"
	if _, err := st.ApplyManagementDeferred(cfg); err == nil || len(cmds) != 6 {
		t.Fatal("invalid bridge accepted")
	}
}

func TestRunPONAction(t *testing.T) {
	st := NewStore(false)
	var cmds []string
	st.SetRunner(func(name string, args ...string) (string, error) {
		cmds = append(cmds, name+" "+strings.Join(args, " "))
		return "", nil
	})
	cases := []struct {
		action string
		want   string
	}{
		{"register", "/usr/sbin/zte-ponctl reregister"},
		{"calibrate", "/usr/sbin/zte-ponctl recalibrate"},
		{"reinit", "/usr/sbin/zte-ponctl reinit"},
	}
	for i, tc := range cases {
		msg, err := st.RunPONAction(tc.action)
		if err != nil || msg == "" {
			t.Fatalf("RunPONAction(%q) failed: msg=%q err=%v", tc.action, msg, err)
		}
		if cmds[i] != tc.want {
			t.Fatalf("RunPONAction(%q) ran %q, want %q", tc.action, cmds[i], tc.want)
		}
	}
	if _, err := st.RunPONAction("unknown"); err == nil {
		t.Fatal("expected error for unsupported PON action")
	}
}
