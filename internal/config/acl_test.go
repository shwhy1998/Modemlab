package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"modemlab/internal/model"
)

const savedACL = `modemlab.hardware=hardware
modemlab.hardware.led_night_mode='1'
modemlab.acl=acl
modemlab.acl.enabled='1'
modemlab.acl.protect_web='1'
modemlab.acl.protect_ssh='1'
modemlab.acl.allowed_cidrs='192.0.2.0/24 198.51.100.8/32'
`

type aclRunner struct {
	t                                         *testing.T
	uci, ssh, tables, snapshot, fail, changes string
	batches, writes                           []string
}

func newACLStore(t *testing.T) (*Store, *aclRunner) {
	t.Helper()
	s := NewStore(false)
	s.aclPath = filepath.Join(t.TempDir(), "modemlab")
	r := &aclRunner{t: t, ssh: "dropbear.main=dropbear\ndropbear.main.Port='22'", tables: "table bridge iptv_mcast_iso\n"}
	s.SetRunner(r.run)
	return s, r
}

func (r *aclRunner) run(name string, args ...string) (string, error) {
	r.t.Helper()
	if name == "uci" && args[0] == "-t" {
		if _, err := os.Stat(args[1]); err != nil {
			r.t.Fatal(err)
		}
		args = args[2:]
	}
	cmd := name + " " + strings.Join(args, " ")
	if r.fail != "" && strings.HasPrefix(cmd, r.fail) {
		return "", errors.New("simulated failure")
	}
	switch cmd {
	case "uci changes":
		return r.changes, nil
	case "uci show modemlab":
		return r.uci, nil
	case "uci show dropbear":
		return r.ssh, nil
	case "nft list tables":
		return r.tables, nil
	case "nft -n -s list table inet modemlab_acl":
		return r.snapshot, nil
	case "uci commit modemlab":
		r.writes = append(r.writes, cmd)
		return "", nil
	}
	if strings.HasPrefix(cmd, "uci set modemlab.acl") {
		r.writes = append(r.writes, cmd)
		return "", nil
	}
	if name == "nft" && len(args) == 2 && args[0] == "-f" {
		data, err := os.ReadFile(args[1])
		if err != nil {
			r.t.Fatal(err)
		}
		rules := string(data)
		if !strings.HasPrefix(rules, clearACL) || strings.Contains(rules, "iptv_mcast_iso") || strings.Contains(rules, "flush ruleset") {
			r.t.Fatal(rules)
		}
		r.batches = append(r.batches, rules)
		return "", nil
	}
	r.t.Fatalf("unexpected command: %s", cmd)
	return "", nil
}

func TestACLStartupAndSSHRefresh(t *testing.T) {
	s, r := newACLStore(t)
	r.fail = "nft"
	if err := s.InitACL(":80"); err != nil {
		t.Fatal(err)
	}
	if err := ensureUCIConfigFile(s.aclPath); err != nil {
		t.Fatal(err)
	}
	r.fail = ""
	r.uci = "modemlab.hardware=hardware"
	if err := s.InitACL(":80"); err != nil || len(r.batches) != 0 {
		t.Fatal(err, r.batches)
	}
	r.tables += aclTable + "\n"
	if err := s.InitACL(":80"); err != nil || len(r.batches) != 1 || r.batches[0] != clearACL {
		t.Fatal(err, r.batches)
	}
	r.uci = savedACL
	if err := s.InitACL("127.0.0.1:8080"); err != nil {
		t.Fatal(err)
	}
	if len(r.batches) != 2 || !strings.Contains(r.batches[1], "tcp dport { 80, 443, 8080, 22 } ip saddr != { 192.0.2.0/24, 198.51.100.8/32 } drop") {
		t.Fatal(r.batches)
	}
	r.ssh = "dropbear.main=dropbear\ndropbear.main.Port='2222'\ndropbear.@dropbear[1]=dropbear\ndropbear.@dropbear[1].Port='2223'"
	if err := s.SyncSSHACL(); err != nil || len(r.batches) != 3 || !strings.Contains(r.batches[2], "{ 80, 443, 8080, 2222, 2223 }") {
		t.Fatal(err, r.batches)
	}
	r.ssh = "dropbear.main=dropbear"
	if err := s.SyncSSHACL(); err != nil || len(r.batches) != 4 || r.batches[3] != r.batches[1] {
		t.Fatal(err, r.batches)
	}
	if len(r.writes) != 0 {
		t.Fatal("startup modified UCI", r.writes)
	}
}

