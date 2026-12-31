package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"modemlab/internal/model"
	"modemlab/internal/phy"
)

// Keep separate readback and write behavior: drivers can reject a request,
// change some parameters before failing, or silently ignore a successful write.
type testPHY struct {
	name, link, energy, flow string
	reject, partial, ignore  string
	writes                   []string
	uci                      map[string]string
	uciCommits               int
}

func (d *testPHY) run(cmd string, args ...string) (string, error) {
	if cmd == "uci" {
		if d.uci == nil {
			d.uci = map[string]string{}
		}
		if len(args) < 2 {
			return "", errors.New("bad uci args")
		}
		switch args[0] {
		case "get":
			v, ok := d.uci[args[1]]
			if !ok {
				return "", errors.New("uci: Entry not found")
			}
			return v, nil
		case "set":
			k, v, ok := strings.Cut(args[1], "=")
			if !ok {
				return "", errors.New("bad uci set")
			}
			d.uci[k] = v
			return "", nil
		case "delete":
			prefix := args[1]
			delete(d.uci, prefix)
			for k := range d.uci {
				if strings.HasPrefix(k, prefix+".") {
					delete(d.uci, k)
				}
			}
			return "", nil
		case "commit":
			d.uciCommits++
			return "", nil
		case "show":
			return "", nil
		default:
			panic("uci " + strings.Join(args, " "))
		}
	}
	if cmd != "ethtool" {
		panic(cmd)
	}
	switch args[0] {
	case d.name:
		return d.link, nil
	case "--show-eee":
		if d.energy == "" {
			return "", errors.New("Cannot get EEE settings: Not supported")
		}
		return d.energy, nil
	case "-a":
		return d.flow, nil
	}
	d.writes = append(d.writes, strings.Join(args, " "))
	if args[0] == d.reject {
		return "", errors.New("driver rejected")
	}
	if args[0] == d.ignore {
		return "", nil
	}
	switch args[0] {
	case "-s":
		pauseNo := strings.Contains(d.link, "Supported pause frame use: No")
		d.link = "Auto-negotiation: " + args[3]
		if args[3] == "off" {
			d.link += fmt.Sprintf("\nSpeed: %sMb/s\nDuplex: %s", args[5], args[7])
		}
		if pauseNo {
			d.link += "\n\tSupported pause frame use: No"
		}
	case "--set-eee":
		if args[3] == "on" {
			d.energy = "EEE status: enabled - inactive"
		} else {
			d.energy = "EEE status: disabled"
		}
	case "-A":
		d.flow = fmt.Sprintf("Autonegotiate: %s\nRX: %s\nTX: %s", args[3], args[5], args[7])
	default:
		panic(strings.Join(args, " "))
	}
	if args[0] == d.partial {
		d.partial = ""
		if args[0] == "-A" {
			d.flow = "Autonegotiate: on\nRX: on\nTX: off"
		}
		return "", errors.New("partial failure")
	}
	return "", nil
}

func newTestPHY(t *testing.T, name string) (*Store, *testPHY) {
	t.Helper()
	s := NewStore(false)
	s.configPath = filepath.Join(t.TempDir(), "modemlab")
	d := &testPHY{
		name:   name,
		link:   "Speed: 2500Mb/s\nDuplex: Full\nAuto-negotiation: on",
		energy: "EEE status: enabled - inactive\nTx LPI: disabled",
		flow:   "Autonegotiate: on\nRX: off\nTX: off\nRX negotiated: on",
		uci:    map[string]string{},
	}
	if name != "lan1" {
		d.link = "Speed: Unknown!\nDuplex: Unknown! (255)\nAuto-negotiation: on"
		d.energy = ""
		d.flow = "Autonegotiate: on\nRX: on\nTX: off"
	}
	s.SetRunner(d.run)
	return s, d
}

