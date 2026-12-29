package config

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"modemlab/internal/model"
)

func defaultCmdRunner(name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = time.Second
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	return out.String(), err
}

// SetRunner overrides command execution (for unit testing without real uci/init.d).
func (s *Store) SetRunner(r CmdRunner) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r != nil {
		s.run = r
	}
}

// SetPaths overrides filesystem paths (for unit testing).
func (s *Store) SetPaths(iptvInitPath, sysfsDir string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if iptvInitPath != "" {
		s.iptvInitPath = iptvInitPath
	}
	if sysfsDir != "" {
		s.sysfsDir = sysfsDir
	}
}

func (s *Store) execCmd(name string, args ...string) (string, error) {
	s.mu.RLock()
	r := s.run
	s.mu.RUnlock()
	if r == nil {
		r = defaultCmdRunner
	}
	return r(name, args...)
}

func (s *Store) runStep(name string, args ...string) error {
	out, err := s.execCmd(name, args...)
	if err != nil {
		if name == "uci" && len(args) == 2 && args[0] == "set" {
			field, _, _ := strings.Cut(args[1], "=")
			if strings.HasPrefix(field, "pon.main.") || (strings.HasPrefix(field, "network.") && strings.HasSuffix(field, ".macaddr")) {
				// Both the command output and runner error may echo the value.
				return fmt.Errorf("uci set %s 失败", field)
			}
		}
		detail := strings.TrimSpace(out)
		if detail != "" {
			return fmt.Errorf("%s %s 失败: %w (%s)", name, strings.Join(args, " "), err, detail)
		}
		return fmt.Errorf("%s %s 失败: %w", name, strings.Join(args, " "), err)
	}
	return nil
}

func (s *Store) deleteUCIOption(key string) error {
	out, err := s.execCmd("uci", "delete", key)
	if err != nil && !strings.Contains(out, "Entry not found") {
		return fmt.Errorf("清除 %s 失败: %w", key, err)
	}
	return nil
}

// ApplyNTP writes NTP settings using uci argument arrays and restarts sysntpd.
func (s *Store) ApplyNTP(cfg model.NTPConfig) error {
	if _, err := s.PlanNTP(cfg); err != nil {
		return err
	}
	if s.mock {
		s.SaveMockNTP(cfg)
		return nil
	}
	if !cfg.Enabled {
		if err := s.runStep("uci", "set", "system.ntp.enabled=0"); err != nil {
			return err
		}
		if err := s.runStep("uci", "commit", "system"); err != nil {
			return err
		}
		return s.runStep("/etc/init.d/sysntpd", "restart")
	}

	if err := s.runStep("uci", "set", "system.ntp.enabled=1"); err != nil {
		return err
	}
	if err := s.deleteUCIOption("system.ntp.server"); err != nil {
		return err
	}
	for _, srv := range cfg.Servers {
		srv = strings.TrimSpace(srv)
		if srv == "" {
			continue
		}
		if err := s.runStep("uci", "add_list", fmt.Sprintf("system.ntp.server=%s", srv)); err != nil {
			return err
		}
	}
	if err := s.runStep("uci", "commit", "system"); err != nil {
		return err
	}
	return s.runStep("/etc/init.d/sysntpd", "restart")
}