func TestACLStartupErrors(t *testing.T) {
	s, r := newACLStore(t)
	if err := ensureUCIConfigFile(s.aclPath); err != nil {
		t.Fatal(err)
	}
	r.uci = savedACL
	for _, r.fail = range []string{"uci show modemlab", "uci show dropbear", "nft -f"} {
		if err := s.InitACL(":80"); err == nil {
			t.Fatal("startup ignored", r.fail)
		}
	}
	r.fail = ""
	r.ssh = "dropbear.main=dropbear\ndropbear.main.Port='invalid'"
	if err := s.InitACL(":80"); err == nil {
		t.Fatal("invalid SSH port ignored")
	}
	r.ssh = "dropbear.main=dropbear"
	for _, r.uci = range []string{"modemlab.acl=acl", strings.Replace(savedACL, "enabled='1'", "enabled='invalid'", 1), strings.Replace(savedACL, "/24", "/65", 1)} {
		if err := s.InitACL(":80"); err == nil {
			t.Fatal("malformed ACL accepted")
		}
	}
	if len(r.batches) != 0 {
		t.Fatal(r.batches)
	}
}

func TestACLConfirmAndRollback(t *testing.T) {
	s, r := newACLStore(t)
	c := model.AccessACLConfig{Enabled: true, ProtectWeb: true, AllowedCIDRs: []string{"192.0.2.9/24"}}
	ch, err := s.PrepareACL(c)
	if err != nil {
		t.Fatal(err)
	}
	if err = ch.Apply(); err != nil || len(r.batches) != 1 || len(r.writes) != 0 {
		t.Fatal(err, r.batches, r.writes)
	}
	if _, err = os.Stat(s.aclPath); !os.IsNotExist(err) {
		t.Fatal("file created before confirmation")
	}
	if err = ch.Undo(); err != nil || len(r.batches) != 2 || r.batches[1] != clearACL {
		t.Fatal(err, r.batches)
	}
	r.tables += aclTable + "\n"
	r.snapshot = aclTable + " {\n\tchain input {\n\t\ttype filter hook input priority filter; policy accept;\n\t}\n}\n"
	ch, err = s.PrepareACL(c)
	if err != nil {
		t.Fatal(err)
	}
	if err = ch.Apply(); err != nil || len(r.batches) != 3 || len(r.writes) != 0 {
		t.Fatal(err)
	}
	r.fail = "uci commit"
	if err = ch.Commit(); err == nil {
		t.Fatal("ignored failed commit")
	}
	if err = ch.Undo(); err != nil || len(r.batches) != 4 || r.batches[3] != clearACL+r.snapshot {
		t.Fatal(err, r.batches)
	}
	r.writes = nil
	r.fail = ""
	ch, err = s.PrepareACL(c)
	if err != nil {
		t.Fatal(err)
	}
	if err = ch.Apply(); err != nil {
		t.Fatal(err)
	}
	if err = ch.Commit(); err != nil || len(r.writes) != 6 || r.writes[4] != "uci set modemlab.acl.allowed_cidrs=192.0.2.0/24" || r.writes[5] != "uci commit modemlab" {
		t.Fatal(err, r.writes)
	}
}

func TestACLApplyFailures(t *testing.T) {
	s, r := newACLStore(t)
	r.tables += aclTable + "\n"
	r.snapshot = aclTable + " {\n}\n"
	for _, r.fail = range []string{"uci changes", "nft list tables", "nft -n", "nft -f"} {
		ch, err := s.PrepareACL(model.AccessACLConfig{})
		if err != nil {
			t.Fatal(err)
		}
		if ch.Apply() == nil || ch.Undo() != nil || len(r.writes) > 0 || len(r.batches) > 0 {
			t.Fatal("failure modified state", r.fail)
		}
	}
	r.fail = ""
	r.changes = "modemlab.hardware.led_night_mode='1'"
	ch, err := s.PrepareACL(model.AccessACLConfig{})
	if err != nil || ch.Apply() == nil || len(r.batches) > 0 {
		t.Fatal("did not guard outstanding UCI changes")
	}
}