func TestPHYRealFormats(t *testing.T) {
	s, d := newTestPHY(t, "lan2")
	st := phy.Read(s.execCmd, d.name)
	if !st.AutoKnown || !st.Auto || st.EEEKnown || !st.PauseKnown || !st.RX || st.TX {
		t.Fatalf("bad snapshot %+v", st)
	}
	c := model.PortPHYConfig{Name: d.name, AutoNeg: true}
	ch, err := s.PreparePHY(c)
	if err != nil {
		t.Fatal(err)
	}
	if err := ch.Apply(); err != nil {
		t.Fatal(err)
	}
	if d.uci["modemlab.phy_lan2"] != "phy" || d.uci["modemlab.phy_lan2.autoneg"] != "1" || d.uci["modemlab.phy_lan2.pause"] != "0" {
		t.Fatalf("unexpected persisted uci: %+v", d.uci)
	}
	if _, hasEEE := d.uci["modemlab.phy_lan2.eee"]; hasEEE {
		t.Fatalf("unsupported eee should not be persisted: %+v", d.uci)
	}
	if err := ch.Undo(); err != nil || strings.Join(d.writes, ";") != "-A lan2 autoneg on rx off tx off;-A lan2 autoneg on rx on tx off" {
		t.Fatal(d.writes, err)
	}
	if len(d.uci) != 0 {
		t.Fatalf("undo should delete newly created phy uci section, got %+v", d.uci)
	}
	c.EEE = true
	if _, err := s.PreparePHY(c); err == nil {
		t.Fatal("unsupported EEE was accepted")
	}
	c.EEE = false
	c.AutoNeg = false
	c.SpeedMbps = 100
	c.Pause = true
	ch, err = s.PreparePHY(c)
	if err != nil || len(ch.Steps) != 2 || !strings.Contains(ch.Steps[0], "autoneg off") || !strings.Contains(ch.Steps[1], "uci commit modemlab") {
		t.Fatal(ch.Steps, err)
	}

	// Real F7005TV3 lan1 npu driver reports "Supported pause frame use: No".
	s1, d1 := newTestPHY(t, "lan1")
	d1.link = "Speed: 2500Mb/s\nDuplex: Full\nAuto-negotiation: on\n\tSupported pause frame use: No"
	st1 := phy.Read(s1.execCmd, d1.name)
	if !st1.PauseUnsupported || st1.PauseKnown {
		t.Fatalf("expected lan1 pause unsupported, got %+v", st1)
	}
	if _, err := s1.PreparePHY(model.PortPHYConfig{Name: "lan1", AutoNeg: true, Pause: true}); err == nil || !strings.Contains(err.Error(), "不支持流控") {
		t.Fatalf("expected unsupported pause error, got %v", err)
	}
}

func TestPHYPartialWrites(t *testing.T) {
	for _, op := range []string{"-s", "--set-eee", "-A"} {
		for _, mode := range []string{"reject", "partial", "ignore"} {
			t.Run(op+"/"+mode, func(t *testing.T) {
				s, d := newTestPHY(t, "lan1")
				switch mode {
				case "reject":
					d.reject = op
				case "partial":
					d.partial = op
				case "ignore":
					d.ignore = op
				}
				old := phy.Read(s.execCmd, d.name)
				if !old.AutoKnown || !old.Auto || !old.EEEKnown || !old.EEE || !old.PauseKnown || old.RX || old.TX {
					t.Fatal(old)
				}
				ch, err := s.PreparePHY(model.PortPHYConfig{Name: d.name, SpeedMbps: 1000, Pause: true})
				if err != nil {
					t.Fatal(err)
				}
				if err := ch.Apply(); err == nil || !strings.Contains(err.Error(), op) {
					t.Fatalf("driver issue undetected: %v %v", err, d.writes)
				}
				if len(d.uci) != 0 {
					t.Fatalf("failed ethtool apply must not persist uci: %+v", d.uci)
				}
				if err := ch.Undo(); err != nil {
					t.Fatal(err)
				}
				got := phy.Read(s.execCmd, d.name)
				if !got.AutoKnown || !got.Auto || got.Energy != old.Energy || got.Flow != old.Flow {
					t.Fatalf("incomplete undo: %+v %v", got, d.writes)
				}
				if op == "-s" && mode != "partial" && len(d.writes) != 1 {
					t.Fatal("unnecessary renegotiation", d.writes)
				}
			})
		}
	}
}

func TestPHYUndoRetry(t *testing.T) {
	s, d := newTestPHY(t, "lan1")
	ch, err := s.PreparePHY(model.PortPHYConfig{Name: d.name, SpeedMbps: 1000, Pause: true})
	if err != nil {
		t.Fatal(err)
	}
	if err = ch.Apply(); err != nil {
		t.Fatal(err)
	}
	d.ignore = "--set-eee"
	if err = ch.Undo(); err == nil {
		t.Fatal("missed failed restore")
	}
	d.writes = nil
	d.ignore = ""
	if err = ch.Undo(); err != nil || strings.Join(d.writes, ";") != "--set-eee lan1 eee on" {
		t.Fatal(d.writes, err)
	}
	if len(d.uci) != 0 {
		t.Fatalf("expected uci cleaned after undo, got %+v", d.uci)
	}
}

