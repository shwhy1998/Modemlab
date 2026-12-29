package config

import (
	"errors"
	"fmt"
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
}

func (d *testPHY) run(cmd string, args ...string) (string, error) {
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
		d.link = "Auto-negotiation: " + args[3]
		if args[3] == "off" {
			d.link += fmt.Sprintf("\nSpeed: %sMb/s\nDuplex: %s", args[5], args[7])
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

func newTestPHY(name string) (*Store, *testPHY) {
	s := NewStore(false)
	d := &testPHY{name: name, link: "Speed: 2500Mb/s\nDuplex: Full\nAuto-negotiation: on", energy: "EEE status: enabled - inactive\nTx LPI: disabled", flow: "Autonegotiate: on\nRX: off\nTX: off\nRX negotiated: on"}
	if name != "lan1" {
		d.link = "Speed: Unknown!\nDuplex: Unknown! (255)\nAuto-negotiation: on"
		d.energy = ""
		d.flow = "Autonegotiate: on\nRX: on\nTX: off"
	}
	s.SetRunner(d.run)
	return s, d
}

func TestPHYRealFormats(t *testing.T) {
	s, d := newTestPHY("lan2")
	st := phy.Read(s.execCmd, d.name)
	if !st.AutoKnown || !st.Auto || st.EEEKnown || !st.PauseKnown || !st.RX || st.TX {
		t.Fatalf("bad snapshot %+v", st)
	}
	c := model.PortPHYConfig{Name: d.name, AutoNeg: true}
	ch, err := s.PreparePHY(c)
	if err != nil {
		t.Fatal(err)
	}
	if ch.Apply() != nil || ch.Undo() != nil || strings.Join(d.writes, ";") != "-A lan2 autoneg on rx off tx off;-A lan2 autoneg on rx on tx off" {
		t.Fatal(d.writes)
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
	if err != nil || len(ch.Steps) != 1 || !strings.Contains(ch.Steps[0], "autoneg off") {
		t.Fatal(ch.Steps, err)
	}

	// Real F7005TV3 lan1 npu driver reports "Supported pause frame use: No".
	s1, d1 := newTestPHY("lan1")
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
				s, d := newTestPHY("lan1")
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
	s, d := newTestPHY("lan1")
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
}

func TestForcedPHY(t *testing.T) {
	s, d := newTestPHY("lan1")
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
	if err != nil || len(ch.Steps) != 1 || !strings.Contains(ch.Steps[0], "--set-eee") {
		t.Fatal(ch.Steps, err)
	}
	d.link = "Auto-negotiation: off\nSpeed: Unknown!"
	if _, err = s.PreparePHY(model.PortPHYConfig{Name: d.name, AutoNeg: true}); err == nil {
		t.Fatal("accepted incomplete snapshot")
	}
}
