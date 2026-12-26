package collector

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"modemlab/internal/model"
)

const iptvFixtureNPU = `enabled=1 active_groups=2 active_acls=2
syncs=900001 installs=40 updates=2 removals=38 errors=1
skipped: ctrl=10 host=0 topo=0 querier=1 router=0 member=0
wifi=1 cpu_copy=1 retry_pending=0 cpu_copy_rx=0 cpu_copy_tx=0 cpu_copy_other_dev=0
  [00] ipv4 (*,239.255.1.1) in_vid=51 gid=1024 cnt=2 zcam=(0,4,65) ports=[5(v85),4(v85)]
  [01] ipv4 (*,239.255.1.2) in_vid=52 gid=1025 cnt=1 zcam=(0,4,66) ports=[3(v86)]`

const iptvFixtureMDB = `dev br-iptv port lan1.85 grp 239.255.1.1 temp proto kernel  250.25
dev br-iptv port lan2.85 grp 239.255.1.1 temp proto kernel  40.00
dev br-iptv port lan1.85 grp 239.255.1.3 temp proto kernel  11.00
dev br-iptv port lan1.85 grp 192.0.2.1 temp proto kernel  18.00
dev br-lan port lan1 grp 239.255.1.9 temp proto kernel  200.00
router ports on br-iptv: pon.51    0.00 permanent
router ports on br-iptv: pon.85    0.00 permanent`

func TestIPTVCompare(t *testing.T) {
	n, rows := parseIPTVNPU(iptvFixtureNPU)
	if n == nil || !n.Enabled || n.ActiveGroups != 2 || n.Syncs != 900001 || n.Errors != 1 || len(rows) != 2 {
		t.Fatalf("npu=%+v rows=%v", n, rows)
	}
	b := IPTVBridge{SnoopingBridge: SnoopingBridge{Name: "br-iptv"}, McastVLAN: 51, LANVLAN: 85, MDBOK: true}
	b.compareMDB(iptvFixtureMDB, n, rows)
	if !slices.Equal(b.RouterPorts, []string{"pon.51", "pon.85"}) || len(b.Groups) != 3 {
		t.Fatalf("bridge: %+v", b)
	}
	for _, g := range b.Groups[:2] {
		if g.State != "matched" || g.GID == nil || *g.GID != 1024 || *g.InVID != 51 || *g.OutVID != 85 {
			t.Fatalf("match: %+v", g)
		}
	}
	if *b.Groups[0].TTLSeconds != 250.25 || b.Groups[2].State != "mdb_only" {
		t.Fatalf("groups: %+v", b.Groups)
	}
	other := IPTVBridge{SnoopingBridge: SnoopingBridge{Name: "br-iptv2"}, PONVLAN: 52, LANVLAN: 86, MDBOK: true}
	other.compareMDB(iptvFixtureMDB, n, rows)
	if len(other.Groups) != 1 || other.Groups[0].State != "npu_only" || *other.Groups[0].GID != 1025 {
		t.Fatalf("cross-bridge leak: %+v", other)
	}
}

func TestIPTVIncompleteData(t *testing.T) {
	n, rows := parseIPTVNPU(strings.Replace(iptvFixtureNPU, "active_groups=2", "active_groups=3", 1))
	if n == nil || rows != nil {
		t.Fatal("truncated table must keep counters but suppress comparisons")
	}
	b := IPTVBridge{SnoopingBridge: SnoopingBridge{Name: "br-iptv"}, McastVLAN: 51, LANVLAN: 85, MDBOK: true}
	b.compareMDB(iptvFixtureMDB, n, rows)
	if b.Groups[0].State != "unknown" {
		t.Fatal(b.Groups)
	}
	n, rows = parseIPTVNPU(iptvFixtureNPU)
	b.Groups = nil
	b.MDBOK = false
	b.compareMDB("", n, rows)
	if len(b.Groups) != 1 || b.Groups[0].State != "unknown" {
		t.Fatal(b.Groups)
	}
	if n, _ := parseIPTVNPU("enabled=1"); n != nil {
		t.Fatal("unknown counters presented as zero")
	}
	if iptvOff("") != nil || iptvSwitch("bad") != nil || !*iptvOff("0") || *iptvOff("1") {
		t.Fatal("bad tri-state")
	}
}

func TestIPTVVIDMismatch(t *testing.T) {
	n, rows := parseIPTVNPU(strings.ReplaceAll(iptvFixtureNPU, "(v85)", "(v90)"))
	b := IPTVBridge{SnoopingBridge: SnoopingBridge{Name: "br-iptv"}, McastVLAN: 51, LANVLAN: 85, MDBOK: true}
	b.compareMDB(iptvFixtureMDB, n, rows)
	if len(b.Groups) != 4 || b.Groups[0].State != "mdb_only" || b.Groups[3].State != "npu_only" {
		t.Fatalf("wrong output VLAN was matched: %+v", b.Groups)
	}
}