// ApplySSH writes Dropbear SSH UCI settings, atomically writes authorized_keys (0600), and restarts dropbear.
func (s *Store) ApplySSH(cfg model.SSHConfig) error {
	if _, err := s.PlanSSH(cfg); err != nil {
		return err
	}
	cleanedKeys, err := cleanAndValidateSSHKeys(cfg.AuthorizedKeys)
	if err != nil {
		return err
	}
	cfg.AuthorizedKeys = cleanedKeys
	if s.mock {
		s.SaveMockSSH(cfg)
		return nil
	}

	sec := s.detectDropbearSection()
	enableVal := "0"
	if cfg.Enabled {
		enableVal = "1"
	}
	pwAuthVal := "off"
	if cfg.PasswordAuth {
		pwAuthVal = "on"
	}
	rootPwAuthVal := "off"
	if cfg.RootPasswordAuth {
		rootPwAuthVal = "on"
	}

	sets := [][2]string{
		{fmt.Sprintf("dropbear.%s.enable", sec), enableVal},
		{fmt.Sprintf("dropbear.%s.Port", sec), fmt.Sprintf("%d", cfg.Port)},
		{fmt.Sprintf("dropbear.%s.PasswordAuth", sec), pwAuthVal},
		{fmt.Sprintf("dropbear.%s.RootPasswordAuth", sec), rootPwAuthVal},
	}
	if iface := strings.TrimSpace(cfg.Interface); iface == "lan" {
		sets = append(sets, [2]string{fmt.Sprintf("dropbear.%s.Interface", sec), iface})
	} else {
		_, _ = s.execCmd("uci", "delete", fmt.Sprintf("dropbear.%s.Interface", sec))
	}
	if cfg.IdleTimeout >= 0 && cfg.IdleTimeout <= 86400 {
		sets = append(sets, [2]string{fmt.Sprintf("dropbear.%s.IdleTimeout", sec), fmt.Sprintf("%d", cfg.IdleTimeout)})
	}
	gwVal := "off"
	if cfg.GatewayPorts {
		gwVal = "on"
	}
	sets = append(sets, [2]string{fmt.Sprintf("dropbear.%s.GatewayPorts", sec), gwVal})
	for _, kv := range sets {
		if err := s.runStep("uci", "set", fmt.Sprintf("%s=%s", kv[0], kv[1])); err != nil {
			return err
		}
	}
	if err := s.runStep("uci", "commit", "dropbear"); err != nil {
		return err
	}

	if err := writeAuthorizedKeysAtomic(s.getAuthKeysPath(), cleanedKeys); err != nil {
		return err
	}
	return s.runStep("/etc/init.d/dropbear", "restart")
}

func writeAuthorizedKeysAtomic(path string, keys []string) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("创建公钥目录 %s 失败: %w", dir, err)
	}
	var body string
	if len(keys) > 0 {
		body = strings.Join(keys, "\n") + "\n"
	}
	tmpPath := path + ".tmp"
	if err := os.WriteFile(tmpPath, []byte(body), 0o600); err != nil {
		return fmt.Errorf("写入临时公钥文件失败: %w", err)
	}
	if err := os.Chmod(tmpPath, 0o600); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("设置公钥文件权限 0600 失败: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("替换公钥文件 %s 失败: %w", path, err)
	}
	return nil
}

// ApplyPON writes PON authentication settings to /etc/config/pon (pon.main) and optional PON MAC to /etc/config/network.
func (s *Store) ApplyPON(cfg model.PONConfig) error {
	if _, err := s.PlanPON(cfg); err != nil {
		return err
	}
	if s.mock {
		s.SaveMockPON(cfg)
		return nil
	}

	sets := [][2]string{
		{"pon.main.mode", cfg.Mode},
		{"pon.main.operator_id", cfg.OperatorID},
		{"pon.main.oam_operator", cfg.OAMOperator},
	}
	for _, kv := range sets {
		if err := s.runStep("uci", "set", fmt.Sprintf("%s=%s", kv[0], kv[1])); err != nil {
			return err
		}
	}
	// Preserve existing LOID / SN when left blank (aligned with PlanPON and UI contract).
	if cfg.LOID != "" {
		if err := s.runStep("uci", "set", fmt.Sprintf("pon.main.loid=%s", cfg.LOID)); err != nil {
			return err
		}
	}
	if cfg.SerialNumber != "" {
		if err := s.runStep("uci", "set", fmt.Sprintf("pon.main.serial_number=%s", cfg.SerialNumber)); err != nil {
			return err
		}
	}
	// Sensitive passwords are only overwritten when non-empty.
	if cfg.LOIDPassword != "" {
		if err := s.runStep("uci", "set", fmt.Sprintf("pon.main.loid_password=%s", cfg.LOIDPassword)); err != nil {
			return err
		}
	}
	isGPON := cfg.Mode == "gpon" || cfg.Mode == "xgpon"
	if cfg.PLOAMPass != "" && isGPON {
		if err := s.runStep("uci", "set", fmt.Sprintf("pon.main.registration_id=%s", cfg.PLOAMPass)); err != nil {
			return err
		}
	}

	optSets := [][2]string{
		{"vendor_id", cfg.VendorID},
		{"equipment_id", cfg.EquipmentID},
		{"hardware_version", cfg.HardwareVersion},
		{"software_version_a", cfg.SoftwareVersionA},
		{"software_version_b", cfg.SoftwareVersionB},
		{"ddm_rx_offset", cfg.DDMRxOffset},
		{"ddm_tx_offset", cfg.DDMTxOffset},
	}
	if !isGPON {
		optSets = append(optSets,
			[2]string{"epon_auth_mode", cfg.EPONAuthMode},
			[2]string{"ctc_oui", cfg.CTCOUI},
			[2]string{"onu_model", cfg.ONUModel},
		)
	} else {
		optSets = append(optSets,
			[2]string{"omcc_version", cfg.OMCCVersion},
			[2]string{"enh_sec_mode", cfg.EnhSecMode},
			[2]string{"mcast_gem", cfg.McastGEM},
		)
	}
	for _, kv := range optSets {
		if kv[1] == "" {
			continue
		}
		if err := s.runStep("uci", "set", fmt.Sprintf("pon.main.%s=%s", kv[0], kv[1])); err != nil {
			return err
		}
	}

	if cfg.PONMAC != "" {
		netOut, err := s.execCmd("uci", "show", "network")
		if err != nil {
			return fmt.Errorf("读取 network 配置失败: %w", err)
		}
		sec, _ := parsePONDeviceFromNetworkUCI(netOut)
		if sec == "" {
			sec = "pon_dev"
			if err := s.runStep("uci", "set", fmt.Sprintf("network.%s=device", sec)); err != nil {
				return err
			}
			if err := s.runStep("uci", "set", fmt.Sprintf("network.%s.name=pon", sec)); err != nil {
				return err
			}
		}
		if err := s.runStep("uci", "set", fmt.Sprintf("network.%s.macaddr=%s", sec, cfg.PONMAC)); err != nil {
			return err
		}
		if err := s.runStep("uci", "commit", "network"); err != nil {
			return err
		}
	}

	if err := s.runStep("uci", "commit", "pon"); err != nil {
		return err
	}
	return s.runStep("/etc/init.d/zte-pond", "restart")
}

