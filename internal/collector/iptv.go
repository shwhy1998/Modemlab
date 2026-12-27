package collector

import (
	"fmt"
	"math"
	"net/netip"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"modemlab/internal/model"
)

// IPTVReport is a point-in-time comparison, not a stream or viewer count.
// A nil switch/check denotes unavailable or inapplicable, never success.
type IPTVReport struct {
	AutoSnooping    *bool            `json:"auto_snooping"`
	NPU             *IPTVNPU         `json:"npu"`
	SnoopingBridges []SnoopingBridge `json:"snooping_bridges"`
	Bridges         []IPTVBridge     `json:"bridges"`
}
type SnoopingBridge struct {
	Name           string `json:"name"`
	SnoopingConfig bool   `json:"snooping_config"`
	Snooping       *bool  `json:"snooping"`
	Querier        *bool  `json:"querier"`
}
type IPTVBridge struct {
	SnoopingBridge
	PONVLAN     int         `json:"pon_vlan"`
	McastVLAN   int         `json:"mcast_vlan"`
	LANVLAN     int         `json:"lan_vlan"`
	Members     []string    `json:"members"`
	MembersOK   *bool       `json:"members_ok"`
	LearningOff *bool       `json:"learning_off"`
	FloodOff    *bool       `json:"flood_off"`
	Isolation   *bool       `json:"isolation"`
	PPU         *bool       `json:"ppu"`
	MDBOK       bool        `json:"mdb_ok"`
	RouterPorts []string    `json:"router_ports"`
	Groups      []IPTVGroup `json:"groups"`
}
type IPTVGroup struct {
	Address    string   `json:"address"`
	Port       string   `json:"port"`
	TTLSeconds *float64 `json:"ttl_seconds"`
	GID        *int     `json:"gid"`
	InVID      *int     `json:"in_vid"`
	OutVID     *int     `json:"out_vid"`
	State      string   `json:"state"`
}
type IPTVNPU struct {
	Enabled      bool   `json:"enabled"`
	ActiveGroups uint64 `json:"active_groups"`
	ActiveACLs   uint64 `json:"active_acls"`
	Syncs        uint64 `json:"syncs"`
	Installs     uint64 `json:"installs"`
	Updates      uint64 `json:"updates"`
	Removals     uint64 `json:"removals"`
	Errors       uint64 `json:"errors"`
}

// Keep all device reads out of mock mode. No shell, raw debugfs text or UCI
// output crosses the API boundary.
func (c *Collector) CollectIPTV(cfg model.BridgePageConfig) IPTVReport {
	report := IPTVReport{Bridges: []IPTVBridge{}, SnoopingBridges: []SnoopingBridge{}}
	var npuRows []IPTVGroup
	var nft, mdb string
	var ppu model.PPUStatus
	var mdbOK bool
	if c.mock {
		report.AutoSnooping = iptvBool(true)
		report.NPU = &IPTVNPU{Enabled: true, Syncs: 108, Installs: 17, Removals: 17}
		mdbOK = true
	} else {
		if auto, err := runCmd("uci", "-q", "get", "zte_mcast.global.auto_snooping"); err == nil {
			report.AutoSnooping = iptvSwitch(strings.TrimSpace(auto))
		}
		if data, err := os.ReadFile("/sys/kernel/debug/zx279133-mcast"); err == nil {
			report.NPU, npuRows = parseIPTVNPU(string(data))
		}
		ppu = c.collectPPU()
		if out, err := runCmd("nft", "list", "chain", "bridge", "iptv_mcast_iso", "forward"); err == nil {
			nft = out
		}
		if out, err := runCmd("bridge", "-s", "-d", "mdb", "show"); err == nil {
			mdb, mdbOK = out, true
		}
	}
	for _, rule := range cfg.Bridges {
		if !rule.Enabled || !iptvBridgeName.MatchString(rule.Name) {
			continue
		}
		s := SnoopingBridge{Name: rule.Name, SnoopingConfig: rule.IGMPSnooping}
		path := "/sys/class/net/" + rule.Name + "/"
		if c.mock {
			s.Snooping, s.Querier = iptvBool(true), iptvBool(false)
		} else {
			s.Snooping = iptvSwitch(readTrim(path + "bridge/multicast_snooping"))
			s.Querier = iptvSwitch(readTrim(path + "bridge/multicast_querier"))
		}
		report.SnoopingBridges = append(report.SnoopingBridges, s)
		if rule.McastVLAN <= 0 && rule.Kind != "iptv" && !strings.Contains(strings.ToLower(rule.Name), "iptv") {
			continue
		}
		ponVLAN := rule.PONVLAN
		if rule.PONMode == "untagged" {
			ponVLAN = 0
		}
		lanVLAN := rule.LANVLAN
		if rule.LANMode == "untagged" {
			lanVLAN = 0
		}
		b := IPTVBridge{SnoopingBridge: s, PONVLAN: ponVLAN, McastVLAN: rule.McastVLAN, LANVLAN: lanVLAN,
			Members: []string{}, RouterPorts: []string{}, Groups: []IPTVGroup{}, MDBOK: mdbOK}
		pon, mc := iptvEndpoint("pon", ponVLAN), ""
		expected := []string{pon}
		if rule.McastVLAN > 0 {
			mc = iptvEndpoint("pon", rule.McastVLAN)
			expected = append(expected, mc)
		}
		var downstream []string
		for _, lan := range rule.LANPorts {
			if iptvLANName.MatchString(lan) {
				downstream = append(downstream, iptvEndpoint(lan, lanVLAN))
			}
		}
		expected = append(expected, downstream...)
		slices.Sort(expected)
		if c.mock {
			b.Members = expected
			b.MembersOK, b.PPU = iptvBool(true), iptvBool(true)
			if mc != "" {
				b.LearningOff, b.FloodOff = iptvBool(true), iptvBool(true)
				if b.PONVLAN > 0 {
					b.Isolation = iptvBool(true)
				}
				b.RouterPorts = []string{pon, mc}
				if len(downstream) > 0 {
					gid, ttl := 1024+len(report.Bridges), 215.0
					b.Groups = append(b.Groups, IPTVGroup{Address: "239.255.1.1", Port: downstream[0], TTLSeconds: &ttl, GID: &gid, InVID: &rule.McastVLAN, OutVID: &lanVLAN, State: "matched"})
					report.NPU.ActiveGroups++
					report.NPU.ActiveACLs++
					report.NPU.Installs++
				}
			}
		} else {
			b.checkBridge(path, pon, mc, expected, len(downstream) > 0 && len(downstream) == len(rule.LANPorts), nft, ppu)
			b.compareMDB(mdb, report.NPU, npuRows)
		}
		report.Bridges = append(report.Bridges, b)
	}
	return report
}

