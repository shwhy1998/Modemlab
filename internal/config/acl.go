package config

import (
	"cmp"
	"fmt"
	"log"
	"net"
	"os"
	"strings"

	"modemlab/internal/model"
)

const aclTable = "table inet modemlab_acl"
const clearACL = "destroy " + aclTable + "\n"

// Read the committed section, not changes left by another UCI client.
func (s *Store) GetAccessACL() (model.AccessACLConfig, error) {
	if s.mock {
		s.mu.RLock()
		defer s.mu.RUnlock()
		c := s.mockACL
		c.AllowedCIDRs = append([]string(nil), c.AllowedCIDRs...)
		return c, nil
	}
	c := model.AccessACLConfig{ProtectWeb: true, ProtectSSH: true, AllowedCIDRs: []string{}}
	if _, err := os.Stat(s.aclPath); os.IsNotExist(err) {
		return c, nil
	} else if err != nil {
		return c, err
	}
	dir, err := os.MkdirTemp("", "modemlab-read-*")
	if err != nil {
		return c, err
	}
	defer os.RemoveAll(dir)
	raw, err := s.execCmd("uci", "-t", dir, "show", "modemlab")
	if err != nil {
		return c, fmt.Errorf("读取白名单配置失败: %w", err)
	}
	var hasACL, hasEnabled bool
	for _, line := range strings.Split(raw, "\n") {
		k, v, _ := strings.Cut(line, "=")
		v = strings.Trim(strings.TrimSpace(v), "'")
		switch k {
		case "modemlab.acl":
			hasACL = true
		case "modemlab.acl.enabled", "modemlab.acl.protect_web", "modemlab.acl.protect_ssh":
			var value bool
			switch strings.ToLower(v) {
			case "1", "true", "yes", "on":
				value = true
			case "0", "false", "no", "off":
			default:
				return c, fmt.Errorf("白名单配置 %s 的开关值无效", k)
			}
			switch k {
			case "modemlab.acl.enabled":
				c.Enabled, hasEnabled = value, true
			case "modemlab.acl.protect_web":
				c.ProtectWeb = value
			case "modemlab.acl.protect_ssh":
				c.ProtectSSH = value
			}
		case "modemlab.acl.allowed_cidrs":
			c.AllowedCIDRs = strings.Fields(v)
		}
	}
	if hasACL && !hasEnabled {
		return c, fmt.Errorf("白名单配置缺少启用状态")
	}
	return c, nil
}

func (s *Store) persistACL(c model.AccessACLConfig) error {
	if s.mock {
		return nil
	}
	if pending, err := s.execCmd("uci", "changes"); err != nil || strings.TrimSpace(pending) != "" {
		return fmt.Errorf("无法确认 UCI 工作区干净")
	}
	dir, err := os.MkdirTemp("", "modemlab-uci-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	if err = ensureUCIConfigFile(s.aclPath); err != nil {
		return err
	}
	bit := func(b bool) string {
		if b {
			return "1"
		}
		return "0"
	}
	for _, entry := range []string{
		"=acl",
		".enabled=" + bit(c.Enabled),
		".protect_web=" + bit(c.ProtectWeb),
		".protect_ssh=" + bit(c.ProtectSSH),
		".allowed_cidrs=" + strings.Join(c.AllowedCIDRs, " "),
	} {
		if err := s.runStep("uci", "-t", dir, "set", "modemlab.acl"+entry); err != nil {
			return err
		}
	}
	return s.runStep("uci", "-t", dir, "commit", "modemlab")
}

func (s *Store) aclRules(c model.AccessACLConfig) (string, error) {
	if !c.Enabled {
		return clearACL, nil
	}
	if _, err := s.PlanAccessACL(c); err != nil {
		return "", err
	}
	cidrs, err := cleanAccessACLCIDRs(c.AllowedCIDRs)
	if err != nil {
		return "", err
	}
	var ports []string
	add := func(p string) {
		for _, port := range ports {
			if p == port {
				return
			}
		}
		ports = append(ports, p)
	}
	if c.ProtectWeb {
		add("80")
		add("443")
		if p, ok := parseTCPPort(s.webPort); ok {
			add(p)
		}
	}
	if c.ProtectSSH {
		raw, err := s.execCmd("uci", "show", "dropbear")
		if err != nil {
			return "", fmt.Errorf("读取 SSH 端口失败: %w", err)
		}
		// Cover every Dropbear instance. Only an omitted Port defaults to 22.
		var instances []string
		sshPorts := make(map[string]string)
		for _, line := range strings.Split(raw, "\n") {
			k, v, _ := strings.Cut(line, "=")
			if !strings.HasPrefix(k, "dropbear.") {
				continue
			}
			v = strings.Trim(strings.TrimSpace(v), "'")
			section, key, isOption := strings.Cut(strings.TrimPrefix(k, "dropbear."), ".")
			if !isOption && v == "dropbear" {
				instances = append(instances, section)
			} else if strings.EqualFold(key, "port") {
				p, ok := parseTCPPort(v)
				if !ok {
					return "", fmt.Errorf("SSH 端口无效")
				}
				sshPorts[section] = p
			}
		}
		if len(instances) == 0 {
			return "", fmt.Errorf("未找到 Dropbear 实例")
		}
		for _, instance := range instances {
			add(cmp.Or(sshPorts[instance], "22"))
		}
	}
	return clearACL + aclTable + fmt.Sprintf(` {
 chain input {
  type filter hook input priority 0; policy accept;
  iifname "lo" accept
  tcp dport { %s } ip saddr != { %s } drop
 }
}
`, strings.Join(ports, ", "), strings.Join(cidrs, ", ")), nil
}

