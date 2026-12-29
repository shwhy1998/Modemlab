// Package phy parses ethtool output shared by telemetry and reversible writes.
package phy

import (
	"strconv"
	"strings"
)

type State struct {
	Link
	Energy
	Flow
}

type Link struct {
	Auto, AutoKnown  bool
	Speed            int
	Duplex           string
	PauseUnsupported bool
}

type Energy struct {
	EEE, EEEKnown bool
}

type Flow struct {
	RX, TX, PauseAuto, PauseKnown bool
}

func field(raw, key string) string {
	for _, line := range strings.Split(raw, "\n") {
		label, value, ok := strings.Cut(line, ":")
		if ok && strings.EqualFold(strings.TrimSpace(label), key) {
			return strings.ToLower(strings.TrimSpace(value))
		}
	}
	return ""
}

func flag(raw, key string) (bool, bool) {
	v := field(raw, key)
	return v == "on", v == "on" || v == "off"
}

func Read(run func(string, ...string) (string, error), name string) State {
	link := ReadLink(run, name)
	energy := ReadEnergy(run, name)
	flow := ReadFlow(run, name)
	if link.PauseUnsupported {
		flow.PauseKnown = false
		flow.RX, flow.TX = false, false
	}
	return State{link, energy, flow}
}

// Use targeted reads during writes so checking a single option does not
// require querying unrelated, potentially unsupported driver features.
func ReadLink(run func(string, ...string) (string, error), name string) Link {
	var s Link
	if raw, err := run("ethtool", name); err == nil {
		s.Auto, s.AutoKnown = flag(raw, "Auto-negotiation")
		s.Duplex = field(raw, "Duplex")
		s.Speed, _ = strconv.Atoi(strings.TrimSuffix(field(raw, "Speed"), "mb/s"))
		s.PauseUnsupported = field(raw, "Supported pause frame use") == "no"
	}
	return s
}

func ReadEnergy(run func(string, ...string) (string, error), name string) Energy {
	var s Energy
	if raw, err := run("ethtool", "--show-eee", name); err == nil {
		fields := strings.Fields(field(raw, "EEE status"))
		if len(fields) == 0 {
			// ZWRT ethtool omits the "EEE status:" label and emits status directly after "EEE settings for <dev>:".
			sawHeader := false
			for _, line := range strings.Split(raw, "\n") {
				t := strings.TrimSpace(line)
				if t == "" {
					continue
				}
				if !sawHeader {
					if strings.HasPrefix(strings.ToLower(t), "eee settings for ") {
						sawHeader = true
					}
					continue
				}
				fields = strings.Fields(strings.ToLower(t))
				break
			}
		}
		if len(fields) == 0 {
			return s
		}
		switch fields[0] {
		case "enabled":
			s.EEE, s.EEEKnown = true, true
		case "disabled":
			s.EEEKnown = true
		}
	}
	return s
}

func ReadFlow(run func(string, ...string) (string, error), name string) Flow {
	var s Flow
	if raw, err := run("ethtool", "-a", name); err == nil {
		rx, r := flag(raw, "RX")
		tx, t := flag(raw, "TX")
		auto, a := flag(raw, "Autonegotiate")
		s.RX, s.TX, s.PauseAuto, s.PauseKnown = rx, tx, auto, r && t && a
	}
	return s
}