func TestPHYUndoRestoresPreviousUCI(t *testing.T) {
	s, d := newTestPHY(t, "lan1")
	d.uci["modemlab.phy_lan1"] = "phy"
	d.uci["modemlab.phy_lan1.autoneg"] = "1"
	d.uci["modemlab.phy_lan1.eee"] = "1"
	d.uci["modemlab.phy_lan1.pause"] = "0"

	ch, err := s.PreparePHY(model.PortPHYConfig{Name: "lan1", AutoNeg: false, SpeedMbps: 1000, EEE: false, Pause: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := ch.Apply(); err != nil {
		t.Fatal(err)
	}
	if d.uci["modemlab.phy_lan1.autoneg"] != "0" || d.uci["modemlab.phy_lan1.speed"] != "1000" || d.uci["modemlab.phy_lan1.eee"] != "0" || d.uci["modemlab.phy_lan1.pause"] != "1" {
		t.Fatalf("unexpected uci after apply: %+v", d.uci)
	}
	if err := ch.Undo(); err != nil {
		t.Fatal(err)
	}
	if d.uci["modemlab.phy_lan1.autoneg"] != "1" || d.uci["modemlab.phy_lan1.eee"] != "1" || d.uci["modemlab.phy_lan1.pause"] != "0" {
		t.Fatalf("unexpected uci after undo: %+v", d.uci)
	}
	if _, hasSpeed := d.uci["modemlab.phy_lan1.speed"]; hasSpeed {
		t.Fatalf("undo should remove speed option when restoring autoneg=1: %+v", d.uci)
	}
}

func TestForcedPHY(t *testing.T) {
	s, d := newTestPHY(t, "lan1")
	d.link = "Auto-negotiation: off\nSpeed: 100Mb/s\nDuplex: Half"
	d.energy = "EEE status: disabled\nTx LPI: enabled"
	snap := phy.Read(s.execCmd, d.name)
	if !snap.AutoKnown || snap.Auto || !snap.EEEKnown || snap.EEE {
		t.Fatal(snap)
	}
	ch, err := s.PreparePHY(model.PortPHYConfig{Name: d.name, AutoNeg: true})
	if err != nil || ch.Apply() != nil || ch.Undo() != nil || strings.Join(d.writes, ";") != "-s lan1 autoneg on;-s lan1 autoneg off speed 100 duplex half" {
		t.Fatal(d.writes, err)
	}
	ch, err = s.PreparePHY(model.PortPHYConfig{Name: d.name, SpeedMbps: 100, EEE: true})
	if err != nil || len(ch.Steps) != 2 || !strings.Contains(ch.Steps[0], "--set-eee") || !strings.Contains(ch.Steps[1], "uci commit modemlab") {
		t.Fatal(ch.Steps, err)
	}
	d.link = "Auto-negotiation: off\nSpeed: Unknown!"
	if _, err = s.PreparePHY(model.PortPHYConfig{Name: d.name, AutoNeg: true}); err == nil {
		t.Fatal("accepted incomplete snapshot")
	}
}

func TestRestorePersistedHardware(t *testing.T) {
	s, d := newTestPHY(t, "lan1")
	d.link = "Speed: 2500Mb/s\nDuplex: Full\nAuto-negotiation: on\n\tSupported pause frame use: No"
	d.uci["modemlab.hardware.led_night_mode"] = "1"
	d.uci["modemlab.phy_lan1"] = "phy"
	d.uci["modemlab.phy_lan1.autoneg"] = "0"
	d.uci["modemlab.phy_lan1.speed"] = "1000"
	d.uci["modemlab.phy_lan1.eee"] = "0"
	d.uci["modemlab.phy_lan1.pause"] = "1" // should be skipped because lan1 pause is unsupported

	ledsDir := t.TempDir()
	mkLED := func(name, trig, bright string) {
		p := filepath.Join(ledsDir, name)
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(p, "trigger"), []byte(trig), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(p, "brightness"), []byte(bright), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mkLED("blue-power", "none [default-on]", "1")
	mkLED("blue-lan1", "none [netdev]", "1")
	mkLED("red-los", "[none] default-on", "1")
	s.ledsDir = ledsDir

	if errs := s.RestorePersistedHardware(); len(errs) != 0 {
		t.Fatalf("unexpected restore errors: %v", errs)
	}
	wantWrites := "-s lan1 autoneg off speed 1000 duplex full;--set-eee lan1 eee off"
	if got := strings.Join(d.writes, ";"); got != wantWrites {
		t.Fatalf("restore writes = %q, want %q", got, wantWrites)
	}

	readFile := func(name, file string) string {
		b, err := os.ReadFile(filepath.Join(ledsDir, name, file))
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(b))
	}
	if readFile("blue-power", "brightness") != "0" || readFile("blue-power", "trigger") != "none" {
		t.Fatalf("blue-power should be off")
	}
	if readFile("blue-lan1", "brightness") != "0" || readFile("blue-lan1", "trigger") != "none" {
		t.Fatalf("blue-lan1 should be off")
	}
	if readFile("red-los", "brightness") != "1" {
		t.Fatalf("red-los must be skipped in night mode")
	}

	// Second call should be idempotent for PHY (no extra ethtool writes).
	d.writes = nil
	if errs := s.RestorePersistedHardware(); len(errs) != 0 {
		t.Fatalf("unexpected second restore errors: %v", errs)
	}
	if len(d.writes) != 0 {
		t.Fatalf("expected idempotent restore with 0 writes, got %v", d.writes)
	}
}