// RunPONAction executes a whitelisted zte-ponctl maintenance action.
func (s *Store) RunPONAction(action string) (string, error) {
	actions := map[string]struct {
		subcmd string
		label  string
	}{
		"register":  {subcmd: "reregister", label: "已触发 ONU 重新注册"},
		"calibrate": {subcmd: "recalibrate", label: "已完成 BOSA 光模块重新校准"},
		"reinit":    {subcmd: "reinit", label: "已重新初始化光口 SerDes 与驱动"},
	}
	spec, ok := actions[action]
	if !ok {
		return "", fmt.Errorf("不支持的光口操作：%q", action)
	}
	if s.mock {
		return spec.label + "（Mock 模拟）", nil
	}
	if err := s.runStep("/usr/sbin/zte-ponctl", spec.subcmd); err != nil {
		return "", err
	}
	return spec.label, nil
}

// ApplyBridge writes bridge devices, interface sections, management interface, npu_pon sysfs parameters,
// /etc/init.d/iptv-mcast-iso (enabled & persisted in sysupgrade.conf), and immediately reloads network.
func (s *Store) ApplyBridge(cfg model.BridgePageConfig) error {
	_, err := s.ApplyBridgeDeferred(cfg, false)
	return err
}

// ApplyBridgeDeferred writes all bridge configs and optionally defers network reload + iptv-mcast-iso start
// so callers can flush the HTTP response before changing the management IP.
func (s *Store) ApplyBridgeDeferred(cfg model.BridgePageConfig, deferReload bool) (func() error, error) {
	if _, err := s.PlanBridge(cfg); err != nil {
		return nil, err
	}
	if s.mock {
		s.SaveMockBridge(cfg)
		return nil, nil
	}

	netOut, err := s.execCmd("uci", "show", "network")
	if err != nil {
		return nil, fmt.Errorf("读取 network 配置失败: %w", err)
	}
	existingBridgeSec := parseBridgeSectionsFromNetworkUCI(netOut)
	existingBridgeIf := parseBridgeInterfacesFromNetworkUCI(netOut)
	// A generated section name can also belong to an unrelated section or
	// a removed bridge (br-a-b and br-a_b both map to br_a_b).
	occupied := make(map[string]bool)
	for _, line := range strings.Split(netOut, "\n") {
		key, _, ok := strings.Cut(strings.TrimSpace(line), "=")
		if ok && strings.HasPrefix(key, "network.") {
			sec, _, _ := strings.Cut(strings.TrimPrefix(key, "network."), ".")
			occupied[sec] = true
		}
	}
	for _, b := range cfg.Bridges {
		sec := sanitizeUCISectionName(b.Name)
		if existingBridgeSec[b.Name] == "" && occupied[sec] {
			return nil, fmt.Errorf("网桥 %s 的配置段 network.%s 已被占用", b.Name, sec)
		}
		if b.Name != cfg.Management.BridgeName && existingBridgeIf[b.Name] == "" && occupied["if_"+sec] {
			return nil, fmt.Errorf("网桥 %s 的接口配置段 network.if_%s 已被占用", b.Name, sec)
		}
	}
	usedSections := make(map[string]bool, len(cfg.Bridges))
	usedInterfaces := make(map[string]bool, len(cfg.Bridges))

	for _, b := range cfg.Bridges {
		sec, exists := existingBridgeSec[b.Name]
		if !exists {
			sec = sanitizeUCISectionName(b.Name)
			if err := s.runStep("uci", "set", fmt.Sprintf("network.%s=device", sec)); err != nil {
				return nil, err
			}
			if err := s.runStep("uci", "set", fmt.Sprintf("network.%s.name=%s", sec, b.Name)); err != nil {
				return nil, err
			}
			if err := s.runStep("uci", "set", fmt.Sprintf("network.%s.type=bridge", sec)); err != nil {
				return nil, err
			}
		}
		usedSections[sec] = true

		members := buildBridgeMembers(b)
		if err := s.deleteUCIOption("network." + sec + ".ports"); err != nil {
			return nil, err
		}
		for _, m := range members {
			if err := s.runStep("uci", "add_list", fmt.Sprintf("network.%s.ports=%s", sec, m)); err != nil {
				return nil, err
			}
		}
		igmpVal := "0"
		if b.IGMPSnooping {
			igmpVal = "1"
		}
		if err := s.runStep("uci", "set", fmt.Sprintf("network.%s.igmp_snooping=%s", sec, igmpVal)); err != nil {
			return nil, err
		}
		if b.MTU >= 576 && b.MTU <= 9000 {
			if err := s.runStep("uci", "set", fmt.Sprintf("network.%s.mtu=%d", sec, b.MTU)); err != nil {
				return nil, err
			}
		} else if err := s.deleteUCIOption("network." + sec + ".mtu"); err != nil {
			return nil, err
		}
		if mac := strings.TrimSpace(b.MACAddr); mac != "" {
			if err := s.runStep("uci", "set", fmt.Sprintf("network.%s.macaddr=%s", sec, mac)); err != nil {
				return nil, err
			}
		} else if err := s.deleteUCIOption("network." + sec + ".macaddr"); err != nil {
			return nil, err
		}

		// Ensure non-management bridges have a proto='none' interface section so netifd brings them up.
		if b.Name != cfg.Management.BridgeName {
			ifSec, hasIf := existingBridgeIf[b.Name]
			if !hasIf {
				ifSec = "if_" + sanitizeUCISectionName(b.Name)
				if err := s.runStep("uci", "set", fmt.Sprintf("network.%s=interface", ifSec)); err != nil {
					return nil, err
				}
				if err := s.runStep("uci", "set", fmt.Sprintf("network.%s.proto=none", ifSec)); err != nil {
					return nil, err
				}
				if err := s.runStep("uci", "set", fmt.Sprintf("network.%s.device=%s", ifSec, b.Name)); err != nil {
					return nil, err
				}
			}
			usedInterfaces[ifSec] = true
		}
	}

	// Remove orphan proto='none' bridge interface sections before device sections (anonymous indices descending).
	var delIfs []string
	for _, ifSec := range existingBridgeIf {
		if !usedInterfaces[ifSec] {
			delIfs = append(delIfs, ifSec)
		}
	}
	for _, ifSec := range sortSectionsForDeletion(delIfs) {
		if err := s.runStep("uci", "delete", fmt.Sprintf("network.%s", ifSec)); err != nil {
			return nil, err
		}
	}

	// Remove bridge device sections that were deleted by the user (anonymous indices descending to prevent index shift).
	var delDevs []string
	for _, sec := range existingBridgeSec {
		if !usedSections[sec] {
			delDevs = append(delDevs, sec)
		}
	}
	for _, sec := range sortSectionsForDeletion(delDevs) {
		if err := s.runStep("uci", "delete", fmt.Sprintf("network.%s", sec)); err != nil {
			return nil, err
		}
	}

	if err := s.writeManagement(cfg); err != nil {
		return nil, err
	}

	// Write npu_pon sysfs parameters
	s.mu.RLock()
	sysfsDir := s.sysfsDir
	iptvInitPath := s.iptvInitPath
	s.mu.RUnlock()

	eponFlag := "N"
	if cfg.Offload.EPONUntagged {
		eponFlag = "Y"
	}
	gponFlag := "N"
	if cfg.Offload.GPONUntagged {
		gponFlag = "Y"
	}
	if err := writeSysfsParam(filepath.Join(sysfsDir, "l2br_epon_untagged"), eponFlag); err != nil {
		return nil, err
	}
	if err := writeSysfsParam(filepath.Join(sysfsDir, "l2br_gpon_untagged"), gponFlag); err != nil {
		return nil, err
	}

	// Render /etc/init.d/iptv-mcast-iso, enable on boot, and persist in /etc/sysupgrade.conf
	if err := os.MkdirAll(filepath.Dir(iptvInitPath), 0o755); err != nil {
		return nil, fmt.Errorf("准备 iptv-mcast-iso 目录失败: %w", err)
	}
	script := renderIPTVMcastIsoScript(cfg)
	if err := os.WriteFile(iptvInitPath, []byte(script), 0o755); err != nil {
		return nil, fmt.Errorf("写入 %s 失败: %w", iptvInitPath, err)
	}
	_, _ = s.execCmd(iptvInitPath, "disable")
	if err := s.runStep(iptvInitPath, "enable"); err != nil {
		return nil, err
	}
	if err := ensureSysupgradeConfLine(s.getSysupgradeConfPath(), iptvInitPath); err != nil {
		return nil, err
	}

	if err := s.runStep("uci", "commit", "network"); err != nil {
		return nil, err
	}

	reloadFn := func() error {
		if err := s.runStep("/etc/init.d/network", "reload"); err != nil {
			return err
		}
		return s.runStep(iptvInitPath, "start")
	}
	if deferReload {
		return reloadFn, nil
	}
	if err := reloadFn(); err != nil {
		return nil, err
	}
	return nil, nil
}