func (b *IPTVBridge) checkBridge(path, pon, mc string, expected []string, validLAN bool, nft string, ppu model.PPUStatus) {
	if entries, err := os.ReadDir(path + "brif"); err == nil {
		for _, e := range entries {
			if iptvPortName.MatchString(e.Name()) {
				b.Members = append(b.Members, e.Name())
			}
		}
		b.MembersOK = iptvBool(len(entries) == len(expected) && validLAN && slices.Equal(expected, b.Members))
	}
	if mc != "" {
		if slices.Contains(b.Members, mc) {
			b.LearningOff = iptvOff(readTrim(path + "brif/" + mc + "/learning"))
			b.FloodOff = iptvOff(readTrim(path + "brif/" + mc + "/unicast_flood"))
		}
		if b.PONVLAN > 0 && nft != "" {
			b.Isolation = iptvBool(iptvIsolation(nft, pon, mc))
		}
	}
	if ppu.Available {
		hit := slices.ContainsFunc(ppu.Slots, func(sl model.PPUSlot) bool {
			return strings.HasPrefix(sl.Mode, "pon") && sl.Bridge == b.Name && sl.PONDev == pon && sl.McastDev == mc
		})
		b.PPU = iptvBool(ppu.PPUArmed && hit)
	}
}

var (
	iptvBridgeName = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,15}$`)
	iptvPortName   = regexp.MustCompile(`^(?:pon|lan[1-4])(?:\.[0-9]{1,4})?$`)
	iptvLANName    = regexp.MustCompile(`^lan[1-4]$`)
)

func iptvBool(b bool) *bool { return &b }
func iptvSwitch(raw string) *bool {
	switch raw {
	case "1", "on", "yes", "true":
		return iptvBool(true)
	case "0", "off", "no", "false":
		return iptvBool(false)
	}
	return nil
}
func iptvOff(raw string) *bool {
	if on := iptvSwitch(raw); on != nil {
		return iptvBool(!*on)
	}
	return nil
}
func iptvEndpoint(name string, vid int) string {
	if vid > 0 {
		return name + "." + strconv.Itoa(vid)
	}
	return name
}

// Inspect the actual base chain and exact unconditional rules emitted by
// Modemlab. Seeing only one direction is not enough.
func iptvIsolation(chain, pon, mc string) bool {
	var forward, reverse, hook bool
	for _, line := range strings.Split(chain, "\n") {
		line = strings.Join(strings.Fields(line), " ")
		switch line {
		case fmt.Sprintf("iifname %q oifname %q drop", pon, mc):
			forward = true
		case fmt.Sprintf("iifname %q oifname %q drop", mc, pon):
			reverse = true
		default:
			if strings.HasPrefix(line, "type filter hook forward ") {
				hook = true
			}
		}
	}
	return hook && forward && reverse
}

// Native debugfs rows look like "[00] ipv4 (*,239.255.1.1) in_vid=51
// gid=1024 cnt=1 zcam=(0,4,65) ports=[5(v85)]". cnt is not a byte rate.
var (
	iptvNPURow = regexp.MustCompile(`^\[\d+\]\s+ipv[46]\s+\([^,]+,([^ )]+)\)\s+in_vid=(\d{1,4})\s+gid=(\d{1,9})\s+.*ports=\[([^\]]*)\]`)
	iptvOutVID = regexp.MustCompile(`\(v(\d{1,4})\)`)
)

func parseIPTVNPU(raw string) (*IPTVNPU, []IPTVGroup) {
	n := &IPTVNPU{}
	var enabled, parsed uint64
	counters := map[string]*uint64{"enabled": &enabled, "active_groups": &n.ActiveGroups, "active_acls": &n.ActiveACLs,
		"syncs": &n.Syncs, "installs": &n.Installs, "updates": &n.Updates, "removals": &n.Removals, "errors": &n.Errors}
	var rows []IPTVGroup
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "[") {
			for _, token := range strings.Fields(line) {
				k, v, _ := strings.Cut(token, "=")
				if dst := counters[k]; dst != nil {
					value, err := strconv.ParseUint(v, 10, 64)
					if err != nil {
						return nil, nil
					}
					*dst = value
					delete(counters, k)
				}
			}
			continue
		}
		parts := iptvNPURow.FindStringSubmatch(line)
		if parts == nil {
			continue
		}
		addr, err := netip.ParseAddr(parts[1])
		if err != nil || !addr.IsMulticast() || addr.Zone() != "" {
			continue
		}
		vid, _ := strconv.Atoi(parts[2])
		gid, _ := strconv.Atoi(parts[3])
		ports := iptvOutVID.FindAllStringSubmatch(parts[4], -1)
		if len(ports) == 0 || vid > 4094 {
			continue
		}
		// Multiple LAN ports can share one output VLAN.
		seen := map[int]bool{}
		for _, p := range ports {
			out, _ := strconv.Atoi(p[1])
			if seen[out] || out > 4094 {
				continue
			}
			seen[out] = true
			rows = append(rows, IPTVGroup{Address: addr.String(), GID: &gid, InVID: &vid, OutVID: &out})
		}
		if len(seen) > 0 {
			parsed++
		}
	}
	if len(counters) > 0 || enabled > 1 {
		return nil, nil
	}
	n.Enabled = enabled == 1
	// A truncated/unknown table must not turn a subscription into a false miss.
	if parsed != n.ActiveGroups {
		return n, nil
	}
	if rows == nil {
		rows = []IPTVGroup{}
	}
	return n, rows
}

func (b *IPTVBridge) compareMDB(raw string, npu *IPTVNPU, rows []IPTVGroup) {
	routerPrefix := "router ports on " + b.Name + ":"
	byAddress := make(map[string][]int)
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if tail, ok := strings.CutPrefix(line, routerPrefix); ok {
			for _, port := range strings.Fields(tail) {
				if iptvPortName.MatchString(port) && !slices.Contains(b.RouterPorts, port) {
					b.RouterPorts = append(b.RouterPorts, port)
				}
			}
			continue
		}
		f := strings.Fields(line)
		if len(f) < 6 || f[0] != "dev" || f[1] != b.Name || f[2] != "port" || !iptvPortName.MatchString(f[3]) || f[4] != "grp" {
			continue
		}
		addr, err := netip.ParseAddr(f[5])
		if err != nil || !addr.IsMulticast() || addr.Zone() != "" {
			continue
		}
		group := IPTVGroup{Address: addr.String(), Port: f[3], State: "unknown"}
		if ttl, err := strconv.ParseFloat(f[len(f)-1], 64); err == nil && ttl >= 0 && !math.IsInf(ttl, 0) && strings.Contains(f[len(f)-1], ".") {
			group.TTLSeconds = &ttl
		}
		if npu != nil && rows != nil {
			group.State = "mdb_only"
		}
		port, _, _ := strings.Cut(group.Port, ".")
		if iptvLANName.MatchString(port) && group.Port == iptvEndpoint(port, b.LANVLAN) {
			byAddress[group.Address] = append(byAddress[group.Address], len(b.Groups))
		}
		b.Groups = append(b.Groups, group)
	}

	input := b.McastVLAN
	if input == 0 {
		input = b.PONVLAN
	}
	for _, row := range rows {
		if *row.InVID != input {
			continue
		}
		if indexes := byAddress[row.Address]; len(indexes) > 0 && *row.OutVID == b.LANVLAN {
			for _, i := range indexes {
				g := &b.Groups[i]
				g.GID, g.InVID, g.OutVID = row.GID, row.InVID, row.OutVID
				if npu != nil && npu.Enabled {
					g.State = "matched"
				} else {
					g.State = "unknown"
				}
			}
		} else {
			row.State = "npu_only"
			if !b.MDBOK {
				row.State = "unknown"
			}
			b.Groups = append(b.Groups, row)
		}
	}
}