func TestIPTVIsolation(t *testing.T) {
	chain := `chain forward {
        type filter hook forward priority 0; policy accept;
        iifname "pon.51" oifname "pon.85" drop
        iifname "pon.85" oifname "pon.51" drop
    }`
	if !iptvIsolation(chain, "pon.85", "pon.51") {
		t.Fatal("valid pair missed")
	}
	for _, bad := range []string{strings.Replace(chain, "drop", "accept", 1), strings.Replace(chain, "hook forward", "hook input", 1), strings.Replace(chain, "pon.51", "pon.511", 1)} {
		if iptvIsolation(bad, "pon.85", "pon.51") {
			t.Fatal("invalid pair reported active")
		}
	}
}

func TestIPTVBridgeHealth(t *testing.T) {
	path := t.TempDir() + "/"
	ports := []string{"lan1.85", "pon.51", "pon.85"}
	for _, port := range ports {
		if err := os.MkdirAll(path+"brif/"+port, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for file, v := range map[string]string{"learning": "0\n", "unicast_flood": "1\n"} {
		if err := os.WriteFile(path+"brif/pon.51/"+file, []byte(v), 0600); err != nil {
			t.Fatal(err)
		}
	}
	ppu := parsePPUDebug("ppu_armed=1 active_count=1\nslot[0] mode=pon br=br-iptv pon=pon.85 mcast=pon.51 ports=lan1.85")
	b := IPTVBridge{SnoopingBridge: SnoopingBridge{Name: "br-iptv"}, McastVLAN: 51, PONVLAN: 85, LANVLAN: 85}
	b.checkBridge(path, "pon.85", "pon.51", ports, true, "", ppu)
	if !*b.MembersOK || !*b.PPU || !*b.LearningOff || *b.FloodOff || b.Isolation != nil {
		t.Fatal(b)
	}
	missing := IPTVBridge{}
	missing.checkBridge(path+"missing/", "pon.85", "pon.51", ports, true, "", model.PPUStatus{})
	if missing.MembersOK != nil || missing.PPU != nil || missing.LearningOff != nil || missing.FloodOff != nil {
		t.Fatal(missing)
	}
}

func TestIPTVMock(t *testing.T) {
	cfg := model.BridgePageConfig{Bridges: []model.BridgeRule{
		{Name: "br-lan", Enabled: true, LANPorts: []string{"lan1"}},
		{Name: "br-iptv", Enabled: true, PONVLAN: 85, McastVLAN: 51, LANPorts: []string{"lan1"}, LANVLAN: 85},
		{Name: "br-tv2", Enabled: true, PONVLAN: 86, McastVLAN: 52, LANPorts: []string{"lan2"}, IGMPSnooping: true},
		{Name: "../secret", Enabled: true, McastVLAN: 55},
	}, Management: model.ManagementConfig{Gateway: "secret"}}
	r := New(true, "test").CollectIPTV(cfg)
	if len(r.Bridges) != 2 || len(r.SnoopingBridges) != 3 || r.NPU.ActiveGroups != 2 {
		t.Fatal(r)
	}
	if r.Bridges[0].SnoopingConfig || !*r.Bridges[0].Snooping || *r.Bridges[1].Groups[0].InVID != 52 || *r.Bridges[0].Groups[0].InVID != 51 {
		t.Fatalf("incorrect per-bridge fields: %+v", r)
	}
	data, err := json.Marshal(r)
	if err != nil || strings.Contains(string(data), "secret") {
		t.Fatal("unsafe report")
	}
}

func TestIPTVUntaggedModeIgnoresStaleVLAN(t *testing.T) {
	cfg := model.BridgePageConfig{Bridges: []model.BridgeRule{
		{
			Name:      "br-iptv",
			Enabled:   true,
			Kind:      "iptv",
			PONMode:   "untagged",
			PONVLAN:   99,
			McastVLAN: 51,
			LANPorts:  []string{"lan2"},
			LANMode:   "untagged",
			LANVLAN:   88,
		},
	}}
	r := New(true, "test").CollectIPTV(cfg)
	if len(r.Bridges) != 1 {
		t.Fatalf("expected 1 iptv bridge, got %d", len(r.Bridges))
	}
	b := r.Bridges[0]
	if b.PONVLAN != 0 || b.LANVLAN != 0 || b.Isolation != nil {
		t.Fatalf("stale VLAN leaked in untagged mode: %+v", b)
	}
	if !slices.Equal(b.Members, []string{"lan2", "pon", "pon.51"}) {
		t.Fatalf("unexpected untagged members: %v", b.Members)
	}
	if len(b.Groups) != 1 || b.Groups[0].Port != "lan2" || *b.Groups[0].OutVID != 0 {
		t.Fatalf("unexpected untagged group: %+v", b.Groups)
	}
}