func writeSysfsParam(path, val string) error {
	if _, err := os.Stat(path); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("检查内核参数 %s 失败: %w", path, err)
	}
	if err := os.WriteFile(path, []byte(val+"\n"), 0o644); err != nil {
		return fmt.Errorf("写入内核参数 %s 失败: %w", path, err)
	}
	return nil
}

func buildBridgeMembers(b model.BridgeRule) []string {
	var members []string
	if b.PONMode == "vlan" && b.PONVLAN > 0 {
		members = append(members, fmt.Sprintf("pon.%d", b.PONVLAN))
	} else {
		members = append(members, "pon")
	}
	if b.McastVLAN > 0 {
		members = append(members, fmt.Sprintf("pon.%d", b.McastVLAN))
	}
	for _, lp := range b.LANPorts {
		if b.LANMode == "vlan" && b.LANVLAN > 0 {
			members = append(members, fmt.Sprintf("%s.%d", lp, b.LANVLAN))
		} else {
			members = append(members, lp)
		}
	}
	return members
}

func sanitizeUCISectionName(bridgeName string) string {
	s := strings.ReplaceAll(bridgeName, "-", "_")
	if s == "" {
		return "br_custom"
	}
	return s
}

func parseBridgeSectionsFromNetworkUCI(out string) map[string]string {
	type devInfo struct {
		name    string
		devType string
	}
	devs := make(map[string]*devInfo)
	lines := strings.Split(out, "\n")
	for _, line := range lines {
		line = strings.TrimSpace(line)
		eq := strings.IndexByte(line, '=')
		if eq < 0 {
			continue
		}
		parts := strings.Split(line[:eq], ".")
		rhs := strings.Trim(line[eq+1:], "'\"")
		if len(parts) == 2 && parts[0] == "network" && rhs == "device" {
			if _, ok := devs[parts[1]]; !ok {
				devs[parts[1]] = &devInfo{}
			}
		}
	}
	for _, line := range lines {
		line = strings.TrimSpace(line)
		eq := strings.IndexByte(line, '=')
		if eq < 0 {
			continue
		}
		parts := strings.Split(line[:eq], ".")
		rhs := strings.Trim(line[eq+1:], "'\"")
		if len(parts) < 3 || parts[0] != "network" {
			continue
		}
		d, ok := devs[parts[1]]
		if !ok {
			continue
		}
		switch parts[2] {
		case "name":
			d.name = rhs
		case "type":
			d.devType = rhs
		}
	}
	res := make(map[string]string)
	for sec, d := range devs {
		if d.name != "" && (d.devType == "bridge" || strings.HasPrefix(d.name, "br-")) {
			res[d.name] = sec
		}
	}
	return res
}