// nft commits the entire batch or leaves the previous table intact.
func (s *Store) loadACL(rules string) error {
	f, err := os.CreateTemp("", "modemlab-acl-*.nft")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.WriteString(rules)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return s.runStep("nft", "-f", f.Name())
}

// InitACL runs before accepting HTTP connections. Never derive this port from Host.
func (s *Store) InitACL(listen string) error {
	_, port, err := net.SplitHostPort(listen)
	if err != nil {
		return err
	}
	if _, ok := parseTCPPort(port); !ok {
		return fmt.Errorf("无效监听端口")
	}
	s.webPort = port
	return s.syncACL(true)
}
func (s *Store) SyncSSHACL() error { return s.syncACL(false) }

func (s *Store) aclTableExists() (bool, error) {
	tables, err := s.execCmd("nft", "list", "tables")
	if err != nil {
		return false, err
	}
	for _, line := range strings.Split(tables, "\n") {
		if strings.TrimSpace(line) == aclTable {
			return true, nil
		}
	}
	return false, nil
}

func (s *Store) syncACL(startup bool) error {
	if s.mock {
		return nil
	}
	c, err := s.GetAccessACL()
	if err != nil {
		return err
	}
	if !startup && (!c.Enabled || !c.ProtectSSH) {
		return nil
	}
	if !c.Enabled {
		// After a process restart, an unconfirmed table may still be live.
		exists, err := s.aclTableExists()
		if err != nil {
			log.Printf("白名单未启用，无法检查残留规则: %v", err)
			return nil
		}
		if !exists {
			return nil
		}
	}
	rules, err := s.aclRules(c)
	if err != nil {
		return err
	}
	return s.loadACL(rules)
}

func (s *Store) PrepareACL(c model.AccessACLConfig) (RuntimeChange, error) {
	var ch RuntimeChange
	steps, err := s.PlanAccessACL(c)
	if err != nil {
		return ch, err
	}
	ch.Steps = steps
	c.AllowedCIDRs, _ = cleanAccessACLCIDRs(c.AllowedCIDRs)
	if s.mock {
		prev, _ := s.GetAccessACL()
		set := func(cfg model.AccessACLConfig) error { s.mu.Lock(); defer s.mu.Unlock(); s.mockACL = cfg; return nil }
		ch.Apply = func() error { return set(c) }
		ch.Undo = func() error { return set(prev) }
		return ch, nil
	}
	rules, err := s.aclRules(c)
	if err != nil {
		return ch, err
	}
	previous := clearACL
	changed := false
	ch.Apply = func() error {
		if out, err := s.execCmd("uci", "changes"); err != nil || strings.TrimSpace(out) != "" {
			return fmt.Errorf("请先处理 UCI 未提交变更")
		}
		exists, err := s.aclTableExists()
		if err != nil {
			return err
		}
		if exists {
			raw, err := s.execCmd("nft", "-n", "-s", "list", "table", "inet", "modemlab_acl")
			if err != nil {
				return err
			}
			raw = strings.TrimSpace(raw)
			if !strings.HasPrefix(raw, aclTable+" {") || !strings.HasSuffix(raw, "}") {
				return fmt.Errorf("无法备份现有白名单")
			}
			previous = clearACL + raw + "\n"
		}
		if err := s.loadACL(rules); err != nil {
			return err
		}
		changed = true
		return nil
	}
	ch.Undo = func() error {
		if !changed {
			return nil
		}
		return s.loadACL(previous)
	}
	ch.Commit = func() error { return s.persistACL(c) }
	return ch, nil
}