var anonUCISectionRe = regexp.MustCompile(`^@([a-zA-Z0-9_]+)\[(\d+)\]$`)

// sortSectionsForDeletion sorts anonymous UCI sections (@type[N]) by index descending so deleting
// multiple entries never shifts remaining indices, followed by named sections sorted lexicographically.
func sortSectionsForDeletion(secs []string) []string {
	out := append([]string(nil), secs...)
	sort.Slice(out, func(i, j int) bool {
		mi := anonUCISectionRe.FindStringSubmatch(out[i])
		mj := anonUCISectionRe.FindStringSubmatch(out[j])
		if mi != nil && mj != nil {
			if mi[1] != mj[1] {
				return mi[1] < mj[1]
			}
			ni, _ := strconv.Atoi(mi[2])
			nj, _ := strconv.Atoi(mj[2])
			return ni > nj
		}
		if mi != nil {
			return true
		}
		if mj != nil {
			return false
		}
		return out[i] < out[j]
	})
	return out
}

// parseBridgeInterfacesFromNetworkUCI parses non-management proto='none' interface sections pointing at br-* devices.
func parseBridgeInterfacesFromNetworkUCI(out string) map[string]string {
	type ifInfo struct {
		proto  string
		device string
	}
	ifs := make(map[string]*ifInfo)
	lines := strings.Split(out, "\n")
	for _, line := range lines {
		line = strings.TrimSpace(line)
		eq := strings.IndexByte(line, '=')
		if eq < 0 {
			continue
		}
		parts := strings.Split(line[:eq], ".")
		rhs := strings.Trim(line[eq+1:], "'\"")
		if len(parts) == 2 && parts[0] == "network" && rhs == "interface" {
			sec := parts[1]
			if sec == "lan" || sec == "loopback" {
				continue
			}
			if _, ok := ifs[sec]; !ok {
				ifs[sec] = &ifInfo{}
			}
		}
	}
	for _, line := range lines {
		line = strings.TrimSpace(line)
		eq := strings.IndexByte(line, '=')
		if eq < 0 {
			continue
		}
		parts := strings.Split(line[:eq], ".")
		rhs := strings.Trim(line[eq+1:], "'\"")
		if len(parts) < 3 || parts[0] != "network" {
			continue
		}
		info, ok := ifs[parts[1]]
		if !ok {
			continue
		}
		switch parts[2] {
		case "proto":
			info.proto = rhs
		case "device":
			info.device = rhs
		}
	}
	res := make(map[string]string)
	for sec, info := range ifs {
		if info.proto == "none" && strings.HasPrefix(info.device, "br-") {
			res[info.device] = sec
		}
	}
	return res
}

func ensureSysupgradeConfLine(confPath, entry string) error {
	if confPath == "" || entry == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(confPath), 0o755); err != nil {
		return fmt.Errorf("准备 sysupgrade.conf 目录失败: %w", err)
	}
	var existing string
	if raw, err := os.ReadFile(confPath); err == nil {
		existing = string(raw)
		for _, line := range strings.Split(existing, "\n") {
			if strings.TrimSpace(line) == entry {
				return nil
			}
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("读取 %s 失败: %w", confPath, err)
	}
	var next string
	if existing != "" && !strings.HasSuffix(existing, "\n") {
		next = existing + "\n" + entry + "\n"
	} else {
		next = existing + entry + "\n"
	}
	if err := os.WriteFile(confPath, []byte(next), 0o644); err != nil {
		return fmt.Errorf("更新 %s 失败: %w", confPath, err)
	}
	return nil
}

func renderIPTVMcastIsoScript(cfg model.BridgePageConfig) string {
	eponFlag := "N"
	if cfg.Offload.EPONUntagged {
		eponFlag = "Y"
	}
	gponFlag := "N"
	if cfg.Offload.GPONUntagged {
		gponFlag = "Y"
	}

	var b strings.Builder
	b.WriteString("#!/bin/sh /etc/rc.common\n")
	b.WriteString("# Managed by Modemlab\n")
	b.WriteString("START=99\n\n")
	b.WriteString("start() {\n")
	b.WriteString(fmt.Sprintf("\t[ -w /sys/module/npu_pon/parameters/l2br_epon_untagged ] && echo %s > /sys/module/npu_pon/parameters/l2br_epon_untagged\n", eponFlag))
	b.WriteString(fmt.Sprintf("\t[ -w /sys/module/npu_pon/parameters/l2br_gpon_untagged ] && echo %s > /sys/module/npu_pon/parameters/l2br_gpon_untagged\n", gponFlag))

	var nftRules []string
	for _, br := range cfg.Bridges {
		if br.McastVLAN > 0 {
			b.WriteString(fmt.Sprintf("\t_i=0\n\twhile [ ! -w /sys/class/net/pon.%d/brport/learning ] && [ \"$_i\" -lt 3 ]; do\n\t\t_i=$((_i + 1))\n\t\tsleep 1\n\tdone\n", br.McastVLAN))
			b.WriteString(fmt.Sprintf("\t[ -w /sys/class/net/pon.%d/brport/learning ] && echo 0 > /sys/class/net/pon.%d/brport/learning\n", br.McastVLAN, br.McastVLAN))
			b.WriteString(fmt.Sprintf("\t[ -w /sys/class/net/pon.%d/brport/unicast_flood ] && echo 0 > /sys/class/net/pon.%d/brport/unicast_flood\n", br.McastVLAN, br.McastVLAN))
			if br.PONVLAN > 0 {
				nftRules = append(nftRules,
					fmt.Sprintf("\t\tiifname \"pon.%d\" oifname \"pon.%d\" drop", br.McastVLAN, br.PONVLAN),
					fmt.Sprintf("\t\tiifname \"pon.%d\" oifname \"pon.%d\" drop", br.PONVLAN, br.McastVLAN),
				)
			}
		}
	}

	if len(nftRules) > 0 {
		b.WriteString("\tnft -f - <<'EOF'\n")
		b.WriteString("table bridge iptv_mcast_iso\n")
		b.WriteString("delete table bridge iptv_mcast_iso\n")
		b.WriteString("table bridge iptv_mcast_iso {\n")
		b.WriteString("\tchain forward {\n")
		b.WriteString("\t\ttype filter hook forward priority 0; policy accept;\n")
		for _, r := range nftRules {
			b.WriteString(r + "\n")
		}
		b.WriteString("\t}\n")
		b.WriteString("}\n")
		b.WriteString("EOF\n")
	} else {
		b.WriteString("\tnft delete table bridge iptv_mcast_iso 2>/dev/null || true\n")
	}
	b.WriteString("}\n")
	return b.String()
}

func (s *Store) writeManagement(cfg model.BridgePageConfig) error {
	// Management interface
	if err := s.runStep("uci", "set", fmt.Sprintf("network.lan.device=%s", cfg.Management.BridgeName)); err != nil {
		return err
	}
	if err := s.runStep("uci", "set", fmt.Sprintf("network.lan.ipaddr=%s", cfg.Management.IPAddr)); err != nil {
		return err
	}
	if err := s.runStep("uci", "set", fmt.Sprintf("network.lan.netmask=%s", cfg.Management.Netmask)); err != nil {
		return err
	}
	if cfg.Management.Gateway != "" {
		if err := s.runStep("uci", "set", fmt.Sprintf("network.lan.gateway=%s", cfg.Management.Gateway)); err != nil {
			return err
		}
	} else {
		return s.deleteUCIOption("network.lan.gateway")
	}
	return nil
}

// ApplyManagementDeferred leaves channel membership, hardware offload and IPTV untouched.
func (s *Store) ApplyManagementDeferred(cfg model.BridgePageConfig) (func() error, error) {
	if cfg.Management.BridgeName != "br-lan" {
		return nil, fmt.Errorf("管理网络必须挂载在 br-lan")
	}
	if _, err := s.PlanBridge(cfg); err != nil {
		return nil, err
	}
	if s.mock {
		s.mu.Lock()
		s.mockBridge.Management = cfg.Management
		s.mu.Unlock()
		return nil, nil
	}
	if err := s.writeManagement(cfg); err != nil {
		return nil, err
	}
	if err := s.runStep("uci", "commit", "network"); err != nil {
		return nil, err
	}
	return func() error { return s.runStep("/etc/init.d/network", "reload") }, nil
}
